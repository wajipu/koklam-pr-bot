package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

func matchCommentTrigger(body string, cfg Config) bool {
	if triggerRe.MatchString(body) {
		return true
	}
	lower := strings.ToLower(body)
	for _, m := range cfg.TriggerMentions {
		m = strings.TrimSpace(strings.TrimLeft(strings.ToLower(m), "@/"))
		if m == "" {
			continue
		}
		if strings.Contains(lower, "@"+m) || strings.Contains(lower, "/"+m) {
			return true
		}
	}
	return false
}

func appendUniqueModels(dst []string, seen map[string]bool, items ...string) []string {
	for _, s := range items {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		dst = append(dst, s)
	}
	return dst
}

func discoverCLIModels() map[string][]string {
	home, _ := os.UserHomeDir()
	out := map[string][]string{
		"codex":    {},
		"claude":   {},
		"agy":      {},
		"pi":       {},
		"opencode": {},
	}

	// 1. Codex: ~/.codex/config.toml + model_catalog_json
	{
		seen := map[string]bool{}
		var list []string
		var catalogPath string
		if raw, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); err == nil {
			kvRe := regexp.MustCompile(`(?m)^\s*(review_model|model|model_catalog_json)\s*=\s*"([^"]+)"`)
			for _, m := range kvRe.FindAllStringSubmatch(string(raw), -1) {
				if m[1] == "model_catalog_json" {
					catalogPath = m[2]
				} else {
					list = appendUniqueModels(list, seen, m[2])
				}
			}
		}
		if catalogPath != "" {
			if strings.HasPrefix(catalogPath, "~/") {
				catalogPath = filepath.Join(home, catalogPath[2:])
			}
			if raw, err := os.ReadFile(catalogPath); err == nil {
				var cat struct {
					Models []struct {
						Slug string `json:"slug"`
						ID   string `json:"id"`
					} `json:"models"`
				}
				if json.Unmarshal(raw, &cat) == nil {
					for _, m := range cat.Models {
						id := m.Slug
						if id == "" {
							id = m.ID
						}
						list = appendUniqueModels(list, seen, id)
					}
				}
			}
		}
		if len(list) == 0 {
			list = []string{"gpt-5.4", "gpt-5.3-codex", "o3"}
		}
		out["codex"] = list
	}

	// 2. Claude: ~/.claude/settings.json
	{
		seen := map[string]bool{}
		var list []string
		if raw, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json")); err == nil {
			var s struct {
				Model string            `json:"model"`
				Env   map[string]string `json:"env"`
			}
			if json.Unmarshal(raw, &s) == nil {
				list = appendUniqueModels(list, seen,
					s.Model,
					s.Env["ANTHROPIC_MODEL"],
					s.Env["ANTHROPIC_DEFAULT_OPUS_MODEL"],
					s.Env["ANTHROPIC_DEFAULT_SONNET_MODEL"],
					s.Env["ANTHROPIC_DEFAULT_HAIKU_MODEL"],
					s.Env["ANTHROPIC_SMALL_FAST_MODEL"],
				)
				if caps := s.Env["CLAUDE_CODE_MODEL_CAPABILITIES"]; caps != "" {
					for _, entry := range strings.Split(caps, ";") {
						name := strings.TrimSpace(strings.SplitN(entry, "=", 2)[0])
						if name == "" || strings.HasPrefix(name, "mythos-magpie-") {
							continue
						}
						list = appendUniqueModels(list, seen, name)
					}
				}
			}
		}
		list = appendUniqueModels(list, seen, "sonnet", "opus", "haiku")
		out["claude"] = list
	}

	// 3. Agy: ~/.gemini/antigravity-cli/settings.json
	{
		seen := map[string]bool{}
		var list []string
		if raw, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")); err == nil {
			var s struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(raw, &s) == nil {
				list = appendUniqueModels(list, seen, s.Model)
			}
		}
		out["agy"] = list
	}

	// 4. Pi: ~/.pi/agent/settings.json + ~/.pi/agent/models.json
	{
		seen := map[string]bool{}
		var list []string
		if raw, err := os.ReadFile(filepath.Join(home, ".pi", "agent", "settings.json")); err == nil {
			var s struct {
				DefaultModel    string `json:"defaultModel"`
				DefaultProvider string `json:"defaultProvider"`
			}
			if json.Unmarshal(raw, &s) == nil && s.DefaultModel != "" {
				if s.DefaultProvider != "" && !strings.Contains(s.DefaultModel, "/") {
					list = appendUniqueModels(list, seen, s.DefaultProvider+"/"+s.DefaultModel)
				} else {
					list = appendUniqueModels(list, seen, s.DefaultModel)
				}
			}
		}
		if raw, err := os.ReadFile(filepath.Join(home, ".pi", "agent", "models.json")); err == nil {
			var m struct {
				Providers map[string]struct {
					Models []struct {
						ID string `json:"id"`
					} `json:"models"`
				} `json:"providers"`
			}
			if json.Unmarshal(raw, &m) == nil {
				pnames := make([]string, 0, len(m.Providers))
				for k := range m.Providers {
					pnames = append(pnames, k)
				}
				sort.Strings(pnames)
				for _, p := range pnames {
					for _, mod := range m.Providers[p].Models {
						if mod.ID != "" {
							list = appendUniqueModels(list, seen, p+"/"+mod.ID)
						}
					}
				}
			}
		}
		out["pi"] = list
	}

	// 5. OpenCode: ~/.config/opencode/opencode.json
	{
		seen := map[string]bool{}
		var list []string
		if raw, err := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json")); err == nil {
			var oc struct {
				Model    string `json:"model"`
				Provider map[string]struct {
					Models map[string]any `json:"models"`
				} `json:"provider"`
			}
			if json.Unmarshal(raw, &oc) == nil {
				list = appendUniqueModels(list, seen, oc.Model)
				pnames := make([]string, 0, len(oc.Provider))
				for k := range oc.Provider {
					pnames = append(pnames, k)
				}
				sort.Strings(pnames)
				for _, p := range pnames {
					mnames := make([]string, 0, len(oc.Provider[p].Models))
					for mk := range oc.Provider[p].Models {
						mnames = append(mnames, mk)
					}
					sort.Strings(mnames)
					for _, mk := range mnames {
						list = appendUniqueModels(list, seen, p+"/"+mk)
					}
				}
			}
		}
		out["opencode"] = list
	}

	return out
}

