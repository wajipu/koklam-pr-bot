package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type SSHHostCandidate struct {
	Alias    string `json:"alias"`
	HostName string `json:"host_name,omitempty"`
	User     string `json:"user,omitempty"`
}

func listSSHConfigHosts() []SSHHostCandidate {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	f, err := os.Open(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []SSHHostCandidate
	seen := map[string]bool{}
	var curIdxs []int

	skipHost := func(a string) bool {
		low := strings.ToLower(a)
		if strings.ContainsAny(a, "*?!") || !safeSSHHostRe.MatchString(a) {
			return true
		}
		// Skip pure git code hosting aliases
		if strings.Contains(low, "github.com") || strings.Contains(low, "codeup.") || strings.Contains(low, "gitlab.") || strings.Contains(low, "gitee.com") {
			return true
		}
		return false
	}

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.ToLower(fields[0])
		switch key {
		case "host":
			curIdxs = nil
			for _, tok := range fields[1:] {
				if skipHost(tok) || seen[tok] {
					continue
				}
				seen[tok] = true
				out = append(out, SSHHostCandidate{Alias: tok})
				curIdxs = append(curIdxs, len(out)-1)
			}
		case "hostname":
			val := strings.TrimSpace(fields[1])
			for _, idx := range curIdxs {
				if out[idx].HostName == "" {
					out[idx].HostName = val
				}
			}
		case "user":
			val := strings.TrimSpace(fields[1])
			for _, idx := range curIdxs {
				if out[idx].User == "" {
					out[idx].User = val
				}
			}
		}
	}
	return out
}

// MARK: - Configurable Multi-Server Health Sentinel, Logs & Container Discovery

type ServerContainerConfig struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

type ServerTargetConfig struct {
	ID                string                  `json:"id"`
	Name              string                  `json:"name"`
	SSHHost           string                  `json:"ssh_host"`
	PrimaryContainer  string                  `json:"primary_container,omitempty"`
	RollbackImageRepo string                  `json:"rollback_image_repo,omitempty"`
	RollbackTagPrefix string                  `json:"rollback_tag_prefix,omitempty"`
	AllowRollback     bool                    `json:"allow_rollback,omitempty"`
	Containers        []ServerContainerConfig `json:"containers"`
}

type ServerHealthSnapshot struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	SSHHost          string              `json:"ssh_host"`
	PrimaryContainer string              `json:"primary_container"`
	AllowRollback    bool                `json:"allow_rollback"`
	CheckedAt        string              `json:"checked_at"`
	Reachable        bool                `json:"reachable"`
	AllHealthy       bool                `json:"all_healthy"`
	CurrentImage     string              `json:"current_image"`
	Services         []BetaServiceStatus `json:"services"`
	RollbackImages   []string            `json:"rollback_images"`
	Error            string              `json:"error,omitempty"`
}

var (
	safeSSHHostRe       = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,120}$`)
	safeContainerNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	safeImageTokenRe    = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,160}$`)
)

func defaultServersConfig() []ServerTargetConfig {
	return []ServerTargetConfig{
		{
			ID:                "beta",
			Name:              "Beta",
			SSHHost:           "koklam",
			PrimaryContainer:  "koklam-ruoyi-server",
			RollbackImageRepo: "koklam-plus",
			RollbackTagPrefix: "beta-local-",
			AllowRollback:     true,
			Containers: []ServerContainerConfig{
				{Name: "koklam-ruoyi-server", Label: "云端主服务"},
				{Name: "koklam-ai-mcp-tools", Label: "AI MCP 服务"},
				{Name: "koklam-edge-rpc-edge-rpc-gateway-1", Label: "Edge RPC 网关"},
			},
		},
	}
}

func slugifyServerID(name, host string, idx int) string {
	src := strings.ToLower(strings.TrimSpace(name))
	if src == "" {
		src = strings.ToLower(strings.TrimSpace(host))
	}
	var sb strings.Builder
	for _, r := range src {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		} else if r == ' ' {
			sb.WriteByte('-')
		}
	}
	s := strings.Trim(sb.String(), "-_")
	if s == "" {
		s = fmt.Sprintf("server-%d", idx+1)
	}
	return s
}

func (b *Bot) effectiveServers(cfg Config) []ServerTargetConfig {
	raw := cfg.Servers
	if len(raw) == 0 {
		raw = defaultServersConfig()
	}
	seenID := map[string]bool{}
	out := make([]ServerTargetConfig, 0, len(raw))
	for i, s := range raw {
		host := strings.TrimSpace(s.SSHHost)
		name := strings.TrimSpace(s.Name)
		if host == "" || !safeSSHHostRe.MatchString(host) {
			continue
		}
		if name == "" {
			name = host
		}
		id := strings.TrimSpace(s.ID)
		if id == "" {
			id = slugifyServerID(name, host, i)
		}
		baseID := id
		for suffix := 2; seenID[id]; suffix++ {
			id = fmt.Sprintf("%s-%d", baseID, suffix)
		}
		seenID[id] = true

		cleanContainers := make([]ServerContainerConfig, 0, len(s.Containers))
		for _, c := range s.Containers {
			cn := strings.TrimSpace(c.Name)
			if cn == "" || !safeContainerNameRe.MatchString(cn) {
				continue
			}
			lbl := strings.TrimSpace(c.Label)
			if lbl == "" {
				lbl = cn
			}
			cleanContainers = append(cleanContainers, ServerContainerConfig{Name: cn, Label: lbl})
		}

		primary := strings.TrimSpace(s.PrimaryContainer)
		if primary != "" && !safeContainerNameRe.MatchString(primary) {
			primary = ""
		}
		if primary == "" && len(cleanContainers) > 0 {
			primary = cleanContainers[0].Name
		}

		out = append(out, ServerTargetConfig{
			ID:                id,
			Name:              name,
			SSHHost:           host,
			PrimaryContainer:  primary,
			RollbackImageRepo: strings.TrimSpace(s.RollbackImageRepo),
			RollbackTagPrefix: strings.TrimSpace(s.RollbackTagPrefix),
			AllowRollback:     s.AllowRollback,
			Containers:        cleanContainers,
		})
	}
	if len(out) == 0 {
		return defaultServersConfig()
	}
	return out
}

func (b *Bot) checkServerHealthOnce(srv ServerTargetConfig) ServerHealthSnapshot {
	snap := ServerHealthSnapshot{
		ID:               srv.ID,
		Name:             srv.Name,
		SSHHost:          srv.SSHHost,
		PrimaryContainer: srv.PrimaryContainer,
		AllowRollback:    srv.AllowRollback,
		CheckedAt:        nowISO(),
		Services:         []BetaServiceStatus{},
		RollbackImages:   []string{},
	}
	if !safeSSHHostRe.MatchString(srv.SSHHost) {
		snap.Error = "非法 SSH Host 配置"
		return snap
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	remoteCmd := "docker ps -a --format '{{.Names}}|{{.Image}}|{{.Status}}'\n"
	if srv.AllowRollback && srv.RollbackImageRepo != "" && safeImageTokenRe.MatchString(srv.RollbackImageRepo) {
		prefix := srv.RollbackTagPrefix
		if prefix != "" && safeImageTokenRe.MatchString(prefix) {
			remoteCmd += fmt.Sprintf("echo '---IMAGES---'\ndocker images --format '{{.Repository}}:{{.Tag}}' '%s' | grep '^%s:%s' | head -n 6\n",
				srv.RollbackImageRepo, srv.RollbackImageRepo, prefix)
		} else {
			remoteCmd += fmt.Sprintf("echo '---IMAGES---'\ndocker images --format '{{.Repository}}:{{.Tag}}' '%s' | head -n 6\n",
				srv.RollbackImageRepo)
		}
	}

	out, errOut, err := runCmd(ctx, "", "", "/usr/bin/ssh", "-o", "ConnectTimeout=8", "-o", "BatchMode=yes", srv.SSHHost, remoteCmd)
	if err != nil {
		snap.Reachable = false
		snap.AllHealthy = false
		snap.Error = truncate(strings.TrimSpace(errOut), 140)
		if snap.Error == "" {
			snap.Error = err.Error()
		}
		return snap
	}

	snap.Reachable = true
	parts := strings.Split(out, "---IMAGES---")
	psMap := map[string][2]string{}
	var psOrder []string
	for _, line := range strings.Split(parts[0], "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), "|", 3)
		if len(fields) == 3 {
			psMap[fields[0]] = [2]string{fields[1], fields[2]}
			psOrder = append(psOrder, fields[0])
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

	watched := srv.Containers
	// If no containers explicitly configured, monitor all running containers on the host
	if len(watched) == 0 {
		for _, cn := range psOrder {
			if strings.HasPrefix(psMap[cn][1], "Up ") {
				watched = append(watched, ServerContainerConfig{Name: cn, Label: cn})
			}
		}
	}

	allOK := len(watched) > 0
	for i, w := range watched {
		info, found := psMap[w.Name]
		st := BetaServiceStatus{
			Name:  w.Name,
			Label: w.Label,
		}
		if found {
			st.Image = info[0]
			st.Status = info[1]
			lowerSt := strings.ToLower(info[1])
			st.Healthy = strings.HasPrefix(info[1], "Up ") &&
				!strings.Contains(lowerSt, "restarting") &&
				!strings.Contains(lowerSt, "unhealthy")
		} else {
			st.Status = "未运行"
			st.Healthy = false
		}
		if (srv.PrimaryContainer != "" && w.Name == srv.PrimaryContainer) || (srv.PrimaryContainer == "" && i == 0) {
			snap.CurrentImage = st.Image
			if snap.PrimaryContainer == "" {
				snap.PrimaryContainer = w.Name
			}
		}
		if !st.Healthy {
			allOK = false
		}
		snap.Services = append(snap.Services, st)
	}
	snap.AllHealthy = allOK
	return snap
}

func (b *Bot) checkAllServersHealthOnce(cfg Config) []ServerHealthSnapshot {
	servers := b.effectiveServers(cfg)
	results := make([]ServerHealthSnapshot, len(servers))
	var wg sync.WaitGroup
	for i, srv := range servers {
		wg.Add(1)
		go func(idx int, s ServerTargetConfig) {
			defer wg.Done()
			results[idx] = b.checkServerHealthOnce(s)
		}(i, srv)
	}
	wg.Wait()

	b.mu.Lock()
	b.serversHealth = results
	// Keep legacy betaHealth synced for backwards compatibility
	for _, r := range results {
		if strings.EqualFold(r.ID, "beta") || strings.EqualFold(r.Name, "beta") {
			legacy := BetaHealthSnapshot{
				CheckedAt:      r.CheckedAt,
				Reachable:      r.Reachable,
				AllHealthy:     r.AllHealthy,
				CurrentImage:   r.CurrentImage,
				Services:       r.Services,
				RollbackImages: r.RollbackImages,
				Error:          r.Error,
			}
			b.betaHealth = &legacy
			break
		}
	}
	b.mu.Unlock()
	return results
}

func (b *Bot) startMultiServerSentinel() {
	time.Sleep(4 * time.Second)
	prevHealthy := map[string]bool{}
	initialized := map[string]bool{}

	runProbe := func() {
		cfg := b.reloadConfig()
		snaps := b.checkAllServersHealthOnce(cfg)
		for _, cur := range snaps {
			if !cur.Reachable {
				continue
			}
			for _, s := range cur.Services {
				key := cur.ID + "|" + s.Name
				if !initialized[key] {
					initialized[key] = true
					prevHealthy[key] = s.Healthy
					continue
				}
				wasOK := prevHealthy[key]
				if wasOK && !s.Healthy {
					msg := fmt.Sprintf("[%s] 容器 %s（%s）异常：%s", cur.Name, s.Label, s.Name, s.Status)
					b.log("🚨 " + msg)
					b.appendEvent(TimelineEvent{
						Kind:    "error",
						Actor:   cur.Name + " 哨兵",
						Pill:    s.Label,
						Summary: msg,
					})
					notifyMac(fmt.Sprintf("🚨 %s 服务异常", cur.Name), s.Label, s.Status, "Basso")
				} else if !wasOK && s.Healthy {
					msg := fmt.Sprintf("[%s] 容器 %s（%s）已恢复健康", cur.Name, s.Label, s.Name)
					b.log("✅ " + msg)
					b.appendEvent(TimelineEvent{
						Kind:    "done",
						Actor:   cur.Name + " 哨兵",
						Pill:    s.Label,
						Summary: msg,
					})
				}
				prevHealthy[key] = s.Healthy
			}
		}
	}

	runProbe()
	ticker := time.NewTicker(90 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			runProbe()
		case <-b.wakeServerProbe:
			runProbe()
		}
	}
}

func (b *Bot) fetchServerLogs(cfg Config, serverID, container string, lines int) (bool, string) {
	if lines <= 0 || lines > 300 {
		lines = 100
	}
	servers := b.effectiveServers(cfg)
	var target *ServerTargetConfig
	for i := range servers {
		if strings.EqualFold(servers[i].ID, serverID) || (serverID == "" && i == 0) {
			target = &servers[i]
			break
		}
	}
	if target == nil {
		return false, "未找到服务器配置: " + serverID
	}
	cn := strings.TrimSpace(container)
	if cn == "" {
		cn = target.PrimaryContainer
	}
	if cn == "" && len(target.Containers) > 0 {
		cn = target.Containers[0].Name
	}
	if cn == "" || !safeContainerNameRe.MatchString(cn) {
		return false, "未配置有效的容器名"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, errOut, err := runCmd(ctx, "", "", "/usr/bin/ssh", "-o", "ConnectTimeout=8", "-o", "BatchMode=yes", target.SSHHost,
		fmt.Sprintf("docker logs --tail %d %s 2>&1", lines, cn))
	if err != nil {
		return false, fmt.Sprintf("拉取 [%s] %s 日志失败: %s", target.Name, cn, truncate(strings.TrimSpace(errOut), 160))
	}
	return true, out
}

func (b *Bot) discoverServerContainers(sshHost string) (bool, []ServerContainerConfig, string) {
	host := strings.TrimSpace(sshHost)
	if host == "" || !safeSSHHostRe.MatchString(host) {
		return false, nil, "SSH Host 格式无效（仅支持字母、数字、._@-）"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	out, errOut, err := runCmd(ctx, "", "", "/usr/bin/ssh", "-o", "ConnectTimeout=8", "-o", "BatchMode=yes", host,
		"docker ps --format '{{.Names}}|{{.Status}}'")
	if err != nil {
		return false, nil, "SSH 探测失败: " + truncate(strings.TrimSpace(errOut), 160)
	}
	var found []ServerContainerConfig
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 2)
		if len(parts) < 1 {
			continue
		}
		cn := strings.TrimSpace(parts[0])
		if cn == "" || !safeContainerNameRe.MatchString(cn) {
			continue
		}
		found = append(found, ServerContainerConfig{Name: cn, Label: guessContainerLabel(cn)})
	}
	return true, found, fmt.Sprintf("在 %s 发现 %d 个运行中容器", host, len(found))
}

func guessContainerLabel(name string) string {
	low := strings.ToLower(name)
	switch {
	case strings.Contains(low, "ruoyi-server") || strings.Contains(low, "production-api"):
		return "云端主服务"
	case strings.Contains(low, "mcp"):
		return "AI MCP 服务"
	case strings.Contains(low, "edge-rpc"):
		return "Edge RPC 网关"
	case strings.Contains(low, "postgres"):
		return "PostgreSQL"
	case strings.Contains(low, "redis"):
		return "Redis"
	case strings.Contains(low, "mqtt"):
		return "MQTT 服务"
	case strings.Contains(low, "caddy") || strings.Contains(low, "nginx"):
		return "HTTPS 网关"
	case strings.Contains(low, "website"):
		return "官网服务"
	default:
		return name
	}
}
