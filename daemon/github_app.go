package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// MARK: - GitHub App [Bot] Auth & Live Comment Create/Edit (stdlib RS256 JWT)

func signGitHubAppJWT(appID, keyPathOrPEM string) (string, error) {
	trimmed := strings.TrimSpace(keyPathOrPEM)
	var raw []byte
	if strings.Contains(trimmed, "BEGIN") && strings.Contains(trimmed, "PRIVATE KEY") {
		raw = []byte(strings.ReplaceAll(trimmed, `\n`, "\n"))
	} else {
		var err error
		raw, err = os.ReadFile(expandHome(trimmed))
		if err != nil {
			if len(trimmed) > 256 || strings.Contains(trimmed, "BEGIN") || strings.Contains(trimmed, "\n") {
				return "", fmt.Errorf("failed to read private key (invalid path or malformed PEM)")
			}
			return "", err
		}
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return "", fmt.Errorf("invalid PEM private key")
	}
	var priv *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		priv = k
	} else if k2, err2 := x509.ParsePKCS8PrivateKey(block.Bytes); err2 == nil {
		rk, ok := k2.(*rsa.PrivateKey)
		if !ok {
			return "", fmt.Errorf("private key is not RSA")
		}
		priv = rk
	} else {
		return "", fmt.Errorf("failed to parse RSA private key: %v", err)
	}

	now := time.Now().Unix()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payloadJSON := fmt.Sprintf(`{"iat":%d,"exp":%d,"iss":"%s"}`, now-60, now+540, strings.TrimSpace(appID))
	payload := base64.RawURLEncoding.EncodeToString([]byte(payloadJSON))
	signingInput := header + "." + payload
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (b *Bot) githubAppToken(cfg Config, repo string) (string, error) {
	appID := strings.TrimSpace(cfg.GitHubAppID)
	keyPath := strings.TrimSpace(cfg.GitHubAppPrivateKey)
	if appID == "" || keyPath == "" {
		return "", nil
	}
	b.mu.Lock()
	if cached, ok := b.appTokens[repo]; ok && time.Now().Before(cached.ExpiresAt) {
		b.mu.Unlock()
		return cached.Token, nil
	}
	b.mu.Unlock()

	jwt, err := signGitHubAppJWT(appID, keyPath)
	if err != nil {
		return "", err
	}

	client := &http.Client{Timeout: 20 * time.Second}
	// 1) Look up installation id for this repo
	req1, _ := http.NewRequest("GET", fmt.Sprintf("https://api.github.com/repos/%s/installation", repo), nil)
	req1.Header.Set("Authorization", "Bearer "+jwt)
	req1.Header.Set("Accept", "application/vnd.github+json")
	req1.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp1, err := client.Do(req1)
	if err != nil {
		return "", err
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != 200 {
		body, _ := io.ReadAll(resp1.Body)
		return "", fmt.Errorf("installation lookup HTTP %d: %s", resp1.StatusCode, truncate(string(body), 140))
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(resp1.Body).Decode(&inst); err != nil || inst.ID == 0 {
		return "", fmt.Errorf("invalid installation response")
	}

	// 2) Mint installation access token
	req2, _ := http.NewRequest("POST", fmt.Sprintf("https://api.github.com/app/installations/%d/access_tokens", inst.ID), nil)
	req2.Header.Set("Authorization", "Bearer "+jwt)
	req2.Header.Set("Accept", "application/vnd.github+json")
	req2.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp2, err := client.Do(req2)
	if err != nil {
		return "", err
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 201 {
		body, _ := io.ReadAll(resp2.Body)
		return "", fmt.Errorf("access_token HTTP %d: %s", resp2.StatusCode, truncate(string(body), 140))
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&tok); err != nil || tok.Token == "" {
		return "", fmt.Errorf("invalid installation token")
	}

	b.mu.Lock()
	b.appTokens[repo] = cachedInstallToken{Token: tok.Token, ExpiresAt: time.Now().Add(45 * time.Minute)}
	b.mu.Unlock()
	return tok.Token, nil
}

func (b *Bot) postPRComment(cfg Config, gh, repo string, number int, body string) (int64, error) {
	if tok, err := b.githubAppToken(cfg, repo); err == nil && tok != "" {
		payload, _ := json.Marshal(map[string]string{"body": body})
		req, _ := http.NewRequest("POST", fmt.Sprintf("https://api.github.com/repos/%s/issues/%d/comments", repo, number), bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 201 {
				var out struct{ ID int64 `json:"id"` }
				_ = json.NewDecoder(resp.Body).Decode(&out)
				return out.ID, nil
			}
			respBody, _ := io.ReadAll(resp.Body)
			b.log(fmt.Sprintf("⚠️ GitHub App 发评失败（HTTP %d: %s），降级使用 gh CLI", resp.StatusCode, truncate(strings.TrimSpace(string(respBody)), 140)))
		} else {
			b.log(fmt.Sprintf("⚠️ GitHub App 发评网络失败（%v），降级使用 gh CLI", err))
		}
	} else if err != nil {
		b.log(fmt.Sprintf("⚠️ GitHub App 鉴权失败（%v），降级使用 gh CLI", err))
	}

	payload, _ := json.Marshal(map[string]string{"body": body})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	stdout, stderr, err := runCmd(ctx, "", string(payload), gh, "api",
		fmt.Sprintf("repos/%s/issues/%d/comments", repo, number),
		"--method", "POST", "--input", "-")
	if err != nil {
		return 0, fmt.Errorf("gh api comment 失败: %s", truncate(strings.TrimSpace(stderr), 180))
	}
	var out struct{ ID int64 `json:"id"` }
	_ = json.Unmarshal([]byte(stdout), &out)
	return out.ID, nil
}

func (b *Bot) editPRComment(cfg Config, gh, repo string, commentID int64, body string) error {
	if tok, err := b.githubAppToken(cfg, repo); err == nil && tok != "" {
		payload, _ := json.Marshal(map[string]string{"body": body})
		req, _ := http.NewRequest("PATCH", fmt.Sprintf("https://api.github.com/repos/%s/issues/comments/%d", repo, commentID), bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
	}

	payload, _ := json.Marshal(map[string]string{"body": body})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, stderr, err := runCmd(ctx, "", string(payload), gh, "api",
		fmt.Sprintf("repos/%s/issues/comments/%d", repo, commentID),
		"--method", "PATCH", "--input", "-")
	if err != nil {
		return fmt.Errorf("gh api edit comment 失败: %s", truncate(strings.TrimSpace(stderr), 180))
	}
	return nil
}

func runCmd(ctx context.Context, cwd, stdinText string, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func notifyMac(title, subtitle, message, sound string) {
	if runtime.GOOS != "darwin" {
		return
	}
	// If the SwiftUI menu bar app is running, it handles notifications — avoid duplicate banners
	if exec.Command("/usr/bin/pgrep", "-x", "KoKLamPRBot").Run() == nil {
		return
	}
	esc := func(s string) string {
		s = strings.ReplaceAll(s, `\`, `\\`)
		s = strings.ReplaceAll(s, `"`, `\"`)
		s = strings.ReplaceAll(s, "\n", " ")
		return truncate(s, 200)
	}
	script := fmt.Sprintf(`display notification "%s" with title "%s" subtitle "%s" sound name "%s"`,
		esc(message), esc(title), esc(subtitle), esc(sound))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, _ = runCmd(ctx, "", "", "/usr/bin/osascript", "-e", script)
}

func hasMarker(comments []GHComment, marker string) bool {
	for _, c := range comments {
		if strings.Contains(c.Body, marker) {
			return true
		}
	}
	return false
}

func parseAgentSession(pr GHPR, bindings map[string]SessionBinding, repo string) (string, string) {
	prKey := fmt.Sprintf("%s#%d", repo, pr.Number)
	if bound, ok := bindings[prKey]; ok && bound.Agent != "" && bound.SessionID != "" {
		return strings.ToLower(bound.Agent), bound.SessionID
	}
	if m := sessionRe.FindStringSubmatch(pr.Body); len(m) == 3 {
		return strings.ToLower(m[1]), m[2]
	}
	for _, c := range pr.Comments {
		if m := sessionRe.FindStringSubmatch(c.Body); len(m) == 3 {
			return strings.ToLower(m[1]), m[2]
		}
	}
	return "", ""
}

func classifyVerdict(body string) string {
	first := ""
	if idx := strings.IndexByte(body, '\n'); idx >= 0 {
		first = strings.TrimSpace(body[:idx])
	} else {
		first = strings.TrimSpace(body)
	}
	if strings.Contains(first, "🤔") || strings.Contains(first, "需人工拍板") || strings.Contains(first, "需要授权") {
		return "NEEDS_DECISION"
	}
	if strings.Contains(first, "❌") || strings.Contains(first, "高风险") || strings.Contains(first, "⚠️") || strings.Contains(first, "建议修改") {
		return "CHANGES_REQUESTED"
	}
	if strings.Contains(first, "✅") || strings.Contains(first, "未发现明显阻断") || strings.Contains(first, "通过") {
		return "PASS"
	}
	return "CHANGES_REQUESTED"
}

func extractTestChecklist(body string) []string {
	lines := strings.Split(body, "\n")
	inSec := false
	out := []string{}
	for _, line := range lines {
		st := strings.TrimSpace(line)
		if testHeadRe.MatchString(st) {
			inSec = true
			continue
		}
		if inSec {
			if strings.HasPrefix(st, "#") {
				break
			}
			if m := bulletRe.FindStringSubmatch(st); len(m) == 2 {
				txt := strings.TrimSpace(m[1])
				if txt != "" && txt != "无" && txt != "None" && txt != "N/A" {
					out = append(out, truncate(txt, 180))
					if len(out) >= 12 {
						break
					}
				}
			}
		}
	}
	return out
}

