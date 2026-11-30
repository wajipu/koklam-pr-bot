package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var migrationVerifiedCommentRe = regexp.MustCompile(`(?m)^\s*BETA_DBX_MIGRATION_VERIFIED:\s*([0-9a-fA-F]{7,40})\s*$`)

type ghPRFile struct {
	Filename         string `json:"filename"`
	Status           string `json:"status"`
	PreviousFilename string `json:"previous_filename"`
}

type ghIssueComment struct {
	Body string `json:"body"`
	User struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
}

func isMigrationSQLPath(p string) bool {
	return strings.HasSuffix(p, ".sql") && (strings.HasPrefix(p, "script/sql/postgres/deploy/migrations/") ||
		strings.HasPrefix(p, "script/sql/postgres/migrations/"))
}

func isSchemaSQLPath(p string) bool {
	return strings.HasSuffix(p, ".sql") && (strings.HasPrefix(p, "script/sql/postgres/modules/") ||
		strings.HasPrefix(p, "script/sql/postgres/postgres_koklam_dev_"))
}

func isAuditSQLPath(p string) bool {
	return strings.HasSuffix(p, ".sql") && (strings.HasPrefix(p, "script/sql/postgres/deploy/audits/") ||
		strings.HasPrefix(p, "script/sql/postgres/audits/"))
}

// checkMigrationAuditGate synchronously verifies DB migration audit rules right before merge.
func (b *Bot) checkMigrationAuditGate(cfg Config, gh, repo string, pr GHPR) (bool, string) {
	if !strings.EqualFold(repo, "koklam-saas/koklam-plus") || pr.BaseRefName != "develop" {
		return true, "无需迁移审计门禁"
	}

	ctxF, cancelF := context.WithTimeout(context.Background(), 30*time.Second)
	out, stderr, err := runCmd(ctxF, "", "", gh, "api", "--paginate", fmt.Sprintf("repos/%s/pulls/%d/files", repo, pr.Number))
	cancelF()
	if err != nil {
		return false, "拉取 PR 变更文件失败，拒绝放行迁移门禁: " + truncate(strings.TrimSpace(stderr), 120)
	}

	var files []ghPRFile
	// gh api --paginate may emit concatenated JSON arrays; normalize
	normalized := strings.ReplaceAll(strings.TrimSpace(out), "][", ",")
	if err := json.Unmarshal([]byte(normalized), &files); err != nil {
		return false, "解析 PR 变更文件失败: " + err.Error()
	}

	migFiles := map[string]bool{}
	schemaFiles := map[string]bool{}
	auditFiles := map[string]bool{}

	for _, f := range files {
		st := strings.ToLower(strings.TrimSpace(f.Status))
		for _, cand := range []string{strings.TrimSpace(f.Filename), strings.TrimSpace(f.PreviousFilename)} {
			if cand == "" {
				continue
			}
			if isMigrationSQLPath(cand) {
				migFiles[cand] = true
			}
			if isSchemaSQLPath(cand) {
				schemaFiles[cand] = true
			}
		}
		if st != "removed" && isAuditSQLPath(strings.TrimSpace(f.Filename)) {
			auditFiles[strings.TrimSpace(f.Filename)] = true
		}
	}

	if len(migFiles) == 0 && len(schemaFiles) == 0 {
		return true, "未涉及数据库迁移 SQL"
	}

	var reasons []string
	if len(auditFiles) == 0 {
		reasons = append(reasons, "缺少审计脚本（script/sql/postgres/deploy/audits/*.sql）")
	}
	if !strings.Contains(pr.Body, "需先在 Beta DBX 执行迁移") {
		reasons = append(reasons, "PR 正文缺少「需先在 Beta DBX 执行迁移」标注")
	}
	for mp := range migFiles {
		if !strings.Contains(pr.Body, mp) {
			reasons = append(reasons, "PR 正文未列出迁移路径 "+mp)
		}
	}

	// Fetch live comments right now to eliminate any async race window
	ctxC, cancelC := context.WithTimeout(context.Background(), 30*time.Second)
	cOut, cErrOut, cErr := runCmd(ctxC, "", "", gh, "api", "--paginate", fmt.Sprintf("repos/%s/issues/%d/comments", repo, pr.Number))
	cancelC()
	if cErr != nil {
		return false, "拉取 PR 确认评论失败: " + truncate(strings.TrimSpace(cErrOut), 120)
	}
	var comments []ghIssueComment
	cNorm := strings.ReplaceAll(strings.TrimSpace(cOut), "][", ",")
	_ = json.Unmarshal([]byte(cNorm), &comments)

	headLower := strings.ToLower(strings.TrimSpace(pr.HeadRefOid))
	verified := false
	for _, c := range comments {
		login := strings.ToLower(strings.TrimSpace(c.User.Login))
		if strings.EqualFold(c.User.Type, "Bot") || strings.HasSuffix(login, "[bot]") || login == "koklam-pr-bot" {
			continue
		}
		for _, m := range migrationVerifiedCommentRe.FindAllStringSubmatch(c.Body, -1) {
			if len(m) >= 2 {
				sha := strings.ToLower(strings.TrimSpace(m[1]))
				if len(sha) >= 7 && strings.HasPrefix(headLower, sha) {
					verified = true
					break
				}
			}
		}
		if verified {
			break
		}
	}
	if !verified {
		reasons = append(reasons, fmt.Sprintf("缺少非 Bot 确认评论 `BETA_DBX_MIGRATION_VERIFIED: %s`", shaPrefix(pr.HeadRefOid)))
	}

	if len(reasons) > 0 {
		return false, "迁移审计硬门禁未通过：" + strings.Join(reasons, "；")
	}
	return true, "迁移审计硬门禁通过"
}

func isSafeNonBuildPath(repo, p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return true
	}
	if strings.HasSuffix(p, ".md") || strings.HasPrefix(p, "docs/") || strings.HasPrefix(p, ".github/") {
		return true
	}
	if strings.EqualFold(repo, "koklam-saas/koklam-plus") {
		if strings.HasPrefix(p, "script/sql/") || strings.HasPrefix(p, "scripts/ci/") {
			return true
		}
	}
	return false
}

func findJDK17Home() string {
	candidates := []string{
		"/opt/homebrew/Cellar/openjdk@17/17.0.15/libexec/openjdk.jdk/Contents/Home",
		"/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home",
		"/usr/local/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home",
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	if matches, err := filepath.Glob("/opt/homebrew/Cellar/openjdk@17/*/libexec/openjdk.jdk/Contents/Home"); err == nil && len(matches) > 0 {
		return matches[len(matches)-1]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _, err := runCmd(ctx, "", "", "/usr/libexec/java_home", "-v", "17")
	if err == nil && strings.TrimSpace(out) != "" {
		return strings.TrimSpace(out)
	}
	return ""
}

func runCmdWithEnv(ctx context.Context, cwd string, extraEnv []string, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Env = append(os.Environ(), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// runLocalCheck executes local CI build/test inside an ephemeral worktree and wipes all build output afterwards.
func (b *Bot) runLocalCheck(cfg Config, repo string, pr GHPR, onProgress func(string)) (bool, string) {
	report := func(msg string) {
		if onProgress != nil && msg != "" {
			onProgress(msg)
		}
	}
	isJava := strings.EqualFold(repo, "koklam-saas/koklam-plus")
	isGo := strings.EqualFold(repo, "koklam-saas/local-server-ddd")
	if !isJava && !isGo {
		return true, "该仓库无需本地编译检查"
	}

	repoDir := b.getLocalRepoDir(cfg, repo)
	if repoDir == "" {
		return true, "未配置本地仓库路径，跳过本地编译检查"
	}

	// Serialize local builds so Maven/Go caches never contend across concurrent PRs
	report("等待本机编译锁...")
	b.localCheckMu.Lock()
	defer b.localCheckMu.Unlock()

	gitBin := findBin("", "git", []string{"/opt/homebrew/bin/git", "/usr/bin/git"})
	short := shortRepoName(repo)
	tmpWT := filepath.Join(os.TempDir(), fmt.Sprintf("koklam-pr-bot-ci-%s-%d-%d", short, pr.Number, time.Now().UnixMilli()))

	defer func() {
		report("清理临时 worktree 与构建缓存...")
		ctxRm, cancelRm := context.WithTimeout(context.Background(), 30*time.Second)
		_, _, _ = runCmd(ctxRm, repoDir, "", gitBin, "worktree", "remove", "--force", tmpWT)
		cancelRm()
		_ = os.RemoveAll(tmpWT)
		ctxPr, cancelPr := context.WithTimeout(context.Background(), 20*time.Second)
		_, _, _ = runCmd(ctxPr, repoDir, "", gitBin, "worktree", "prune")
		cancelPr()
	}()

	startAt := time.Now()
	baseRef := pr.BaseRefName
	if baseRef == "" {
		baseRef = "develop"
	}

	report("拉取 PR 到临时隔离 worktree...")
	ctxF, cancelF := context.WithTimeout(context.Background(), 90*time.Second)
	_, fErrOut, fErr := runCmd(ctxF, repoDir, "", gitBin, "fetch", "origin", baseRef, fmt.Sprintf("pull/%d/head", pr.Number))
	cancelF()
	if fErr != nil {
		return false, "本地拉取 PR 分支失败: " + truncate(strings.TrimSpace(fErrOut), 140)
	}

	ctxAdd, cancelAdd := context.WithTimeout(context.Background(), 60*time.Second)
	_, addErrOut, addErr := runCmd(ctxAdd, repoDir, "", gitBin, "worktree", "add", "--detach", tmpWT, "FETCH_HEAD")
	cancelAdd()
	if addErr != nil {
		return false, "创建本地 CI 临时 worktree 失败: " + truncate(strings.TrimSpace(addErrOut), 140)
	}

	// Check changed files vs origin/<baseRef>; skip heavy build if all files are pure docs/SQL/workflow
	ctxDiff, cancelDiff := context.WithTimeout(context.Background(), 30*time.Second)
	diffOut, _, diffErr := runCmd(ctxDiff, tmpWT, "", gitBin, "diff", "--no-renames", "--name-only", "origin/"+baseRef+"...HEAD")
	cancelDiff()
	if diffErr == nil {
		lines := strings.Split(strings.TrimSpace(diffOut), "\n")
		nonEmpty := 0
		needBuild := false
		for _, l := range lines {
			l = strings.TrimSpace(l)
			if l == "" {
				continue
			}
			nonEmpty++
			if !isSafeNonBuildPath(repo, l) {
				needBuild = true
				break
			}
		}
		if nonEmpty > 0 && !needBuild {
			return true, fmt.Sprintf("纯文档/非构建改动，跳过本地编译（%ds）", int(time.Since(startAt).Seconds()))
		}
	}

	if isJava {
		mvnBin := findBin("", "mvn", []string{"/opt/homebrew/bin/mvn", "/usr/local/bin/mvn"})
		var extraEnv []string
		if jdk17 := findJDK17Home(); jdk17 != "" {
			extraEnv = append(extraEnv, "JAVA_HOME="+jdk17, "PATH="+filepath.Join(jdk17, "bin")+":"+os.Getenv("PATH"))
		}
		b.log(fmt.Sprintf("🔨 [%s#%d] 启动本机 Maven 并行编译检查...", short, pr.Number))
		report("本机 Maven 并行 test-compile（全模块）...")
		ctxM1, cancelM1 := context.WithTimeout(context.Background(), 8*time.Minute)
		out1, err1Out, err1 := runCmdWithEnv(ctxM1, tmpWT, extraEnv, mvnBin, "-B", "-ntp", "-T", "1C", "test-compile")
		cancelM1()
		if err1 != nil {
			tail := lastNonEmptyLines(out1+"\n"+err1Out, 8)
			return false, "本机 Maven test-compile 失败：" + truncate(tail, 260)
		}
		report(fmt.Sprintf("test-compile 通过（%ds），正在打包部署模块...", int(time.Since(startAt).Seconds())))
		ctxM2, cancelM2 := context.WithTimeout(context.Background(), 8*time.Minute)
		out2, err2Out, err2 := runCmdWithEnv(ctxM2, tmpWT, extraEnv, mvnBin, "-B", "-ntp", "-T", "1C",
			"-pl", "ruoyi-admin,ruoyi-modules/ruoyi-ai-mcp,ruoyi-extend/ruoyi-edge-gateway", "-am", "package", "-DskipTests")
		cancelM2()
		if err2 != nil {
			tail := lastNonEmptyLines(out2+"\n"+err2Out, 8)
			return false, "本机 Maven package 失败：" + truncate(tail, 260)
		}
		sec := int(time.Since(startAt).Seconds())
		b.log(fmt.Sprintf("✅ [%s#%d] 本机 Maven 编译打包通过（%ds，已清理临时 worktree 与 target 缓存）", short, pr.Number, sec))
		return true, fmt.Sprintf("本机 Maven 编译打包通过（%ds）", sec)
	}

	// Go check for local-server-ddd
	goBin := findBin("", "go", []string{"/opt/homebrew/bin/go", "/usr/local/go/bin/go"})
	b.log(fmt.Sprintf("🔨 [%s#%d] 启动本机 Go build/vet/test 检查...", short, pr.Number))
	ctxG, cancelG := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelG()
	for _, sub := range [][]string{{"build", "./..."}, {"vet", "./..."}, {"test", "./..."}} {
		report(fmt.Sprintf("本机运行 go %s ./...（已用 %ds）", sub[0], int(time.Since(startAt).Seconds())))
		outG, errGOut, errG := runCmd(ctxG, tmpWT, "", goBin, sub...)
		if errG != nil {
			tail := lastNonEmptyLines(outG+"\n"+errGOut, 8)
			return false, fmt.Sprintf("本机 go %s 失败：%s", sub[0], truncate(tail, 260))
		}
	}
	sec := int(time.Since(startAt).Seconds())
	b.log(fmt.Sprintf("✅ [%s#%d] 本机 Go build/vet/test 通过（%ds，已清理临时 worktree）", short, pr.Number, sec))
	return true, fmt.Sprintf("本机 Go 编译与测试通过（%ds）", sec)
}

func lastNonEmptyLines(s string, maxLines int) string {
	raw := strings.Split(s, "\n")
	var kept []string
	for i := len(raw) - 1; i >= 0 && len(kept) < maxLines; i-- {
		t := strings.TrimSpace(raw[i])
		if t != "" {
			kept = append([]string{t}, kept...)
		}
	}
	return strings.Join(kept, " | ")
}

// runPreMergeGates runs synchronous migration hard gate + local CI check right before merging.
func (b *Bot) runPreMergeGates(cfg Config, gh, repo string, pr GHPR, onProgress ...func(string)) (bool, string) {
	var cb func(string)
	if len(onProgress) > 0 {
		cb = onProgress[0]
	}
	if cb != nil {
		cb("核验数据库迁移硬门禁...")
	}
	if okMig, migMsg := b.checkMigrationAuditGate(cfg, gh, repo, pr); !okMig {
		b.log(fmt.Sprintf("🛑 %s#%d %s", shortRepoName(repo), pr.Number, migMsg))
		notifyMac("🛑 迁移门禁未通过", fmt.Sprintf("%s#%d", shortRepoName(repo), pr.Number), migMsg, "Basso")
		b.addDecision(repo, pr, "migration_gate", migMsg, migMsg, nil)
		return false, migMsg
	}
	if okCI, ciMsg := b.runLocalCheck(cfg, repo, pr, cb); !okCI {
		b.log(fmt.Sprintf("❌ %s#%d %s", shortRepoName(repo), pr.Number, ciMsg))
		notifyMac("❌ 本机 CI 检查失败", fmt.Sprintf("%s#%d", shortRepoName(repo), pr.Number), ciMsg, "Basso")
		b.addDecision(repo, pr, "local_ci_failed", ciMsg, ciMsg, nil)
		return false, ciMsg
	} else {
		return true, ciMsg
	}
}

// scheduleCodeupSync debounces koklam-plus develop pushes to Codeup (5 min) to batch consecutive merges.
func (b *Bot) scheduleCodeupSync(cfg Config, repo, baseBranch string) {
	if !strings.EqualFold(repo, "koklam-saas/koklam-plus") || baseBranch != "develop" {
		return
	}
	b.mu.Lock()
	if b.codeupSyncTimer != nil {
		b.codeupSyncTimer.Stop()
	}
	b.codeupSyncAt = time.Now().Add(5 * time.Minute)
	b.codeupSyncTimer = time.AfterFunc(5*time.Minute, func() {
		b.syncCodeupNow(b.reloadConfig())
	})
	b.mu.Unlock()
	b.log("⏱️ 已预约 5 分钟防抖后同步 koklam-plus develop 到 Codeup（期间有新合并将自动合并推送）")
}

func (b *Bot) syncCodeupNow(cfg Config) (bool, string) {
	b.mu.Lock()
	if b.codeupSyncTimer != nil {
		b.codeupSyncTimer.Stop()
		b.codeupSyncTimer = nil
	}
	b.codeupSyncAt = time.Time{}
	b.mu.Unlock()
	repo := "koklam-saas/koklam-plus"
	repoDir := b.getLocalRepoDir(cfg, repo)
	if repoDir == "" {
		return false, "未配置 koklam-plus 本地仓库路径"
	}
	gitBin := findBin("", "git", []string{"/opt/homebrew/bin/git", "/usr/bin/git"})

	ctxF, cancelF := context.WithTimeout(context.Background(), 60*time.Second)
	_, fErrOut, fErr := runCmd(ctxF, repoDir, "", gitBin, "fetch", "origin", "develop")
	cancelF()
	if fErr != nil {
		msg := "拉取 origin/develop 失败: " + truncate(strings.TrimSpace(fErrOut), 140)
		b.log("⚠️ Codeup 同步失败：" + msg)
		notifyMac("⚠️ Codeup 同步失败", "koklam-plus develop", msg, "Basso")
		return false, msg
	}

	ctxP, cancelP := context.WithTimeout(context.Background(), 90*time.Second)
	_, pErrOut, pErr := runCmd(ctxP, repoDir, "", gitBin, "push", "codeup", "refs/remotes/origin/develop:refs/heads/develop")
	cancelP()
	if pErr != nil {
		msg := "推送 codeup develop 失败: " + truncate(strings.TrimSpace(pErrOut), 140)
		b.log("⚠️ Codeup 同步失败：" + msg)
		notifyMac("⚠️ Codeup 同步失败", "koklam-plus develop", msg, "Basso")
		return false, msg
	}

	msg := "已同步 koklam-plus develop 到 Codeup（云效 Beta 部署已触发）"
	b.log("🚀 " + msg)
	b.appendEvent(TimelineEvent{
		Kind:    "done",
		Actor:   "Beta 同步",
		Pill:    "koklam-plus",
		Summary: msg,
		Repo:    repo,
	})
	notifyMac("🚀 Beta 同步完成", "koklam-plus develop", "已推送到 Codeup 触发云效 Beta 部署", "Glass")
	return true, msg
}
