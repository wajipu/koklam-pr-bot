package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MARK: - Beta DB Migration Plugin (Tiered Risk Gate + Execution Ledger)

type MigrationLedgerEntry struct {
	Repo       string `json:"repo"`
	PRNumber   int    `json:"pr_number"`
	HeadSHA    string `json:"head_sha"`
	FilePath   string `json:"file_path"`
	FileSHA256 string `json:"file_sha256"`
	Kind       string `json:"kind"` // migration | audit
	RiskLevel  string `json:"risk_level"`
	ApprovedBy string `json:"approved_by"` // auto | user
	ExecutedAt string `json:"executed_at"`
	ElapsedSec int    `json:"elapsed_sec"`
}

type sqlRiskRule struct {
	label string
	re    *regexp.Regexp
}

var (
	sqlBlockCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	sqlLineCommentRe  = regexp.MustCompile(`--[^\n]*`)

	highRiskSQLRules = []sqlRiskRule{
		{label: "DROP TABLE", re: regexp.MustCompile(`(?i)\bDROP\s+TABLE\b`)},
		{label: "DROP COLUMN", re: regexp.MustCompile(`(?i)\bDROP\s+COLUMN\b`)},
		{label: "DROP SCHEMA", re: regexp.MustCompile(`(?i)\bDROP\s+SCHEMA\b`)},
		{label: "TRUNCATE", re: regexp.MustCompile(`(?i)\bTRUNCATE\b`)},
		{label: "DELETE FROM", re: regexp.MustCompile(`(?i)\bDELETE\s+FROM\b`)},
		{label: "ALTER COLUMN TYPE", re: regexp.MustCompile(`(?i)\bALTER\s+TABLE\b[^;]*\bALTER\s+COLUMN\b[^;]*\bTYPE\b`)},
		{label: "ALTER TABLE RENAME", re: regexp.MustCompile(`(?i)\bALTER\s+TABLE\b[^;]*\bRENAME\b`)},
	}

	twoStepRetireHintRe = regexp.MustCompile(`(?i)(两步退役|先发代码|先部署代码|先下线.*再清理|前置条件.*已部署)`)
)

func (b *Bot) effectiveDBMigrationMode(cfg Config) string {
	m := strings.ToLower(strings.TrimSpace(cfg.DBMigrationMode))
	switch m {
	case "auto_tiered", "manual_approve", "disabled":
		return m
	default:
		return "auto_tiered"
	}
}

func (b *Bot) effectiveDBMigrationScript(cfg Config) string {
	s := strings.TrimSpace(cfg.DBMigrationScript)
	if s == "" {
		return "~/.koklam-pr-bot/scripts/run-beta-migration.sh"
	}
	return s
}

func (b *Bot) migrationLedgerPath() string {
	return filepath.Join(b.dataDir, "migration-ledger.json")
}

func (b *Bot) loadMigrationLedger() []MigrationLedgerEntry {
	var out []MigrationLedgerEntry
	raw, err := os.ReadFile(b.migrationLedgerPath())
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (b *Bot) saveMigrationLedger(entries []MigrationLedgerEntry) {
	if len(entries) > 500 {
		entries = entries[len(entries)-500:]
	}
	writeJSONAtomic(b.migrationLedgerPath(), entries)
}

func (b *Bot) hasLedgerMatch(entries []MigrationLedgerEntry, repo, filePath, sum string) bool {
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if strings.EqualFold(e.Repo, repo) && e.FilePath == filePath && e.FileSHA256 == sum {
			return true
		}
	}
	return false
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func classifyMigrationSQL(filePath, content string) (bool, []string, []string) {
	stripped := sqlBlockCommentRe.ReplaceAllString(content, " ")
	stripped = sqlLineCommentRe.ReplaceAllString(stripped, " ")

	seenReason := map[string]bool{}
	var reasons []string
	var snippets []string

	addReason := func(r string) {
		if !seenReason[r] {
			seenReason[r] = true
			reasons = append(reasons, r)
		}
	}

	if twoStepRetireHintRe.MatchString(content) {
		addReason("两步退役/前置发布依赖")
	}

	for _, rule := range highRiskSQLRules {
		if rule.re.MatchString(stripped) {
			addReason(rule.label)
		}
	}

	if len(reasons) > 0 {
		base := filepath.Base(filePath)
		for idx, rawLine := range strings.Split(content, "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" || strings.HasPrefix(line, "--") {
				continue
			}
			matched := false
			for _, rule := range highRiskSQLRules {
				if rule.re.MatchString(line) {
					matched = true
					break
				}
			}
			if matched {
				snippets = append(snippets, fmt.Sprintf("%s:%d: %s", base, idx+1, truncate(line, 110)))
				if len(snippets) >= 6 {
					break
				}
			}
		}
	}

	return len(reasons) > 0, reasons, snippets
}

func migrationApprovalKey(repo string, number int, sha8 string) string {
	return fmt.Sprintf("%s#%d@%s", strings.ToLower(strings.TrimSpace(repo)), number, strings.ToLower(strings.TrimSpace(sha8)))
}

func (b *Bot) isMigrationApproved(repo string, number int, sha8 string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.migrationApprovals == nil {
		return false
	}
	return b.migrationApprovals[migrationApprovalKey(repo, number, sha8)]
}

func (b *Bot) setMigrationApproved(repo string, number int, sha8 string, val bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.migrationApprovals == nil {
		b.migrationApprovals = map[string]bool{}
	}
	k := migrationApprovalKey(repo, number, sha8)
	if val {
		b.migrationApprovals[k] = true
	} else {
		delete(b.migrationApprovals, k)
	}
}

func (b *Bot) fetchGitHubRawFile(gh, repo, filePath, ref string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("repos/%s/contents/%s?ref=%s", repo, filePath, ref)
	out, stderr, err := runCmd(ctx, "", "", gh, "api", endpoint, "-H", "Accept: application/vnd.github.raw")
	if err != nil {
		return nil, fmt.Errorf("拉取 %s 失败: %s", filePath, truncate(strings.TrimSpace(stderr), 140))
	}
	return []byte(out), nil
}

func hasManualDBXVerifiedComment(comments []ghIssueComment, headRefOid string) bool {
	headLower := strings.ToLower(strings.TrimSpace(headRefOid))
	for _, c := range comments {
		login := strings.ToLower(strings.TrimSpace(c.User.Login))
		if strings.EqualFold(c.User.Type, "Bot") || strings.HasSuffix(login, "[bot]") || login == "koklam-pr-bot" {
			continue
		}
		for _, m := range migrationVerifiedCommentRe.FindAllStringSubmatch(c.Body, -1) {
			if len(m) >= 2 {
				sha := strings.ToLower(strings.TrimSpace(m[1]))
				if len(sha) >= 7 && strings.HasPrefix(headLower, sha) {
					return true
				}
			}
		}
	}
	return false
}

// runMigrationPluginGate handles DB migration verification and tiered automated Beta execution.
// Returns (passed, message, waitingApproval).
func (b *Bot) runMigrationPluginGate(cfg Config, gh, repo string, pr GHPR, cb func(string)) (bool, string, bool) {
	if !strings.EqualFold(repo, "koklam-saas/koklam-plus") || pr.BaseRefName != "develop" {
		return true, "无需迁移门禁", false
	}

	ctxF, cancelF := context.WithTimeout(context.Background(), 30*time.Second)
	out, stderr, err := runCmd(ctxF, "", "", gh, "api", "--paginate", fmt.Sprintf("repos/%s/pulls/%d/files", repo, pr.Number))
	cancelF()
	if err != nil {
		return false, "拉取 PR 变更文件失败，拒绝放行迁移门禁: " + truncate(strings.TrimSpace(stderr), 120), false
	}

	var files []ghPRFile
	normalized := strings.ReplaceAll(strings.TrimSpace(out), "][", ",")
	if err := json.Unmarshal([]byte(normalized), &files); err != nil {
		return false, "解析 PR 变更文件失败: " + err.Error(), false
	}

	migSet := map[string]bool{}
	schemaSet := map[string]bool{}
	auditSet := map[string]bool{}

	for _, f := range files {
		st := strings.ToLower(strings.TrimSpace(f.Status))
		fn := strings.TrimSpace(f.Filename)
		prev := strings.TrimSpace(f.PreviousFilename)
		if st != "removed" {
			if isMigrationSQLPath(fn) {
				migSet[fn] = true
			}
			if isSchemaSQLPath(fn) {
				schemaSet[fn] = true
			}
			if isAuditSQLPath(fn) {
				auditSet[fn] = true
			}
		} else {
			if isMigrationSQLPath(fn) || isMigrationSQLPath(prev) {
				schemaSet[fn] = true
			}
			if isSchemaSQLPath(fn) || isSchemaSQLPath(prev) {
				schemaSet[fn] = true
			}
		}
	}

	if len(migSet) == 0 && len(schemaSet) == 0 {
		return true, "未涉及数据库迁移 SQL", false
	}

	// Sort deterministically
	var migPaths, auditPaths []string
	for p := range migSet {
		migPaths = append(migPaths, p)
	}
	for p := range auditSet {
		auditPaths = append(auditPaths, p)
	}
	sort.Strings(migPaths)
	sort.Strings(auditPaths)

	if len(auditPaths) == 0 {
		return false, "迁移审计门禁未通过：缺少只读审计脚本（script/sql/postgres/deploy/audits/*.sql）", false
	}

	// Always allow manual DBX verified comment as an escape hatch / compatibility path
	alreadyPostedFailMarker := false
	alreadyPostedPendingMarker := false
	shaPrefixLower := strings.ToLower(shaPrefix(pr.HeadRefOid))
	failMarkerLower := "<!-- beta-db-migration-plugin-failed:" + shaPrefixLower + " -->"
	pendingMarkerLower := "<!-- beta-db-migration-plugin-pending:" + shaPrefixLower + " -->"
	ctxC, cancelC := context.WithTimeout(context.Background(), 30*time.Second)
	cOut, cErrOut, cErr := runCmd(ctxC, "", "", gh, "api", "--paginate", fmt.Sprintf("repos/%s/issues/%d/comments", repo, pr.Number))
	cancelC()
	if cErr == nil {
		var comments []ghIssueComment
		cNorm := strings.ReplaceAll(strings.TrimSpace(cOut), "][", ",")
		_ = json.Unmarshal([]byte(cNorm), &comments)
		if hasManualDBXVerifiedComment(comments, pr.HeadRefOid) {
			return true, "已命中人工 BETA_DBX_MIGRATION_VERIFIED 确认评论", false
		}
		for _, c := range comments {
			lowBody := strings.ToLower(c.Body)
			if strings.Contains(lowBody, failMarkerLower) {
				alreadyPostedFailMarker = true
			}
			if strings.Contains(lowBody, pendingMarkerLower) {
				alreadyPostedPendingMarker = true
			}
		}
	} else {
		b.log(fmt.Sprintf("⚠️ %s#%d 拉取评论失败（忽略继续走插件检查）: %s", shortRepoName(repo), pr.Number, truncate(strings.TrimSpace(cErrOut), 100)))
	}

	mode := b.effectiveDBMigrationMode(cfg)
	if mode == "disabled" {
		okLegacy, legacyMsg := b.checkMigrationAuditGate(cfg, gh, repo, pr)
		return okLegacy, legacyMsg, false
	}

	scriptPath := expandHome(b.effectiveDBMigrationScript(cfg))
	if st, err := os.Stat(scriptPath); err != nil || st.IsDir() {
		return false, fmt.Sprintf("Beta DB 迁移插件脚本不存在：%s", scriptPath), false
	}

	// Extract PR SQL contents at exact pr.HeadRefOid into isolated temp dir
	tmpDir, err := os.MkdirTemp("", fmt.Sprintf("koklam-dbmig-%d-*", pr.Number))
	if err != nil {
		return false, "创建临时迁移目录失败: " + err.Error(), false
	}
	defer os.RemoveAll(tmpDir)

	type extractedSQL struct {
		relPath   string
		localPath string
		sha256    string
		kind      string
		content   string
	}
	var migExtracted, audExtracted []extractedSQL

	for i, p := range migPaths {
		raw, err := b.fetchGitHubRawFile(gh, repo, p, pr.HeadRefOid)
		if err != nil {
			return false, err.Error(), false
		}
		lp := filepath.Join(tmpDir, fmt.Sprintf("mig_%02d_%s", i, filepath.Base(p)))
		if err := os.WriteFile(lp, raw, 0600); err != nil {
			return false, "写入临时迁移文件失败: " + err.Error(), false
		}
		migExtracted = append(migExtracted, extractedSQL{
			relPath:   p,
			localPath: lp,
			sha256:    sha256Hex(raw),
			kind:      "migration",
			content:   string(raw),
		})
	}
	for i, p := range auditPaths {
		raw, err := b.fetchGitHubRawFile(gh, repo, p, pr.HeadRefOid)
		if err != nil {
			return false, err.Error(), false
		}
		lp := filepath.Join(tmpDir, fmt.Sprintf("aud_%02d_%s", i, filepath.Base(p)))
		if err := os.WriteFile(lp, raw, 0600); err != nil {
			return false, "写入临时审计文件失败: " + err.Error(), false
		}
		audExtracted = append(audExtracted, extractedSQL{
			relPath:   p,
			localPath: lp,
			sha256:    sha256Hex(raw),
			kind:      "audit",
			content:   string(raw),
		})
	}

	// Check local ledger — if every migration + audit file with identical SHA256 already succeeded on Beta, pass!
	b.dbMigrationMu.Lock()
	ledger := b.loadMigrationLedger()
	allInLedger := len(migExtracted)+len(audExtracted) > 0
	for _, it := range append(append([]extractedSQL{}, migExtracted...), audExtracted...) {
		if !b.hasLedgerMatch(ledger, repo, it.relPath, it.sha256) {
			allInLedger = false
			break
		}
	}
	b.dbMigrationMu.Unlock()
	if allInLedger {
		return true, fmt.Sprintf("Beta 迁移账本命中（%d 个迁移 + %d 个审计同版已验证）", len(migExtracted), len(audExtracted)), false
	}

	// Static SQL Risk Classification
	seenRisk := map[string]bool{}
	var allRisks, allSnippets []string
	for _, it := range migExtracted {
		isHigh, reasons, snippets := classifyMigrationSQL(it.relPath, it.content)
		if isHigh {
			for _, r := range reasons {
				if !seenRisk[r] {
					seenRisk[r] = true
					allRisks = append(allRisks, r)
				}
			}
			allSnippets = append(allSnippets, snippets...)
		}
	}
	if len(allSnippets) > 8 {
		allSnippets = allSnippets[:8]
	}

	riskLevel := "low"
	if len(allRisks) > 0 {
		riskLevel = "high"
	}

	sha8 := shaPrefix(pr.HeadRefOid)
	needsApproval := (mode == "manual_approve") || (mode == "auto_tiered" && riskLevel == "high")
	approved := b.isMigrationApproved(repo, pr.Number, sha8)

	if needsApproval && !approved {
		var q string
		if riskLevel == "high" {
			q = fmt.Sprintf("🔴 高危 Beta SQL 迁移待一键审批（命中 %s）· 迁移 %d 个 / 审计 %d 个", strings.Join(allRisks, "、"), len(migExtracted), len(audExtracted))
		} else {
			q = fmt.Sprintf("🗄️ Beta SQL 迁移待确认执行 · 迁移 %d 个 / 审计 %d 个", len(migExtracted), len(audExtracted))
		}
		var ctxSB strings.Builder
		ctxSB.WriteString(fmt.Sprintf("目标环境：koklam_beta（koklam_migrator） · PR #%d (%s)\n", pr.Number, sha8))
		if len(allRisks) > 0 {
			ctxSB.WriteString("高危命中：" + strings.Join(allRisks, "、") + "\n")
		}
		ctxSB.WriteString("\n迁移脚本：\n")
		for _, it := range migExtracted {
			ctxSB.WriteString("- " + it.relPath + "\n")
		}
		ctxSB.WriteString("\n审计脚本：\n")
		for _, it := range audExtracted {
			ctxSB.WriteString("- " + it.relPath + "\n")
		}
		if len(allSnippets) > 0 {
			ctxSB.WriteString("\n风险语句摘要：\n")
			for _, s := range allSnippets {
				ctxSB.WriteString("  " + s + "\n")
			}
		}
		b.addDecision(repo, pr, "db_migration", q, ctxSB.String(), nil)
		if !alreadyPostedPendingMarker {
			pendBody := fmt.Sprintf("⏸️ **Beta 数据库迁移门禁暂停等待人工审批**（`%s`）\n\n%s\n\n```text\n%s\n```\n\n请在桌面端 **KoKLam PR Bot** 面板点击 **「🗄️ 批准执行迁移并合并」**（或在手动完成 Beta DBX 迁移与审计后发表 `BETA_DBX_MIGRATION_VERIFIED: %s`）。\n<!-- beta-db-migration-plugin-pending:%s -->",
				sha8, q, strings.TrimSpace(ctxSB.String()), sha8, sha8)
			_, _ = b.postPRComment(cfg, gh, repo, pr.Number, pendBody)
		}
		b.appendEvent(TimelineEvent{
			Kind:    "decision",
			Actor:   "Beta DB",
			Pill:    fmt.Sprintf("%s#%d", shortRepoName(repo), pr.Number),
			Summary: q,
			Repo:    repo,
			Number:  pr.Number,
			URL:     pr.URL,
		})
		return false, q, true
	}

	// Execute Beta DB migration plugin (serialized!)
	approvedBy := "auto"
	if approved {
		approvedBy = "user"
	}
	if cb != nil {
		cb(fmt.Sprintf("🗄️ 正在 Beta 库执行迁移（%d 个 ×2 幂等）与只读审计（%d 个）...", len(migExtracted), len(audExtracted)))
	}
	b.log(fmt.Sprintf("🗄️ [%s#%d] 启动 Beta DB 迁移插件（risk=%s, approved_by=%s, mig=%d, aud=%d）...",
		shortRepoName(repo), pr.Number, riskLevel, approvedBy, len(migExtracted), len(audExtracted)))

	var migLocals, audLocals []string
	for _, it := range migExtracted {
		migLocals = append(migLocals, it.localPath)
	}
	for _, it := range audExtracted {
		audLocals = append(audLocals, it.localPath)
	}

	b.dbMigrationMu.Lock()
	startRun := time.Now()
	ctxRun, cancelRun := context.WithTimeout(context.Background(), 180*time.Second)
	env := []string{
		"MIGRATION_FILES=" + strings.Join(migLocals, "\n"),
		"AUDIT_FILES=" + strings.Join(audLocals, "\n"),
		"PR_REPO=" + repo,
		"PR_NUMBER=" + strconv.Itoa(pr.Number),
		"HEAD_SHA=" + sha8,
	}
	stdout, stderrRun, runErr := runCmdWithEnv(ctxRun, "", env, "/bin/bash", scriptPath)
	cancelRun()
	elapsedSec := int(time.Since(startRun).Seconds())

	if runErr != nil {
		b.dbMigrationMu.Unlock()
		b.setMigrationApproved(repo, pr.Number, sha8, false)
		errTail := lastNonEmptyLines(stderrRun, 8)
		if errTail == "" {
			errTail = lastNonEmptyLines(stdout, 8)
		}
		if errTail == "" {
			errTail = runErr.Error()
		}
		errSummary := fmt.Sprintf("Beta 迁移/审计插件执行失败（%ds）：%s", elapsedSec, truncate(strings.ReplaceAll(errTail, "\n", " | "), 220))
		b.log(fmt.Sprintf("❌ [%s#%d] %s", shortRepoName(repo), pr.Number, errSummary))
		notifyMac("❌ Beta DB 迁移失败", fmt.Sprintf("%s#%d (%s)", shortRepoName(repo), pr.Number, sha8), errSummary, "Basso")
		b.appendEvent(TimelineEvent{
			Kind:    "error",
			Actor:   "Beta DB",
			Pill:    fmt.Sprintf("%s#%d", shortRepoName(repo), pr.Number),
			Summary: errSummary,
			Repo:    repo,
			Number:  pr.Number,
			URL:     pr.URL,
		})
		// Post failure detail on GitHub PR once per HEAD SHA (avoid duplicate spam comments)
		if !alreadyPostedFailMarker {
			failBody := fmt.Sprintf("❌ **Beta 数据库迁移/审计插件执行失败**（`%s` · 耗时 %ds）\n\n```text\n%s\n```\n\n请修复 SQL 并重新推送，中枢将在下次过审后自动重试。\n<!-- beta-db-migration-plugin-failed:%s -->",
				sha8, elapsedSec, truncate(strings.TrimSpace(stderrRun+"\n"+stdout), 1800), sha8)
			_, _ = b.postPRComment(cfg, gh, repo, pr.Number, failBody)
		}
		return false, errSummary, false
	}

	// Success: persist ledger entries
	ledger = b.loadMigrationLedger()
	nowStr := nowISO()
	for _, it := range append(append([]extractedSQL{}, migExtracted...), audExtracted...) {
		ledger = append(ledger, MigrationLedgerEntry{
			Repo:       repo,
			PRNumber:   pr.Number,
			HeadSHA:    sha8,
			FilePath:   it.relPath,
			FileSHA256: it.sha256,
			Kind:       it.kind,
			RiskLevel:  riskLevel,
			ApprovedBy: approvedBy,
			ExecutedAt: nowStr,
			ElapsedSec: elapsedSec,
		})
	}
	b.saveMigrationLedger(ledger)
	b.dbMigrationMu.Unlock()

	b.setMigrationApproved(repo, pr.Number, sha8, false)
	b.clearDecisionsForPR(repo, pr.Number)

	// Post clean audit receipt comment on GitHub PR
	var recSB strings.Builder
	modeTag := "低危自动放行"
	if approvedBy == "user" {
		modeTag = "桌面端人工一键批准"
	}
	recSB.WriteString(fmt.Sprintf("✅ **Beta 数据库迁移与只读审计已自动验证通过**（%s · 耗时 %ds）\n\n", modeTag, elapsedSec))
	recSB.WriteString("- 目标库：`koklam_beta`（`koklam-infrastructure-postgres-1` · `koklam_migrator`）\n")
	if len(migExtracted) > 0 {
		recSB.WriteString(fmt.Sprintf("- 迁移脚本（×2 幂等通过）：`%s`\n", strings.Join(migPaths, "`, `")))
	}
	recSB.WriteString(fmt.Sprintf("- 只读审计脚本（`default_transaction_read_only=on` 通过）：`%s`\n", strings.Join(auditPaths, "`, `")))
	recSB.WriteString(fmt.Sprintf("\n`HEAD`: `%s`\n<!-- beta-db-migration-plugin-verified:%s -->", sha8, sha8))
	_, _ = b.postPRComment(cfg, gh, repo, pr.Number, recSB.String())

	okMsg := fmt.Sprintf("Beta 迁移（%d×2）与审计（%d）通过，耗时 %ds（%s）", len(migExtracted), len(audExtracted), elapsedSec, modeTag)
	b.log(fmt.Sprintf("✅ [%s#%d] %s", shortRepoName(repo), pr.Number, okMsg))
	b.appendEvent(TimelineEvent{
		Kind:    "done",
		Actor:   "Beta DB",
		Pill:    fmt.Sprintf("%s#%d", shortRepoName(repo), pr.Number),
		Summary: okMsg,
		Repo:    repo,
		Number:  pr.Number,
		URL:     pr.URL,
	})
	return true, okMsg, false
}

// approveAndRunMigration approves a pending Beta DB migration for a PR's current HEAD and triggers gate+merge.
func (b *Bot) approveAndRunMigration(repo string, number int) (bool, string) {
	cfg := b.reloadConfig()
	gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
	short := shortRepoName(repo)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	out, stderr, err := runCmd(ctx, "", "", gh, "pr", "view", strconv.Itoa(number), "--repo", repo,
		"--json", "number,title,url,body,headRefName,headRefOid,baseRefName,isDraft,updatedAt,state")
	cancel()
	if err != nil {
		return false, "查询 PR 状态失败: " + truncate(strings.TrimSpace(stderr), 120)
	}
	var pr struct {
		GHPR
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(out), &pr); err != nil {
		return false, "解析 PR 状态失败: " + err.Error()
	}
	if !strings.EqualFold(pr.State, "OPEN") {
		return false, fmt.Sprintf("%s#%d 当前不是 Open 状态（%s）", short, number, pr.State)
	}

	// If still Draft and user explicitly approved migration+merge, mark Ready first
	if pr.IsDraft {
		ctxR, cancelR := context.WithTimeout(context.Background(), 30*time.Second)
		_, rErrOut, rErr := runCmd(ctxR, "", "", gh, "pr", "ready", strconv.Itoa(number), "--repo", repo)
		cancelR()
		if rErr != nil {
			return false, "自动转正式 PR 失败: " + truncate(strings.TrimSpace(rErrOut), 120)
		}
		pr.IsDraft = false
		b.log(fmt.Sprintf("📝 %s#%d 已随迁移批准自动转为正式 PR", short, number))
	}

	sha8 := shaPrefix(pr.HeadRefOid)
	b.setMigrationApproved(repo, number, sha8, true)

	// Allow immediate re-entry into tryMergeAlreadyPassedPR
	prKey := fmt.Sprintf("%s#%d", repo, number)
	b.mu.Lock()
	delete(b.lastAutoMergeTry, prKey)
	b.mu.Unlock()

	b.log(fmt.Sprintf("🗄️ 用户已批准 %s#%d (%s) 执行 Beta 迁移并自动合并，开始执行...", short, number, sha8))
	go b.tryMergeAlreadyPassedPR(cfg, gh, repo, pr.GHPR, sha8)
	return true, fmt.Sprintf("已批准 %s#%d (%s)，正在执行编译检查 → Beta 迁移与审计 → 自动合并", short, number, sha8)
}
