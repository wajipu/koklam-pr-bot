package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// MARK: - Cross-PR Dependency Auto-Resume (Upstream Merge -> Companion Draft Auto-Ready & Merge)

type PRDepRef struct {
	Repo   string
	Number int
}

func (d PRDepRef) Key() string {
	return fmt.Sprintf("%s#%d", strings.ToLower(strings.TrimSpace(d.Repo)), d.Number)
}

var (
	// Explicit machine directive: <!-- depends-on: koklam-saas/koklam-plus#197, koklam-saas/kservice#40 -->
	explicitDependsCommentRe = regexp.MustCompile(`(?i)<!--\s*depends[-_ ]on\s*:\s*([^>]+?)\s*-->`)
	// Explicit markdown header/line directive: Depends-on: koklam-saas/koklam-plus#197
	explicitDependsLineRe = regexp.MustCompile(`(?im)^\s*(?:depends[-_ ]on|前置\s*PR|依赖\s*PR)\s*[:：]\s*(.+)$`)
	// Pull Request URL: https://github.com/owner/repo/pull/197
	ghPRURLRe = regexp.MustCompile(`https?://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/(\d+)`)
	// Short owner/repo#123 reference (used ONLY inside explicit depends-on directives)
	ghRepoNumRe = regexp.MustCompile(`([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#(\d+)`)
	// Natural language dependency hint keywords on the same paragraph/line as a /pull/N URL
	depContextHintRe = regexp.MustCompile(`(?i)(依赖|配套|等待|待后端|待云端|待上游|合入顺序|前置|depends[-_ ]on|after\s+merge|blocked\s+by)`)
	// Explicit hold-draft opt-out marker
	holdDraftOptOutRe = regexp.MustCompile(`(?i)(<!--\s*hold[-_ ]draft\s*-->|暂不合并|勿自动合|不要自动合并)`)
)

// parseUpstreamPRDeps extracts upstream PR dependencies declared in a PR body.
// Strict by design:
// 1. Always honors explicit `<!-- depends-on: owner/repo#N -->` and `Depends-on: ...` lines.
// 2. For natural-language Chinese/English descriptions, ONLY matches explicit `/pull/<N>` URLs
//    appearing in a dependency-context line/section (never matches `Refs owner/repo#N` issue links).
func parseUpstreamPRDeps(selfRepo string, selfNumber int, body string) []PRDepRef {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	if holdDraftOptOutRe.MatchString(body) {
		return nil
	}

	seen := map[string]bool{}
	var deps []PRDepRef
	add := func(repo string, num int) {
		repo = strings.TrimSpace(repo)
		if repo == "" || num <= 0 {
			return
		}
		if strings.EqualFold(repo, selfRepo) && num == selfNumber {
			return
		}
		ref := PRDepRef{Repo: repo, Number: num}
		k := ref.Key()
		if !seen[k] {
			seen[k] = true
			deps = append(deps, ref)
		}
	}

	extractExplicitRefs := func(segment string) {
		for _, m := range ghPRURLRe.FindAllStringSubmatch(segment, -1) {
			if n, err := strconv.Atoi(m[2]); err == nil {
				add(m[1], n)
			}
		}
		for _, m := range ghRepoNumRe.FindAllStringSubmatch(segment, -1) {
			if n, err := strconv.Atoi(m[2]); err == nil {
				add(m[1], n)
			}
		}
	}

	// 1. Explicit HTML comments: <!-- depends-on: ... -->
	for _, m := range explicitDependsCommentRe.FindAllStringSubmatch(body, -1) {
		extractExplicitRefs(m[1])
	}

	// 2. Explicit line directives: Depends-on: ...
	for _, m := range explicitDependsLineRe.FindAllStringSubmatch(body, -1) {
		extractExplicitRefs(m[1])
	}

	// 3. Natural language lines / paragraphs with explicit GitHub PR URLs (/pull/<N>)
	inDepSection := false
	for _, rawLine := range strings.Split(body, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "#") {
			inDepSection = depContextHintRe.MatchString(line)
			continue
		}
		if line == "" {
			continue
		}
		if inDepSection || depContextHintRe.MatchString(line) {
			for _, m := range ghPRURLRe.FindAllStringSubmatch(line, -1) {
				if n, err := strconv.Atoi(m[2]); err == nil {
					add(m[1], n)
				}
			}
		}
	}

	return deps
}

type prStateCacheEntry struct {
	State     string
	CheckedAt time.Time
}

func (b *Bot) isUpstreamPRMerged(gh string, dep PRDepRef) bool {
	k := dep.Key()
	b.mu.Lock()
	if b.depStateCache != nil {
		if c, ok := b.depStateCache[k]; ok {
			// Merged is immutable; non-merged cached for 90s to stay responsive without spamming API
			if strings.EqualFold(c.State, "MERGED") || time.Since(c.CheckedAt) < 90*time.Second {
				b.mu.Unlock()
				return strings.EqualFold(c.State, "MERGED")
			}
		}
	}
	b.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	out, _, err := runCmd(ctx, "", "", gh, "pr", "view", strconv.Itoa(dep.Number), "--repo", dep.Repo, "--json", "state")
	cancel()
	if err != nil {
		return false
	}
	var res struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return false
	}
	st := strings.ToUpper(strings.TrimSpace(res.State))
	b.mu.Lock()
	if b.depStateCache == nil {
		b.depStateCache = map[string]prStateCacheEntry{}
	}
	b.depStateCache[k] = prStateCacheEntry{State: st, CheckedAt: time.Now()}
	b.mu.Unlock()
	return st == "MERGED"
}

func (b *Bot) markUpstreamMergedInCache(repo string, number int) {
	k := PRDepRef{Repo: repo, Number: number}.Key()
	b.mu.Lock()
	if b.depStateCache == nil {
		b.depStateCache = map[string]prStateCacheEntry{}
	}
	b.depStateCache[k] = prStateCacheEntry{State: "MERGED", CheckedAt: time.Now()}
	b.mu.Unlock()
}

func (b *Bot) hasPassedAtCurrentSHA(repo string, pr GHPR) bool {
	sha8 := shaPrefix(pr.HeadRefOid)
	b.mu.Lock()
	for _, h := range b.history {
		if strings.EqualFold(h.Repo, repo) && h.Number == pr.Number && strings.EqualFold(h.Sha8, sha8) {
			passed := h.Verdict == "PASS"
			b.mu.Unlock()
			return passed
		}
	}
	b.mu.Unlock()

	// Fallback: inspect live PR review comments from koklam-pr-bot
	for i := len(pr.Comments) - 1; i >= 0; i-- {
		c := pr.Comments[i]
		if strings.EqualFold(c.Author.Login, "koklam-pr-bot") || strings.Contains(c.Body, "<!-- codex-cli-review-") {
			return strings.Contains(c.Body, sha8) && classifyVerdict(c.Body) == "PASS"
		}
	}
	return false
}

// maybeAutoUnDraftDependentPR checks whether a Draft PR's declared upstream PR dependencies are all MERGED.
// If all upstream PRs are MERGED and this Draft PR already PASSED review at its current HEAD SHA,
// it automatically marks the PR Ready, posts a clear Bot notification comment, and launches pre-merge gates + merge.
func (b *Bot) maybeAutoUnDraftDependentPR(cfg Config, gh, repo string, pr GHPR) bool {
	if !pr.IsDraft || !boolDefault(cfg.AutoMerge, true) {
		return false
	}
	deps := parseUpstreamPRDeps(repo, pr.Number, pr.Body)
	if len(deps) == 0 {
		return false
	}
	if !b.hasPassedAtCurrentSHA(repo, pr) {
		return false
	}

	for _, dep := range deps {
		if !b.isUpstreamPRMerged(gh, dep) {
			return false
		}
	}

	sha8 := shaPrefix(pr.HeadRefOid)
	resumeKey := fmt.Sprintf("dep-resume|%s#%d:%s", strings.ToLower(repo), pr.Number, sha8)
	b.mu.Lock()
	if b.depResumeTried == nil {
		b.depResumeTried = map[string]bool{}
	}
	if b.depResumeTried[resumeKey] {
		b.mu.Unlock()
		return false
	}
	b.depResumeTried[resumeKey] = true
	b.mu.Unlock()

	short := shortRepoName(repo)
	var depLabels []string
	for _, d := range deps {
		depLabels = append(depLabels, fmt.Sprintf("%s#%d", d.Repo, d.Number))
	}
	depStr := strings.Join(depLabels, ", ")

	// Check mergeability before promoting so we surface conflicts clearly
	ctxM, cancelM := context.WithTimeout(context.Background(), 20*time.Second)
	mOut, _, mErr := runCmd(ctxM, "", "", gh, "pr", "view", strconv.Itoa(pr.Number), "--repo", repo, "--json", "mergeable,isDraft,state")
	cancelM()
	if mErr == nil {
		var mInfo struct {
			Mergeable string `json:"mergeable"`
			IsDraft   bool   `json:"isDraft"`
			State     string `json:"state"`
		}
		if json.Unmarshal([]byte(mOut), &mInfo) == nil {
			if !strings.EqualFold(mInfo.State, "OPEN") || !mInfo.IsDraft {
				return false
			}
			if strings.EqualFold(mInfo.Mergeable, "CONFLICTING") {
				msg := fmt.Sprintf("上游依赖（%s）已全部合并，但本 PR 与目标分支存在合并冲突，请解冲突后再合入", depStr)
				b.log(fmt.Sprintf("⚠️ [联动恢复] %s#%d %s", short, pr.Number, msg))
				b.addDecision(repo, pr, "dep_conflict", msg, msg, nil)
				_, _ = b.postPRComment(cfg, gh, repo, pr.Number,
					fmt.Sprintf("🔗 **上游依赖已合入**（`%s`），但当前分支与 `%s` 存在**合并冲突**，暂无法自动转为正式并合并，请先解冲突并推送。\n<!-- dep-auto-resume-conflict:%s -->", depStr, pr.BaseRefName, sha8))
				return false
			}
		}
	}

	b.log(fmt.Sprintf("🔗 [联动恢复] %s#%d (%s) 的上游依赖（%s）已全部合入且本 PR 已 PASS，自动转为正式并进入合并门禁...", short, pr.Number, sha8, depStr))
	ctxR, cancelR := context.WithTimeout(context.Background(), 30*time.Second)
	_, rErrOut, rErr := runCmd(ctxR, "", "", gh, "pr", "ready", strconv.Itoa(pr.Number), "--repo", repo)
	cancelR()
	if rErr != nil {
		b.log(fmt.Sprintf("⚠️ [联动恢复] %s#%d 自动转正式失败: %s", short, pr.Number, truncate(strings.TrimSpace(rErrOut), 140)))
		return false
	}

	pr.IsDraft = false
	_, _ = b.postPRComment(cfg, gh, repo, pr.Number,
		fmt.Sprintf("🔗 **上游依赖已全部合入**（`%s`），本 PR 已在 `%s` 审查通过，已由 `koklam-pr-bot` 自动转为正式 PR 并进入本机门禁与自动合并流程。\n<!-- dep-auto-resume:%s -->", depStr, sha8, sha8))

	b.appendEvent(TimelineEvent{
		Kind:    "info",
		Actor:   "联动恢复",
		Pill:    fmt.Sprintf("%s#%d", short, pr.Number),
		Summary: fmt.Sprintf("上游 %s 已合入，自动将 %s#%d 转为正式并进入合并门禁", depStr, short, pr.Number),
		Repo:    repo,
		Number:  pr.Number,
		URL:     pr.URL,
	})
	notifyMac("🔗 联动 PR 自动恢复", fmt.Sprintf("%s#%d (%s)", short, pr.Number, sha8), fmt.Sprintf("上游 %s 已合入，已自动转正式并进入合并流程", depStr), "Glass")

	// Clear any previous automerge skip marker and immediately launch pre-merge gates + merge
	prKey := fmt.Sprintf("%s#%d", repo, pr.Number)
	b.mu.Lock()
	delete(b.lastAutoMergeTry, prKey)
	b.mu.Unlock()

	go b.tryMergeAlreadyPassedPR(cfg, gh, repo, pr, sha8)
	return true
}

// onPRMergedCascade immediately notifies the dependency cache and wakes a scan
// so any companion Draft PRs waiting on this upstream PR auto-resume right away.
func (b *Bot) onPRMergedCascade(repo string, number int) {
	b.markUpstreamMergedInCache(repo, number)
	select {
	case b.wakeScan <- struct{}{}:
	default:
	}
}
