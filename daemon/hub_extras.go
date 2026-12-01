package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type BetaServiceStatus struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Image   string `json:"image"`
	Status  string `json:"status"`
	Healthy bool   `json:"healthy"`
}

type BetaHealthSnapshot struct {
	CheckedAt      string              `json:"checked_at"`
	Reachable      bool                `json:"reachable"`
	AllHealthy     bool                `json:"all_healthy"`
	CurrentImage   string              `json:"current_image"`
	Services       []BetaServiceStatus `json:"services"`
	RollbackImages []string            `json:"rollback_images"`
	Error          string              `json:"error,omitempty"`
}

// fetchLocalBaseBranch silently updates origin/<base> after a PR merges so new worktrees start fresh.
func (b *Bot) fetchLocalBaseBranch(cfg Config, repo, baseBranch string) {
	baseBranch = strings.TrimSpace(baseBranch)
	if baseBranch == "" {
		baseBranch = "develop"
	}
	repoDir := b.getLocalRepoDir(cfg, repo)
	if repoDir == "" {
		return
	}
	gitBin := findBin("", "git", []string{"/opt/homebrew/bin/git", "/usr/bin/git"})
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	_, _, err := runCmd(ctx, repoDir, "", gitBin, "fetch", "origin", baseBranch, "--quiet")
	if err == nil {
		b.log(fmt.Sprintf("🔄 [%s] 已静默刷新本机 origin/%s 引用", shortRepoName(repo), baseBranch))
	}
}

// markPRReady converts a Draft PR (or all Draft PRs) to Ready for review via gh pr ready.
func (b *Bot) markPRReady(repo string, number int, allDrafts bool) (bool, string, int) {
	cfg := b.reloadConfig()
	gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})

	type targetPR struct {
		Repo   string
		Number int
	}
	var targets []targetPR
	if allDrafts {
		b.mu.Lock()
		for _, p := range b.openPRs {
			if p.IsDraft {
				targets = append(targets, targetPR{Repo: p.Repo, Number: p.Number})
			}
		}
		b.mu.Unlock()
		if len(targets) == 0 {
			return true, "当前没有草稿 PR", 0
		}
	} else {
		if repo == "" || number <= 0 {
			return false, "缺少 repo 或 number", 0
		}
		targets = append(targets, targetPR{Repo: repo, Number: number})
	}

	okCount := 0
	var errs []string
	for _, t := range targets {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, errOut, err := runCmd(ctx, "", "", gh, "pr", "ready", strconv.Itoa(t.Number), "--repo", t.Repo)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s#%d: %s", shortRepoName(t.Repo), t.Number, truncate(strings.TrimSpace(errOut), 80)))
			continue
		}
		okCount++
		b.log(fmt.Sprintf("🚀 已将 %s#%d 从草稿转为正式 PR", shortRepoName(t.Repo), t.Number))
		b.mu.Lock()
		for i := range b.openPRs {
			if strings.EqualFold(b.openPRs[i].Repo, t.Repo) && b.openPRs[i].Number == t.Number {
				b.openPRs[i].IsDraft = false
			}
		}
		b.mu.Unlock()
	}

	if okCount > 0 {
		select {
		case b.wakeScan <- struct{}{}:
		default:
		}
	}
	if len(errs) > 0 {
		return okCount > 0, fmt.Sprintf("成功 %d 个，失败：%s", okCount, strings.Join(errs, "；")), okCount
	}
	if allDrafts {
		return true, fmt.Sprintf("已将全部 %d 个草稿 PR 转为正式，马上开始自动审合", okCount), okCount
	}
	return true, fmt.Sprintf("已将 %s#%d 转为正式 PR，即将自动评审", shortRepoName(repo), number), okCount
}

// buildDailyDigest builds a human-readable daily merged PR + test checklist summary for copying to Feishu/WeChat.
func (b *Bot) buildDailyDigest(day string) map[string]any {
	day = strings.TrimSpace(day)
	if day == "" {
		day = time.Now().Format("2006-01-02")
	}

	b.mu.Lock()
	histCopy := make([]HistoryItem, len(b.history))
	copy(histCopy, b.history)
	b.mu.Unlock()

	type prSummary struct {
		Repo      string
		ShortRepo string
		Number    int
		Title     string
		URL       string
		Merged    bool
		Checklist []string
	}
	mergedMap := map[string]*prSummary{}
	totalReviews := 0
	for _, h := range histCopy {
		if !strings.HasPrefix(h.FinishedAt, day) {
			continue
		}
		totalReviews++
		isMerged := h.Merged || h.Outcome == "merged"
		if !isMerged && h.Verdict != "PASS" {
			continue
		}
		key := fmt.Sprintf("%s#%d", h.Repo, h.Number)
		cur, exists := mergedMap[key]
		if !exists {
			cur = &prSummary{
				Repo:      h.Repo,
				ShortRepo: shortRepoName(h.Repo),
				Number:    h.Number,
				Title:     strings.TrimSpace(h.Title),
				URL:       h.URL,
				Merged:    isMerged,
			}
			mergedMap[key] = cur
		} else if isMerged {
			cur.Merged = true
		}
		seenCheck := map[string]bool{}
		for _, c := range cur.Checklist {
			seenCheck[c] = true
		}
		for _, c := range h.TestChecklist {
			c = strings.TrimSpace(c)
			if c != "" && !seenCheck[c] {
				seenCheck[c] = true
				cur.Checklist = append(cur.Checklist, c)
			}
		}
	}

	roleOrder := []struct {
		Short string
		Label string
	}{
		{"koklam-plus", "☁️ 云端后端 (koklam-plus)"},
		{"kmanager", "📱 商户 App (kmanager)"},
		{"kservice", "🖥️ 收银机 POS (kservice)"},
		{"local-server-ddd", "⚡ 门店 Edge (local-server-ddd)"},
		{"soybean", "🌐 管理端 Web (soybean)"},
		{"koklam-docs", "📚 文档规范 (koklam-docs)"},
	}
	byRepo := map[string][]*prSummary{}
	for _, item := range mergedMap {
		byRepo[item.ShortRepo] = append(byRepo[item.ShortRepo], item)
	}
	for k := range byRepo {
		sort.Slice(byRepo[k], func(i, j int) bool { return byRepo[k][i].Number < byRepo[k][j].Number })
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("## 📋 KoKLam 每日变更与提测清单（%s）\n\n", day))
	mergedCount := 0
	for _, it := range mergedMap {
		if it.Merged {
			mergedCount++
		}
	}
	sb.WriteString(fmt.Sprintf("- 今日审查：%d 次 · 已合并/通过 PR：%d 个（已合并 %d 个）\n\n", totalReviews, len(mergedMap), mergedCount))

	if len(mergedMap) == 0 {
		sb.WriteString("今日暂无已合并或通过的 PR。\n")
	} else {
		usedRepos := map[string]bool{}
		writeGroup := func(short, label string) {
			items := byRepo[short]
			if len(items) == 0 {
				return
			}
			usedRepos[short] = true
			sb.WriteString(fmt.Sprintf("### %s（%d）\n", label, len(items)))
			for _, it := range items {
				tag := "✅ 已合并"
				if !it.Merged {
					tag = "🟢 已通过待合"
				}
				sb.WriteString(fmt.Sprintf("- **#%d** %s（%s）\n", it.Number, it.Title, tag))
				for _, ck := range it.Checklist {
					sb.WriteString(fmt.Sprintf("  - [ ] %s\n", ck))
				}
			}
			sb.WriteString("\n")
		}
		for _, ro := range roleOrder {
			writeGroup(ro.Short, ro.Label)
		}
		for short := range byRepo {
			if !usedRepos[short] {
				writeGroup(short, "📦 "+short)
			}
		}
	}

	return map[string]any{
		"ok":            true,
		"day":           day,
		"review_count":  totalReviews,
		"pr_count":      len(mergedMap),
		"merged_count":  mergedCount,
		"markdown":      strings.TrimSpace(sb.String()),
	}
}

// checkBetaHealthOnce probes core Beta containers & available rollback images via ssh koklam.
func (b *Bot) checkBetaHealthOnce() BetaHealthSnapshot {
	snap := BetaHealthSnapshot{
		CheckedAt: nowISO(),
		Services:  []BetaServiceStatus{},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	remoteCmd := `
docker ps -a --format '{{.Names}}|{{.Image}}|{{.Status}}'
echo '---IMAGES---'
docker images --format '{{.Repository}}:{{.Tag}}' 'koklam-plus' | grep '^koklam-plus:beta-local-' | head -n 6
`
	out, errOut, err := runCmd(ctx, "", "", "/usr/bin/ssh", "-o", "ConnectTimeout=8", "-o", "BatchMode=yes", "koklam", remoteCmd)
	if err != nil {
		snap.Reachable = false
		snap.AllHealthy = false
		snap.Error = truncate(strings.TrimSpace(errOut), 120)
		return snap
	}

	snap.Reachable = true
	parts := strings.Split(out, "---IMAGES---")
	psMap := map[string][2]string{}
	for _, line := range strings.Split(parts[0], "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), "|", 3)
		if len(fields) == 3 {
			psMap[fields[0]] = [2]string{fields[1], fields[2]}
		}
	}
	if len(parts) > 1 {
		for _, line := range strings.Split(parts[1], "\n") {
			img := strings.TrimSpace(line)
			if img != "" {
				snap.RollbackImages = append(snap.RollbackImages, img)
			}
		}
	}

	watched := []struct {
		Name  string
		Label string
	}{
		{"koklam-ruoyi-server", "云端主服务"},
		{"koklam-ai-mcp-tools", "AI MCP 服务"},
		{"koklam-edge-rpc-edge-rpc-gateway-1", "Edge RPC 网关"},
	}

	allOK := true
	for _, w := range watched {
		info, found := psMap[w.Name]
		st := BetaServiceStatus{
			Name:  w.Name,
			Label: w.Label,
		}
		if found {
			st.Image = info[0]
			st.Status = info[1]
			st.Healthy = strings.HasPrefix(info[1], "Up ") && !strings.Contains(strings.ToLower(info[1]), "restarting") && !strings.Contains(strings.ToLower(info[1]), "unhealthy")
		} else {
			st.Status = "未运行"
			st.Healthy = false
		}
		if w.Name == "koklam-ruoyi-server" {
			snap.CurrentImage = st.Image
		}
		if !st.Healthy {
			allOK = false
		}
		snap.Services = append(snap.Services, st)
	}
	snap.AllHealthy = allOK
	return snap
}

func (b *Bot) startBetaSentinel() {
	// Initial probe shortly after startup, then every 90s
	time.Sleep(5 * time.Second)
	var prevHealthy map[string]bool
	for {
		cur := b.checkBetaHealthOnce()
		b.mu.Lock()
		cp := cur
		b.betaHealth = &cp
		b.mu.Unlock()

		if cur.Reachable {
			if prevHealthy == nil {
				prevHealthy = map[string]bool{}
				for _, s := range cur.Services {
					prevHealthy[s.Name] = s.Healthy
				}
			} else {
				for _, s := range cur.Services {
					wasOK := prevHealthy[s.Name]
					if wasOK && !s.Healthy {
						msg := fmt.Sprintf("Beta 容器 %s（%s）异常：%s", s.Label, s.Name, s.Status)
						b.log("🚨 " + msg)
						b.appendEvent(TimelineEvent{
							Kind:    "error",
							Actor:   "Beta 哨兵",
							Pill:    s.Label,
							Summary: msg,
							Repo:    "koklam-saas/koklam-plus",
						})
						notifyMac("🚨 Beta 服务异常", s.Label, s.Status, "Basso")
					} else if !wasOK && s.Healthy {
						msg := fmt.Sprintf("Beta 容器 %s（%s）已恢复健康", s.Label, s.Name)
						b.log("✅ " + msg)
						b.appendEvent(TimelineEvent{
							Kind:    "done",
							Actor:   "Beta 哨兵",
							Pill:    s.Label,
							Summary: msg,
							Repo:    "koklam-saas/koklam-plus",
						})
					}
					prevHealthy[s.Name] = s.Healthy
				}
			}
		}
		time.Sleep(90 * time.Second)
	}
}

// rollbackBeta switches koklam-ruoyi-server back to a previous local Beta image in ~10s.
func (b *Bot) rollbackBeta(targetImage string) (bool, string) {
	b.localCheckMu.Lock()
	defer b.localCheckMu.Unlock()

	snap := b.checkBetaHealthOnce()
	if !snap.Reachable {
		return false, "无法连接 Beta 服务器: " + snap.Error
	}
	target := strings.TrimSpace(targetImage)
	if target == "" {
		for _, img := range snap.RollbackImages {
			if img != snap.CurrentImage {
				target = img
				break
			}
		}
	}
	if target == "" {
		return false, "没有可回滚的历史 beta-local 镜像（需至少部署过 2 个版本）"
	}

	startAt := time.Now()
	b.log(fmt.Sprintf("⏪ 开始回滚 Beta 到镜像：%s", target))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	remote := fmt.Sprintf(`set -euo pipefail; export KOKLAM_CONTAINER_NAME=koklam-ruoyi-server; bash /opt/koklam/app/deploy-with-ai-secret.sh %q`, target)
	out, errOut, err := runCmd(ctx, "", "", "/usr/bin/ssh", "-o", "ConnectTimeout=10", "-o", "BatchMode=yes", "koklam", remote)
	sec := int(time.Since(startAt).Seconds())
	if err != nil {
		msg := fmt.Sprintf("Beta 回滚失败（%ds）：%s", sec, truncate(lastNonEmptyLines(out+"\n"+errOut, 4), 180))
		b.log("❌ " + msg)
		b.appendEvent(TimelineEvent{
			Kind:    "error",
			Actor:   "Beta 部署",
			Pill:    target,
			Summary: msg,
			Detail:  out + "\n" + errOut,
			Repo:    "koklam-saas/koklam-plus",
		})
		notifyMac("❌ Beta 回滚失败", target, msg, "Basso")
		return false, msg
	}

	// Refresh cached Beta health immediately
	fresh := b.checkBetaHealthOnce()
	b.mu.Lock()
	b.betaHealth = &fresh
	b.mu.Unlock()

	msg := fmt.Sprintf("Beta 已回滚到 %s（耗时 %ds）", target, sec)
	b.log("⏪ " + msg)
	b.appendEvent(TimelineEvent{
		Kind:    "done",
		Actor:   "Beta 部署",
		Pill:    target,
		Summary: msg,
		Repo:    "koklam-saas/koklam-plus",
	})
	notifyMac("⏪ Beta 回滚成功", target, fmt.Sprintf("已切换回 %s（%ds）", target, sec), "Hero")
	return true, msg
}

func (b *Bot) fetchBetaLogs(lines int) (bool, string) {
	if lines <= 0 || lines > 200 {
		lines = 80
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, errOut, err := runCmd(ctx, "", "", "/usr/bin/ssh", "-o", "ConnectTimeout=8", "-o", "BatchMode=yes", "koklam",
		fmt.Sprintf("docker logs --tail %d koklam-ruoyi-server 2>&1", lines))
	if err != nil {
		return false, "拉取 Beta 日志失败: " + truncate(strings.TrimSpace(errOut), 160)
	}
	return true, out
}
