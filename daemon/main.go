package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "--mcp" {
			runMCPServer()
			return
		}
	}
	bot := newBot()
	port := intDefault(bot.cfg.Port, 18787)
	conc := intDefault(bot.cfg.Concurrency, 3)
	if conc > 8 {
		conc = 8
	}

	go bot.pollerLoop()
	go bot.startMultiServerSentinel()
	bot.restorePendingBetaDeploy()
	for i := 1; i <= conc; i++ {
		go bot.workerLoop(i)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, bot.snapshot())
	})
	mux.HandleFunc("/api/scan", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		select {
		case bot.wakeScan <- struct{}{}:
		default:
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": "已触发立即扫描"})
	})
	mux.HandleFunc("/api/pos-build", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		cfg := bot.reloadConfig()
		gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, stderr, err := runCmd(ctx, "", "", gh, "workflow", "run", "release-android-pos.yml", "-R", "koklam-saas/kservice", "--ref", "develop", "-f", "force=true")
		if err != nil {
			msg := "触发收银机打包失败: " + truncate(strings.TrimSpace(stderr), 160)
			bot.log("❌ " + msg)
			writeJSON(w, 500, map[string]any{"ok": false, "message": msg})
			return
		}
		actionsURL := "https://github.com/koklam-saas/kservice/actions/workflows/release-android-pos.yml"
		bot.log("📦 已触发收银机 Android APK 打包（GitHub Actions）")
		bot.appendEvent(TimelineEvent{
			Kind:    "started",
			Actor:   "收银机打包",
			Pill:    "kservice Android APK",
			Summary: "已触发 GitHub Actions 打包 Android POS APK（含内置 Edge）",
			Detail:  "构建完成后将自动上传至 GitHub Releases：\nhttps://github.com/koklam-saas/kservice/releases\n\n实时构建日志：\n" + actionsURL,
			Repo:    "koklam-saas/kservice",
			URL:     actionsURL,
		})
		writeJSON(w, 200, map[string]any{
			"ok":          true,
			"message":     "已触发收银机 Android APK 打包（GitHub Actions）",
			"actions_url": actionsURL,
		})
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var body struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Text) == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "消息不能为空"})
			return
		}
		text := strings.TrimSpace(body.Text)
		lower := strings.ToLower(text)
		bot.appendChat("user", text, "")

		numRe := regexp.MustCompile(`#(\d+)`)
		numMatch := numRe.FindStringSubmatch(text)
		prNum := 0
		if len(numMatch) > 1 {
			prNum, _ = strconv.Atoi(numMatch[1])
		}

		// 0. POS Android APK build trigger
		if strings.Contains(lower, "打包收银机") || strings.Contains(lower, "收银机打包") || strings.Contains(lower, "pos 打包") || strings.Contains(lower, "打包 apk") {
			cfg := bot.reloadConfig()
			gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, stderr, err := runCmd(ctx, "", "", gh, "workflow", "run", "release-android-pos.yml", "-R", "koklam-saas/kservice", "--ref", "develop", "-f", "force=true")
			cancel()
			if err != nil {
				msg := "触发收银机打包失败（请确认 PR #9 已合并到 develop）：" + truncate(strings.TrimSpace(stderr), 140)
				bot.appendChat("assistant", msg, "收银机打包")
				writeJSON(w, 200, map[string]any{"ok": false, "message": msg})
				return
			}
			msg := "已触发 GitHub Actions 打包收银机 Android APK（含内置 Edge），打包完成后自动上传到 GitHub Releases。"
			bot.appendChat("assistant", msg, "📦 收银机打包")
			writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
			return
		}

		// 1. Targeted PR command (#N)
		if prNum > 0 {
			pr := bot.findOpenPRByNumber(prNum)
			if pr == nil {
				msg := fmt.Sprintf("未在当前 Open PR 列表中找到 #%d，先尝试刷新扫描一下。", prNum)
				bot.appendChat("assistant", msg, "")
				select {
				case bot.wakeScan <- struct{}{}:
				default:
				}
				writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
				return
			}
			if strings.Contains(lower, "修") || strings.Contains(lower, "fix") {
				ok, msg := bot.triggerManualFix(pr.Repo, pr.Number, "", "", "", text)
				bot.appendChat("assistant", msg, fmt.Sprintf("%s#%d", pr.ShortRepo, pr.Number))
				writeJSON(w, 200, map[string]any{"ok": ok, "message": msg})
				return
			}
			if strings.Contains(lower, "审") || strings.Contains(lower, "review") || strings.Contains(lower, "看") {
				go func(target OpenPR) {
					cfg := bot.reloadConfig()
					gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
					out, _, err := runCmd(context.Background(), "", "", gh, "pr", "view", strconv.Itoa(target.Number), "-R", target.Repo, "--json", "number,title,url,body,headRefName,headRefOid,baseRefName,isDraft,updatedAt,comments")
					if err != nil {
						return
					}
					var gpr GHPR
					if json.Unmarshal([]byte(out), &gpr) == nil {
						bot.enqueueJob(reviewJob{
							Repo:        target.Repo,
							PR:          gpr,
							StateKey:    fmt.Sprintf("manual|%s#%d:%d", target.Repo, target.Number, time.Now().Unix()),
							Marker:      fmt.Sprintf("<!-- codex-cli-review-manual:%d -->", time.Now().Unix()),
							TriggerInfo: "对话指令（" + truncate(text, 80) + "）",
						})
					}
				}(*pr)
				msg := fmt.Sprintf("已启动对 `%s#%d` 的只读评审，完成后会在此汇总结论。", pr.ShortRepo, pr.Number)
				bot.appendChat("assistant", msg, fmt.Sprintf("%s#%d", pr.ShortRepo, pr.Number))
				writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
				return
			}
		}

		// 0.5 Trigger immediate Beta deploy / Codeup sync
		if strings.Contains(lower, "部署 beta") || strings.Contains(lower, "部署beta") || strings.Contains(lower, "同步 beta") || strings.Contains(lower, "同步beta") || strings.Contains(lower, "同步 codeup") || strings.Contains(lower, "同步codeup") {
			cfgNow := bot.reloadConfig()
			mode := bot.effectiveBetaMode(cfgNow)
			go bot.syncCodeupNow(cfgNow)
			msg := "已触发本机中枢直发 Beta 部署脚本，完成后会通知（可在「进行中」查看进度）。"
			if mode == "codeup" {
				msg = "已触发立即同步 `koklam-plus develop` 到 Codeup，完成后会触发云效 Beta 部署。"
			} else if mode == "disabled" {
				msg = "当前设置中 Beta 自动部署已关闭，请在「设置 → Beta 自动部署」开启后再触发。"
			}
			bot.appendChat("assistant", msg, "Beta 部署")
			writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
			return
		}

		// 2. Scan / review all Open PRs
		if strings.Contains(lower, "open") || strings.Contains(lower, "全审") || strings.Contains(lower, "都看") || strings.Contains(lower, "扫描") || strings.Contains(lower, "scan") {
			forceAll := strings.Contains(lower, "都看") || strings.Contains(lower, "全审") || strings.Contains(lower, "重审")
			bot.mu.Lock()
			if bot.paused {
				bot.paused = false
			}
			openCopy := make([]OpenPR, len(bot.openPRs))
			copy(openCopy, bot.openPRs)
			bot.mu.Unlock()

			select {
			case bot.wakeScan <- struct{}{}:
			default:
			}
			if forceAll && len(openCopy) > 0 {
				go func(prs []OpenPR) {
					cfg := bot.reloadConfig()
					gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
					for _, target := range prs {
						if target.IsDraft && boolDefault(cfg.SkipDraft, true) {
							continue
						}
						out, _, err := runCmd(context.Background(), "", "", gh, "pr", "view", strconv.Itoa(target.Number), "-R", target.Repo, "--json", "number,title,url,body,headRefName,headRefOid,baseRefName,isDraft,updatedAt,comments")
						if err != nil {
							continue
						}
						var gpr GHPR
						if json.Unmarshal([]byte(out), &gpr) == nil {
							bot.enqueueJob(reviewJob{
								Repo:        target.Repo,
								PR:          gpr,
								StateKey:    fmt.Sprintf("manual|%s#%d:%d", target.Repo, target.Number, time.Now().UnixNano()),
								Marker:      fmt.Sprintf("<!-- codex-cli-review-manual:%d -->", time.Now().Unix()),
								TriggerInfo: "对话指令（" + truncate(text, 80) + "）",
							})
						}
					}
				}(openCopy)
				msg := fmt.Sprintf("已启动对当前全部 **%d 个 Open PR** 的只读评审，正在按并发队列同步检查，完成后会逐条汇总结论。", len(openCopy))
				bot.appendChat("assistant", msg, fmt.Sprintf("全部 %d 个 Open PR", len(openCopy)))
				writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
				return
			}
			msg := "已触发全仓库 Open PR 扫描，发现新提交会自动进入评审队列。"
			bot.appendChat("assistant", msg, "Open PR 扫描")
			writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
			return
		}

		// 3. Reply to latest pending decision if any
		bot.mu.Lock()
		var latestDec *DecisionItem
		if len(bot.state.PendingDecisions) > 0 {
			cp := bot.state.PendingDecisions[0]
			latestDec = &cp
		}
		bot.mu.Unlock()
		if latestDec != nil {
			dec := bot.removeDecision(latestDec.ID)
			if dec != nil {
				if strings.Contains(lower, "忽略") || strings.Contains(lower, "跳过") || strings.Contains(lower, "取消") || strings.Contains(lower, "dismiss") {
					bot.recordResolvedDecision(dec, "dismiss", text, "已通过对话忽略")
					msg := fmt.Sprintf("已忽略 `%s#%d` 的待拍板事项。", dec.ShortRepo, dec.Number)
					bot.appendChat("assistant", msg, fmt.Sprintf("%s#%d", dec.ShortRepo, dec.Number))
					writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
					return
				}
				agent := ""
				sid := ""
				if strings.Contains(lower, "新开") || strings.Contains(lower, "新会话") || strings.Contains(lower, "new") {
					sid = "new"
				}
				for _, a := range []string{"codex", "claude", "agy", "pi", "opencode"} {
					if strings.Contains(lower, a) {
						agent = a
						break
					}
				}
				ok, resMsg := bot.triggerManualFix(dec.Repo, dec.Number, dec.Context, agent, sid, text)
				bot.recordResolvedDecision(dec, "authorize_fix", text, resMsg)
				bot.appendChat("assistant", resMsg, fmt.Sprintf("%s#%d", dec.ShortRepo, dec.Number))
				writeJSON(w, 200, map[string]any{"ok": ok, "message": resMsg})
				return
			}
		}

		helpMsg := "收到！你可以直接对我说：`open 都看下吧`、`审 #63`、`修 #42`，或者在出现待拍板卡片时直接输入你的决定。"
		bot.appendChat("assistant", helpMsg, "")
		writeJSON(w, 200, map[string]any{"ok": true, "message": helpMsg})
	})
	mux.HandleFunc("/api/toggle-pause", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		bot.mu.Lock()
		bot.paused = !bot.paused
		if !bot.paused {
			bot.nextScanTime = time.Now().Add(2 * time.Second)
		}
		paused := bot.paused
		bot.mu.Unlock()
		if paused {
			bot.log("已暂停自动轮询")
		} else {
			bot.log("已恢复自动轮询")
		}
		writeJSON(w, 200, map[string]any{"ok": true, "paused": paused})
	})
	mux.HandleFunc("/api/review", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			Repo         string `json:"repo"`
			Number       int    `json:"number"`
			Note         string `json:"note"`
			AgentSession string `json:"agent_session"`
			Force        bool   `json:"force"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Repo == "" || req.Number <= 0 {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "缺少 repo 或 number"})
			return
		}
		ok, msg, reused := bot.triggerManualPR(strings.TrimSpace(req.Repo), req.Number, req.Note, req.AgentSession, req.Force)
		code := 200
		if !ok {
			code = 500
		}
		writeJSON(w, code, map[string]any{"ok": ok, "message": msg, "reused": reused})
	})
	mux.HandleFunc("/api/fix", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			Repo       string `json:"repo"`
			Number     int    `json:"number"`
			ReviewBody string `json:"review_body"`
			Agent      string `json:"agent"`
			SessionID  string `json:"session_id"`
			Note       string `json:"note"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Repo == "" || req.Number <= 0 {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "缺少 repo 或 number"})
			return
		}
		ok, msg := bot.triggerManualFix(strings.TrimSpace(req.Repo), req.Number, req.ReviewBody, req.Agent, req.SessionID, req.Note)
		code := 200
		if !ok {
			code = 500
		}
		writeJSON(w, code, map[string]any{"ok": ok, "message": msg})
	})
	mux.HandleFunc("/api/sync-codeup", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		go bot.syncCodeupNow(bot.reloadConfig())
		writeJSON(w, 200, map[string]any{"ok": true, "message": "已触发立即部署/同步 Beta"})
	})
	mux.HandleFunc("/api/pr-ready", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			Repo      string `json:"repo"`
			Number    int    `json:"number"`
			AllDrafts bool   `json:"all_drafts"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ok, msg, cnt := bot.markPRReady(strings.TrimSpace(req.Repo), req.Number, req.AllDrafts)
		code := 200
		if !ok {
			code = 500
		}
		writeJSON(w, code, map[string]any{"ok": ok, "message": msg, "count": cnt})
	})
	mux.HandleFunc("/api/daily-digest", func(w http.ResponseWriter, r *http.Request) {
		day := r.URL.Query().Get("day")
		writeJSON(w, 200, bot.buildDailyDigest(day))
	})
	mux.HandleFunc("/api/beta-health", func(w http.ResponseWriter, r *http.Request) {
		cfg := bot.reloadConfig()
		bot.checkAllServersHealthOnce(cfg)
		bot.mu.Lock()
		snap := bot.betaHealth
		bot.mu.Unlock()
		if snap != nil {
			writeJSON(w, 200, snap)
			return
		}
		writeJSON(w, 200, bot.checkBetaHealthOnce())
	})
	mux.HandleFunc("/api/servers-health", func(w http.ResponseWriter, r *http.Request) {
		cfg := bot.reloadConfig()
		snaps := bot.checkAllServersHealthOnce(cfg)
		writeJSON(w, 200, map[string]any{"ok": true, "servers": snaps})
	})
	mux.HandleFunc("/api/release/preview", func(w http.ResponseWriter, r *http.Request) {
		cfg := bot.reloadConfig()
		prev := bot.previewReleaseDeploy(cfg)
		code := 200
		if !prev.OK {
			code = 500
		}
		writeJSON(w, code, prev)
	})
	mux.HandleFunc("/api/release/deploy", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			Confirm     bool     `json:"confirm"`
			ExpectedSHA string   `json:"expected_sha"`
			Services    []string `json:"services"`
			BackupDB    *bool    `json:"backup_db"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "JSON 解析失败"})
			return
		}
		if !req.Confirm {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "生产发布需要显式 confirm=true 二次确认"})
			return
		}
		backupDB := true
		if req.BackupDB != nil {
			backupDB = *req.BackupDB
		}
		cfg := bot.reloadConfig()
		go bot.deployReleaseNow(cfg, req.ExpectedSHA, req.Services, backupDB)
		writeJSON(w, 200, map[string]any{"ok": true, "message": "已启动生产发布，请在「进行中」查看实时进度"})
	})
	mux.HandleFunc("/api/release/rollback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			Image string `json:"image"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		cfg := bot.reloadConfig()
		go bot.rollbackReleaseTo(cfg, req.Image)
		writeJSON(w, 200, map[string]any{"ok": true, "message": "已触发生产环境回滚，正在恢复容器并验收健康状态..."})
	})
	mux.HandleFunc("/api/server-logs", func(w http.ResponseWriter, r *http.Request) {
		cfg := bot.reloadConfig()
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		container := strings.TrimSpace(r.URL.Query().Get("container"))
		lines := 100
		if rawL := strings.TrimSpace(r.URL.Query().Get("lines")); rawL != "" {
			if n, err := strconv.Atoi(rawL); err == nil && n > 0 {
				lines = n
			}
		}
		ok, txt := bot.fetchServerLogs(cfg, id, container, lines)
		code := 200
		if !ok {
			code = 500
		}
		writeJSON(w, code, map[string]any{"ok": ok, "logs": txt})
	})
	mux.HandleFunc("/api/ssh-hosts", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "hosts": listSSHConfigHosts()})
	})
	mux.HandleFunc("/api/server-discover", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			SSHHost string `json:"ssh_host"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ok, containers, msg := bot.discoverServerContainers(req.SSHHost)
		code := 200
		if !ok {
			code = 500
		}
		writeJSON(w, code, map[string]any{"ok": ok, "containers": containers, "message": msg})
	})
	mux.HandleFunc("/api/beta-rollback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			Image string `json:"image"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		go bot.rollbackBeta(req.Image)
		writeJSON(w, 200, map[string]any{"ok": true, "message": "已启动 Beta 回滚，请留意系统通知与动态"})
	})
	mux.HandleFunc("/api/beta-logs", func(w http.ResponseWriter, r *http.Request) {
		ok, txt := bot.fetchBetaLogs(80)
		code := 200
		if !ok {
			code = 500
		}
		writeJSON(w, code, map[string]any{"ok": ok, "logs": txt})
	})
	mux.HandleFunc("/api/merge", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			Repo   string `json:"repo"`
			Number int    `json:"number"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		repo := strings.TrimSpace(req.Repo)
		if repo == "" || req.Number <= 0 {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "缺少 repo 或 number"})
			return
		}
		cfg := bot.reloadConfig()
		gh := findBin(cfg.GhBin, "gh", []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"})
		ctxV, cancelV := context.WithTimeout(context.Background(), 30*time.Second)
		stdout, _, _ := runCmd(ctxV, "", "", gh, "pr", "view", strconv.Itoa(req.Number), "--repo", repo, "--json", "title,body,headRefName,baseRefName")
		cancelV()
		var prMeta struct {
			HeadRefName string `json:"headRefName"`
			BaseRefName string `json:"baseRefName"`
		}
		_ = json.Unmarshal([]byte(stdout), &prMeta)
		flag := "--squash"
		label := "squash"
		if noSquashRe.MatchString(stdout) {
			flag = "--merge"
			label = "merge"
		}
		ctxM, cancelM := context.WithTimeout(context.Background(), 60*time.Second)
		_, stderr, err := runCmd(ctxM, "", "", gh, "pr", "merge", strconv.Itoa(req.Number), "--repo", repo, flag, "--delete-branch")
		cancelM()
		if err != nil {
			msg := "合并失败: " + truncate(strings.TrimSpace(stderr), 160)
			bot.log(fmt.Sprintf("❌ 手动合并 %s#%d 失败: %s", shortRepoName(repo), req.Number, msg))
			writeJSON(w, 500, map[string]any{"ok": false, "message": msg})
			return
		}
		go bot.cleanupMergedWorktrees(cfg, repo, prMeta.HeadRefName)
		go bot.fetchLocalBaseBranch(cfg, repo, prMeta.BaseRefName)
		bot.scheduleCodeupSync(cfg, repo, prMeta.BaseRefName)
		bot.onPRMergedCascade(repo, req.Number)
		bot.mu.Lock()
		kept := bot.openPRs[:0]
		for _, p := range bot.openPRs {
			if !(p.Repo == repo && p.Number == req.Number) {
				kept = append(kept, p)
			}
		}
		bot.openPRs = kept
		for i := range bot.history {
			if bot.history[i].Repo == repo && bot.history[i].Number == req.Number {
				bot.history[i].Merged = true
				bot.history[i].Outcome = "merged"
				bot.history[i].MergeNote = fmt.Sprintf("已手动合并（%s）", label)
				break
			}
		}
		writeJSONAtomic(bot.historyPath, bot.history)
		bot.mu.Unlock()
		bot.log(fmt.Sprintf("🎉 手动合并成功 %s#%d（%s）", shortRepoName(repo), req.Number, label))
		writeJSON(w, 200, map[string]any{"ok": true, "message": fmt.Sprintf("已合并 %s#%d（%s）", shortRepoName(repo), req.Number, label)})
	})
	mux.HandleFunc("/api/decision/reply", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			ID        string `json:"id"`
			Action    string `json:"action"` // authorize_fix | dismiss
			ReplyText string `json:"reply_text"`
			Agent     string `json:"agent"`
			SessionID string `json:"session_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		dec := bot.removeDecision(strings.TrimSpace(req.ID))
		if dec == nil {
			writeJSON(w, 404, map[string]any{"ok": false, "message": "未找到该待拍板卡片"})
			return
		}
		if req.Action == "dismiss" {
			bot.recordResolvedDecision(dec, "dismiss", req.ReplyText, "已忽略")
			bot.log(fmt.Sprintf("已忽略待拍板卡片：%s#%d", dec.ShortRepo, dec.Number))
			writeJSON(w, 200, map[string]any{"ok": true, "message": "已忽略"})
			return
		}
		if req.Action == "approve_migration" {
			ok, msg := bot.approveAndRunMigration(dec.Repo, dec.Number)
			bot.recordResolvedDecision(dec, "approve_migration", "批准在 Beta 库执行迁移并合并", msg)
			code := 200
			if !ok {
				code = 500
			}
			writeJSON(w, code, map[string]any{"ok": ok, "message": msg})
			return
		}
		if req.Action == "merge" {
			bot.recordResolvedDecision(dec, "merge", req.ReplyText, "用户拍板直接合并")
			writeJSON(w, 200, map[string]any{"ok": true, "message": "已记录合并决策"})
			return
		}
		// authorize_fix: resume/dispatch agent with user's explicit authorization
		ag := strings.TrimSpace(req.Agent)
		sid := strings.TrimSpace(req.SessionID)
		if ag == "" && dec.AgentSession != nil && strings.Contains(*dec.AgentSession, ":") {
			parts := strings.SplitN(*dec.AgentSession, ":", 2)
			ag = parts[0]
			if sid == "" {
				sid = parts[1]
			}
		}
		replyDisp := strings.TrimSpace(req.ReplyText)
		if replyDisp == "" {
			replyDisp = "授权按审查建议继续修复并推送"
		}
		note := "【用户已明确授权/拍板】" + replyDisp
		bot.mu.Lock()
		bot.state.FixRounds[fmt.Sprintf("%s#%d", dec.Repo, dec.Number)] = 0
		writeJSONAtomic(bot.statePath, bot.state)
		bot.mu.Unlock()

		ok, msg := bot.triggerManualFix(dec.Repo, dec.Number, dec.Context, ag, sid, note)
		bot.recordResolvedDecision(dec, "authorize_fix", replyDisp, msg)
		code := 200
		if !ok {
			code = 500
		}
		writeJSON(w, code, map[string]any{"ok": ok, "message": msg})
	})
	mux.HandleFunc("/api/migration/approve", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		var req struct {
			Repo   string `json:"repo"`
			Number int    `json:"number"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		repo := strings.TrimSpace(req.Repo)
		if repo == "" || req.Number <= 0 {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "缺少 repo 或 number"})
			return
		}
		ok, msg := bot.approveAndRunMigration(repo, req.Number)
		code := 200
		if !ok {
			code = 500
		}
		writeJSON(w, code, map[string]any{"ok": ok, "message": msg})
	})
	mux.HandleFunc("/api/migration/ledger", func(w http.ResponseWriter, r *http.Request) {
		entries := bot.loadMigrationLedger()
		// Return newest first (up to 50)
		rev := make([]MigrationLedgerEntry, 0, len(entries))
		for i := len(entries) - 1; i >= 0 && len(rev) < 50; i-- {
			rev = append(rev, entries[i])
		}
		writeJSON(w, 200, map[string]any{"ok": true, "entries": rev, "total": len(entries)})
	})
	mux.HandleFunc("/api/decision/sync", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]any{"ok": false})
			return
		}
		n := bot.syncStuckToDecisions()
		writeJSON(w, 200, map[string]any{"ok": true, "added": n, "message": fmt.Sprintf("已同步 %d 条待拍板 PR", n)})
	})
	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			cfg := bot.reloadConfig()
			allow := cfg.AllowedCommenters
			if allow == nil {
				allow = []string{}
			}
			writeJSON(w, 200, map[string]any{
				"repos":                 cfg.Repos,
				"watch_orgs":            cfg.WatchOrgs,
				"ignore_repos":          cfg.IgnoreRepos,
				"skip_bot_prs":          boolDefault(cfg.SkipBotPRs, true),
				"local_repo_map":        cfg.LocalRepoMap,
				"allowed_commenters":    allow,
				"auto_review":           boolDefault(cfg.AutoReview, true),
				"comment_trigger":       boolDefault(cfg.CommentTrigger, true),
				"auto_fix":              boolDefault(cfg.AutoFix, true),
				"auto_merge":             boolDefault(cfg.AutoMerge, true),
				"fallback_new_session":   boolDefault(cfg.FallbackNewSession, false),
				"live_status_comment":    boolDefault(cfg.LiveStatusComment, true),
				"skip_draft":             boolDefault(cfg.SkipDraft, true),
				"github_app_id":          cfg.GitHubAppID,
				"github_app_private_key": cfg.GitHubAppPrivateKey,
				"fallback_fixer":         cfg.FallbackFixer,
				"max_fix_rounds":        intDefault(cfg.MaxFixRounds, 2),
				"review_agent":          cfg.ReviewAgent,
				"review_model":          cfg.ReviewModel,
				"discovered_models":     discoverCLIModels(),
				"reasoning_effort":      cfg.ReasoningEffort,
				"poll_interval_seconds": intDefault(cfg.PollIntervalSeconds, 120),
				"concurrency":           intDefault(cfg.Concurrency, 3),
				"beta_deploy_mode":      bot.effectiveBetaMode(cfg),
				"beta_deploy_script":    bot.effectiveBetaScript(cfg),
				"beta_debounce_minutes": bot.effectiveBetaDebounceMin(cfg),
				"repo_beta_hooks":       nonNilRepoBetaHooks(cfg.RepoBetaHooks),
				"db_migration_mode":     bot.effectiveDBMigrationMode(cfg),
				"db_migration_script":   bot.effectiveDBMigrationScript(cfg),
				"servers":               bot.effectiveServers(cfg),
				"ssh_hosts":             listSSHConfigHosts(),
				"config_path":           bot.configPath,
			})
		case http.MethodPost:
			var patch struct {
				Repos               *[]string          `json:"repos"`
				WatchOrgs           *[]string          `json:"watch_orgs"`
				IgnoreRepos         *[]string          `json:"ignore_repos"`
				SkipBotPRs          *bool              `json:"skip_bot_prs"`
				LocalRepoMap        *map[string]string `json:"local_repo_map"`
				AllowedCommenters   *[]string          `json:"allowed_commenters"`
				AutoReview          *bool              `json:"auto_review"`
				CommentTrigger      *bool              `json:"comment_trigger"`
				AutoFix             *bool              `json:"auto_fix"`
				AutoMerge           *bool              `json:"auto_merge"`
				FallbackNewSession  *bool              `json:"fallback_new_session"`
				LiveStatusComment   *bool              `json:"live_status_comment"`
				SkipDraft           *bool              `json:"skip_draft"`
				GitHubAppID         *string            `json:"github_app_id"`
				GitHubAppPrivateKey *string            `json:"github_app_private_key"`
				FallbackFixer       *string            `json:"fallback_fixer"`
				MaxFixRounds        *int               `json:"max_fix_rounds"`
				ReviewAgent         *string            `json:"review_agent"`
				ReviewModel         *string            `json:"review_model"`
				ReasoningEffort     *string            `json:"reasoning_effort"`
				PollIntervalSeconds *int               `json:"poll_interval_seconds"`
				Concurrency         *int               `json:"concurrency"`
				BetaDeployMode      *string                        `json:"beta_deploy_mode"`
				BetaDeployScript    *string                        `json:"beta_deploy_script"`
				BetaDebounceMinutes *int                           `json:"beta_debounce_minutes"`
				RepoBetaHooks       *map[string]RepoBetaHookConfig `json:"repo_beta_hooks"`
				DBMigrationMode     *string                        `json:"db_migration_mode"`
				DBMigrationScript   *string               `json:"db_migration_script"`
				Servers             *[]ServerTargetConfig `json:"servers"`
			}
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				writeJSON(w, 400, map[string]any{"ok": false, "message": "JSON 解析失败"})
				return
			}
			cfg := bot.reloadConfig()
			if patch.Repos != nil {
				cfg.Repos = *patch.Repos
			}
			if patch.WatchOrgs != nil {
				cfg.WatchOrgs = *patch.WatchOrgs
			}
			if patch.IgnoreRepos != nil {
				cfg.IgnoreRepos = *patch.IgnoreRepos
			}
			if patch.SkipBotPRs != nil {
				cfg.SkipBotPRs = patch.SkipBotPRs
			}
			if patch.LocalRepoMap != nil {
				cfg.LocalRepoMap = *patch.LocalRepoMap
			}
			if patch.AllowedCommenters != nil {
				cfg.AllowedCommenters = *patch.AllowedCommenters
			}
			if patch.AutoReview != nil {
				cfg.AutoReview = patch.AutoReview
			}
			if patch.CommentTrigger != nil {
				cfg.CommentTrigger = patch.CommentTrigger
			}
			if patch.AutoFix != nil {
				cfg.AutoFix = patch.AutoFix
			}
			if patch.AutoMerge != nil {
				cfg.AutoMerge = patch.AutoMerge
			}
			if patch.FallbackNewSession != nil {
				cfg.FallbackNewSession = patch.FallbackNewSession
			}
			if patch.LiveStatusComment != nil {
				cfg.LiveStatusComment = patch.LiveStatusComment
			}
			if patch.SkipDraft != nil {
				cfg.SkipDraft = patch.SkipDraft
			}
			appAuthChanged := false
			if patch.GitHubAppID != nil {
				newID := strings.TrimSpace(*patch.GitHubAppID)
				if newID != cfg.GitHubAppID {
					appAuthChanged = true
				}
				cfg.GitHubAppID = newID
			}
			if patch.GitHubAppPrivateKey != nil {
				newKey := strings.TrimSpace(*patch.GitHubAppPrivateKey)
				if strings.Contains(newKey, "BEGIN") && strings.Contains(newKey, "PRIVATE KEY") {
					pemBytes := []byte(strings.ReplaceAll(newKey, `\n`, "\n") + "\n")
					pemPath := filepath.Join(bot.dataDir, "app.pem")
					if err := os.WriteFile(pemPath, pemBytes, 0600); err == nil {
						newKey = "~/.koklam-pr-bot/app.pem"
					}
				}
				if newKey != cfg.GitHubAppPrivateKey {
					appAuthChanged = true
				}
				cfg.GitHubAppPrivateKey = newKey
			}
			if patch.FallbackFixer != nil {
				cfg.FallbackFixer = strings.TrimSpace(*patch.FallbackFixer)
			}
			if patch.MaxFixRounds != nil && *patch.MaxFixRounds > 0 {
				cfg.MaxFixRounds = *patch.MaxFixRounds
			}
			if patch.ReviewAgent != nil {
				cfg.ReviewAgent = strings.TrimSpace(*patch.ReviewAgent)
			}
			if patch.ReviewModel != nil {
				cfg.ReviewModel = strings.TrimSpace(*patch.ReviewModel)
			}
			if patch.ReasoningEffort != nil {
				cfg.ReasoningEffort = strings.TrimSpace(*patch.ReasoningEffort)
			}
			if patch.PollIntervalSeconds != nil && *patch.PollIntervalSeconds >= 15 {
				cfg.PollIntervalSeconds = *patch.PollIntervalSeconds
			}
			if patch.Concurrency != nil && *patch.Concurrency >= 1 && *patch.Concurrency <= 8 {
				cfg.Concurrency = *patch.Concurrency
			}
			if patch.BetaDeployMode != nil {
				m := strings.ToLower(strings.TrimSpace(*patch.BetaDeployMode))
				if m == "local_script" || m == "codeup" || m == "disabled" {
					cfg.BetaDeployMode = m
				}
			}
			if patch.BetaDeployScript != nil {
				cfg.BetaDeployScript = strings.TrimSpace(*patch.BetaDeployScript)
			}
			if patch.BetaDebounceMinutes != nil && *patch.BetaDebounceMinutes >= 0 && *patch.BetaDebounceMinutes <= 60 {
				v := *patch.BetaDebounceMinutes
				cfg.BetaDebounceMinutes = &v
			}
			if patch.RepoBetaHooks != nil {
				cfg.RepoBetaHooks = sanitizeRepoBetaHooks(*patch.RepoBetaHooks)
			}
			if patch.DBMigrationMode != nil {
				m := strings.ToLower(strings.TrimSpace(*patch.DBMigrationMode))
				if m == "auto_tiered" || m == "manual_approve" || m == "disabled" {
					cfg.DBMigrationMode = m
				}
			}
			if patch.DBMigrationScript != nil {
				cfg.DBMigrationScript = strings.TrimSpace(*patch.DBMigrationScript)
			}
			serversChanged := false
			if patch.Servers != nil {
				cfg.Servers = *patch.Servers
				serversChanged = true
			}
			bot.mu.Lock()
			bot.cfg = cfg
			if appAuthChanged {
				bot.appTokens = map[string]cachedInstallToken{}
			}
			writeJSONAtomic(bot.configPath, cfg)
			bot.mu.Unlock()
			if serversChanged {
				select {
				case bot.wakeServerProbe <- struct{}{}:
				default:
				}
			}
			bot.log("⚙️ 已保存新设置（实时生效）")
			writeJSON(w, 200, map[string]any{"ok": true, "message": "设置已保存"})
		default:
			writeJSON(w, 405, map[string]any{"ok": false})
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "service": "koklam-pr-botd"})
	})

	bot.log(fmt.Sprintf("KoKLam PR Bot (Go) 后台服务已启动（并发=%d，自动派修=%v，自动合并=%v，IPC=127.0.0.1:%d）",
		conc, boolDefault(bot.cfg.AutoFix, true), boolDefault(bot.cfg.AutoMerge, true), port))

	srv := &http.Server{
		Addr:              fmt.Sprintf("127.0.0.1:%d", port),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
