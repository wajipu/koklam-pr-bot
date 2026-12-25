package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func parseCodexJSONLine(line string) (display string, usage *TokenUsage) {
	trimmed := strings.TrimSpace(line)
	if strings.Contains(trimmed, "rmcp::transport::worker") || strings.Contains(trimmed, "codex_skills_extension::host_service") {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, "{") {
		return line, nil
	}
	var ev struct {
		Type  string `json:"type"`
		Usage *struct {
			InputTokens       int64 `json:"input_tokens"`
			CachedInputTokens int64 `json:"cached_input_tokens"`
			OutputTokens      int64 `json:"output_tokens"`
		} `json:"usage"`
		Item *struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Command string `json:"command"`
		} `json:"item"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(trimmed), &ev); err != nil {
		return line, nil
	}
	switch ev.Type {
	case "turn.completed":
		if ev.Usage != nil {
			uncached := ev.Usage.InputTokens - ev.Usage.CachedInputTokens
			if uncached < 0 {
				uncached = 0
			}
			u := &TokenUsage{
				InputTokens:  ev.Usage.InputTokens,
				CachedTokens: ev.Usage.CachedInputTokens,
				OutputTokens: ev.Usage.OutputTokens,
				TotalTokens:  uncached + ev.Usage.OutputTokens,
				GrossTokens:  ev.Usage.InputTokens + ev.Usage.OutputTokens,
			}
			return fmt.Sprintf("✓ 本轮完成（实际=%d, 缓存=%d, 输出=%d）", u.TotalTokens, u.CachedTokens, u.OutputTokens), u
		}
	case "item.completed":
		if ev.Item != nil {
			if ev.Item.Command != "" {
				return "$ " + truncate(ev.Item.Command, 160), nil
			}
			if ev.Item.Text != "" {
				first := strings.SplitN(strings.TrimSpace(ev.Item.Text), "\n", 2)[0]
				return truncate(first, 180), nil
			}
		}
	case "error":
		if ev.Message != "" {
			return "ERR: " + truncate(ev.Message, 180), nil
		}
	}
	return "", nil
}

func (b *Bot) runStreamingCmd(ctx context.Context, cwd, stdinText string, appendLive func(string), name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}

	// Ensure the entire process group is terminated if ctx expires
	killDone := make(chan struct{})
	go func(pid int) {
		select {
		case <-ctx.Done():
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		case <-killDone:
		}
	}(cmd.Process.Pid)

	// Use bufio.Reader instead of bufio.Scanner so arbitrarily long JSON lines (>512KB) never hit ErrTooLong and deadlock io.Pipe
	doneRead := make(chan struct{})
	go func() {
		defer close(doneRead)
		defer pr.Close()
		rd := bufio.NewReaderSize(pr, 64*1024)
		for {
			line, rErr := rd.ReadString('\n')
			if len(line) > 0 {
				appendLive(strings.TrimRight(line, "\r\n"))
			}
			if rErr != nil {
				return
			}
		}
	}()

	err := cmd.Wait()
	close(killDone)
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = pw.Close()
	<-doneRead
	return err
}

func (b *Bot) runAutoFix(cfg Config, repo string, pr GHPR, reviewBody, agentType, sessID string, setStage func(string), appendLive func(string)) (bool, string) {
	localRepo := b.getLocalRepoDir(cfg, repo)
	if localRepo == "" {
		return false, fmt.Sprintf("本地未配置 %s 的克隆路径（local_repo_map）", repo)
	}

	head := pr.HeadRefName
	short := shortRepoName(repo)
	_ = os.MkdirAll(b.worktreesDir, 0o755)
	wtPath := filepath.Join(b.worktreesDir, fmt.Sprintf("%s-pr%d-%d", short, pr.Number, time.Now().Unix()))

	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _, _ = runCmd(ctx, localRepo, "", "git", "worktree", "remove", "--force", wtPath)
		_ = os.RemoveAll(wtPath)
	}()

	setStage("创建隔离 worktree 拉取 PR 分支...")
	ctxFetch, cancelFetch := context.WithTimeout(context.Background(), 90*time.Second)
	_, stderr, err := runCmd(ctxFetch, localRepo, "", "git", "fetch", "origin", head)
	cancelFetch()
	if err != nil {
		return false, "git fetch 失败: " + truncate(strings.TrimSpace(stderr), 160)
	}

	ctxWt, cancelWt := context.WithTimeout(context.Background(), 60*time.Second)
	_, stderr, err = runCmd(ctxWt, localRepo, "", "git", "worktree", "add", "--detach", wtPath, "origin/"+head)
	cancelWt()
	if err != nil {
		return false, "git worktree add 失败: " + truncate(strings.TrimSpace(stderr), 160)
	}
	beforeOut, _, _ := runCmd(context.Background(), localRepo, "", "git", "rev-parse", "origin/"+head)
	beforeSHA := strings.TrimSpace(beforeOut)

	fixPrompt := fmt.Sprintf(
		"你在仓库 `%s` 的 PR #%d（分支 `%s`）收到了 Codex CLI 代码审查意见，请直接修复以下问题：\n\n%s\n\n要求：\n"+
			"1. 当前工作目录已检出到该 PR 分支最新提交（`%s`），请直接在此目录修复问题并运行必要的构建/单测验证。\n"+
			"2. 修复完成后执行 `git add -A && git commit -m \"fix: address Codex PR review feedback\" && git push origin HEAD:%s` 推送新提交。\n"+
			"3. 不要合并 PR，不要改无关代码。完成后用一句话总结修复内容。",
		repo, pr.Number, head, reviewBody, wtPath, head,
	)

	useAgent := strings.ToLower(agentType)
	if useAgent == "" {
		useAgent = strings.ToLower(cfg.FallbackFixer)
		if useAgent == "" {
			useAgent = "codex"
		}
	}

	timeoutS := intDefault(cfg.FixTimeoutSeconds, 900)
	ctxFix, cancelFix := context.WithTimeout(context.Background(), time.Duration(timeoutS)*time.Second)
	defer cancelFix()

	buildAgentCmd := func(sid string) (string, []string, string, string) {
		switch useAgent {
		case "claude":
			bin := findBin(cfg.ClaudeBin, "claude", []string{"/opt/homebrew/bin/claude", "/usr/local/bin/claude", "~/.local/bin/claude"})
			if sid != "" {
				return bin, []string{"--resume", sid, "-p", fixPrompt, "--permission-mode", "acceptEdits"}, "", fmt.Sprintf("恢复 Claude 会话 (%s) 自动修复中...", shaPrefix(sid))
			}
			return bin, []string{"-p", fixPrompt, "--permission-mode", "acceptEdits"}, "", "启动新 Claude 会话自动修复中..."
		case "agy":
			bin := findBin(cfg.AgyBin, "agy", []string{"~/.local/bin/agy", "/opt/homebrew/bin/agy", "/usr/local/bin/agy"})
			if sid != "" {
				return bin, []string{"--conversation", sid, "--mode", "accept-edits", "--dangerously-skip-permissions", "-p", fixPrompt}, "", fmt.Sprintf("恢复 Antigravity 会话 (%s) 自动修复中...", shaPrefix(sid))
			}
			return bin, []string{"--mode", "accept-edits", "--dangerously-skip-permissions", "-p", fixPrompt}, "", "启动新 Antigravity 会话自动修复中..."
		case "pi":
			bin := findBin(cfg.PiBin, "pi", []string{"/opt/homebrew/bin/pi", "/usr/local/bin/pi", "~/.local/bin/pi"})
			if sid != "" {
				return bin, []string{"--session", sid, "-p", fixPrompt}, "", fmt.Sprintf("恢复 Pi 会话 (%s) 自动修复中...", shaPrefix(sid))
			}
			return bin, []string{"-p", fixPrompt}, "", "启动新 Pi 会话自动修复中..."
		case "opencode":
			bin := findBin(cfg.OpencodeBin, "opencode", []string{"/opt/homebrew/bin/opencode", "/usr/local/bin/opencode", "~/.local/bin/opencode"})
			if sid != "" {
				return bin, []string{"run", "--session", sid, "--auto", fixPrompt}, "", fmt.Sprintf("恢复 OpenCode 会话 (%s) 自动修复中...", shaPrefix(sid))
			}
			return bin, []string{"run", "--auto", fixPrompt}, "", "启动新 OpenCode 会话自动修复中..."
		default:
			if spec, ok := cfg.CustomAgents[useAgent]; ok {
				tpl := spec.Fresh
				if sid != "" && len(spec.Resume) > 0 {
					tpl = spec.Resume
				}
				if len(tpl) == 0 {
					return "", nil, "", ""
				}
				resolved := make([]string, 0, len(tpl))
				for _, a := range tpl {
					a = strings.ReplaceAll(a, "{session_id}", sid)
					a = strings.ReplaceAll(a, "{prompt}", fixPrompt)
					a = strings.ReplaceAll(a, "{cwd}", wtPath)
					resolved = append(resolved, a)
				}
				return resolved[0], resolved[1:], "", fmt.Sprintf("运行自定义 Agent %s 自动修复中...", useAgent)
			}
			bin := findBin(cfg.CodexBin, "codex", []string{"/opt/homebrew/bin/codex", "/usr/local/bin/codex", "/Applications/Codex.app/Contents/Resources/codex"})
			effort := strings.TrimSpace(cfg.ReasoningEffort)
			if effort == "" {
				effort = "high"
			}
			if sid != "" {
				return bin, []string{"exec", "resume", sid, "--skip-git-repo-check",
					"-c", `sandbox_mode="danger-full-access"`,
					"-c", `approval_policy="never"`,
					"-c", fmt.Sprintf(`model_reasoning_effort="%s"`, effort),
					"-"}, fixPrompt, fmt.Sprintf("恢复 Codex 会话 (%s) 自动修复中...", shaPrefix(sid))
			}
			return bin, []string{"exec", "-C", wtPath, "--skip-git-repo-check",
				"-c", `sandbox_mode="danger-full-access"`,
				"-c", `approval_policy="never"`,
				"-c", fmt.Sprintf(`model_reasoning_effort="%s"`, effort),
				"-"}, fixPrompt, "启动新 Codex 会话自动修复中..."
		}
	}

	if strings.EqualFold(strings.TrimSpace(sessID), "new") {
		sessID = ""
	}
	binName, args, stdinText, stageMsg := buildAgentCmd(sessID)
	if binName == "" {
		return false, fmt.Sprintf("custom_agents.%s 未配置命令模板", useAgent)
	}
	setStage(stageMsg)

	var tailLines []string
	captureLive := func(line string) {
		appendLive(line)
		st := strings.TrimSpace(line)
		if st != "" {
			tailLines = append(tailLines, truncate(st, 160))
			if len(tailLines) > 3 {
				tailLines = tailLines[len(tailLines)-3:]
			}
		}
	}

	err = b.runStreamingCmd(ctxFix, wtPath, stdinText, captureLive, binName, args...)
	if err != nil && sessID != "" && ctxFix.Err() != context.DeadlineExceeded {
		joined := strings.ToLower(strings.Join(tailLines, " "))
		if useAgent == "codex" && (strings.Contains(joined, "thread-store conflict") || strings.Contains(joined, "conflict")) {
			b.log(fmt.Sprintf("⚠️ Codex 会话 %s 正被桌面端占用，自动改用 codex exec fork 继承上下文修复", shaPrefix(sessID)))
			tailLines = nil
			effort := strings.TrimSpace(cfg.ReasoningEffort)
			if effort == "" {
				effort = "medium"
			}
			forkArgs := []string{"exec", "fork", sessID, "--skip-git-repo-check",
				"-c", `sandbox_mode="danger-full-access"`,
				"-c", `approval_policy="never"`,
				"-c", fmt.Sprintf(`model_reasoning_effort="%s"`, effort),
				"-"}
			setStage(fmt.Sprintf("原会话被占用，已 fork (%s) 继承上下文修复中...", shaPrefix(sessID)))
			err = b.runStreamingCmd(ctxFix, wtPath, fixPrompt, captureLive, binName, forkArgs...)
		} else if strings.Contains(joined, "not found") || strings.Contains(joined, "not_found") || strings.Contains(joined, "no session") || strings.Contains(joined, "unknown session") || strings.Contains(joined, "trajectory") {
			if boolDefault(cfg.FallbackNewSession, false) {
				b.log(fmt.Sprintf("⚠️ %s 原会话 %s 不可恢复，自动降级为新 %s 会话修复", useAgent, shaPrefix(sessID), useAgent))
				tailLines = nil
				sessID = ""
				binName, args, stdinText, stageMsg = buildAgentCmd("")
				setStage("原会话不可用，已自动改用新 " + useAgent + " 会话修复中...")
				err = b.runStreamingCmd(ctxFix, wtPath, stdinText, captureLive, binName, args...)
			} else {
				return false, fmt.Sprintf("原会话 %s:%s 无法从命令行恢复（已按配置不新开会话，请点「复制修复指令」粘贴给原会话）", useAgent, shaPrefix(sessID))
			}
		}
	}

	if err != nil {
		if ctxFix.Err() == context.DeadlineExceeded {
			return false, fmt.Sprintf("自动修复超时（>%ds）", timeoutS)
		}
		detail := strings.Join(tailLines, " | ")
		if detail != "" {
			return false, fmt.Sprintf("修复 Agent 执行失败 (%v): %s", err, truncate(detail, 240))
		}
		return false, fmt.Sprintf("修复 Agent 执行失败: %v", err)
	}

	// Verify the fix agent actually pushed a new commit to origin/<head>
	if beforeSHA != "" {
		ctxChk, cancelChk := context.WithTimeout(context.Background(), 30*time.Second)
		_, _, _ = runCmd(ctxChk, localRepo, "", "git", "fetch", "origin", head)
		afterOut, _, _ := runCmd(ctxChk, localRepo, "", "git", "rev-parse", "origin/"+head)
		cancelChk()
		afterSHA := strings.TrimSpace(afterOut)
		if afterSHA == "" || afterSHA == beforeSHA {
			return false, fmt.Sprintf("%s 执行结束但未向分支 %s 推送任何新提交（HEAD 仍为 %s），已阻止假成功", useAgent, head, shaPrefix(beforeSHA))
		}
	}

	mode := fmt.Sprintf("新 %s 会话", useAgent)
	if sessID != "" {
		mode = fmt.Sprintf("%s:%s", useAgent, shaPrefix(sessID))
	}
	return true, fmt.Sprintf("已由 %s 修复并推送新提交，等待自动重审", mode)
}

func checkPRChecksOnce(gh, repo string, number int) (status string, detail string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	out, _, err := runCmd(ctx, "", "", gh, "pr", "view", strconv.Itoa(number), "--repo", repo, "--json", "statusCheckRollup")
	cancel()
	if err != nil {
		return "error", "查询 GitHub CI 状态失败，已暂缓自动合并"
	}
	var parsed struct {
		StatusCheckRollup []struct {
			Name       string `json:"name"`
			Context    string `json:"context"`
			Status     string `json:"status"`
			State      string `json:"state"`
			Conclusion string `json:"conclusion"`
		} `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		return "error", "解析 GitHub CI 状态失败，已暂缓自动合并"
	}
	if len(parsed.StatusCheckRollup) == 0 {
		return "pass", "无 CI 检查项"
	}
	var pending []string
	var failed []string
	for _, c := range parsed.StatusCheckRollup {
		name := c.Name
		if name == "" {
			name = c.Context
		}
		if name == "" {
			name = "check"
		}
		st := strings.ToUpper(strings.TrimSpace(c.Status))
		concl := strings.ToUpper(strings.TrimSpace(c.Conclusion))
		state := strings.ToUpper(strings.TrimSpace(c.State))

		if st != "" {
			if st != "COMPLETED" {
				pending = append(pending, name)
			} else if concl != "SUCCESS" && concl != "SKIPPED" && concl != "NEUTRAL" {
				failed = append(failed, fmt.Sprintf("%s(%s)", name, concl))
			}
		} else if state != "" {
			if state == "PENDING" || state == "EXPECTED" {
				pending = append(pending, name)
			} else if state != "SUCCESS" {
				failed = append(failed, fmt.Sprintf("%s(%s)", name, state))
			}
		}
	}
	if len(failed) > 0 {
		return "fail", "CI 未通过：" + strings.Join(failed, ", ") + "，已阻止自动合并"
	}
	if len(pending) > 0 {
		return "pending", strings.Join(pending, ", ")
	}
	return "pass", fmt.Sprintf("全部 %d 项 CI 已通过", len(parsed.StatusCheckRollup))
}

func waitForPRChecks(gh, repo string, number int, setStage func(string)) (bool, bool, string) {
	deadline := time.Now().Add(6 * time.Minute)
	for {
		st, detail := checkPRChecksOnce(gh, repo, number)
		switch st {
		case "pass":
			return true, false, detail
		case "fail", "error":
			return false, false, detail
		case "pending":
			if time.Now().After(deadline) {
				return false, true, "等待 CI 超时（仍在运行：" + detail + "），CI 变绿后将在下次轮询自动补合并"
			}
			setStage("评审已通过，等待 GitHub CI 通过：" + detail + "...")
			time.Sleep(15 * time.Second)
		}
	}
}

func (b *Bot) watchAndMergePR(repo string, pr GHPR, sha8 string) {
	prKey := fmt.Sprintf("%s#%d", repo, pr.Number)
	short := shortRepoName(repo)
	cfg := b.reloadConfig()
	gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})

	deadline := time.Now().Add(15 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(20 * time.Second)
		b.mu.Lock()
		pendingSha := b.state.PendingMerges[prKey]
		b.mu.Unlock()
		if pendingSha != sha8 {
			return
		}
		st, detail := checkPRChecksOnce(gh, repo, pr.Number)
		switch st {
		case "pass":
			if okGate, gateMsg := b.runPreMergeGates(cfg, gh, repo, pr); !okGate {
				b.mu.Lock()
				delete(b.state.PendingMerges, prKey)
				writeJSONAtomic(b.statePath, b.state)
				b.mu.Unlock()
				b.log(fmt.Sprintf("🛑 %s#%d 本机门禁未通过，已取消后台自动合并：%s", short, pr.Number, gateMsg))
				return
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
				b.log(fmt.Sprintf("🎉 CI 已变绿，后台自动合并 %s#%d（%s）", short, pr.Number, label))
				go b.cleanupMergedWorktrees(cfg, repo, pr.HeadRefName)
				go b.fetchLocalBaseBranch(cfg, repo, pr.BaseRefName)
				b.scheduleCodeupSync(cfg, repo, pr.BaseRefName)
				b.onPRMergedCascade(repo, pr.Number)
				b.appendEvent(TimelineEvent{
					Kind:    "done",
					Actor:   "自动合并",
					Pill:    fmt.Sprintf("%s#%d", short, pr.Number),
					Summary: fmt.Sprintf("%s#%d CI 已通过，自动合并成功（%s）", short, pr.Number, label),
					Repo:    repo,
					Number:  pr.Number,
					URL:     pr.URL,
				})
			} else {
				b.log(fmt.Sprintf("⚠️ CI 已变绿但自动合并 %s#%d 失败: %s", short, pr.Number, truncate(strings.TrimSpace(stderr), 140)))
			}
			return
		case "fail":
			b.mu.Lock()
			delete(b.state.PendingMerges, prKey)
			writeJSONAtomic(b.statePath, b.state)
			b.mu.Unlock()
			b.log(fmt.Sprintf("🛑 %s#%d %s，已取消自动合并", short, pr.Number, detail))
			return
		}
	}
}

func (b *Bot) executeReview(workerID int, job reviewJob) {
	cfg := b.reloadConfig()
	gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
	codex := findBin(cfg.CodexBin, "codex", []string{"/opt/homebrew/bin/codex", "/usr/local/bin/codex", "/Applications/Codex.app/Contents/Resources/codex"})

	repo := job.Repo
	short := shortRepoName(repo)
	pr := job.PR
	prKey := fmt.Sprintf("%s#%d", repo, pr.Number)
	b.appendEvent(TimelineEvent{
		Kind:    "started",
		Actor:   "PR 评审",
		Pill:    fmt.Sprintf("%s#%d", short, pr.Number),
		Summary: fmt.Sprintf("Task: %s#%d 只读完整评审 · %s", short, pr.Number, truncate(pr.Title, 55)),
		Repo:    repo,
		Number:  pr.Number,
		URL:     pr.URL,
	})
	sha8 := shaPrefix(pr.HeadRefOid)
	started := time.Now()

	sourceKind := "auto"
	if strings.HasPrefix(job.StateKey, "cmd|") {
		sourceKind = "comment"
	} else if strings.HasPrefix(job.StateKey, "manual|") {
		sourceKind = "manual"
	}

	b.mu.Lock()
	ag, sid := parseAgentSession(pr, b.state.SessionBindings, repo)
	var sessPtr *string
	if ag != "" && sid != "" {
		s := ag + ":" + sid
		sessPtr = &s
	}
	filtered := b.pendingQueue[:0]
	for _, q := range b.pendingQueue {
		if q.StateKey != job.StateKey {
			filtered = append(filtered, q)
		}
	}
	b.pendingQueue = filtered
	initSteps := []PipelineStep{
		{Name: "来源", Status: "done", Detail: job.TriggerInfo, DurationSec: 0, At: time.Now().Format("15:04:05")},
	}
	b.activeTasks[job.StateKey] = &ActiveTask{
		ID:           job.StateKey,
		WorkerID:     workerID,
		Repo:         repo,
		ShortRepo:    short,
		Number:       pr.Number,
		Title:        pr.Title,
		URL:          pr.URL,
		Sha8:         sha8,
		SourceKind:   sourceKind,
		TriggerInfo:  job.TriggerInfo,
		AgentSession: sessPtr,
		StartedAt:    nowISO(),
		StartedTS:    float64(started.UnixNano()) / 1e9,
		Stage:        "拉取 PR Diff...",
		LiveLines:    []string{},
		Steps:        initSteps,
	}
	b.mu.Unlock()

	var stepStarted time.Time
	startStep := func(name, detail string) {
		stepStarted = time.Now()
		b.mu.Lock()
		if cur, ok := b.activeTasks[job.StateKey]; ok {
			cur.Stage = detail
			cur.Steps = append(cur.Steps, PipelineStep{
				Name:   name,
				Status: "running",
				Detail: detail,
				At:     stepStarted.Format("15:04:05"),
			})
		}
		b.mu.Unlock()
	}
	finishStep := func(status, detail string) {
		dur := int(time.Since(stepStarted).Seconds())
		b.mu.Lock()
		if cur, ok := b.activeTasks[job.StateKey]; ok && len(cur.Steps) > 0 {
			last := &cur.Steps[len(cur.Steps)-1]
			last.Status = status
			if detail != "" {
				last.Detail = detail
			}
			last.DurationSec = dur
		}
		b.mu.Unlock()
	}
	setStage := func(st string) {
		b.mu.Lock()
		if cur, ok := b.activeTasks[job.StateKey]; ok {
			cur.Stage = st
		}
		b.mu.Unlock()
	}
	appendLive := func(line string) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return
		}
		b.mu.Lock()
		if cur, ok := b.activeTasks[job.StateKey]; ok {
			cur.LiveLines = append(cur.LiveLines, truncate(line, 300))
			if len(cur.LiveLines) > 40 {
				cur.LiveLines = cur.LiveLines[len(cur.LiveLines)-40:]
			}
		}
		b.mu.Unlock()
	}

	b.log(fmt.Sprintf("[Worker #%d] 开始审查 %s#%d (%s) [%s]", workerID, short, pr.Number, sha8, job.TriggerInfo))

	ok := false
	reviewBody := ""
	errorMsg := ""
	verdict := "ERROR"
	var testChecklist []string
	merged := false
	mergeNote := ""
	fixDispatched := false
	fixNote := ""
	fixerAgent := ""
	var totalJobUsage TokenUsage
	var liveCommentID int64

	func() {
		if boolDefault(cfg.LiveStatusComment, true) {
			initBody := fmt.Sprintf("⏳ **Working** · 正在拉取 PR Diff 并审查 `%s`，完成后将原地更新本条评论...\n\n<sub>触发：%s</sub>\n%s\n",
				sha8, job.TriggerInfo, job.Marker)
			if cid, err := b.postPRComment(cfg, gh, repo, pr.Number, initBody); err == nil && cid > 0 {
				liveCommentID = cid
			}
		}

		startStep("拉取 Diff", "拉取 PR Diff...")
		ctxDiff, cancelDiff := context.WithTimeout(context.Background(), 60*time.Second)
		diffText, stderr, err := runCmd(ctxDiff, "", "", gh, "pr", "diff", strconv.Itoa(pr.Number), "--repo", repo)
		cancelDiff()
		if err != nil {
			b.log(fmt.Sprintf("[Worker #%d] ⚠️ %s#%d gh pr diff 失败，尝试本机 git diff 回退（自动排除生成文件）...", workerID, short, pr.Number))
			localDiff, localErr := b.fetchLocalPRDiff(cfg, repo, pr)
			if localErr != nil {
				errorMsg = "gh pr diff 失败: " + truncate(strings.TrimSpace(stderr), 140) + "；本机回退也失败: " + localErr.Error()
				finishStep("failed", errorMsg)
				return
			}
			diffText = localDiff
		}
		var skippedGen []string
		diffText, skippedGen = filterGeneratedDiff(diffText)
		if len(skippedGen) > 0 {
			finishStep("done", fmt.Sprintf("%d 字符（已排除 %d 个生成/锁文件）", len(diffText), len(skippedGen)))
		} else {
			finishStep("done", fmt.Sprintf("%d 字符", len(diffText)))
		}

		maxDiff := intDefault(cfg.MaxDiffChars, 60000)
		diffText = strings.ToValidUTF8(diffText, "")
		if len(diffText) > maxDiff {
			// Cut cleanly on a UTF-8 rune boundary so Rust CLIs (codex) never see invalid UTF-8 on stdin
			cut := maxDiff
			for cut > 0 && (diffText[cut]&0xC0) == 0x80 {
				cut--
			}
			diffText = strings.ToValidUTF8(diffText[:cut], "") + fmt.Sprintf("\n... [diff truncated at %d bytes]", cut)
		}

		workDir, agentsMD := b.readLocalAgentsMD(cfg, repo)
		prevCount, prevReviews := b.getPreviousPRReviews(repo, pr.Number, sha8)
		prompt := b.buildReviewPrompt(repo, pr, diffText, job.TriggerInfo, agentsMD, prevCount, prevReviews)

		reviewAgent := strings.ToLower(strings.TrimSpace(cfg.ReviewAgent))
		if reviewAgent == "" {
			reviewAgent = "codex"
		}
		effort := strings.TrimSpace(cfg.ReasoningEffort)
		model := strings.TrimSpace(cfg.ReviewModel)
		timeoutS := intDefault(cfg.TimeoutSeconds, 900)
		ctxRev, cancelRev := context.WithTimeout(context.Background(), time.Duration(timeoutS)*time.Second)

		var runErr error
		if reviewAgent == "codex" {
			startStep("Codex 审查", "运行本机 Codex CLI 审查中...")
			tmpFile, err := os.CreateTemp("", "codex-review-*.md")
			if err != nil {
				cancelRev()
				errorMsg = "创建临时文件失败"
				finishStep("failed", errorMsg)
				return
			}
			outPath := tmpFile.Name()
			_ = tmpFile.Close()
			defer os.Remove(outPath)

			args := []string{"exec", "--json", "--ephemeral", "-s", "read-only", "-C", workDir, "--skip-git-repo-check"}
			if model != "" {
				args = append(args, "-m", model)
			}
			if effort != "" {
				args = append(args, "-c", fmt.Sprintf(`model_reasoning_effort="%s"`, effort))
			}
			args = append(args, "-o", outPath, "-")

			runErr = b.runStreamingCmd(ctxRev, workDir, prompt, func(line string) {
				disp, u := parseCodexJSONLine(line)
				if u != nil {
					totalJobUsage.add(*u)
				}
				if disp != "" {
					appendLive(disp)
				}
			}, codex, args...)
			outBytes, _ := os.ReadFile(outPath)
			reviewBody = strings.TrimSpace(string(outBytes))
		} else {
			startStep(strings.ToUpper(reviewAgent)+" 审查", fmt.Sprintf("运行本机 %s CLI 审查中...", reviewAgent))
			var bin string
			var args []string
			switch reviewAgent {
			case "claude":
				bin = findBin(cfg.ClaudeBin, "claude", []string{"/opt/homebrew/bin/claude", "/usr/local/bin/claude", "~/.local/bin/claude"})
				args = []string{"-p", prompt, "--output-format", "text", "--permission-mode", "plan"}
				if model != "" {
					args = append(args, "--model", model)
				}
			case "agy":
				bin = findBin(cfg.AgyBin, "agy", []string{"/opt/homebrew/bin/agy", "/usr/local/bin/agy", "~/.local/bin/agy"})
				args = []string{"-p", prompt, "--output-format", "text", "--mode", "plan"}
				if model != "" {
					args = append(args, "--model", model)
				}
				if effort != "" {
					args = append(args, "--effort", effort)
				}
			case "pi":
				bin = findBin(cfg.PiBin, "pi", []string{"/opt/homebrew/bin/pi", "/usr/local/bin/pi", "~/.local/bin/pi"})
				args = []string{"-p", "--mode", "text"}
				if model != "" {
					args = append(args, "--model", model)
				}
				args = append(args, prompt)
			case "opencode":
				bin = findBin(cfg.OpencodeBin, "opencode", []string{"/opt/homebrew/bin/opencode", "/usr/local/bin/opencode", "~/.local/bin/opencode"})
				args = []string{"run"}
				if model != "" {
					args = append(args, "--model", model)
				}
				args = append(args, prompt)
			default:
				cancelRev()
				errorMsg = fmt.Sprintf("不支持的 review_agent: %s", reviewAgent)
				finishStep("failed", errorMsg)
				return
			}
			var outBuf strings.Builder
			runErr = b.runStreamingCmd(ctxRev, workDir, "", func(line string) {
				outBuf.WriteString(line)
				outBuf.WriteByte('\n')
				appendLive(line)
			}, bin, args...)
			reviewBody = strings.TrimSpace(outBuf.String())
		}
		cancelRev()

		if runErr != nil || reviewBody == "" {
			if ctxRev.Err() == context.DeadlineExceeded {
				errorMsg = fmt.Sprintf("%s 审查超时（>%ds）", reviewAgent, timeoutS)
			} else {
				errorMsg = fmt.Sprintf("%s 审查失败: %v", reviewAgent, runErr)
			}
			finishStep("failed", errorMsg)
			return
		}

		verdict = classifyVerdict(reviewBody)
		testChecklist = extractTestChecklist(reviewBody)
		finishStep("done", verdict)
		b.appendEvent(TimelineEvent{
			Kind:    "done",
			Actor:   "PR 评审",
			Pill:    fmt.Sprintf("%s#%d", short, pr.Number),
			Summary: fmt.Sprintf("%s#%d 评审完成，%s", short, pr.Number, verdict),
			Detail:  reviewBody,
			Repo:    repo,
			Number:  pr.Number,
			URL:     pr.URL,
		})

		startStep("回写评论", "回写 GitHub PR 评论...")
		commentBody := fmt.Sprintf("%s\n\n<sub>`%s` · 触发：%s</sub>\n%s\n",
			reviewBody, sha8, job.TriggerInfo, job.Marker)
		var postErr error
		if liveCommentID > 0 {
			postErr = b.editPRComment(cfg, gh, repo, liveCommentID, commentBody)
		} else {
			_, postErr = b.postPRComment(cfg, gh, repo, pr.Number, commentBody)
		}
		if postErr != nil {
			errorMsg = postErr.Error()
			finishStep("failed", errorMsg)
			return
		}
		finishStep("done", "已更新到 PR 评论")

		ok = true
		b.log(fmt.Sprintf("[Worker #%d] 审查完成 %s#%d -> %s", workerID, short, pr.Number, verdict))

		prAll := pr.Body + "\n" + pr.Title
		if verdict == "PASS" {
			b.clearDecisionsForPR(repo, pr.Number)
		}
		if verdict == "PASS" && boolDefault(cfg.AutoMerge, true) && !pr.IsDraft && !noMergeRe.MatchString(prAll) {
			startStep("本机门禁与编译", "执行本机迁移硬门禁与隔离编译检查...")
			if okGate, gateMsg := b.runPreMergeGates(cfg, gh, repo, pr, func(msg string) {
				appendLive(msg)
				b.mu.Lock()
				if cur, ok := b.activeTasks[job.StateKey]; ok {
					cur.Stage = msg
				}
				b.mu.Unlock()
			}); !okGate {
				mergeNote = gateMsg
				finishStep("failed", gateMsg)
				b.log(fmt.Sprintf("[Worker #%d] 🛑 %s#%d %s", workerID, short, pr.Number, gateMsg))
			} else {
				finishStep("done", gateMsg)
				startStep("CI 门禁", "核验外部 CI 状态...")
				ciSt, ciDetail := checkPRChecksOnce(gh, repo, pr.Number)
				if ciSt == "pending" {
					// Non-blocking: hand off CI wait + merge to a dedicated goroutine and free this Worker immediately!
					mergeNote = "评审与本机检查已通过，后台等待外部 CI 变绿后自动合并（" + ciDetail + "）"
					finishStep("done", mergeNote)
					if sha8 != "" {
						b.mu.Lock()
						if b.state.PendingMerges == nil {
							b.state.PendingMerges = map[string]string{}
						}
						b.state.PendingMerges[prKey] = sha8
						writeJSONAtomic(b.statePath, b.state)
						b.mu.Unlock()
						go b.watchAndMergePR(repo, pr, sha8)
					}
					b.log(fmt.Sprintf("[Worker #%d] ⏳ %s#%d %s", workerID, short, pr.Number, mergeNote))
				} else if ciSt != "pass" {
					mergeNote = ciDetail
					finishStep("failed", ciDetail)
					b.log(fmt.Sprintf("[Worker #%d] 🛑 %s#%d %s", workerID, short, pr.Number, ciDetail))
					notifyMac("🛑 外部 CI 失败", fmt.Sprintf("%s#%d", short, pr.Number), ciDetail, "Basso")
				} else {
					finishStep("done", ciDetail)
					useMerge := noSquashRe.MatchString(prAll)
					flag := "--squash"
					label := "squash"
					if useMerge {
						flag = "--merge"
						label = "merge"
					}
					startStep("自动合并", fmt.Sprintf("本机门禁与审查均通过，自动合并（%s）...", label))
					ctxM, cancelM := context.WithTimeout(context.Background(), 60*time.Second)
					_, stderr, err = runCmd(ctxM, "", "", gh, "pr", "merge", strconv.Itoa(pr.Number), "--repo", repo, flag, "--delete-branch")
					cancelM()
					if err == nil {
						merged = true
						mergeNote = fmt.Sprintf("已自动合并（%s）", label)
						finishStep("done", mergeNote)
						b.log(fmt.Sprintf("[Worker #%d] 🎉 %s#%d %s", workerID, short, pr.Number, mergeNote))
						go b.cleanupMergedWorktrees(cfg, repo, pr.HeadRefName)
						go b.fetchLocalBaseBranch(cfg, repo, pr.BaseRefName)
						b.scheduleCodeupSync(cfg, repo, pr.BaseRefName)
						b.onPRMergedCascade(repo, pr.Number)
					} else {
						rawErr := strings.TrimSpace(stderr)
						mergeNote = "自动合并失败: " + truncate(rawErr, 140)
						finishStep("failed", mergeNote)
						b.log(fmt.Sprintf("[Worker #%d] ⚠️ %s#%d %s", workerID, short, pr.Number, mergeNote))
						b.recordMergeFailureDecision(repo, pr, rawErr, sessPtr)
						notifyMac("⚠️ 自动合并失败", fmt.Sprintf("%s#%d", short, pr.Number), mergeNote, "Basso")
					}
				}
			}
		} else if verdict == "NEEDS_DECISION" {
			firstQ := reviewBody
			if idx := strings.IndexByte(firstQ, '\n'); idx >= 0 {
				firstQ = firstQ[:idx]
			}
			b.addDecision(repo, pr, "needs_decision", firstQ, reviewBody, sessPtr)
			fixNote = "需人工拍板：已生成待确认卡片"
		} else if verdict == "CHANGES_REQUESTED" && strings.Contains(job.TriggerInfo, "MCP") {
			fixNote = "已通过 MCP 返回评审意见给原会话自行修复（跳过外部抢跑修复）"
		} else if verdict == "CHANGES_REQUESTED" && boolDefault(cfg.AutoFix, true) {
			if sid == "" && !boolDefault(cfg.FallbackNewSession, false) {
				fixNote = "未绑定可恢复的 CLI 会话（已按配置不新开会话，请拍板或复制修复指令）"
				b.addDecision(repo, pr, "session_unresumable", fixNote, reviewBody, sessPtr)
				b.log(fmt.Sprintf("[Worker #%d] ⏸ %s#%d %s", workerID, short, pr.Number, fixNote))
			} else {
				maxRounds := intDefault(cfg.MaxFixRounds, 2)
				b.mu.Lock()
				used := b.state.FixRounds[prKey]
				b.mu.Unlock()
				if used < maxRounds {
					b.mu.Lock()
					b.state.FixRounds[prKey] = used + 1
					writeJSONAtomic(b.statePath, b.state)
					b.mu.Unlock()

					fixerAgent = ag
					if fixerAgent == "" {
						fixerAgent = strings.ToLower(cfg.FallbackFixer)
						if fixerAgent == "" {
							fixerAgent = "codex"
						}
					}
					startStep("自动派修", fmt.Sprintf("派给 %s 修复（第 %d/%d 轮）...", fixerAgent, used+1, maxRounds))
					b.log(fmt.Sprintf("[Worker #%d] 🔧 派发自动修复 %s#%d（第 %d/%d 轮）", workerID, short, pr.Number, used+1, maxRounds))
					fixOK, fNote := b.runAutoFix(cfg, repo, pr, reviewBody, ag, sid, setStage, appendLive)
					fixDispatched = fixOK
					fixNote = fNote
					if fixOK {
						finishStep("done", fNote)
						b.log(fmt.Sprintf("[Worker #%d] ✅ %s", workerID, fNote))
						select {
						case b.wakeScan <- struct{}{}:
						default:
						}
					} else {
						finishStep("failed", fNote)
						b.addDecision(repo, pr, "session_unresumable", fNote, reviewBody, sessPtr)
						b.log(fmt.Sprintf("[Worker #%d] ❌ %s", workerID, fNote))
					}
				} else {
					fixNote = fmt.Sprintf("已达自动修复上限（%d 轮），请人工拍板继续修还是直接合并", maxRounds)
					b.addDecision(repo, pr, "max_rounds", fixNote, reviewBody, sessPtr)
					b.log(fmt.Sprintf("[Worker #%d] ⏹ %s#%d %s", workerID, short, pr.Number, fixNote))
				}
			}
		}
	}()

	if !ok {
		b.log(fmt.Sprintf("[Worker #%d] ❌ 审查失败 %s#%d: %s", workerID, short, pr.Number, errorMsg))
		if liveCommentID > 0 {
			failBody := fmt.Sprintf("❌ **审查未能完成**：%s\n\n<sub>`%s` · 触发：%s</sub>\n",
				errorMsg, sha8, job.TriggerInfo)
			_ = b.editPRComment(cfg, gh, repo, liveCommentID, failBody)
		}
	}

	duration := int(time.Since(started).Seconds())
	bodyOut := reviewBody
	if bodyOut == "" {
		bodyOut = errorMsg
	}
	firstLine := bodyOut
	if idx := strings.IndexByte(firstLine, '\n'); idx >= 0 {
		firstLine = firstLine[:idx]
	}
	firstLine = truncate(strings.TrimSpace(firstLine), 180)

	outcome := "failed"
	if ok {
		if merged {
			outcome = "merged"
		} else if fixDispatched {
			outcome = "fixed"
		} else if verdict == "PASS" {
			outcome = "passed"
		} else {
			outcome = "changes"
		}
	}

	b.mu.Lock()
	var finalSteps []PipelineStep
	if cur, exists := b.activeTasks[job.StateKey]; exists {
		finalSteps = append([]PipelineStep(nil), cur.Steps...)
	}
	b.mu.Unlock()

	var usagePtr *TokenUsage
	if totalJobUsage.TotalTokens > 0 {
		u := totalJobUsage
		usagePtr = &u
	}

	rec := HistoryItem{
		ID:            fmt.Sprintf("%d-%d", time.Now().UnixMilli(), workerID),
		FinishedAt:    nowISO(),
		DurationSec:   duration,
		OK:            ok,
		Verdict:       verdict,
		Outcome:       outcome,
		SourceKind:    sourceKind,
		FixerAgent:    fixerAgent,
		Merged:        merged,
		MergeNote:     mergeNote,
		FixDispatched: fixDispatched,
		FixNote:       fixNote,
		TestChecklist: testChecklist,
		Steps:         finalSteps,
		Usage:         usagePtr,
		Repo:          repo,
		ShortRepo:     short,
		Number:        pr.Number,
		Title:         pr.Title,
		URL:           pr.URL,
		Sha8:          sha8,
		TriggerInfo:   job.TriggerInfo,
		Summary:       firstLine,
		Body:          bodyOut,
	}

	b.mu.Lock()
	if totalJobUsage.TotalTokens > 0 {
		today := time.Now().Format("2006-01-02")
		b.state.TotalUsage.add(totalJobUsage)
		du := b.state.DailyUsage[today]
		du.add(totalJobUsage)
		b.state.DailyUsage[today] = du
		writeJSONAtomic(b.statePath, b.state)
	}
	b.history = append([]HistoryItem{rec}, b.history...)
	if len(b.history) > 50 {
		b.history = b.history[:50]
	}
	writeJSONAtomic(b.historyPath, b.history)

	if ok {
		if sha8 != "" {
			b.state.SeenAuto[fmt.Sprintf("%s#%d:%s", repo, pr.Number, sha8)] = nowISO()
		}
		if parts := strings.SplitN(job.StateKey, "|", 2); len(parts) == 2 {
			switch parts[0] {
			case "auto":
				b.state.SeenAuto[parts[1]] = nowISO()
			case "cmd":
				b.state.SeenCmd[parts[1]] = nowISO()
			}
		}
		writeJSONAtomic(b.statePath, b.state)
		if merged {
			kept := b.openPRs[:0]
			for _, p := range b.openPRs {
				if !(p.Repo == repo && p.Number == pr.Number) {
					kept = append(kept, p)
				}
			}
			b.openPRs = kept
		} else {
			for i := range b.openPRs {
				if b.openPRs[i].Repo == repo && b.openPRs[i].Number == pr.Number && b.openPRs[i].Sha8 == sha8 {
					b.openPRs[i].Reviewed = true
				}
			}
		}
	}
	delete(b.enqueuedKeys, job.StateKey)
	delete(b.activeTasks, job.StateKey)
	b.mu.Unlock()

	sub := fmt.Sprintf("%s#%d (%s) · %ds", short, pr.Number, sha8, duration)
	switch {
	case !ok:
		notifyMac("❌ Codex Review 失败", sub, errorMsg, "Basso")
	case merged:
		preview := "无额外真机测试项"
		if len(testChecklist) > 0 {
			end := 2
			if len(testChecklist) < end {
				end = len(testChecklist)
			}
			preview = strings.Join(testChecklist[:end], "；")
		}
		notifyMac("🎉 PR 已通过并自动合并 · 请测试", sub, "待测："+preview, "Glass")
	case verdict == "PASS":
		msg := mergeNote
		if msg == "" {
			msg = firstLine
		}
		notifyMac("✅ Codex Review 通过", sub, msg, "Glass")
	case fixDispatched:
		notifyMac("🔧 发现问题，已自动派回 Agent 修复", sub, fixNote, "Ping")
	default:
		msg := fixNote
		if msg == "" {
			msg = firstLine
		}
		notifyMac("⚠️ PR 需修改（请人工查看）", sub, msg, "Sosumi")
	}
}

func (b *Bot) pollerLoop() {
	for {
		interval := time.Duration(intDefault(b.cfg.PollIntervalSeconds, 120)) * time.Second
		b.mu.Lock()
		paused := b.paused
		due := time.Now().After(b.nextScanTime)
		b.mu.Unlock()

		if !paused && due {
			b.scanOnce()
			b.mu.Lock()
			b.nextScanTime = time.Now().Add(interval)
			b.mu.Unlock()
		}

		select {
		case <-b.wakeScan:
			b.mu.Lock()
			b.nextScanTime = time.Time{}
			b.mu.Unlock()
		case <-time.After(2 * time.Second):
		}
	}
}

func (b *Bot) workerLoop(id int) {
	for job := range b.jobCh {
		b.executeReview(id, job)
	}
}

func (b *Bot) snapshot() Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := float64(time.Now().UnixNano()) / 1e9
	actives := make([]ActiveTask, 0, len(b.activeTasks))
	for _, cur := range b.activeTasks {
		cp := *cur
		cp.ElapsedSec = int(now - cur.StartedTS)
		cp.LiveLines = make([]string, len(cur.LiveLines))
		copy(cp.LiveLines, cur.LiveLines)
		cp.Steps = make([]PipelineStep, len(cur.Steps))
		copy(cp.Steps, cur.Steps)
		actives = append(actives, cp)
	}
	sort.Slice(actives, func(i, j int) bool { return actives[i].StartedTS < actives[j].StartedTS })

	status := "idle"
	if len(actives) > 0 {
		status = "reviewing"
	} else if b.scanning {
		status = "scanning"
	}

	var nextIn *int
	if !b.paused {
		sec := int(time.Until(b.nextScanTime).Seconds())
		if sec < 0 {
			sec = 0
		}
		nextIn = &sec
	}

	histLimit := len(b.history)
	if histLimit > 80 {
		histLimit = 80
	}
	histCopy := make([]HistoryItem, histLimit)
	copy(histCopy, b.history[:histLimit])

	repos := b.cfg.Repos
	if repos == nil {
		repos = []string{}
	}
	pending := make([]QueuedTask, len(b.pendingQueue))
	copy(pending, b.pendingQueue)
	openPRs := make([]OpenPR, len(b.openPRs))
	copy(openPRs, b.openPRs)
	logs := make([]string, len(b.logs))
	copy(logs, b.logs)

	decs := make([]DecisionItem, len(b.state.PendingDecisions))
	copy(decs, b.state.PendingDecisions)
	resDecs := make([]ResolvedDecision, len(b.state.ResolvedDecisions))
	copy(resDecs, b.state.ResolvedDecisions)
	chats := make([]ChatMessage, len(b.state.ChatMessages))
	copy(chats, b.state.ChatMessages)
	events := make([]TimelineEvent, len(b.state.TimelineEvents))
	copy(events, b.state.TimelineEvents)
	today := time.Now().Format("2006-01-02")
	codeupIn := 0
	if !b.codeupSyncAt.IsZero() {
		rem := int(time.Until(b.codeupSyncAt).Seconds())
		if rem > 0 {
			codeupIn = rem
		}
	}
	return Snapshot{
		Status:            status,
		Paused:            b.paused,
		Concurrency:       intDefault(b.cfg.Concurrency, 3),
		AutoMerge:         boolDefault(b.cfg.AutoMerge, true),
		AutoFix:           boolDefault(b.cfg.AutoFix, true),
		LastScanAt:        b.lastScanAt,
		NextScanIn:        nextIn,
		Repos:             repos,
		ActiveTasks:       actives,
		PendingQueue:      pending,
		OpenPRs:           openPRs,
		History:           histCopy,
		Logs:              logs,
		TodayUsage:        b.state.DailyUsage[today],
		TotalUsage:        b.state.TotalUsage,
		PendingDecisions:  decs,
		ResolvedDecisions: resDecs,
		ChatMessages:      chats,
		TimelineEvents:    events,
		CodeupSyncInSec:   codeupIn,
		BetaHealth:        b.betaHealth,
		ServersHealth:     append([]ServerHealthSnapshot(nil), b.serversHealth...),
	}
}

func (b *Bot) appendEvent(ev TimelineEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("ev-%d", time.Now().UnixNano())
	}
	if ev.At == "" {
		ev.At = nowISO()
	}
	b.state.TimelineEvents = append(b.state.TimelineEvents, ev)
	if len(b.state.TimelineEvents) > 80 {
		b.state.TimelineEvents = b.state.TimelineEvents[len(b.state.TimelineEvents)-80:]
	}
	writeJSONAtomic(b.statePath, b.state)
}

func (b *Bot) appendChat(role, text, badge string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.state.ChatMessages = append(b.state.ChatMessages, ChatMessage{
		ID:    fmt.Sprintf("msg-%d", time.Now().UnixNano()),
		Role:  role,
		At:    nowISO(),
		Text:  strings.TrimSpace(text),
		Badge: badge,
	})
	if len(b.state.ChatMessages) > 60 {
		b.state.ChatMessages = b.state.ChatMessages[len(b.state.ChatMessages)-60:]
	}
	writeJSONAtomic(b.statePath, b.state)
}

func (b *Bot) findOpenPRByNumber(num int) *OpenPR {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.openPRs {
		if b.openPRs[i].Number == num {
			cp := b.openPRs[i]
			return &cp
		}
	}
	return nil
}

