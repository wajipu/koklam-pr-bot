package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const botHeader = "### 🤖 Codex CLI Review"

var (
	triggerRe  = regexp.MustCompile(`(?i)(?:^|\s)(?:[/@]koklam-pr-bot(?:\[bot\])?(?:\s|$|[,.:;!?，。：；！？])|[/@]codex\s+review\b)`)
	sessionRe  = regexp.MustCompile(`(?i)(?:<!--\s*agent-session\s*:\s*|agent-session\s*:\s*)(claude|codex|agy|pi|opencode|[a-z0-9_-]+)\s*:\s*([A-Za-z0-9_./-]+)`)
	noSquashRe = regexp.MustCompile(`(?i)(勿\s*squash|不要\s*squash|保留提交|no\s*squash|use\s+merge\s+commit)`)
	noMergeRe  = regexp.MustCompile(`(?i)(勿自动合并|不要自动合并|do\s+not\s+auto[\s-]?merge|\[wip\])`)
	testHeadRe = regexp.MustCompile(`(?i)^#{1,3}\s*(待测试功能清单|测试清单|验收清单|Test Checklist)`)
	bulletRe   = regexp.MustCompile(`^[-*]\s*(?:\[[ xX]\]\s*)?(.+)$`)

	supportedAgents = map[string]bool{
		"claude": true, "codex": true, "agy": true, "pi": true, "opencode": true,
	}
)


// MARK: - Config & State

type CustomAgentSpec struct {
	Resume []string `json:"resume"`
	Fresh  []string `json:"fresh"`
}

type RepoBetaHookConfig struct {
	Branch          string `json:"branch,omitempty"`           // default "develop"
	Script          string `json:"script"`                     // e.g. ~/.koklam-pr-bot/scripts/deploy-miniapps-beta.sh
	DebounceMinutes *int   `json:"debounce_minutes,omitempty"` // nil -> cfg.BetaDebounceMinutes (default 5); 0 -> immediate
	Enabled         *bool  `json:"enabled,omitempty"`          // default true
}

type Config struct {
	Repos                []string                   `json:"repos"`
	WatchOrgs            []string                   `json:"watch_orgs,omitempty"`   // GitHub orgs to auto-discover repos with open PRs (e.g. ["koklam-saas"])
	IgnoreRepos          []string                   `json:"ignore_repos,omitempty"` // Repos excluded from org auto-discovery (e.g. ["koklam-saas/vben"])
	SkipBotPRs           *bool                      `json:"skip_bot_prs,omitempty"` // Default true: ignore dependabot / bot-authored PRs
	LocalRepoMap         map[string]string          `json:"local_repo_map"`
	AutoReview           *bool                      `json:"auto_review"`
	CommentTrigger       *bool                      `json:"comment_trigger"`
	AutoFix              *bool                      `json:"auto_fix"`
	AutoMerge            *bool                      `json:"auto_merge"`
	FallbackNewSession   *bool                      `json:"fallback_new_session"`
	LiveStatusComment    *bool                      `json:"live_status_comment"`
	SkipDraft            *bool                      `json:"skip_draft"`
	GitHubAppID          string                     `json:"github_app_id"`
	GitHubAppPrivateKey  string                     `json:"github_app_private_key"`
	TriggerMentions      []string                   `json:"trigger_mentions"`
	FallbackFixer        string                     `json:"fallback_fixer"`
	MaxFixRounds         int                        `json:"max_fix_rounds"`
	IgnoreBranchPrefixes []string                   `json:"ignore_branch_prefixes"`
	AllowedCommenters    []string                   `json:"allowed_commenters"`
	ReviewAgent          string                     `json:"review_agent"`
	ReviewModel          string                     `json:"review_model"`
	ReasoningEffort      string                     `json:"reasoning_effort"`
	TimeoutSeconds       int                        `json:"timeout_seconds"`
	FixTimeoutSeconds    int                        `json:"fix_timeout_seconds"`
	MaxDiffChars         int                        `json:"max_diff_chars"`
	Port                 int                        `json:"port"`
	PollIntervalSeconds  int                        `json:"poll_interval_seconds"`
	Concurrency          int                        `json:"concurrency"`
	GhBin                string                     `json:"gh_bin"`
	CodexBin             string                     `json:"codex_bin"`
	ClaudeBin            string                     `json:"claude_bin"`
	AgyBin               string                     `json:"agy_bin"`
	PiBin                string                     `json:"pi_bin"`
	OpencodeBin          string                     `json:"opencode_bin"`
	CustomAgents         map[string]CustomAgentSpec `json:"custom_agents"`
	BetaDeployMode       string                        `json:"beta_deploy_mode"`             // local_script | codeup | disabled
	BetaDeployScript     string                        `json:"beta_deploy_script"`           // e.g. ~/.koklam-pr-bot/scripts/deploy-koklam-beta.sh
	BetaDebounceMinutes  *int                          `json:"beta_debounce_minutes"`        // default 5
	ReleaseDeployHost    string                        `json:"release_deploy_host,omitempty"`   // default koklam_release
	ReleaseDeployScript  string                        `json:"release_deploy_script,omitempty"` // default ~/.koklam-pr-bot/scripts/deploy-koklam-release.sh
	RepoBetaHooks        map[string]RepoBetaHookConfig `json:"repo_beta_hooks,omitempty"`    // per-repo post-merge Beta deploy hooks
	DBMigrationMode      string                        `json:"db_migration_mode"`       // auto_tiered | manual_approve | disabled
	DBMigrationScript    string                     `json:"db_migration_script"`   // e.g. ~/.koklam-pr-bot/scripts/run-beta-migration.sh
	Servers              []ServerTargetConfig       `json:"servers,omitempty"`     // configurable multi-server health targets
}

func boolDefault(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func intDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

type SessionBinding struct {
	Agent     string `json:"agent"`
	SessionID string `json:"session_id"`
}

type TokenUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	CachedTokens int64 `json:"cached_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"` // net uncached tokens: (input - cached) + output
	GrossTokens  int64 `json:"gross_tokens"` // gross context including cache hits
}

func (u *TokenUsage) add(other TokenUsage) {
	u.InputTokens += other.InputTokens
	u.CachedTokens += other.CachedTokens
	u.OutputTokens += other.OutputTokens
	uncached := u.InputTokens - u.CachedTokens
	if uncached < 0 {
		uncached = 0
	}
	u.TotalTokens = uncached + u.OutputTokens
	u.GrossTokens = u.InputTokens + u.OutputTokens
}

type DecisionItem struct {
	ID           string  `json:"id"`
	CreatedAt    string  `json:"created_at"`
	Repo         string  `json:"repo"`
	ShortRepo    string  `json:"short_repo"`
	Number       int     `json:"number"`
	Title        string  `json:"title"`
	URL          string  `json:"url"`
	Sha8         string  `json:"sha8"`
	Reason       string  `json:"reason"` // needs_decision | max_rounds | session_unresumable
	Question     string  `json:"question"`
	Context      string  `json:"context"`
	AgentSession *string `json:"agent_session,omitempty"`
}

type ResolvedDecision struct {
	ID         string `json:"id"`
	ResolvedAt string `json:"resolved_at"`
	Repo       string `json:"repo"`
	ShortRepo  string `json:"short_repo"`
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Question   string `json:"question"`
	ReplyText  string `json:"reply_text"`
	Action     string `json:"action"` // authorize_fix | merge | dismiss
	ResultNote string `json:"result_note"`
}

type ChatMessage struct {
	ID    string `json:"id"`
	Role  string `json:"role"` // user | assistant | event
	At    string `json:"at"`
	Text  string `json:"text"`
	Badge string `json:"badge,omitempty"`
}

type TimelineEvent struct {
	ID      string `json:"id"`
	At      string `json:"at"`
	Kind    string `json:"kind"` // added | started | done | failed | fix_started | fix_done | fix_failed | decision | commented
	Actor   string `json:"actor,omitempty"`
	Pill    string `json:"pill,omitempty"`
	Summary string `json:"summary"`
	Detail  string `json:"detail,omitempty"`
	Repo    string `json:"repo,omitempty"`
	Number  int    `json:"number,omitempty"`
	URL     string `json:"url,omitempty"`
}

type State struct {
	SeenAuto          map[string]string         `json:"seen_auto"`
	SeenCmd           map[string]string         `json:"seen_cmd"`
	FixRounds         map[string]int            `json:"fix_rounds"`
	PendingMerges     map[string]string         `json:"pending_merges"`
	SessionBindings   map[string]SessionBinding `json:"session_bindings"`
	TotalUsage        TokenUsage                `json:"total_usage"`
	DailyUsage        map[string]TokenUsage     `json:"daily_usage"`
	PendingDecisions  []DecisionItem            `json:"pending_decisions"`
	ResolvedDecisions []ResolvedDecision        `json:"resolved_decisions"`
	ChatMessages         []ChatMessage     `json:"chat_messages"`
	TimelineEvents       []TimelineEvent   `json:"timeline_events"`
	PendingBetaDeployAt  string            `json:"pending_beta_deploy_at,omitempty"`
	PendingRepoBetaHooks map[string]string `json:"pending_repo_beta_hooks,omitempty"`
}

// MARK: - GitHub PR JSON

type GHCommentAuthor struct {
	Login string `json:"login"`
	IsBot bool   `json:"is_bot,omitempty"`
}

type GHComment struct {
	ID        string          `json:"id"`
	Body      string          `json:"body"`
	CreatedAt string          `json:"createdAt"`
	Author    GHCommentAuthor `json:"author"`
}

type GHPR struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	URL         string          `json:"url"`
	Body        string          `json:"body"`
	HeadRefName string          `json:"headRefName"`
	HeadRefOid  string          `json:"headRefOid"`
	BaseRefName string          `json:"baseRefName"`
	IsDraft     bool            `json:"isDraft"`
	UpdatedAt   string          `json:"updatedAt"`
	Author      GHCommentAuthor `json:"author"`
	Comments    []GHComment     `json:"comments"`
}

// MARK: - API Models (100% compatible with SwiftUI MenuBar app)

type PipelineStep struct {
	Name        string `json:"name"`
	Status      string `json:"status"` // done | running | failed | skipped
	Detail      string `json:"detail"`
	DurationSec int    `json:"duration_sec"`
	At          string `json:"at"`
}

type ActiveTask struct {
	ID           string         `json:"id"`
	WorkerID     int            `json:"worker_id"`
	Repo         string         `json:"repo"`
	ShortRepo    string         `json:"short_repo"`
	Number       int            `json:"number"`
	Title        string         `json:"title"`
	URL          string         `json:"url"`
	Sha8         string         `json:"sha8"`
	SourceKind   string         `json:"source_kind"` // auto | comment | manual
	TriggerInfo  string         `json:"trigger_info"`
	AgentSession *string        `json:"agent_session,omitempty"`
	StartedAt    string         `json:"started_at"`
	StartedTS    float64        `json:"started_ts"`
	Stage        string         `json:"stage"`
	ElapsedSec   int            `json:"elapsed_sec"`
	LiveLines    []string       `json:"live_lines"`
	Steps        []PipelineStep `json:"steps"`
}

type QueuedTask struct {
	ID          string `json:"id"`
	Repo        string `json:"repo"`
	ShortRepo   string `json:"short_repo"`
	Number      int    `json:"number"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Sha8        string `json:"sha8"`
	TriggerInfo string `json:"trigger_info"`
	StateKey    string `json:"state_key"`
}

type OpenPR struct {
	ID           string  `json:"id"`
	Repo         string  `json:"repo"`
	ShortRepo    string  `json:"short_repo"`
	Number       int     `json:"number"`
	Title        string  `json:"title"`
	URL          string  `json:"url"`
	Head         string  `json:"head"`
	Base         string  `json:"base"`
	Sha8         string  `json:"sha8"`
	IsDraft      bool    `json:"is_draft"`
	UpdatedAt    string  `json:"updated_at"`
	Reviewed     bool    `json:"reviewed"`
	AgentSession *string `json:"agent_session,omitempty"`
}

type HistoryItem struct {
	ID            string         `json:"id"`
	FinishedAt    string         `json:"finished_at"`
	DurationSec   int            `json:"duration_sec"`
	OK            bool           `json:"ok"`
	Verdict       string         `json:"verdict"`
	Outcome       string         `json:"outcome"` // merged | fixed | passed | changes | failed
	SourceKind    string         `json:"source_kind"`
	FixerAgent    string         `json:"fixer_agent,omitempty"`
	Merged        bool           `json:"merged"`
	MergeNote     string         `json:"merge_note"`
	FixDispatched bool           `json:"fix_dispatched"`
	FixNote       string         `json:"fix_note"`
	TestChecklist []string       `json:"test_checklist"`
	Steps         []PipelineStep `json:"steps"`
	Usage         *TokenUsage    `json:"usage,omitempty"`
	Repo          string         `json:"repo"`
	ShortRepo     string         `json:"short_repo"`
	Number        int            `json:"number"`
	Title         string         `json:"title"`
	URL           string         `json:"url"`
	Sha8          string         `json:"sha8"`
	TriggerInfo   string         `json:"trigger_info"`
	Summary       string         `json:"summary"`
	Body          string         `json:"body"`
}

type Snapshot struct {
	Status       string        `json:"status"`
	Paused       bool          `json:"paused"`
	Concurrency  int           `json:"concurrency"`
	AutoMerge    bool          `json:"auto_merge"`
	AutoFix      bool          `json:"auto_fix"`
	LastScanAt   *string       `json:"last_scan_at"`
	NextScanIn   *int          `json:"next_scan_in_sec"`
	Repos        []string      `json:"repos"`
	ActiveTasks  []ActiveTask  `json:"active_tasks"`
	PendingQueue []QueuedTask  `json:"pending_queue"`
	OpenPRs      []OpenPR      `json:"open_prs"`
	History          []HistoryItem  `json:"history"`
	Logs             []string       `json:"logs"`
	TodayUsage        TokenUsage         `json:"today_usage"`
	TotalUsage        TokenUsage         `json:"total_usage"`
	PendingDecisions  []DecisionItem     `json:"pending_decisions"`
	ResolvedDecisions []ResolvedDecision `json:"resolved_decisions"`
	ChatMessages      []ChatMessage       `json:"chat_messages"`
	TimelineEvents    []TimelineEvent     `json:"timeline_events"`
	CodeupSyncInSec   int                    `json:"codeup_sync_pending_sec"`
	BetaHealth        *BetaHealthSnapshot    `json:"beta_health,omitempty"`
	ServersHealth     []ServerHealthSnapshot `json:"servers_health,omitempty"`
}

type reviewJob struct {
	Repo        string
	PR          GHPR
	StateKey    string
	Marker      string
	TriggerInfo string
}

// MARK: - Bot Runtime

type cachedInstallToken struct {
	Token     string
	ExpiresAt time.Time
}

type Bot struct {
	mu           sync.Mutex
	dataDir      string
	worktreesDir string
	configPath   string
	statePath    string
	historyPath  string

	cfg           Config
	state         State
	history       []HistoryItem
	logs          []string
	paused        bool
	scanning      bool
	activeTasks   map[string]*ActiveTask
	pendingQueue  []QueuedTask
	openPRs       []OpenPR
	lastScanAt    *string
	nextScanTime  time.Time
	enqueuedKeys    map[string]bool
	appTokens       map[string]cachedInstallToken
	localCheckMu       sync.Mutex
	dbMigrationMu      sync.Mutex
	migrationApprovals map[string]bool
	depStateCache      map[string]prStateCacheEntry
	depResumeTried     map[string]bool
	codeupSyncTimer    *time.Timer
	codeupSyncAt       time.Time
	repoHookTimers     map[string]*time.Timer
	repoHookGen        map[string]uint64
	repoHookAt         map[string]time.Time
	repoHookMu         map[string]*sync.Mutex
	repoHookRunner     func(cfg Config, repo string, hook RepoBetaHookConfig) (bool, string)
	repoHookDelayUnit  time.Duration // optional test override; 0 defaults to time.Minute
	betaHealth         *BetaHealthSnapshot
	serversHealth    []ServerHealthSnapshot
	lastAutoMergeTry map[string]string

	wakeScan        chan struct{}
	wakeServerProbe chan struct{}
	jobCh           chan reviewJob
}

func newBot() *Bot {
	home, _ := os.UserHomeDir()
	dataDir := os.Getenv("KOKLAM_PR_BOT_HOME")
	if dataDir == "" {
		dataDir = os.Getenv("CODEX_PR_BOT_HOME")
	}
	if dataDir == "" {
		primary := filepath.Join(home, ".koklam-pr-bot")
		legacy := filepath.Join(home, ".codex-pr-bot")
		if _, err := os.Stat(primary); err == nil {
			dataDir = primary
		} else if _, err := os.Stat(legacy); err == nil {
			dataDir = legacy
		} else {
			dataDir = primary
		}
	}
	_ = os.MkdirAll(dataDir, 0o755)

	b := &Bot{
		dataDir:      dataDir,
		worktreesDir: filepath.Join(dataDir, "worktrees"),
		configPath:   filepath.Join(dataDir, "config.json"),
		statePath:    filepath.Join(dataDir, "state.json"),
		historyPath:  filepath.Join(dataDir, "history.json"),
		activeTasks:        make(map[string]*ActiveTask),
		enqueuedKeys:       make(map[string]bool),
		appTokens:          make(map[string]cachedInstallToken),
		migrationApprovals: make(map[string]bool),
		depStateCache:      make(map[string]prStateCacheEntry),
		depResumeTried:     make(map[string]bool),
		repoHookTimers:     make(map[string]*time.Timer),
		repoHookGen:        make(map[string]uint64),
		repoHookAt:         make(map[string]time.Time),
		repoHookMu:         make(map[string]*sync.Mutex),
		nextScanTime:       time.Now().Add(3 * time.Second),
		wakeScan:           make(chan struct{}, 1),
		wakeServerProbe:    make(chan struct{}, 1),
		jobCh:              make(chan reviewJob, 128),
	}
	b.reloadConfig()
	b.loadState()
	b.loadHistory()
	return b
}

func nowISO() string {
	return time.Now().Format("2006-01-02T15:04:05")
}

func shortRepoName(repo string) string {
	parts := strings.Split(repo, "/")
	return parts[len(parts)-1]
}

func shaPrefix(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func findBin(configured, name string, fallbacks []string) string {
	if configured != "" {
		exp := expandHome(configured)
		if _, err := os.Stat(exp); err == nil {
			return exp
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, fb := range fallbacks {
		exp := expandHome(fb)
		if _, err := os.Stat(exp); err == nil {
			return exp
		}
	}
	return name
}

func writeJSONAtomic(path string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		_ = os.Rename(tmp, path)
	}
}

func (b *Bot) log(msg string) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	b.mu.Lock()
	b.logs = append(b.logs, line)
	if len(b.logs) > 250 {
		b.logs = b.logs[len(b.logs)-250:]
	}
	b.mu.Unlock()
	fmt.Println(line)
}

func (b *Bot) reloadConfig() Config {
	var cfg Config
	if raw, err := os.ReadFile(b.configPath); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}
	b.mu.Lock()
	b.cfg = cfg
	b.mu.Unlock()
	return cfg
}

func (b *Bot) loadState() {
	b.state = State{
		SeenAuto:             make(map[string]string),
		SeenCmd:              make(map[string]string),
		FixRounds:            make(map[string]int),
		SessionBindings:      make(map[string]SessionBinding),
		DailyUsage:           make(map[string]TokenUsage),
		PendingRepoBetaHooks: make(map[string]string),
	}
	if raw, err := os.ReadFile(b.statePath); err == nil {
		_ = json.Unmarshal(raw, &b.state)
		if b.state.SeenAuto == nil {
			b.state.SeenAuto = make(map[string]string)
		}
		if b.state.SeenCmd == nil {
			b.state.SeenCmd = make(map[string]string)
		}
		if b.state.FixRounds == nil {
			b.state.FixRounds = make(map[string]int)
		}
		if b.state.SessionBindings == nil {
			b.state.SessionBindings = make(map[string]SessionBinding)
		}
		if b.state.DailyUsage == nil {
			b.state.DailyUsage = make(map[string]TokenUsage)
		}
		if b.state.PendingRepoBetaHooks == nil {
			b.state.PendingRepoBetaHooks = make(map[string]string)
		}
	}
}

func (b *Bot) loadHistory() {
	if raw, err := os.ReadFile(b.historyPath); err == nil {
		_ = json.Unmarshal(raw, &b.history)
	}
	if b.history == nil {
		b.history = []HistoryItem{}
	}
}

