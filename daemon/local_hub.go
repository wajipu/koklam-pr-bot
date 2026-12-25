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
	"strconv"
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

	worktreeCreated := false
	defer func() {
		if !worktreeCreated {
			_ = os.RemoveAll(tmpWT)
			return
		}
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
	prRef := fmt.Sprintf("refs/koklam-pr-bot/ci-pr-%d", pr.Number)
	baseFetchSpec := fmt.Sprintf("+refs/heads/%s:refs/remotes/origin/%s", baseRef, baseRef)
	prFetchSpec := fmt.Sprintf("+refs/pull/%d/head:%s", pr.Number, prRef)
	ctxF, cancelF := context.WithTimeout(context.Background(), 90*time.Second)
	_, fErrOut, fErr := runCmd(ctxF, repoDir, "", gitBin, "fetch", "--no-tags", "origin", baseFetchSpec, prFetchSpec)
	fCtxErr := ctxF.Err()
	cancelF()
	if fErr != nil {
		return false, "本地拉取 PR 分支失败: " + cmdFailureDetail(fErrOut, fErr, fCtxErr, 90)
	}
	defer func() {
		ctxD, cancelD := context.WithTimeout(context.Background(), 10*time.Second)
		_, _, _ = runCmd(ctxD, repoDir, "", gitBin, "update-ref", "-d", prRef)
		cancelD()
	}()

	checkoutRef := prRef
	if oid := strings.TrimSpace(pr.HeadRefOid); oid != "" {
		// Prefer exact expected PR HEAD commit if fetched, ensuring we never test a stale commit
		ctxV, cancelV := context.WithTimeout(context.Background(), 10*time.Second)
		_, _, vErr := runCmd(ctxV, repoDir, "", gitBin, "cat-file", "-e", oid+"^{commit}")
		cancelV()
		if vErr == nil {
			checkoutRef = oid
		}
	}

	ctxAdd, cancelAdd := context.WithTimeout(context.Background(), 60*time.Second)
	_, addErrOut, addErr := runCmd(ctxAdd, repoDir, "", gitBin, "worktree", "add", "--detach", tmpWT, checkoutRef)
	addCtxErr := ctxAdd.Err()
	cancelAdd()
	if addErr != nil {
		return false, "创建本地 CI 临时 worktree 失败: " + cmdFailureDetail(addErrOut, addErr, addCtxErr, 60)
	}
	worktreeCreated = true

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
		// Modules that may be migrated in-place from Maven to Go (detected via go.mod)
		type hybridModule struct {
			relPath string
			label   string
		}
		candidates := []hybridModule{
			{relPath: "ruoyi-modules/ruoyi-ai-mcp", label: "AI MCP"},
			{relPath: "ruoyi-extend/ruoyi-edge-gateway", label: "Edge RPC 网关"},
		}
		mavenModuleList := []string{"ruoyi-admin"}
		var goModules []hybridModule
		for _, m := range candidates {
			modDir := filepath.Join(tmpWT, m.relPath)
			_, goModErr := os.Stat(filepath.Join(modDir, "go.mod"))
			if goModErr == nil {
				goModules = append(goModules, m)
			} else if os.IsNotExist(goModErr) {
				if _, pomErr := os.Stat(filepath.Join(modDir, "pom.xml")); pomErr == nil {
					mavenModuleList = append(mavenModuleList, m.relPath)
				}
			} else {
				return false, fmt.Sprintf("读取 %s go.mod 失败：%s", m.label, goModErr.Error())
			}
		}
		mavenProjects := strings.Join(mavenModuleList, ",")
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
			"-pl", mavenProjects, "-am", "package", "-DskipTests")
		cancelM2()
		if err2 != nil {
			tail := lastNonEmptyLines(out2+"\n"+err2Out, 8)
			return false, "本机 Maven package 失败：" + truncate(tail, 260)
		}
		if len(goModules) > 0 {
			var labels []string
			for _, m := range goModules {
				b.log(fmt.Sprintf("🔨 [%s#%d] 启动 %s Go build/vet/test 检查...", short, pr.Number, m.label))
				if failure := runLocalGoCheck(filepath.Join(tmpWT, m.relPath), startAt, report); failure != "" {
					return false, fmt.Sprintf("%s：%s", m.label, failure)
				}
				labels = append(labels, m.label)
			}
			sec := int(time.Since(startAt).Seconds())
			msg := fmt.Sprintf("本机 Maven 与 %s Go 检查通过（%ds）", strings.Join(labels, " / "), sec)
			b.log(fmt.Sprintf("✅ [%s#%d] %s", short, pr.Number, msg))
			return true, msg
		}
		sec := int(time.Since(startAt).Seconds())
		b.log(fmt.Sprintf("✅ [%s#%d] 本机 Maven 编译打包通过（%ds，已清理临时 worktree 与 target 缓存）", short, pr.Number, sec))
		return true, fmt.Sprintf("本机 Maven 编译打包通过（%ds）", sec)
	}

	// Go check for local-server-ddd
	b.log(fmt.Sprintf("🔨 [%s#%d] 启动本机 Go build/vet/test 检查...", short, pr.Number))
	if failure := runLocalGoCheck(tmpWT, startAt, report); failure != "" {
		return false, failure
	}
	sec := int(time.Since(startAt).Seconds())
	b.log(fmt.Sprintf("✅ [%s#%d] 本机 Go build/vet/test 通过（%ds，已清理临时 worktree）", short, pr.Number, sec))
	return true, fmt.Sprintf("本机 Go 编译与测试通过（%ds）", sec)
}

func runLocalGoCheck(dir string, startAt time.Time, report func(string)) string {
	goBin := findBin("", "go", []string{"/opt/homebrew/bin/go", "/usr/local/go/bin/go"})
	ctxG, cancelG := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelG()
	for _, sub := range [][]string{{"build", "./..."}, {"vet", "./..."}, {"test", "./..."}} {
		report(fmt.Sprintf("本机运行 go %s ./...（已用 %ds）", sub[0], int(time.Since(startAt).Seconds())))
		outG, errGOut, errG := runCmd(ctxG, dir, "", goBin, sub...)
		if errG != nil {
			tail := lastNonEmptyLines(outG+"\n"+errGOut, 8)
			return fmt.Sprintf("本机 go %s 失败：%s", sub[0], truncate(tail, 260))
		}
	}
	return ""
}

func (b *Bot) checkPRMergeConflict(gh, repo string, pr GHPR) (bool, string) {
	base := strings.TrimSpace(pr.BaseRefName)
	if base == "" {
		base = "develop"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	out, _, err := runCmd(ctx, "", "", gh, "pr", "view", strconv.Itoa(pr.Number), "--repo", repo, "--json", "mergeable")
	cancel()
	if err != nil {
		return false, base
	}
	var res struct {
		Mergeable string `json:"mergeable"`
	}
	if json.Unmarshal([]byte(out), &res) == nil && strings.EqualFold(res.Mergeable, "CONFLICTING") {
		return true, base
	}
	return false, base
}

func (b *Bot) recordMergeFailureDecision(repo string, pr GHPR, rawErr string, sessPtr *string) {
	base := strings.TrimSpace(pr.BaseRefName)
	if base == "" {
		base = "develop"
	}
	low := strings.ToLower(rawErr)
	if strings.Contains(low, "merge conflict") || strings.Contains(low, "not mergeable") || strings.Contains(low, "cannot be cleanly created") {
		q := fmt.Sprintf("⚠️ 与目标分支 %s 存在合并冲突，需先合并/rebase 最新 %s 解决冲突后推送", base, base)
		b.addDecision(repo, pr, "merge_conflict", q, q+"\n\n原始报错："+truncate(rawErr, 300), sessPtr)
		return
	}
	q := "⚠️ 自动合并失败：" + truncate(rawErr, 180)
	b.addDecision(repo, pr, "merge_failed", q, q, sessPtr)
}

func cmdFailureDetail(errOut string, err error, ctxErr error, timeoutSec int) string {
	if s := strings.TrimSpace(errOut); s != "" {
		return truncate(s, 180)
	}
	if ctxErr == context.DeadlineExceeded {
		return fmt.Sprintf("执行超时（%ds），请检查网络代理或 macOS「文稿」文件夹访问权限弹窗", timeoutSec)
	}
	if err != nil {
		return truncate(err.Error(), 180)
	}
	return "未知错误"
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

func isGeneratedOrLockFile(path string) bool {
	p := strings.ToLower(strings.TrimSpace(path))
	if p == "" {
		return false
	}
	base := filepath.Base(p)
	for _, exact := range []string{
		"package-lock.json",
		"pnpm-lock.yaml",
		"yarn.lock",
		"podfile.lock",
		"pubspec.lock",
		"go.sum",
		"cargo.lock",
		"composer.lock",
	} {
		if base == exact {
			return true
		}
	}
	for _, suf := range []string{
		".freezed.dart",
		".g.dart",
		".gr.dart",
		".mocks.dart",
		".pb.go",
		"_gen.go",
		".lock",
		".pbxproj",
		".min.js",
		".min.css",
		".js.map",
		".css.map",
		".svg",
		".snap",
	} {
		if strings.HasSuffix(p, suf) {
			return true
		}
	}
	if strings.Contains(p, "/generated/") || strings.HasPrefix(p, "generated/") {
		return true
	}
	return false
}

// filterGeneratedDiff strips auto-generated and lockfile diff sections from any PR diff
// so they never waste review tokens or crowd out handwritten code before truncation.
func filterGeneratedDiff(diffText string) (string, []string) {
	if !strings.Contains(diffText, "diff --git ") {
		return diffText, nil
	}
	lines := strings.Split(diffText, "\n")
	var kept []string
	var skipped []string
	skipCurrent := false
	seenSkipped := map[string]bool{}

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			// Format: diff --git a/path b/path
			path := ""
			if idx := strings.LastIndex(line, " b/"); idx >= 0 {
				path = strings.TrimSpace(line[idx+3:])
			}
			if isGeneratedOrLockFile(path) {
				skipCurrent = true
				if !seenSkipped[path] {
					seenSkipped[path] = true
					skipped = append(skipped, path)
				}
				continue
			}
			skipCurrent = false
		}
		if !skipCurrent {
			kept = append(kept, line)
		}
	}

	if len(skipped) == 0 {
		return diffText, nil
	}
	preview := skipped
	more := ""
	if len(preview) > 12 {
		more = fmt.Sprintf(" 等共 %d 个文件", len(skipped))
		preview = preview[:12]
	}
	header := fmt.Sprintf("# [已自动排除 %d 个生成/锁文件，节省审查额度：%s%s]\n\n",
		len(skipped), strings.Join(preview, ", "), more)
	body := strings.TrimSpace(strings.Join(kept, "\n"))
	if body == "" {
		return header + "# (本 PR 仅包含上述生成/锁文件变更)\n", skipped
	}
	return header + body + "\n", skipped
}

// fetchLocalPRDiff falls back to local git diff when GitHub API returns HTTP 406 (>20,000 lines),
// automatically excluding generated/lock files while prepending the full --stat overview.
func (b *Bot) fetchLocalPRDiff(cfg Config, repo string, pr GHPR) (string, error) {
	repoDir := b.getLocalRepoDir(cfg, repo)
	if repoDir == "" {
		return "", fmt.Errorf("未配置本地仓库路径，无法本地回退拉取 Diff")
	}
	gitBin := findBin("", "git", []string{"/opt/homebrew/bin/git", "/usr/bin/git"})
	baseRef := strings.TrimSpace(pr.BaseRefName)
	if baseRef == "" {
		baseRef = "develop"
	}

	prRef := fmt.Sprintf("refs/koklam-pr-bot/diff-pr-%d", pr.Number)
	baseFetchSpec := fmt.Sprintf("+refs/heads/%s:refs/remotes/origin/%s", baseRef, baseRef)
	prFetchSpec := fmt.Sprintf("+refs/pull/%d/head:%s", pr.Number, prRef)
	ctxF, cancelF := context.WithTimeout(context.Background(), 90*time.Second)
	_, errOut, err := runCmd(ctxF, repoDir, "", gitBin, "fetch", "--no-tags", "--quiet", "origin", baseFetchSpec, prFetchSpec)
	cancelF()
	if err != nil {
		return "", fmt.Errorf("本地 git fetch 失败: %s", truncate(strings.TrimSpace(errOut), 140))
	}
	defer func() {
		ctxD, cancelD := context.WithTimeout(context.Background(), 10*time.Second)
		_, _, _ = runCmd(ctxD, repoDir, "", gitBin, "update-ref", "-d", prRef)
		cancelD()
	}()

	targetRef := prRef
	if oid := strings.TrimSpace(pr.HeadRefOid); oid != "" {
		ctxV, cancelV := context.WithTimeout(context.Background(), 10*time.Second)
		_, _, vErr := runCmd(ctxV, repoDir, "", gitBin, "cat-file", "-e", oid+"^{commit}")
		cancelV()
		if vErr == nil {
			targetRef = oid
		}
	}

	diffRange := "origin/" + baseRef + "..." + targetRef
	ctxS, cancelS := context.WithTimeout(context.Background(), 30*time.Second)
	statOut, _, _ := runCmd(ctxS, repoDir, "", gitBin, "diff", "--stat", diffRange)
	cancelS()

	args := []string{
		"diff", diffRange, "--", ".",
		":(exclude)*.freezed.dart",
		":(exclude)*.g.dart",
		":(exclude)*.gr.dart",
		":(exclude)*.lock",
		":(exclude)package-lock.json",
		":(exclude)pnpm-lock.yaml",
		":(exclude)yarn.lock",
		":(exclude)Podfile.lock",
		":(exclude)*.pbxproj",
		":(exclude)*.min.js",
		":(exclude)*.map",
		":(exclude)*.svg",
	}
	ctxD, cancelD := context.WithTimeout(context.Background(), 60*time.Second)
	diffOut, diffErrOut, diffErr := runCmd(ctxD, repoDir, "", gitBin, args...)
	cancelD()
	if diffErr != nil {
		return "", fmt.Errorf("本地 git diff 失败: %s", truncate(strings.TrimSpace(diffErrOut), 140))
	}

	var sb strings.Builder
	sb.WriteString("# [本地 git diff 回退：原 PR Diff 超过 GitHub API 20,000 行上限，已自动过滤 *.freezed.dart/*.g.dart/*.gr.dart/lock 等生成文件]\n")
	if strings.TrimSpace(statOut) != "" {
		sb.WriteString("# Full diff --stat:\n")
		for _, line := range strings.Split(strings.TrimSpace(statOut), "\n") {
			sb.WriteString("# " + line + "\n")
		}
		sb.WriteString("\n")
	}
	sb.WriteString(diffOut)
	return sb.String(), nil
}

// tryMergeAlreadyPassedPR runs pre-merge hard gates + local CI and merges a PR that already PASSED review
// (e.g. after switching from Draft->Ready or after posting BETA_DBX_MIGRATION_VERIFIED comment).
func (b *Bot) tryMergeAlreadyPassedPR(cfg Config, gh, repo string, pr GHPR, sha8 string) {
	short := shortRepoName(repo)
	startAt := time.Now()
	taskKey := fmt.Sprintf("automerge|%s#%d:%s", repo, pr.Number, sha8)

	b.mu.Lock()
	if _, exists := b.activeTasks[taskKey]; exists {
		b.mu.Unlock()
		return
	}
	b.activeTasks[taskKey] = &ActiveTask{
		ID:        taskKey,
		WorkerID:  0,
		Repo:      repo,
		ShortRepo: short,
		Number:    pr.Number,
		Title:     pr.Title,
		Stage:     "执行本机迁移硬门禁与编译检查...",
		StartedTS: float64(startAt.UnixNano()) / 1e9,
		Steps: []PipelineStep{
			{Name: "本机门禁与编译", Status: "running", Detail: sha8, At: nowISO()},
			{Name: "自动合并", Status: "pending", Detail: "", At: ""},
		},
	}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.activeTasks, taskKey)
		b.mu.Unlock()
	}()

	// Fast pre-check: if GitHub already marks the PR CONFLICTING, avoid wasting minutes on local Maven/Go CI
	if conflict, base := b.checkPRMergeConflict(gh, repo, pr); conflict {
		msg := fmt.Sprintf("⚠️ 与目标分支 %s 存在合并冲突，需先合并/rebase 最新 %s 解决冲突后推送", base, base)
		b.log(fmt.Sprintf("⚠️ %s#%d %s", short, pr.Number, msg))
		b.addDecision(repo, pr, "merge_conflict", msg, msg, nil)
		return
	}

	okGate, gateMsg := b.runPreMergeGates(cfg, gh, repo, pr, func(msg string) {
		b.mu.Lock()
		if cur, ok := b.activeTasks[taskKey]; ok {
			cur.Stage = msg
			cur.LiveLines = append(cur.LiveLines, msg)
			if len(cur.LiveLines) > 20 {
				cur.LiveLines = cur.LiveLines[len(cur.LiveLines)-20:]
			}
		}
		b.mu.Unlock()
	})
	if !okGate {
		b.log(fmt.Sprintf("🛑 %s#%d 本机门禁未通过，暂不合并：%s", short, pr.Number, gateMsg))
		return
	}
	// Pre-merge gates passed; clear any stale local_ci_failed / migration card from earlier failures
	b.clearDecisionsForPR(repo, pr.Number)

	b.mu.Lock()
	if cur, ok := b.activeTasks[taskKey]; ok && len(cur.Steps) >= 2 {
		cur.Steps[0].Status = "done"
		cur.Steps[0].Detail = gateMsg
		cur.Steps[1].Status = "running"
		cur.Stage = "正在自动合并 PR..."
	}
	b.mu.Unlock()

	flag := "--squash"
	label := "squash"
	if noSquashRe.MatchString(pr.Body + "\n" + pr.Title) {
		flag = "--merge"
		label = "merge"
	}
	ctxM, cancelM := context.WithTimeout(context.Background(), 60*time.Second)
	_, stderr, errM := runCmd(ctxM, "", "", gh, "pr", "merge", strconv.Itoa(pr.Number), "--repo", repo, flag, "--delete-branch")
	cancelM()
	if errM != nil {
		rawErr := strings.TrimSpace(stderr)
		msg := "自动合并失败: " + truncate(rawErr, 140)
		b.log(fmt.Sprintf("⚠️ %s#%d %s", short, pr.Number, msg))
		b.recordMergeFailureDecision(repo, pr, rawErr, nil)
		notifyMac("⚠️ 自动合并失败", fmt.Sprintf("%s#%d", short, pr.Number), msg, "Basso")
		return
	}

	b.log(fmt.Sprintf("🎉 %s#%d (%s) 已通过本机门禁并自动合并（%s）", short, pr.Number, sha8, label))
	b.mu.Lock()
	for i := range b.history {
		if strings.EqualFold(b.history[i].Repo, repo) && b.history[i].Number == pr.Number && strings.EqualFold(b.history[i].Sha8, sha8) {
			b.history[i].Merged = true
			b.history[i].Outcome = "merged"
			b.history[i].MergeNote = fmt.Sprintf("已自动合并（%s）", label)
			break
		}
	}
	writeJSONAtomic(b.historyPath, b.history)
	b.mu.Unlock()

	b.clearDecisionsForPR(repo, pr.Number)
	go b.cleanupMergedWorktrees(cfg, repo, pr.HeadRefName)
	go b.fetchLocalBaseBranch(cfg, repo, pr.BaseRefName)
	b.scheduleCodeupSync(cfg, repo, pr.BaseRefName)
	b.onPRMergedCascade(repo, pr.Number)
	b.appendEvent(TimelineEvent{
		Kind:    "done",
		Actor:   "自动合并",
		Pill:    fmt.Sprintf("%s#%d", short, pr.Number),
		Summary: fmt.Sprintf("%s#%d 转正式/确认后已通过本机门禁并自动合并（%s）", short, pr.Number, label),
		Repo:    repo,
		Number:  pr.Number,
		URL:     pr.URL,
	})
}

// runPreMergeGates runs local CI build check FIRST, then tiered Beta DB migration & audit plugin gate right before merging.
func (b *Bot) runPreMergeGates(cfg Config, gh, repo string, pr GHPR, onProgress ...func(string)) (bool, string) {
	var cb func(string)
	if len(onProgress) > 0 {
		cb = onProgress[0]
	}
	// 1. Run local build/compile CI FIRST so Beta DB is never mutated if code fails to compile
	okCI, ciMsg := b.runLocalCheck(cfg, repo, pr, cb)
	if !okCI {
		b.log(fmt.Sprintf("❌ %s#%d %s", shortRepoName(repo), pr.Number, ciMsg))
		notifyMac("❌ 本机 CI 检查失败", fmt.Sprintf("%s#%d", shortRepoName(repo), pr.Number), ciMsg, "Basso")
		b.addDecision(repo, pr, "local_ci_failed", ciMsg, ciMsg, nil)
		return false, ciMsg
	}

	// 2. Run tiered Beta DB migration & audit plugin gate
	if cb != nil {
		cb("核验 Beta 数据库迁移门禁...")
	}
	okMig, migMsg, waitingApproval := b.runMigrationPluginGate(cfg, gh, repo, pr, cb)
	if !okMig {
		if waitingApproval {
			// Pending decision card (reason="db_migration") already created by runMigrationPluginGate
			b.log(fmt.Sprintf("⏸️ %s#%d %s", shortRepoName(repo), pr.Number, migMsg))
			return false, migMsg
		}
		b.log(fmt.Sprintf("🛑 %s#%d %s", shortRepoName(repo), pr.Number, migMsg))
		notifyMac("🛑 迁移门禁未通过", fmt.Sprintf("%s#%d", shortRepoName(repo), pr.Number), migMsg, "Basso")
		b.addDecision(repo, pr, "migration_gate", migMsg, migMsg, nil)
		return false, migMsg
	}
	if migMsg != "" && migMsg != "无需迁移门禁" && migMsg != "未涉及数据库迁移 SQL" {
		return true, ciMsg + " · " + migMsg
	}
	return true, ciMsg
}

func (b *Bot) effectiveBetaMode(cfg Config) string {
	m := strings.ToLower(strings.TrimSpace(cfg.BetaDeployMode))
	switch m {
	case "local_script", "codeup", "disabled":
		return m
	default:
		return "local_script"
	}
}

func (b *Bot) effectiveBetaScript(cfg Config) string {
	s := strings.TrimSpace(cfg.BetaDeployScript)
	if s == "" {
		s = filepath.Join(b.dataDir, "scripts", "deploy-koklam-beta.sh")
	}
	return expandHome(s)
}

func (b *Bot) effectiveBetaDebounceMin(cfg Config) int {
	if cfg.BetaDebounceMinutes == nil {
		return 5
	}
	if *cfg.BetaDebounceMinutes < 0 {
		return 0
	}
	return *cfg.BetaDebounceMinutes
}

// scheduleCodeupSync debounces koklam-plus develop Beta deployment (local script or Codeup push).
func (b *Bot) scheduleCodeupSync(cfg Config, repo, baseBranch string) {
	if !strings.EqualFold(repo, "koklam-saas/koklam-plus") || baseBranch != "develop" {
		return
	}
	mode := b.effectiveBetaMode(cfg)
	if mode == "disabled" {
		return
	}
	debMin := b.effectiveBetaDebounceMin(cfg)
	delay := time.Duration(debMin) * time.Minute
	b.mu.Lock()
	if b.codeupSyncTimer != nil {
		b.codeupSyncTimer.Stop()
	}
	if delay <= 0 {
		b.codeupSyncAt = time.Time{}
		b.state.PendingBetaDeployAt = ""
		writeJSONAtomic(b.statePath, b.state)
		b.mu.Unlock()
		go b.syncCodeupNow(b.reloadConfig())
		return
	}
	targetAt := time.Now().Add(delay)
	b.codeupSyncAt = targetAt
	b.state.PendingBetaDeployAt = targetAt.Format(time.RFC3339)
	writeJSONAtomic(b.statePath, b.state)
	b.codeupSyncTimer = time.AfterFunc(delay, func() {
		b.syncCodeupNow(b.reloadConfig())
	})
	b.mu.Unlock()
	modeLabel := "本机脚本直发 Beta"
	if mode == "codeup" {
		modeLabel = "同步 Codeup 走云效 Beta"
	}
	b.log(fmt.Sprintf("⏱️ 已预约 %d 分钟防抖后执行 %s（期间有新合并将自动合并触发）", debMin, modeLabel))
}

// restorePendingBetaDeploy resumes any persisted Beta deploy debounce countdown across daemon restarts.
func (b *Bot) restorePendingBetaDeploy() {
	b.mu.Lock()
	raw := strings.TrimSpace(b.state.PendingBetaDeployAt)
	b.mu.Unlock()
	if raw == "" {
		return
	}
	targetAt, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		b.mu.Lock()
		b.state.PendingBetaDeployAt = ""
		writeJSONAtomic(b.statePath, b.state)
		b.mu.Unlock()
		return
	}
	rem := time.Until(targetAt)
	if rem < 10*time.Second {
		rem = 10 * time.Second
	}
	b.mu.Lock()
	b.codeupSyncAt = time.Now().Add(rem)
	b.codeupSyncTimer = time.AfterFunc(rem, func() {
		b.syncCodeupNow(b.reloadConfig())
	})
	b.mu.Unlock()
	b.log(fmt.Sprintf("⏱️ 重启恢复未完成的 Beta 自动部署预约（剩余 %ds）", int(rem.Seconds())))
}

func (b *Bot) syncCodeupNow(cfg Config) (bool, string) {
	b.mu.Lock()
	if b.codeupSyncTimer != nil {
		b.codeupSyncTimer.Stop()
		b.codeupSyncTimer = nil
	}
	b.codeupSyncAt = time.Time{}
	if b.state.PendingBetaDeployAt != "" {
		b.state.PendingBetaDeployAt = ""
		writeJSONAtomic(b.statePath, b.state)
	}
	b.mu.Unlock()

	mode := b.effectiveBetaMode(cfg)
	if mode == "disabled" {
		return false, "Beta 自动部署已关闭"
	}
	repo := "koklam-saas/koklam-plus"
	repoDir := b.getLocalRepoDir(cfg, repo)
	if repoDir == "" {
		return false, "未配置 koklam-plus 本地仓库路径"
	}

	if mode == "local_script" {
		scriptPath := b.effectiveBetaScript(cfg)
		if _, err := os.Stat(scriptPath); err != nil {
			msg := fmt.Sprintf("部署脚本不存在：%s", scriptPath)
			b.log("⚠️ Beta 部署失败：" + msg)
			notifyMac("⚠️ Beta 部署失败", "koklam-plus", msg, "Basso")
			return false, msg
		}

		b.localCheckMu.Lock()
		defer b.localCheckMu.Unlock()

		startAt := time.Now()
		gitBin := findBin("", "git", []string{"/opt/homebrew/bin/git", "/usr/bin/git"})
		ctxPre, cancelPre := context.WithTimeout(context.Background(), 30*time.Second)
		_, _, _ = runCmd(ctxPre, repoDir, "", gitBin, "fetch", "origin", "develop", "--quiet")
		logOut, _, _ := runCmd(ctxPre, repoDir, "", gitBin, "log", "-1", "--format=%h %s", "origin/develop")
		cancelPre()
		commitSummary := strings.TrimSpace(logOut)
		if commitSummary == "" {
			commitSummary = "origin/develop"
		}
		commitSha8 := ""
		if parts := strings.SplitN(commitSummary, " ", 2); len(parts) > 0 {
			commitSha8 = parts[0]
		}

		taskKey := fmt.Sprintf("beta-deploy|%d", startAt.UnixMilli())
		b.mu.Lock()
		b.activeTasks[taskKey] = &ActiveTask{
			ID:        taskKey,
			WorkerID:  0,
			Repo:      repo,
			ShortRepo: "koklam-plus",
			Number:    0,
			Title:     truncate(commitSummary, 64),
			Stage:     "[1/4] 拉取最新 origin/develop...",
			StartedTS: float64(startAt.UnixNano()) / 1e9,
			Steps: []PipelineStep{
				{Name: "拉取代码", Status: "running", Detail: commitSha8, At: nowISO()},
				{Name: "Maven 打包", Status: "pending", Detail: "", At: ""},
				{Name: "上传产物", Status: "pending", Detail: "", At: ""},
				{Name: "构镜像重启", Status: "pending", Detail: "", At: ""},
			},
		}
		b.mu.Unlock()
		defer func() {
			b.mu.Lock()
			delete(b.activeTasks, taskKey)
			b.mu.Unlock()
		}()

		advanceStep := func(idx int, detail string) {
			b.mu.Lock()
			defer b.mu.Unlock()
			cur, ok := b.activeTasks[taskKey]
			if !ok || idx < 0 || idx >= len(cur.Steps) {
				return
			}
			for i := 0; i < idx; i++ {
				if cur.Steps[i].Status != "done" {
					cur.Steps[i].Status = "done"
				}
			}
			cur.Steps[idx].Status = "running"
			cur.Steps[idx].Detail = detail
			cur.Steps[idx].At = nowISO()
		}

		b.log(fmt.Sprintf("🚀 启动本机中枢直发 Beta（%s）：%s", commitSummary, scriptPath))
		b.appendEvent(TimelineEvent{
			Kind:    "started",
			Actor:   "Beta 部署",
			Pill:    "koklam-plus@" + commitSha8,
			Summary: fmt.Sprintf("本机中枢正在构建并部署 Beta（%s）...", commitSummary),
			Repo:    repo,
		})
		ctxD, cancelD := context.WithTimeout(context.Background(), 12*time.Minute)
		defer cancelD()

		var outBuf bytes.Buffer
		err := b.runStreamingCmd(ctxD, repoDir, "", func(line string) {
			outBuf.WriteString(line)
			outBuf.WriteByte('\n')
			t := strings.TrimSpace(line)
			if t == "" {
				return
			}
			switch {
			case strings.Contains(t, "[1/4]"):
				advanceStep(0, commitSha8)
			case strings.Contains(t, "[2/4]"):
				advanceStep(1, "ruoyi-admin")
			case strings.Contains(t, "[3/4]"):
				advanceStep(2, "rsync")
			case strings.Contains(t, "[4/4]"):
				advanceStep(3, "docker")
			}
			b.mu.Lock()
			if cur, ok := b.activeTasks[taskKey]; ok {
				cur.Stage = truncate(t, 80)
				cur.LiveLines = append(cur.LiveLines, truncate(t, 160))
				if len(cur.LiveLines) > 30 {
					cur.LiveLines = cur.LiveLines[len(cur.LiveLines)-30:]
				}
			}
			b.mu.Unlock()
		}, "/usr/bin/env", "KOKLAM_REPO_DIR="+repoDir, "/bin/bash", scriptPath)
		sec := int(time.Since(startAt).Seconds())
		if err != nil {
			tail := lastNonEmptyLines(outBuf.String(), 6)
			msg := fmt.Sprintf("本机直发 Beta 失败（%s · %ds）：%s", commitSha8, sec, truncate(tail, 180))
			b.log("❌ " + msg)
			b.appendEvent(TimelineEvent{
				Kind:    "error",
				Actor:   "Beta 部署",
				Pill:    "koklam-plus@" + commitSha8,
				Summary: msg,
				Detail:  outBuf.String(),
				Repo:    repo,
			})
			notifyMac("❌ Beta 部署失败", "koklam-plus @ "+commitSha8, truncate(tail, 120), "Basso")
			return false, msg
		}

		msg := fmt.Sprintf("本机中枢已构建并部署 Beta（%s · 耗时 %ds，已清理临时工作区与缓存）", commitSummary, sec)
		b.log("🚀 " + msg)
		b.appendEvent(TimelineEvent{
			Kind:    "done",
			Actor:   "Beta 部署",
			Pill:    "koklam-plus@" + commitSha8,
			Summary: msg,
			Detail:  outBuf.String(),
			Repo:    repo,
		})
		notifyMac("🚀 Beta 部署完成", "koklam-plus @ "+commitSha8, fmt.Sprintf("本机直发成功（耗时 %ds）", sec), "Glass")
		return true, msg
	}

	// Fallback / explicit mode: push develop to Codeup for Yunxiao pipeline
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
