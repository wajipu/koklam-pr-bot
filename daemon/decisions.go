package main

import (
	"fmt"
	"strings"
	"time"
)

func (b *Bot) addDecision(repo string, pr GHPR, reason, question, contextBody string, sessPtr *string) {
	short := shortRepoName(repo)
	sha8 := shaPrefix(pr.HeadRefOid)
	item := DecisionItem{
		ID:           fmt.Sprintf("dec-%s-%d-%d", short, pr.Number, time.Now().UnixMilli()),
		CreatedAt:    nowISO(),
		Repo:         repo,
		ShortRepo:    short,
		Number:       pr.Number,
		Title:        pr.Title,
		URL:          pr.URL,
		Sha8:         sha8,
		Reason:       reason,
		Question:     truncate(strings.TrimSpace(question), 240),
		Context:      truncate(strings.TrimSpace(contextBody), 4000),
		AgentSession: sessPtr,
	}
	b.mu.Lock()
	// Replace any older pending decision for the same PR
	kept := make([]DecisionItem, 0, len(b.state.PendingDecisions)+1)
	kept = append(kept, item)
	for _, old := range b.state.PendingDecisions {
		if !(old.Repo == repo && old.Number == pr.Number) {
			kept = append(kept, old)
		}
	}
	if len(kept) > 20 {
		kept = kept[:20]
	}
	b.state.PendingDecisions = kept
	writeJSONAtomic(b.statePath, b.state)
	b.mu.Unlock()
	b.log(fmt.Sprintf("🙋 已生成待拍板卡片：%s#%d（%s）", short, pr.Number, reason))
	notifyMac("🙋 需要你拍板", fmt.Sprintf("%s#%d (%s)", short, pr.Number, sha8), item.Question, "Ping")
}

func (b *Bot) clearDecisionsForPR(repo string, number int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.state.PendingDecisions) == 0 {
		return
	}
	kept := make([]DecisionItem, 0, len(b.state.PendingDecisions))
	removed := 0
	for _, old := range b.state.PendingDecisions {
		if strings.EqualFold(old.Repo, repo) && old.Number == number {
			removed++
			continue
		}
		kept = append(kept, old)
	}
	if removed > 0 {
		b.state.PendingDecisions = kept
		writeJSONAtomic(b.statePath, b.state)
	}
}

func (b *Bot) recordResolvedDecision(dec *DecisionItem, action, replyText, resultNote string) {
	if dec == nil {
		return
	}
	b.mu.Lock()
	res := ResolvedDecision{
		ID:         dec.ID,
		ResolvedAt: nowISO(),
		Repo:       dec.Repo,
		ShortRepo:  dec.ShortRepo,
		Number:     dec.Number,
		Title:      dec.Title,
		URL:        dec.URL,
		Question:   dec.Question,
		ReplyText:  strings.TrimSpace(replyText),
		Action:     action,
		ResultNote: resultNote,
	}
	b.state.ResolvedDecisions = append([]ResolvedDecision{res}, b.state.ResolvedDecisions...)
	if len(b.state.ResolvedDecisions) > 30 {
		b.state.ResolvedDecisions = b.state.ResolvedDecisions[:30]
	}
	writeJSONAtomic(b.statePath, b.state)
	b.mu.Unlock()
}

func (b *Bot) syncStuckToDecisions() int {
	b.mu.Lock()
	openMap := make(map[string]OpenPR)
	for _, p := range b.openPRs {
		openMap[p.ID] = p
	}
	existing := make(map[string]bool)
	for _, d := range b.state.PendingDecisions {
		existing[fmt.Sprintf("%s#%d", d.Repo, d.Number)] = true
	}
	histCopy := append([]HistoryItem(nil), b.history...)
	b.mu.Unlock()

	seenPR := make(map[string]bool)
	added := 0
	for _, h := range histCopy {
		key := fmt.Sprintf("%s#%d", h.Repo, h.Number)
		if seenPR[key] || existing[key] {
			continue
		}
		seenPR[key] = true
		p, isOpen := openMap[key]
		if !isOpen || h.Merged {
			continue
		}
		if (h.Verdict == "CHANGES_REQUESTED" || h.Verdict == "NEEDS_DECISION") && !h.FixDispatched {
			reason := "needs_decision"
			q := h.Summary
			if h.FixNote != "" {
				q = h.FixNote + "\n" + h.Summary
				if strings.Contains(h.FixNote, "上限") {
					reason = "max_rounds"
				} else if strings.Contains(h.FixNote, "无法") || strings.Contains(h.FixNote, "未绑定") {
					reason = "session_unresumable"
				}
			}
			b.addDecision(h.Repo, GHPR{
				Number:     p.Number,
				Title:      p.Title,
				URL:        p.URL,
				HeadRefOid: p.Sha8,
			}, reason, q, h.Body, p.AgentSession)
			added++
		}
	}
	return added
}

func (b *Bot) removeDecision(id string) *DecisionItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	var found *DecisionItem
	kept := make([]DecisionItem, 0, len(b.state.PendingDecisions))
	for _, d := range b.state.PendingDecisions {
		if d.ID == id {
			cp := d
			found = &cp
			continue
		}
		kept = append(kept, d)
	}
	b.state.PendingDecisions = kept
	writeJSONAtomic(b.statePath, b.state)
	return found
}

func (b *Bot) bindSession(repo string, number int, agent, sessionID string) {
	prKey := fmt.Sprintf("%s#%d", repo, number)
	b.mu.Lock()
	if agent != "" && sessionID != "" {
		b.state.SessionBindings[prKey] = SessionBinding{Agent: strings.ToLower(agent), SessionID: strings.TrimSpace(sessionID)}
	} else {
		delete(b.state.SessionBindings, prKey)
	}
	writeJSONAtomic(b.statePath, b.state)
	for i := range b.openPRs {
		if b.openPRs[i].ID == prKey {
			if agent != "" && sessionID != "" {
				s := fmt.Sprintf("%s:%s", strings.ToLower(agent), strings.TrimSpace(sessionID))
				b.openPRs[i].AgentSession = &s
			} else {
				b.openPRs[i].AgentSession = nil
			}
		}
	}
	b.mu.Unlock()
}

