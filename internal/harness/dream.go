package harness

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/config"
	"github.com/axispx/zeta/internal/memory"
	"github.com/axispx/zeta/internal/session"
	"github.com/axispx/zeta/internal/workspace"
)

const (
	dreamMaxSessionFiles = 10
	dreamMaxTurnsPerSess = 24
)

// DreamConfig is an immutable snapshot passed to a background auto-dream pass
// so the goroutine never shares live Session state.
type DreamConfig struct {
	Cfg              config.Config
	WS               workspace.Context
	CurrentSessionID string
}

// RunAutoDream checks the time and session-count gates for this project and,
// when both pass, consolidates ~/.zeta/memory/<project-key>/ against recent
// sessions. Safe to run in a background goroutine.
func RunAutoDream(ctx context.Context, dc DreamConfig, now time.Time) (memory.DreamResult, error) {
	return runAutoDream(ctx, dc, now, nil)
}

func runAutoDream(ctx context.Context, dc DreamConfig, now time.Time, client memory.Client) (memory.DreamResult, error) {
	if !dc.Cfg.Memory.Enabled() || dc.WS.MemoryDir == "" || dc.WS.Abs == "" {
		return memory.DreamResult{}, nil
	}
	choice, hasChoice := dc.Cfg.ActiveChoice()
	if client == nil && !hasChoice {
		return memory.DreamResult{}, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	store := memory.NewStore(dc.WS.MemoryDir)
	lastDream := store.LastDream()
	candidates := sessionsSince(dc.WS.Abs, lastDream, dc.CurrentSessionID)
	if !store.ShouldDream(now, len(candidates)) {
		return memory.DreamResult{}, nil
	}

	if client == nil {
		if _, err := dc.Cfg.EnsureOAuthFresh(ctx, choice.ProviderID); err != nil {
			return memory.DreamResult{}, err
		}
		p, ok := dc.Cfg.Provider(choice.ProviderID)
		if !ok {
			return memory.DreamResult{}, nil
		}
		client = ai.New(p, choice.ModelID)
	}

	digests := loadSessionDigests(candidates, dreamMaxSessionFiles)
	return store.Dream(ctx, client, memory.DreamInput{
		Now:      now,
		AgentsMD: dc.WS.AgentsMD,
		Sessions: digests,
	})
}

type sessionRef struct {
	cwd     string
	entry   session.IndexEntry
	updated time.Time
}

// sessionsSince returns persisted sessions for cwd (and its git root when
// different) updated after since, excluding excludeID, newest first.
func sessionsSince(cwd string, since time.Time, excludeID string) []sessionRef {
	dirs := []string{cwd}
	if target := workspace.TrustTarget(cwd); target != "" && target != cwd {
		dirs = append(dirs, target)
	}
	seen := make(map[string]struct{})
	var out []sessionRef
	for _, dir := range dirs {
		entries, err := session.List(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.ID == "" || e.ID == excludeID {
				continue
			}
			if _, dup := seen[e.ID]; dup {
				continue
			}
			seen[e.ID] = struct{}{}
			ts := parseSessionTime(e.Updated)
			if !since.IsZero() && !ts.IsZero() && !ts.After(since) {
				continue
			}
			out = append(out, sessionRef{cwd: dir, entry: e, updated: ts})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].entry.Updated > out[j].entry.Updated
	})
	return out
}

func loadSessionDigests(refs []sessionRef, limit int) []memory.SessionDigest {
	if limit > 0 && len(refs) > limit {
		refs = refs[:limit]
	}
	digests := make([]memory.SessionDigest, 0, len(refs))
	for _, ref := range refs {
		_, recs, err := session.OpenID(ref.cwd, ref.entry.ID)
		if err != nil {
			continue
		}
		turns := extractDigestTurns(recs, dreamMaxTurnsPerSess)
		if len(turns) == 0 {
			continue
		}
		digests = append(digests, memory.SessionDigest{
			ID:      ref.entry.ID,
			Name:    ref.entry.Name,
			Updated: ref.updated,
			Turns:   turns,
		})
	}
	return digests
}

// extractDigestTurns pulls user and assistant text turns from a session log,
// skipping tool traffic and errors so dream focuses on user intent and answers.
func extractDigestTurns(recs []session.Record, maxTurns int) []memory.SessionTurn {
	var turns []memory.SessionTurn
	for _, r := range recs {
		text := strings.TrimSpace(r.Text)
		if text == "" {
			continue
		}
		switch r.Role {
		case session.RoleUser:
			turns = append(turns, memory.SessionTurn{Role: "user", Text: text})
		case session.RoleAgent:
			turns = append(turns, memory.SessionTurn{Role: "assistant", Text: text})
		}
	}
	if maxTurns > 0 && len(turns) > maxTurns {
		turns = turns[len(turns)-maxTurns:]
	}
	return turns
}

func parseSessionTime(raw string) time.Time {
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts.UTC()
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}
