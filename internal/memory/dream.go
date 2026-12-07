package memory

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/paths"
)

//go:embed dream.md
var dreamSystemPrompt string

// Dream thresholds and prompt budgets.
const (
	DreamMinInterval  = 24 * time.Hour
	DreamMinSessions  = 5
	dreamStateFile    = ".dream.json"
	dreamMaxTokens    = 2048
	dreamMaxAgents    = 8 << 10
	dreamMaxExisting  = 32 << 10
	dreamMaxSessions  = 24 << 10
	dreamMaxTurnChars = 600
)

// Client is the subset of ai.Client Dream needs.
type Client interface {
	Complete(ctx context.Context, msgs []ai.Message, tools []ai.Tool, maxTokens int64) (string, error)
}

// DreamState tracks when project memory was last consolidated.
type DreamState struct {
	LastDream time.Time `json:"last_dream,omitempty"`
}

// SessionTurn is one user or assistant message from a past session.
type SessionTurn struct {
	Role string // "user" or "assistant"
	Text string
}

// SessionDigest is a compact summary of one recent session fed to Dream.
type SessionDigest struct {
	ID      string
	Name    string
	Updated time.Time
	Turns   []SessionTurn
}

// DreamInput holds the inputs for one consolidation pass.
type DreamInput struct {
	Now      time.Time // defaults to time.Now().UTC()
	AgentsMD string
	Sessions []SessionDigest
}

// DreamResult reports what one consolidation pass changed.
type DreamResult struct {
	Ran     bool
	Saved   []string
	Deleted []string
}

// Changed reports whether any memory file was written or removed.
func (r DreamResult) Changed() bool {
	return len(r.Saved) > 0 || len(r.Deleted) > 0
}

// LastDream returns the UTC timestamp of the last successful consolidation, or
// the zero time if this project has never dreamed.
func (s *Store) LastDream() time.Time {
	if s == nil || s.dir == "" {
		return time.Time{}
	}
	st, err := s.readDreamState()
	if err != nil {
		return time.Time{}
	}
	return st.LastDream
}

// ShouldDream reports whether both the time gate (DreamMinInterval) and the
// session-count gate (DreamMinSessions since LastDream) are satisfied.
func (s *Store) ShouldDream(now time.Time, sessionsSince int) bool {
	if s == nil || s.dir == "" {
		return false
	}
	if sessionsSince < DreamMinSessions {
		return false
	}
	last := s.LastDream()
	if last.IsZero() {
		return true
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return now.Sub(last) >= DreamMinInterval
}

// Dream runs one background consolidation pass: acquires a non-blocking lock,
// asks the model to consolidate existing memories and recent sessions, applies
// the resulting saves/deletes, and stamps .dream.json on success.
//
// Returns DreamResult{Ran: false}, nil when another process holds the lock or
// there are neither existing memories nor recent session turns to inspect.
func (s *Store) Dream(ctx context.Context, client Client, in DreamInput) (DreamResult, error) {
	if s == nil || s.dir == "" || client == nil {
		return DreamResult{}, nil
	}
	if err := paths.EnsureHome(); err != nil {
		return DreamResult{}, fmt.Errorf("create zeta home: %w", err)
	}
	unlock, ok := tryDreamLock(s.dir)
	if !ok {
		return DreamResult{}, nil
	}
	defer unlock()

	now := in.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	existing, err := s.List()
	if err != nil {
		return DreamResult{}, err
	}
	if len(existing) == 0 && !hasSessionText(in.Sessions) {
		return DreamResult{}, nil
	}

	userMsg := buildDreamPrompt(now, in.AgentsMD, existing, in.Sessions)
	reply, err := client.Complete(ctx, []ai.Message{
		{Role: ai.RoleSystem, Text: strings.TrimSpace(dreamSystemPrompt)},
		{Role: ai.RoleUser, Text: userMsg},
	}, nil, dreamMaxTokens)
	if err != nil {
		return DreamResult{}, fmt.Errorf("dream complete: %w", err)
	}
	patch, err := parseDreamPatch(reply)
	if err != nil {
		return DreamResult{}, fmt.Errorf("dream parse: %w", err)
	}

	res := DreamResult{Ran: true}
	for _, file := range patch.Delete {
		if deleted, err := s.Delete(file); err == nil {
			res.Deleted = append(res.Deleted, deleted)
		}
	}
	for _, item := range patch.Save {
		saved, err := s.Save(Entry{
			File:        item.File,
			Name:        item.Name,
			Description: item.Description,
			Type:        Kind(item.Type),
			Modified:    now,
			Content:     item.Content,
		})
		if err == nil {
			res.Saved = append(res.Saved, saved.File)
		}
	}

	if err := s.writeDreamState(DreamState{LastDream: now}); err != nil {
		return res, err
	}
	return res, nil
}

type dreamPatch struct {
	Save []struct {
		File        string `json:"file"`
		Type        string `json:"type"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Content     string `json:"content"`
	} `json:"save"`
	Delete []string `json:"delete"`
}

func parseDreamPatch(raw string) (dreamPatch, error) {
	s := strings.TrimSpace(raw)
	// Strip optional ```json ... ``` fences.
	if strings.HasPrefix(s, "```") {
		if _, after, ok := strings.Cut(s, "\n"); ok {
			s = after
		}
		if before, ok := strings.CutSuffix(strings.TrimSpace(s), "```"); ok {
			s = strings.TrimSpace(before)
		}
	}
	// If a model still wrapped JSON with leading/trailing text, isolate the outer object.
	if start := strings.IndexByte(s, '{'); start >= 0 {
		if end := strings.LastIndexByte(s, '}'); end > start {
			s = s[start : end+1]
		}
	}
	var p dreamPatch
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		return dreamPatch{}, err
	}
	return p, nil
}

func buildDreamPrompt(now time.Time, agentsMD string, existing []Entry, sessions []SessionDigest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Today (UTC): %s\n", now.Format("2006-01-02"))

	if agents := strings.TrimSpace(agentsMD); agents != "" {
		b.WriteString("\n# AGENTS.md (already committed; do not duplicate)\n\n")
		b.WriteString(truncateBytes(agents, dreamMaxAgents))
		b.WriteByte('\n')
	}

	b.WriteString("\n# Existing memories\n\n")
	if len(existing) == 0 {
		b.WriteString("(none)\n")
	} else {
		var memBuf strings.Builder
		for _, e := range existing {
			block := fmt.Sprintf("## %s\n%s\n", e.File, formatFile(e))
			if memBuf.Len()+len(block) > dreamMaxExisting {
				memBuf.WriteString("[remaining memories truncated]\n")
				break
			}
			memBuf.WriteString(block)
		}
		b.WriteString(memBuf.String())
	}

	b.WriteString("\n# Recent sessions\n\n")
	if !hasSessionText(sessions) {
		b.WriteString("(none)\n")
	} else {
		var sessBuf strings.Builder
		for _, s := range sessions {
			if len(s.Turns) == 0 {
				continue
			}
			var one strings.Builder
			header := s.ID
			if !s.Updated.IsZero() {
				header += " (" + s.Updated.UTC().Format("2006-01-02") + ")"
			}
			if s.Name != "" {
				header += " — " + s.Name
			}
			fmt.Fprintf(&one, "## Session %s\n", header)
			for _, t := range s.Turns {
				text := strings.TrimSpace(t.Text)
				if text == "" {
					continue
				}
				fmt.Fprintf(&one, "- %s: %s\n", t.Role, truncateRunes(collapseSpaces(text), dreamMaxTurnChars))
			}
			one.WriteByte('\n')
			if sessBuf.Len()+one.Len() > dreamMaxSessions {
				sessBuf.WriteString("[older session excerpts truncated]\n")
				break
			}
			sessBuf.WriteString(one.String())
		}
		b.WriteString(sessBuf.String())
	}
	return b.String()
}

func hasSessionText(sessions []SessionDigest) bool {
	for _, s := range sessions {
		for _, t := range s.Turns {
			if strings.TrimSpace(t.Text) != "" {
				return true
			}
		}
	}
	return false
}

func (s *Store) readDreamState() (DreamState, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, dreamStateFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DreamState{}, nil
		}
		return DreamState{}, err
	}
	var st DreamState
	if err := json.Unmarshal(data, &st); err != nil {
		return DreamState{}, nil
	}
	return st, nil
}

func (s *Store) writeDreamState(st DreamState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal dream state: %w", err)
	}
	data = append(data, '\n')
	if err := paths.WriteFileAtomic(filepath.Join(s.dir, dreamStateFile), data, 0o600); err != nil {
		return fmt.Errorf("write dream state: %w", err)
	}
	return nil
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}

func truncateBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return strings.TrimSpace(s[:maxBytes]) + "\n[truncated]"
}
