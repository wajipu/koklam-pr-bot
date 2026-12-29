package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func isBotGeneratedComment(c GHComment) bool {
	login := strings.ToLower(strings.TrimSpace(c.Author.Login))
	if login == "koklam-pr-bot" || strings.HasSuffix(login, "[bot]") {
		return true
	}
	if strings.Contains(c.Body, "<!-- codex-cli-review-") ||
		strings.Contains(c.Body, "<!-- beta-db-migration-plugin-") ||
		strings.Contains(c.Body, "<!-- dep-auto-resume") ||
		strings.Contains(c.Body, botHeader) {
		return true
	}
	return false
}

// computeAutoMergeGateKey returns a stable key that changes ONLY on a new commit, PR body edit,
// or a new non-bot comment (never on bot comments, preventing self-triggering retry loops).
// It also reports whether a migration plugin failure marker for this sha8 was already posted
// after the latest non-bot comment (avoiding re-running broken migrations across daemon restarts).
func computeAutoMergeGateKey(sha8 string, pr GHPR) (string, bool) {
	humanCount := 0
	lastHumanID := ""
	lastHumanIdx := -1
	lastMigFailIdx := -1
	failMarker := "<!-- beta-db-migration-plugin-failed:" + strings.ToLower(strings.TrimSpace(sha8)) + " -->"
	for i, c := range pr.Comments {
		if strings.Contains(strings.ToLower(c.Body), failMarker) {
			lastMigFailIdx = i
		}
		if isBotGeneratedComment(c) {
			continue
		}
		humanCount++
		lastHumanID = c.ID
		lastHumanIdx = i
	}
	gateKey := fmt.Sprintf("%s|hc:%d|hid:%s|b:%d", sha8, humanCount, lastHumanID, len(pr.Body))
	failedAfterHuman := lastMigFailIdx >= 0 && lastMigFailIdx > lastHumanIdx
	return gateKey, failedAfterHuman
}

func (b *Bot) enqueueJob(job reviewJob) bool {
	sha8 := shaPrefix(job.PR.HeadRefOid)
	b.mu.Lock()
	if b.enqueuedKeys[job.StateKey] {
		b.mu.Unlock()
		return false
	}
	// Deduplicate across all trigger sources (auto / chat / comment / MCP) for the same PR + commit SHA
	for _, cur := range b.activeTasks {
		if !strings.HasPrefix(cur.ID, "fix|") && strings.EqualFold(cur.Repo, job.Repo) && cur.Number == job.PR.Number && cur.Sha8 == sha8 {
			b.mu.Unlock()
			return false
		}
	}
	for _, q := range b.pendingQueue {
		if strings.EqualFold(q.Repo, job.Repo) && q.Number == job.PR.Number && q.Sha8 == sha8 {
			b.mu.Unlock()
			return false
		}
	}
	b.enqueuedKeys[job.StateKey] = true
	b.pendingQueue = append(b.pendingQueue, QueuedTask{
		ID:          job.StateKey,
		Repo:        job.Repo,
		ShortRepo:   shortRepoName(job.Repo),
		Number:      job.PR.Number,
		Title:       job.PR.Title,
		URL:         job.PR.URL,
		Sha8:        sha8,
		TriggerInfo: job.TriggerInfo,
		StateKey:    job.StateKey,
	})
	b.mu.Unlock()
	b.jobCh <- job
	return true
}

type ghSearchPRItem struct {
	Number     int `json:"number"`
	IsDraft    bool `json:"isDraft"`
	Repository struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"repository"`
	Author GHCommentAuthor `json:"author"`
}

func isBotAuthorLogin(login string, isBot bool) bool {
	if isBot {
		return true
	}
	l := strings.ToLower(strings.TrimSpace(login))
	if l == "" {
		return false
	}
	if strings.HasSuffix(l, "[bot]") || strings.HasPrefix(l, "app/") {
		return true
	}
	switch l {
	case "dependabot", "renovate", "github-actions", "koklam-pr-bot":
		return true
	}
	return false
}

func isIgnoredRepo(repo string, ignoreList []string) bool {
	full := strings.ToLower(strings.TrimSpace(repo))
	short := strings.ToLower(shortRepoName(repo))
	for _, ig := range ignoreList {
		cand := strings.ToLower(strings.TrimSpace(ig))
		if cand == "" {
			continue
		}
		if cand == full || cand == short {
			return true
		}
	}
	return false
}

func mergeDiscoveredOrgRepos(baseRepos, ignoreRepos []string, searchItems []ghSearchPRItem, skipBotPRs bool) ([]string, int) {
	seen := make(map[string]bool, len(baseRepos)+len(searchItems))
	result := make([]string, 0, len(baseRepos)+len(searchItems))
	for _, r := range baseRepos {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		key := strings.ToLower(r)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, r)
	}
	extra := 0
	for _, item := range searchItems {
		if skipBotPRs && isBotAuthorLogin(item.Author.Login, item.Author.IsBot) {
			continue
		}
		repo := strings.TrimSpace(item.Repository.NameWithOwner)
		if repo == "" || isIgnoredRepo(repo, ignoreRepos) {
			continue
		}
		key := strings.ToLower(repo)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, repo)
		extra++
	}
	return result, extra
}

func (b *Bot) discoverWatchedRepos(cfg Config, gh string) ([]string, int, bool) {
	skipBotPRs := boolDefault(cfg.SkipBotPRs, true)
	if len(cfg.WatchOrgs) == 0 {
		repos, extra := mergeDiscoveredOrgRepos(cfg.Repos, cfg.IgnoreRepos, nil, skipBotPRs)
		return repos, extra, true
	}
	var allItems []ghSearchPRItem
	orgOK := true
	for _, org := range cfg.WatchOrgs {
		org = strings.TrimSpace(org)
		if org == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		out, errOut, err := runCmd(ctx, "", "", gh, "search", "prs",
			"--owner", org, "--state", "open", "--limit", "60",
			"--json", "repository,author,number,isDraft")
		cancel()
		if err != nil {
			orgOK = false
			b.log(fmt.Sprintf("⚠️ 组织 %s 自动发现 Open PR 失败（本轮仅扫描已配置仓库）: %s", org, truncate(strings.TrimSpace(errOut), 140)))
			continue
		}
		var items []ghSearchPRItem
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			orgOK = false
			b.log(fmt.Sprintf("⚠️ 解析组织 %s Open PR 列表失败: %v", org, err))
			continue
		}
		allItems = append(allItems, items...)
	}
	repos, extra := mergeDiscoveredOrgRepos(cfg.Repos, cfg.IgnoreRepos, allItems, skipBotPRs)
	return repos, extra, orgOK
}

func (b *Bot) scanOnce() int {
	cfg := b.reloadConfig()
	if len(cfg.Repos) == 0 && len(cfg.WatchOrgs) == 0 {
		b.log("未配置监听仓库或组织，请编辑 " + b.configPath)
		return 0
	}
	gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})

	b.mu.Lock()
	b.scanning = true
	b.mu.Unlock()

	reposToScan, extraOrgRepos, orgDiscoverOK := b.discoverWatchedRepos(cfg, gh)
	if extraOrgRepos > 0 {
		b.log(fmt.Sprintf("开始扫描 %d 个仓库的 Open PR（含组织自动发现 %d 个）...", len(reposToScan), extraOrgRepos))
	} else {
		b.log(fmt.Sprintf("开始扫描 %d 个仓库的 Open PR...", len(reposToScan)))
	}
	foundPRs := make([]OpenPR, 0, 16)
	scannedOKRepos := make(map[string]bool, len(reposToScan))
	inScanSet := make(map[string]bool, len(reposToScan))
	for _, r := range reposToScan {
		inScanSet[strings.ToLower(r)] = true
	}
	skipBotPRs := boolDefault(cfg.SkipBotPRs, true)
	added := 0

	for _, repo := range reposToScan {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		stdout, stderr, err := runCmd(ctx, "", "", gh, "pr", "list",
			"--repo", repo, "--state", "open", "--limit", "20",
			"--json", "number,title,url,body,headRefName,headRefOid,baseRefName,isDraft,author,comments,updatedAt")
		cancel()
		if err != nil {
			b.log(fmt.Sprintf("扫描 %s 失败: %s", repo, truncate(strings.TrimSpace(stderr), 140)))
			continue
		}

		var prs []GHPR
		if err := json.Unmarshal([]byte(stdout), &prs); err != nil {
			continue
		}
		scannedOKRepos[strings.ToLower(repo)] = true

		for _, pr := range prs {
			if skipBotPRs && isBotAuthorLogin(pr.Author.Login, pr.Author.IsBot) {
				continue
			}
			skip := false
			for _, pfx := range cfg.IgnoreBranchPrefixes {
				if pfx != "" && strings.HasPrefix(pr.HeadRefName, pfx) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}

			sha8 := shaPrefix(pr.HeadRefOid)
			autoKey := fmt.Sprintf("%s#%d:%s", repo, pr.Number, sha8)
			autoMarker := fmt.Sprintf("<!-- codex-cli-review:%s -->", sha8)

			b.mu.Lock()
			_, seenAuto := b.state.SeenAuto[autoKey]
			isReviewed := seenAuto || hasMarker(pr.Comments, autoMarker)
			ag, sid := parseAgentSession(pr, b.state.SessionBindings, repo)
			b.mu.Unlock()

			var sessPtr *string
			if ag != "" && sid != "" {
				s := ag + ":" + sid
				sessPtr = &s
			}

			foundPRs = append(foundPRs, OpenPR{
				ID:           fmt.Sprintf("%s#%d", repo, pr.Number),
				Repo:         repo,
				ShortRepo:    shortRepoName(repo),
				Number:       pr.Number,
				Title:        pr.Title,
				URL:          pr.URL,
				Head:         pr.HeadRefName,
				Base:         pr.BaseRefName,
				Sha8:         sha8,
				IsDraft:      pr.IsDraft,
				UpdatedAt:    pr.UpdatedAt,
				Reviewed:     isReviewed,
				AgentSession: sessPtr,
			})

			if boolDefault(cfg.AutoReview, true) && sha8 != "" && !(boolDefault(cfg.SkipDraft, true) && pr.IsDraft) && !isReviewed {
				if b.enqueueJob(reviewJob{
					Repo:        repo,
					PR:          pr,
					StateKey:    "auto|" + autoKey,
					Marker:      autoMarker,
					TriggerInfo: "自动（新 PR / 新提交）",
				}) {
					added++
				}
			}

			// Retry auto-merge for PRs that already PASSED review and were waiting on slow CI
			prKey := fmt.Sprintf("%s#%d", repo, pr.Number)
			short := shortRepoName(repo)
			b.mu.Lock()
			pendingMergeSha := b.state.PendingMerges[prKey]
			b.mu.Unlock()
			if pendingMergeSha != "" && boolDefault(cfg.AutoMerge, true) {
				if pendingMergeSha != sha8 {
					b.mu.Lock()
					delete(b.state.PendingMerges, prKey)
					writeJSONAtomic(b.statePath, b.state)
					b.mu.Unlock()
				} else if !pr.IsDraft && !noMergeRe.MatchString(pr.Body+"\n"+pr.Title) {
					ciSt, ciDetail := checkPRChecksOnce(gh, repo, pr.Number)
					if ciSt == "pass" {
						if okGate, gateMsg := b.runPreMergeGates(cfg, gh, repo, pr); !okGate {
							b.mu.Lock()
							delete(b.state.PendingMerges, prKey)
							writeJSONAtomic(b.statePath, b.state)
							b.mu.Unlock()
							b.log(fmt.Sprintf("🛑 %s#%d 本机门禁未通过，已取消补合并：%s", short, pr.Number, gateMsg))
							continue
						}
						flag := "--squash"
						label := "squash"
						if noSquashRe.MatchString(pr.Body + "\n" + pr.Title) {
							flag = "--merge"
							label = "merge"
						}
						ctxM, cancelM := context.WithTimeout(context.Background(), 60*time.Second)
						_, stderr, errM := runCmd(ctxM, "", "", gh, "pr", "merge", strconv.Itoa(pr.Number), "--repo", repo, flag, "--delete-branch")
						cancelM()
						b.mu.Lock()
						delete(b.state.PendingMerges, prKey)
						writeJSONAtomic(b.statePath, b.state)
						b.mu.Unlock()
						if errM == nil {
							b.log(fmt.Sprintf("🎉 CI 已变绿，自动补合并 %s#%d（%s）", short, pr.Number, label))
							go b.cleanupMergedWorktrees(cfg, repo, pr.HeadRefName)
							go b.fetchLocalBaseBranch(cfg, repo, pr.BaseRefName)
							b.scheduleCodeupSync(cfg, repo, pr.BaseRefName)
							b.onPRMergedCascade(repo, pr.Number)
							b.appendEvent(TimelineEvent{
								Kind:    "done",
								Actor:   "自动补合并",
								Pill:    fmt.Sprintf("%s#%d", short, pr.Number),
								Summary: fmt.Sprintf("%s#%d CI 已通过，自动补合并成功（%s）", short, pr.Number, label),
								Repo:    repo,
								Number:  pr.Number,
								URL:     pr.URL,
							})
						} else {
							b.log(fmt.Sprintf("⚠️ CI 已变绿但补合并 %s#%d 失败: %s", short, pr.Number, truncate(strings.TrimSpace(stderr), 140)))
						}
					} else if ciSt == "fail" {
						b.mu.Lock()
						delete(b.state.PendingMerges, prKey)
						writeJSONAtomic(b.statePath, b.state)
						b.mu.Unlock()
						b.log(fmt.Sprintf("🛑 %s#%d %s，已取消自动补合并", short, pr.Number, ciDetail))
					}
				}
			}

			// Auto-un-draft companion Draft PRs whose declared upstream PR dependencies are all MERGED
			if pr.IsDraft && sha8 != "" && boolDefault(cfg.AutoMerge, true) {
				b.maybeAutoUnDraftDependentPR(cfg, gh, repo, pr)
			}

			// Auto-merge PRs that ALREADY passed review at current SHA (e.g. converted from Draft->Ready,
			// edited PR description to add migration marker, or posted BETA_DBX_MIGRATION_VERIFIED comment)
			if pendingMergeSha == "" && boolDefault(cfg.AutoMerge, true) && sha8 != "" && !pr.IsDraft && !noMergeRe.MatchString(pr.Body+"\n"+pr.Title) {
				gateKey, failedAfterHuman := computeAutoMergeGateKey(sha8, pr)
				b.mu.Lock()
				if b.lastAutoMergeTry == nil {
					b.lastAutoMergeTry = map[string]string{}
				}
				alreadyTried := b.lastAutoMergeTry[prKey] == gateKey || failedAfterHuman
				isRunning := false
				for _, act := range b.activeTasks {
					if strings.EqualFold(act.Repo, repo) && act.Number == pr.Number {
						isRunning = true
						break
					}
				}
				hasPassedAtSha := false
				foundInHistory := false
				for _, h := range b.history {
					if strings.EqualFold(h.Repo, repo) && h.Number == pr.Number && strings.EqualFold(h.Sha8, sha8) && h.OK {
						foundInHistory = true
						if h.Verdict == "PASS" && !h.Merged {
							hasPassedAtSha = true
						}
						break
					}
				}
				b.mu.Unlock()
				// Fallback for older Draft PRs evicted from history: inspect latest koklam-pr-bot GitHub comment for this SHA
				if !foundInHistory && !alreadyTried && !isRunning {
					for i := len(pr.Comments) - 1; i >= 0; i-- {
						c := pr.Comments[i]
						if strings.EqualFold(c.Author.Login, "koklam-pr-bot") || strings.Contains(c.Body, "<!-- codex-cli-review-") {
							if strings.Contains(c.Body, sha8) && classifyVerdict(c.Body) == "PASS" {
								hasPassedAtSha = true
							}
							break
						}
					}
				}
				if hasPassedAtSha && !alreadyTried && !isRunning {
					b.mu.Lock()
					b.lastAutoMergeTry[prKey] = gateKey
					b.mu.Unlock()
					b.log(fmt.Sprintf("⚡ 检测到 %s#%d (%s) 已过审且变为正式/有新确认或正文更新，自动进入本机门禁与合并流程...", short, pr.Number, sha8))
					go b.tryMergeAlreadyPassedPR(cfg, gh, repo, pr, sha8)
				}
			}

			if boolDefault(cfg.CommentTrigger, true) {
				var latestCmd *GHComment
				for i := range pr.Comments {
					c := &pr.Comments[i]
					if strings.Contains(c.Body, botHeader) || strings.Contains(c.Body, "<!-- codex-cli-review-") || strings.Contains(c.Body, "⏳ **Working") {
						continue
					}
					if strings.HasSuffix(strings.ToLower(c.Author.Login), "[bot]") {
						continue
					}
					if matchCommentTrigger(c.Body, cfg) {
						latestCmd = c
					}
				}
				if latestCmd != nil {
					cid := latestCmd.ID
					if cid == "" {
						cid = latestCmd.CreatedAt
					}
					if cid == "" {
						cid = sha8
					}
					cmdKey := fmt.Sprintf("%s#%d:%s", repo, pr.Number, cid)
					cmdMarker := fmt.Sprintf("<!-- codex-cli-review-cmd:%s -->", cid)
					b.mu.Lock()
					_, seenCmd := b.state.SeenCmd[cmdKey]
					b.mu.Unlock()
					if !seenCmd && !hasMarker(pr.Comments, cmdMarker) {
						author := latestCmd.Author.Login
						if author == "" {
							author = "unknown"
						}
						if len(cfg.AllowedCommenters) > 0 {
							allowed := false
							for _, u := range cfg.AllowedCommenters {
								if strings.EqualFold(strings.TrimSpace(u), author) {
									allowed = true
									break
								}
							}
							if !allowed {
								b.mu.Lock()
								b.state.SeenCmd[cmdKey] = "ignored:" + nowISO()
								writeJSONAtomic(b.statePath, b.state)
								b.mu.Unlock()
								b.log(fmt.Sprintf("已忽略非白名单用户 @%s 在 %s#%d 的触发指令", author, shortRepoName(repo), pr.Number))
								continue
							}
						}
						cmdText := truncate(strings.ReplaceAll(strings.TrimSpace(latestCmd.Body), "\n", " "), 240)
						if b.enqueueJob(reviewJob{
							Repo:        repo,
							PR:          pr,
							StateKey:    "cmd|" + cmdKey,
							Marker:      cmdMarker,
							TriggerInfo: fmt.Sprintf("评论触发（@%s: %s）", author, cmdText),
						}) {
							added++
						}
					}
				}
			}
		}
	}

	nowStr := nowISO()
	openSet := make(map[string]bool, len(foundPRs))
	for _, p := range foundPRs {
		openSet[fmt.Sprintf("%s#%d", p.Repo, p.Number)] = true
	}
	repoScanReliable := func(repo string) bool {
		key := strings.ToLower(repo)
		if inScanSet[key] {
			return scannedOKRepos[key]
		}
		// Repo was not in this round's scan set: reliable ONLY if org discovery succeeded (meaning 0 open PRs now)
		return len(cfg.WatchOrgs) > 0 && orgDiscoverOK
	}
	b.mu.Lock()
	// Keep previously cached openPRs for any repo whose scan failed due to transient network error
	for _, prev := range b.openPRs {
		if !repoScanReliable(prev.Repo) {
			foundPRs = append(foundPRs, prev)
			openSet[fmt.Sprintf("%s#%d", prev.Repo, prev.Number)] = true
		}
	}
	b.openPRs = foundPRs
	b.lastScanAt = &nowStr
	b.scanning = false
	if len(b.state.PendingDecisions) > 0 && (len(cfg.Repos) > 0 || len(cfg.WatchOrgs) > 0) {
		kept := b.state.PendingDecisions[:0]
		pruned := 0
		for _, d := range b.state.PendingDecisions {
			// NEVER prune pending decisions for a repo that failed to scan this round
			if !repoScanReliable(d.Repo) || openSet[fmt.Sprintf("%s#%d", d.Repo, d.Number)] {
				kept = append(kept, d)
			} else {
				pruned++
			}
		}
		if pruned > 0 {
			b.state.PendingDecisions = kept
			writeJSONAtomic(b.statePath, b.state)
		}
	}
	b.mu.Unlock()

	b.log(fmt.Sprintf("扫描完成：Open PR %d 个，新增待审任务 %d 条", len(foundPRs), added))
	return added
}

func (b *Bot) triggerManualPR(repo string, number int, note, sessionSpec string, force ...bool) (bool, string, bool) {
	if strings.Contains(sessionSpec, ":") {
		parts := strings.SplitN(sessionSpec, ":", 2)
		ag := strings.ToLower(strings.TrimSpace(parts[0]))
		sid := strings.TrimSpace(parts[1])
		b.mu.Lock()
		_, isCustom := b.cfg.CustomAgents[ag]
		b.mu.Unlock()
		if (supportedAgents[ag] || isCustom) && sid != "" {
			b.bindSession(repo, number, ag, sid)
		}
	}

	cfg := b.reloadConfig()
	gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	stdout, stderr, err := runCmd(ctx, "", "", gh, "pr", "view", strconv.Itoa(number), "--repo", repo,
		"--json", "number,title,url,body,headRefName,headRefOid,baseRefName,isDraft,comments")
	if err != nil {
		return false, "gh pr view 失败: " + truncate(strings.TrimSpace(stderr), 160), false
	}
	var pr GHPR
	if err := json.Unmarshal([]byte(stdout), &pr); err != nil {
		return false, "解析 PR 失败", false
	}
	sha8 := shaPrefix(pr.HeadRefOid)
	trimmedNote := strings.TrimSpace(note)
	isForce := len(force) > 0 && force[0]
	isDefaultNote := trimmedNote == "" || trimmedNote == "MCP 闭环评审触发"
	if !isForce && isDefaultNote && sha8 != "" {
		b.mu.Lock()
		var cached *HistoryItem
		for i := range b.history {
			h := b.history[i]
			if strings.EqualFold(h.Repo, repo) && h.Number == number && strings.EqualFold(h.Sha8, sha8) && h.OK && strings.TrimSpace(h.Body) != "" {
				cp := h
				cached = &cp
				break
			}
		}
		b.mu.Unlock()
		if cached != nil {
			b.log(fmt.Sprintf("♻️ 复用已有审查结论：%s#%d (%s) -> %s", shortRepoName(repo), number, sha8, cached.Verdict))
			return true, fmt.Sprintf("该提交 (%s) 已审查完成，直接复用结论：%s", sha8, cached.Verdict), true
		}
	}

	tsID := strconv.FormatInt(time.Now().UnixMilli(), 10)
	trigger := "桌面端手动触发"
	if trimmedNote != "" {
		trigger += "：" + trimmedNote
	}
	b.enqueueJob(reviewJob{
		Repo:        repo,
		PR:          pr,
		StateKey:    fmt.Sprintf("manual|%s#%d:%s", repo, number, tsID),
		Marker:      fmt.Sprintf("<!-- codex-cli-review-manual:%s-%s -->", sha8, tsID),
		TriggerInfo: trigger,
	})
	b.log(fmt.Sprintf("手动加入队列：%s#%d (%s)", shortRepoName(repo), number, sha8))
	return true, "已加入审查队列", false
}

func (b *Bot) triggerManualFix(repo string, number int, reviewBody, agent, sessionID, note string) (bool, string) {
	cfg := b.reloadConfig()
	gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	stdout, stderr, err := runCmd(ctx, "", "", gh, "pr", "view", strconv.Itoa(number), "--repo", repo,
		"--json", "number,title,url,body,headRefName,headRefOid,baseRefName,isDraft,comments")
	if err != nil {
		return false, "gh pr view 失败: " + truncate(strings.TrimSpace(stderr), 160)
	}
	var pr GHPR
	if err := json.Unmarshal([]byte(stdout), &pr); err != nil {
		return false, "解析 PR 失败"
	}

	ag := strings.ToLower(strings.TrimSpace(agent))
	sid := strings.TrimSpace(sessionID)
	if ag != "" && sid != "" {
		b.bindSession(repo, number, ag, sid)
	} else if ag == "" || sid == "" {
		b.mu.Lock()
		parsedAg, parsedSid := parseAgentSession(pr, b.state.SessionBindings, repo)
		b.mu.Unlock()
		if ag == "" {
			ag = parsedAg
		}
		if sid == "" && ag == parsedAg {
			sid = parsedSid
		}
	}
	if ag == "" {
		ag = strings.ToLower(cfg.FallbackFixer)
		if ag == "" {
			ag = "codex"
		}
	}

	fullFeedback := reviewBody
	if strings.TrimSpace(note) != "" {
		fullFeedback = "【附加要求】" + strings.TrimSpace(note) + "\n\n" + reviewBody
	}

	short := shortRepoName(repo)
	sha8 := shaPrefix(pr.HeadRefOid)
	taskKey := fmt.Sprintf("fix|%s#%d:%d", repo, number, time.Now().UnixMilli())
	started := time.Now()
	sessLabel := ag
	if sid != "" {
		sessLabel = ag + ":" + sid
	}
	sessPtr := &sessLabel

	go func() {
		b.mu.Lock()
		b.activeTasks[taskKey] = &ActiveTask{
			ID:           taskKey,
			WorkerID:     0,
			Repo:         repo,
			ShortRepo:    short,
			Number:       pr.Number,
			Title:        pr.Title,
			URL:          pr.URL,
			Sha8:         sha8,
			SourceKind:   "manual",
			TriggerInfo:  fmt.Sprintf("手动发送给 %s 修复", ag),
			AgentSession: sessPtr,
			StartedAt:    nowISO(),
			StartedTS:    float64(started.UnixNano()) / 1e9,
			Stage:        fmt.Sprintf("派发给 %s 修复...", ag),
			LiveLines:    []string{},
			Steps: []PipelineStep{
				{Name: "发送建议", Status: "done", Detail: ag, At: time.Now().Format("15:04:05")},
				{Name: ag + " 修复", Status: "running", Detail: "准备 worktree...", At: time.Now().Format("15:04:05")},
			},
		}
		b.mu.Unlock()

		setStage := func(st string) {
			b.mu.Lock()
			if cur, ok := b.activeTasks[taskKey]; ok {
				cur.Stage = st
				if len(cur.Steps) > 0 {
					cur.Steps[len(cur.Steps)-1].Detail = st
				}
			}
			b.mu.Unlock()
		}
		appendLive := func(line string) {
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				return
			}
			b.mu.Lock()
			if cur, ok := b.activeTasks[taskKey]; ok {
				cur.LiveLines = append(cur.LiveLines, truncate(line, 300))
				if len(cur.LiveLines) > 40 {
					cur.LiveLines = cur.LiveLines[len(cur.LiveLines)-40:]
				}
			}
			b.mu.Unlock()
		}

		b.log(fmt.Sprintf("🚀 手动发送审查建议给 %s 修复 %s#%d", sessLabel, short, pr.Number))
		b.appendEvent(TimelineEvent{
			Kind:    "fix_started",
			Actor:   "PR 修复",
			Pill:    fmt.Sprintf("%s#%d", short, pr.Number),
			Summary: fmt.Sprintf("Task: %s#%d 续接 %s 修复 · %s", short, pr.Number, sessLabel, truncate(pr.Title, 50)),
			Detail:  fullFeedback,
			Repo:    repo,
			Number:  pr.Number,
			URL:     pr.URL,
		})
		ok, msg := b.runAutoFix(cfg, repo, pr, fullFeedback, ag, sid, setStage, appendLive)
		dur := int(time.Since(started).Seconds())
		b.appendEvent(TimelineEvent{
			Kind:    map[bool]string{true: "fix_done", false: "fix_failed"}[ok],
			Actor:   "PR 修复",
			Pill:    fmt.Sprintf("%s#%d", short, pr.Number),
			Summary: fmt.Sprintf("%s#%d %s（%ds）", short, pr.Number, truncate(msg, 70), dur),
			Detail:  msg + "\n\n---\n" + fullFeedback,
			Repo:    repo,
			Number:  pr.Number,
			URL:     pr.URL,
		})

		b.mu.Lock()
		var steps []PipelineStep
		if cur, exists := b.activeTasks[taskKey]; exists {
			if len(cur.Steps) > 0 {
				last := &cur.Steps[len(cur.Steps)-1]
				if ok {
					last.Status = "done"
				} else {
					last.Status = "failed"
				}
				last.Detail = msg
				last.DurationSec = dur
			}
			steps = append([]PipelineStep(nil), cur.Steps...)
			delete(b.activeTasks, taskKey)
		}
		outcome := "failed"
		if ok {
			outcome = "fixed"
		}
		rec := HistoryItem{
			ID:            fmt.Sprintf("%d-fix", time.Now().UnixMilli()),
			FinishedAt:    nowISO(),
			DurationSec:   dur,
			OK:            ok,
			Verdict:       "FIX",
			Outcome:       outcome,
			SourceKind:    "manual",
			FixerAgent:    ag,
			FixDispatched: ok,
			FixNote:       msg,
			Steps:         steps,
			Repo:          repo,
			ShortRepo:     short,
			Number:        pr.Number,
			Title:         pr.Title,
			URL:           pr.URL,
			Sha8:          sha8,
			TriggerInfo:   fmt.Sprintf("手动发送给 %s 修复", ag),
			Summary:       msg,
			Body:          msg + "\n\n---\n" + fullFeedback,
		}
		b.history = append([]HistoryItem{rec}, b.history...)
		if len(b.history) > 200 {
			b.history = b.history[:200]
		}
		writeJSONAtomic(b.historyPath, b.history)
		b.mu.Unlock()

		if ok {
			b.log(fmt.Sprintf("✅ %s 修复完成 %s#%d（%ds），触发自动重审", ag, short, pr.Number, dur))
			notifyMac("🔧 Agent 修复完成 · 即将重审", fmt.Sprintf("%s#%d · %s", short, pr.Number, ag), msg, "Glass")
			select {
			case b.wakeScan <- struct{}{}:
			default:
			}
		} else {
			b.log(fmt.Sprintf("❌ %s 修复失败 %s#%d: %s", ag, short, pr.Number, msg))
			notifyMac("❌ Agent 修复失败", fmt.Sprintf("%s#%d · %s", short, pr.Number, ag), msg, "Basso")
		}
	}()

	return true, fmt.Sprintf("已发送给 %s 修复", ag)
}

