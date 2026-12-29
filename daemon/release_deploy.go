package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// MARK: - Production (Release) Preview, Deploy & Rollback (Explicit Human-Confirmed Only)

type ReleaseCommitItem struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Date    string `json:"date"`
}

type ReleasePreview struct {
	OK                   bool                `json:"ok"`
	Error                string              `json:"error,omitempty"`
	Host                 string              `json:"host"`
	Branch               string              `json:"branch"`
	TargetSHA            string              `json:"target_sha"`
	TargetSHA9           string              `json:"target_sha9"`
	TargetSummary        string              `json:"target_summary"`
	CurrentAPIImage      string              `json:"current_api_image"`
	CurrentRealtimeImage string              `json:"current_realtime_image"`
	CurrentEdgeImage     string              `json:"current_edge_image"`
	CurrentSHA           string              `json:"current_sha"`
	AlreadyUpToDate      bool                `json:"already_up_to_date"`
	Commits              []ReleaseCommitItem `json:"commits"`
	SQLFiles             []string            `json:"sql_files"`
	HasJavaChanges       bool                `json:"has_java_changes"`
	HasRealtimeChanges   bool                `json:"has_realtime_changes"`
	HasEdgeChanges       bool                `json:"has_edge_changes"`
	DeployScriptExists   bool                `json:"deploy_script_exists"`
	DeployRunning        bool                `json:"deploy_running"`
}

var releaseImageSHARe = regexp.MustCompile(`:release-([0-9a-fA-F]{7,40})(?:-[0-9a-fA-F]{7,40})?$`)

func extractReleaseSHAFromImage(img string) string {
	m := releaseImageSHARe.FindStringSubmatch(strings.TrimSpace(img))
	if len(m) >= 2 {
		return strings.ToLower(m[1])
	}
	return ""
}

func classifyReleaseChangedFiles(files []string) (sqlFiles []string, hasJava, hasRealtime, hasEdge bool) {
	for _, f := range files {
		p := strings.TrimSpace(f)
		if p == "" {
			continue
		}
		low := strings.ToLower(p)
		if strings.HasPrefix(low, "sql/") && strings.HasSuffix(low, ".sql") {
			sqlFiles = append(sqlFiles, p)
			continue
		}
		if strings.HasPrefix(low, "ruoyi-extend/ruoyi-realtime-gateway/") {
			hasRealtime = true
			continue
		}
		if strings.HasPrefix(low, "ruoyi-extend/ruoyi-edge-gateway/") {
			hasEdge = true
			continue
		}
		if strings.HasPrefix(low, "ruoyi-") || low == "pom.xml" {
			hasJava = true
		}
	}
	return sqlFiles, hasJava, hasRealtime, hasEdge
}

func (b *Bot) effectiveReleaseScript(cfg Config) string {
	if s := strings.TrimSpace(cfg.ReleaseDeployScript); s != "" {
		return expandHome(s)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".koklam-pr-bot", "scripts", "deploy-koklam-release.sh")
}

func (b *Bot) effectiveReleaseHost(cfg Config) string {
	if h := strings.TrimSpace(cfg.ReleaseDeployHost); h != "" && safeSSHHostRe.MatchString(h) {
		return h
	}
	for _, s := range b.effectiveServers(cfg) {
		if strings.EqualFold(s.ID, "release") && safeSSHHostRe.MatchString(s.SSHHost) {
			return s.SSHHost
		}
	}
	return "koklam_release"
}

func (b *Bot) previewReleaseDeploy(cfg Config) ReleasePreview {
	host := b.effectiveReleaseHost(cfg)
	scriptPath := b.effectiveReleaseScript(cfg)
	_, scriptErr := os.Stat(scriptPath)

	b.mu.Lock()
	deployRunning := false
	for k := range b.activeTasks {
		if strings.HasPrefix(k, "release-deploy|") {
			deployRunning = true
			break
		}
	}
	b.mu.Unlock()

	res := ReleasePreview{
		Host:               host,
		Branch:             "release",
		Commits:            []ReleaseCommitItem{},
		SQLFiles:           []string{},
		DeployScriptExists: scriptErr == nil,
		DeployRunning:      deployRunning,
	}

	repo := "koklam-saas/koklam-plus"
	repoDir := b.getLocalRepoDir(cfg, repo)
	if repoDir == "" {
		res.Error = "未配置 koklam-plus 本地仓库路径"
		return res
	}

	gitBin := findBin("", "git", []string{"/opt/homebrew/bin/git", "/usr/bin/git"})
	ctxG, cancelG := context.WithTimeout(context.Background(), 30*time.Second)
	_, fetchErrOut, fetchErr := runCmd(ctxG, repoDir, "", gitBin, "fetch", "origin", "release", "--quiet")
	if fetchErr != nil {
		cancelG()
		res.Error = "拉取 origin/release 失败：" + truncate(strings.TrimSpace(fetchErrOut), 160)
		return res
	}
	shaOut, _, shaErr := runCmd(ctxG, repoDir, "", gitBin, "rev-parse", "origin/release")
	sumOut, _, _ := runCmd(ctxG, repoDir, "", gitBin, "log", "-1", "--format=%h %s", "origin/release")
	cancelG()
	if shaErr != nil || strings.TrimSpace(shaOut) == "" {
		res.Error = "解析 origin/release 提交失败"
		return res
	}
	res.TargetSHA = strings.TrimSpace(shaOut)
	if len(res.TargetSHA) >= 9 {
		res.TargetSHA9 = res.TargetSHA[:9]
	} else {
		res.TargetSHA9 = res.TargetSHA
	}
	res.TargetSummary = strings.TrimSpace(sumOut)

	// Read currently running images from koklam_release (100% read-only)
	ctxS, cancelS := context.WithTimeout(context.Background(), 15*time.Second)
	remoteCmd := "for c in koklam-production-api-1 koklam-production-realtime-1 koklam-production-edge-rpc-1; do " +
		"printf '%s|%s\\n' \"$c\" \"$(docker inspect --format '{{.Config.Image}}' \"$c\" 2>/dev/null || echo '')\"; done"
	sOut, sErrOut, sErr := runCmd(ctxS, "", "", "/usr/bin/ssh", "-o", "ConnectTimeout=8", "-o", "BatchMode=yes", host, remoteCmd)
	cancelS()
	if sErr != nil {
		res.Error = fmt.Sprintf("连接生产主机 %s 失败：%s", host, truncate(strings.TrimSpace(sErrOut), 140))
		return res
	}
	for _, line := range strings.Split(sOut, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 2)
		if len(parts) != 2 {
			continue
		}
		switch parts[0] {
		case "koklam-production-api-1":
			res.CurrentAPIImage = parts[1]
		case "koklam-production-realtime-1":
			res.CurrentRealtimeImage = parts[1]
		case "koklam-production-edge-rpc-1":
			res.CurrentEdgeImage = parts[1]
		}
	}
	res.CurrentSHA = extractReleaseSHAFromImage(res.CurrentAPIImage)

	// Inspect diff & commits between current deployed SHA and origin/release
	ctxD, cancelD := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelD()
	baseCommitValid := false
	if res.CurrentSHA != "" {
		_, _, catErr := runCmd(ctxD, repoDir, "", gitBin, "cat-file", "-e", res.CurrentSHA+"^{commit}")
		if catErr == nil {
			baseCommitValid = true
		}
	}

	if baseCommitValid {
		if strings.HasPrefix(strings.ToLower(res.TargetSHA), strings.ToLower(res.CurrentSHA)) {
			res.AlreadyUpToDate = true
		}
		logRange := res.CurrentSHA + ".." + res.TargetSHA
		logOut, _, _ := runCmd(ctxD, repoDir, "", gitBin, "log", "--no-merges", "-n", "20", "--format=%h\t%cs\t%s", logRange)
		if strings.TrimSpace(logOut) == "" && !res.AlreadyUpToDate {
			logOut, _, _ = runCmd(ctxD, repoDir, "", gitBin, "log", "-n", "10", "--format=%h\t%cs\t%s", logRange)
		}
		for _, l := range strings.Split(strings.TrimSpace(logOut), "\n") {
			cols := strings.SplitN(l, "\t", 3)
			if len(cols) == 3 {
				res.Commits = append(res.Commits, ReleaseCommitItem{SHA: cols[0], Date: cols[1], Subject: cols[2]})
			}
		}
		diffFilesOut, _, _ := runCmd(ctxD, repoDir, "", gitBin, "diff", "--name-only", res.CurrentSHA+"..."+res.TargetSHA)
		sqls, hasJ, hasR, hasE := classifyReleaseChangedFiles(strings.Split(diffFilesOut, "\n"))
		res.SQLFiles = sqls
		res.HasJavaChanges = hasJ
		res.HasRealtimeChanges = hasR
		res.HasEdgeChanges = hasE
	} else {
		// Current prod image SHA not an ancestor in git (e.g. hotfix tag); show latest 8 release commits
		logOut, _, _ := runCmd(ctxD, repoDir, "", gitBin, "log", "-n", "8", "--format=%h\t%cs\t%s", res.TargetSHA)
		for _, l := range strings.Split(strings.TrimSpace(logOut), "\n") {
			cols := strings.SplitN(l, "\t", 3)
			if len(cols) == 3 {
				res.Commits = append(res.Commits, ReleaseCommitItem{SHA: cols[0], Date: cols[1], Subject: cols[2]})
			}
		}
		diffFilesOut, _, _ := runCmd(ctxD, repoDir, "", gitBin, "show", "--pretty=", "--name-only", res.TargetSHA)
		sqls, hasJ, hasR, hasE := classifyReleaseChangedFiles(strings.Split(diffFilesOut, "\n"))
		res.SQLFiles = sqls
		res.HasJavaChanges = hasJ || true
		res.HasRealtimeChanges = hasR
		res.HasEdgeChanges = hasE
	}

	if res.SQLFiles == nil {
		res.SQLFiles = []string{}
	}
	res.OK = true
	return res
}

func (b *Bot) deployReleaseNow(cfg Config, expectedSHA string, services []string, backupDB bool) (bool, string) {
	host := b.effectiveReleaseHost(cfg)
	if host == "" || host == "koklam" || strings.Contains(strings.ToLower(host), "beta") {
		return false, "非法生产主机配置：" + host
	}
	scriptPath := b.effectiveReleaseScript(cfg)
	if _, err := os.Stat(scriptPath); err != nil {
		return false, "生产部署脚本不存在：" + scriptPath
	}
	repo := "koklam-saas/koklam-plus"
	repoDir := b.getLocalRepoDir(cfg, repo)
	if repoDir == "" {
		return false, "未配置 koklam-plus 本地仓库路径"
	}

	allowedSvc := map[string]bool{"api": true, "realtime": true, "edge-rpc": true}
	var cleanSvcs []string
	seenSvc := map[string]bool{}
	for _, s := range services {
		s = strings.TrimSpace(s)
		if allowedSvc[s] && !seenSvc[s] {
			seenSvc[s] = true
			cleanSvcs = append(cleanSvcs, s)
		}
	}
	if len(cleanSvcs) == 0 {
		cleanSvcs = []string{"api"}
	}
	svcCSV := strings.Join(cleanSvcs, ",")

	b.localCheckMu.Lock()
	defer b.localCheckMu.Unlock()

	startAt := time.Now()
	gitBin := findBin("", "git", []string{"/opt/homebrew/bin/git", "/usr/bin/git"})
	ctxPre, cancelPre := context.WithTimeout(context.Background(), 30*time.Second)
	_, _, _ = runCmd(ctxPre, repoDir, "", gitBin, "fetch", "origin", "release", "--quiet")
	shaOut, _, _ := runCmd(ctxPre, repoDir, "", gitBin, "rev-parse", "origin/release")
	logOut, _, _ := runCmd(ctxPre, repoDir, "", gitBin, "log", "-1", "--format=%h %s", "origin/release")
	cancelPre()
	shaFull := strings.TrimSpace(shaOut)
	if expectedSHA != "" && shaFull != "" && !strings.HasPrefix(strings.ToLower(shaFull), strings.ToLower(strings.TrimSpace(expectedSHA))) {
		return false, fmt.Sprintf("origin/release 已变更为 %s，与确认时的 %s 不一致，请重新预览确认", shaPrefix(shaFull), expectedSHA)
	}
	commitSummary := strings.TrimSpace(logOut)
	if commitSummary == "" {
		commitSummary = "origin/release"
	}
	sha9 := shaPrefix(shaFull)
	if len(shaFull) >= 9 {
		sha9 = shaFull[:9]
	}

	taskKey := fmt.Sprintf("release-deploy|%d", startAt.UnixMilli())
	b.mu.Lock()
	b.activeTasks[taskKey] = &ActiveTask{
		ID:        taskKey,
		WorkerID:  0,
		Repo:      repo,
		ShortRepo: "koklam-plus (生产)",
		Number:    0,
		Title:     truncate(commitSummary, 64),
		Stage:     "[1/5] 拉取最新 origin/release...",
		StartedTS: float64(startAt.UnixNano()) / 1e9,
		Steps: []PipelineStep{
			{Name: "拉取 release", Status: "running", Detail: sha9, At: nowISO()},
			{Name: "本机编译", Status: "pending", Detail: svcCSV, At: ""},
			{Name: "增量同步", Status: "pending", Detail: host, At: ""},
			{Name: "备份并切换", Status: "pending", Detail: "", At: ""},
			{Name: "健康验收", Status: "pending", Detail: "", At: ""},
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

	b.log(fmt.Sprintf("🚀 启动生产发布（%s · services=%s · backup_db=%v）：%s", commitSummary, svcCSV, backupDB, scriptPath))
	b.appendEvent(TimelineEvent{
		Kind:    "started",
		Actor:   "生产发布",
		Pill:    "Release@" + sha9,
		Summary: fmt.Sprintf("正在构建并发布生产环境（%s · %s）...", svcCSV, commitSummary),
		Repo:    repo,
	})

	ctxD, cancelD := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancelD()
	cmd := exec.CommandContext(ctxD, "/bin/bash", scriptPath)
	cmd.Dir = repoDir
	bkpFlag := "0"
	if backupDB {
		bkpFlag = "1"
	}
	cmd.Env = append(os.Environ(),
		"KOKLAM_REPO_DIR="+repoDir,
		"KOKLAM_RELEASE_HOST="+host,
		"KOKLAM_RELEASE_SERVICES="+svcCSV,
		"KOKLAM_RELEASE_BACKUP_DB="+bkpFlag,
		"KOKLAM_RELEASE_EXPECTED_SHA="+strings.TrimSpace(expectedSHA),
	)
	pr, pw, _ := os.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		pw.Close()
		pr.Close()
		msg := "启动生产发布脚本失败：" + err.Error()
		b.log("❌ " + msg)
		return false, msg
	}
	pw.Close()

	var allLines []string
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		allLines = append(allLines, line)
		if len(allLines) > 160 {
			allLines = allLines[len(allLines)-160:]
		}
		switch {
		case strings.Contains(line, "[2/5]"):
			advanceStep(1, svcCSV)
		case strings.Contains(line, "[3/5]"):
			advanceStep(2, host)
		case strings.Contains(line, "[4/5]"):
			advanceStep(3, "备份并切换容器")
		case strings.Contains(line, "[5/5]"):
			advanceStep(4, "健康检查")
		}
		b.mu.Lock()
		if cur, ok := b.activeTasks[taskKey]; ok {
			cur.Stage = truncate(line, 90)
			cur.LiveLines = append(cur.LiveLines, truncate(line, 120))
			if len(cur.LiveLines) > 20 {
				cur.LiveLines = cur.LiveLines[len(cur.LiveLines)-20:]
			}
		}
		b.mu.Unlock()
	}
	pr.Close()
	err := cmd.Wait()
	sec := int(time.Since(startAt).Seconds())
	if err != nil {
		tail := lastNonEmptyLines(strings.Join(allLines, "\n"), 8)
		msg := fmt.Sprintf("生产发布失败（%s · %ds）：%s", commitSummary, sec, truncate(tail, 280))
		b.log("❌ " + msg)
		b.appendEvent(TimelineEvent{
			Kind:    "failed",
			Actor:   "生产发布",
			Pill:    "Release@" + sha9,
			Summary: msg,
			Detail:  strings.Join(allLines, "\n"),
			Repo:    repo,
		})
		notifyMac("❌ 生产发布失败（已触发保护）", "koklam_release", truncate(tail, 160), "Basso")
		go b.checkAllServersHealthOnce(b.reloadConfig())
		return false, msg
	}

	msg := fmt.Sprintf("生产环境已发布并验收通过（%s · %s · 耗时 %ds）", svcCSV, commitSummary, sec)
	b.log("🚀 " + msg)
	b.appendEvent(TimelineEvent{
		Kind:    "done",
		Actor:   "生产发布",
		Pill:    "Release@" + sha9,
		Summary: msg,
		Detail:  strings.Join(allLines, "\n"),
		Repo:    repo,
	})
	notifyMac("🚀 生产发布成功", "koklam_release · "+sha9, fmt.Sprintf("%s 已切换并验收通过（%ds）", svcCSV, sec), "Hero")
	go b.checkAllServersHealthOnce(b.reloadConfig())
	return true, msg
}

func (b *Bot) rollbackReleaseTo(cfg Config, targetImage string) (bool, string) {
	host := b.effectiveReleaseHost(cfg)
	if host == "" || host == "koklam" || strings.Contains(strings.ToLower(host), "beta") {
		return false, "非法生产主机配置：" + host
	}
	img := strings.TrimSpace(targetImage)
	if img == "" || !strings.HasPrefix(img, "koklam/ruoyi-server:release-") || !safeImageTokenRe.MatchString(img) {
		return false, "非法生产回滚镜像名（必须为 koklam/ruoyi-server:release-*）"
	}

	b.localCheckMu.Lock()
	defer b.localCheckMu.Unlock()

	startAt := time.Now()
	b.log(fmt.Sprintf("⏪ 开始回滚生产环境 (%s) api 镜像至：%s", host, img))
	remoteScript := `set -euo pipefail
TARGET_IMG="$1"
PROD_DIR="/opt/koklam/app/production"
exec 9>/run/lock/koklam-prod-release.lock
flock -n 9 || { echo "生产主机上已有发布/回滚正在运行" >&2; exit 1; }
docker image inspect "$TARGET_IMG" >/dev/null 2>&1 || { echo "镜像不存在: $TARGET_IMG" >&2; exit 1; }
cd "$PROD_DIR"
TS="$(date +%Y%m%d%H%M%S)"
BACKUP="compose.api.yaml.bak.rollback.${TS}"
cp -p compose.api.yaml "$BACKUP"
python3 - "$PROD_DIR/compose.api.yaml" "$TARGET_IMG" <<'PY'
import re, sys
p, img = sys.argv[1], sys.argv[2]
lines = open(p, "r", encoding="utf-8").readlines()
cur = None
done = False
out = []
for line in lines:
    m = re.match(r"^  ([A-Za-z0-9_-]+):\s*$", line)
    if m:
        cur = m.group(1)
        out.append(line)
        continue
    if re.match(r"^[A-Za-z0-9_-]+:", line):
        cur = None
        out.append(line)
        continue
    if cur == "api" and re.match(r"^    image:\s*\S+", line):
        out.append(f"    image: {img}\n")
        done = True
        continue
    out.append(line)
if not done:
    raise SystemExit("未找到 api 服务的 image 字段")
open(p, "w", encoding="utf-8").writelines(out)
PY
docker compose -f compose.yaml -f compose.api.yaml config -q
docker compose -f compose.yaml -f compose.api.yaml up -d --no-deps api
for i in $(seq 1 40); do
  CODE="$(curl -sS -m 4 -o /dev/null -w '%{http_code}' http://127.0.0.1:18081/ 2>/dev/null || echo 000)"
  if [[ "$CODE" == "200" ]]; then
    echo "ROLLBACK_OK:$TARGET_IMG"
    exit 0
  fi
  sleep 2
done
echo "回滚后健康检查超时（HTTP=${CODE:-000}）" >&2
exit 1
`
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	out, errOut, err := runCmd(ctx, "", remoteScript, "/usr/bin/ssh", "-o", "ConnectTimeout=15", "-o", "BatchMode=yes", host, "bash", "-s", "--", img)
	cancel()
	sec := int(time.Since(startAt).Seconds())
	if err != nil {
		detail := strings.TrimSpace(errOut)
		if detail == "" {
			detail = strings.TrimSpace(out)
		}
		msg := fmt.Sprintf("生产回滚失败（%ds）：%s", sec, truncate(detail, 220))
		b.log("❌ " + msg)
		notifyMac("❌ 生产回滚失败", img, truncate(detail, 140), "Basso")
		return false, msg
	}
	msg := fmt.Sprintf("生产环境已回滚至 %s 并通过健康检查（%ds）", img, sec)
	b.log("⏪ " + msg)
	b.appendEvent(TimelineEvent{
		Kind:    "done",
		Actor:   "生产回滚",
		Pill:    "Release",
		Summary: msg,
		Repo:    "koklam-saas/koklam-plus",
	})
	notifyMac("⏪ 生产已回滚", img, fmt.Sprintf("耗时 %ds，已恢复健康", sec), "Hero")
	go b.checkAllServersHealthOnce(b.reloadConfig())
	return true, msg
}
