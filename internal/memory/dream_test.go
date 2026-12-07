package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/axispx/zeta/internal/ai"
)

type stubClient struct {
	reply string
	err   error
	calls int
	msgs  []ai.Message
}

func (s *stubClient) Complete(_ context.Context, msgs []ai.Message, _ []ai.Tool, _ int64) (string, error) {
	s.calls++
	s.msgs = msgs
	return s.reply, s.err
}

func TestShouldDreamGates(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	s := NewStore(t.TempDir())
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	// Never dreamed: needs >= DreamMinSessions.
	if s.ShouldDream(now, DreamMinSessions-1) {
		t.Fatal("should not dream below session threshold")
	}
	if !s.ShouldDream(now, DreamMinSessions) {
		t.Fatal("should dream once session threshold is met on first run")
	}

	// After a dream, both time and session thresholds apply.
	if err := s.writeDreamState(DreamState{LastDream: now}); err != nil {
		t.Fatal(err)
	}
	if s.ShouldDream(now.Add(DreamMinInterval-time.Minute), DreamMinSessions) {
		t.Fatal("should not dream before 24h interval")
	}
	if s.ShouldDream(now.Add(DreamMinInterval), DreamMinSessions-1) {
		t.Fatal("should not dream below session threshold after interval")
	}
	if !s.ShouldDream(now.Add(DreamMinInterval), DreamMinSessions) {
		t.Fatal("should dream once both gates pass")
	}
}

func TestDreamConsolidatesAndStampsState(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	s := NewStore(t.TempDir())

	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if _, err := s.Save(Entry{
		File:        "old_npm.md",
		Name:        "Use npm",
		Description: "Run npm test",
		Type:        KindFeedback,
		SessionID:   "20261201-100000000",
		Modified:    t0,
		Content:     "Use npm test.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(Entry{
		File:        "testing_rule.md",
		Name:        "Testing rule",
		Description: "Run tests before pushing",
		Type:        KindFeedback,
		SessionID:   "20261201-110000000",
		Modified:    t0,
		Content:     "Always run tests.",
	}); err != nil {
		t.Fatal(err)
	}

	// Model responds with fenced JSON deleting old_npm.md and updating testing_rule.md.
	client := &stubClient{
		reply: "```json\n" + `{
			"delete": ["old_npm.md"],
			"save": [{
				"file": "testing_rule.md",
				"type": "feedback",
				"name": "Use pnpm test",
				"description": "Switched from npm to pnpm on 2026-12-07",
				"content": "Run pnpm test before pushing."
			}]
		}` + "\n```",
	}

	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	res, err := s.Dream(context.Background(), client, DreamInput{
		Now:      now,
		AgentsMD: "Pre-1.0 project.",
		Sessions: []SessionDigest{{
			ID:      "20261207-120000000",
			Name:    "Switch to pnpm",
			Updated: now.Add(-time.Hour),
			Turns: []SessionTurn{
				{Role: "user", Text: "we switched to pnpm, stop running npm"},
				{Role: "assistant", Text: "Got it, using pnpm from now on."},
			},
		}},
	})
	if err != nil {
		t.Fatalf("Dream: %v", err)
	}
	if !res.Ran || !res.Changed() {
		t.Fatalf("res = %+v", res)
	}
	if len(res.Deleted) != 1 || res.Deleted[0] != "old_npm.md" {
		t.Fatalf("Deleted = %v", res.Deleted)
	}
	if len(res.Saved) != 1 || res.Saved[0] != "testing_rule.md" {
		t.Fatalf("Saved = %v", res.Saved)
	}

	// Verify disk state, preserved origin session_id, and .dream.json timestamp.
	if _, err := s.Read("old_npm.md"); err == nil {
		t.Fatal("old_npm.md should have been deleted")
	}
	got, err := s.Read("testing_rule.md")
	if err != nil {
		t.Fatalf("Read updated: %v", err)
	}
	if got.Name != "Use pnpm test" || got.SessionID != "20261201-110000000" || !got.Modified.Equal(now) {
		t.Fatalf("updated entry = %+v", got)
	}
	if !s.LastDream().Equal(now) {
		t.Fatalf("LastDream = %v, want %v", s.LastDream(), now)
	}
	if !strings.Contains(client.msgs[1].Text, "AGENTS.md") || !strings.Contains(client.msgs[1].Text, "Switch to pnpm") {
		t.Fatalf("prompt missing context:\n%s", client.msgs[1].Text)
	}
}

func TestDreamLockContentionSkipsSilently(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	s := NewStore(t.TempDir())
	unlock, ok := tryDreamLock(s.Dir())
	if !ok {
		t.Fatal("failed to acquire initial lock")
	}
	defer unlock()

	client := &stubClient{reply: `{"save":[],"delete":[]}`}
	res, err := s.Dream(context.Background(), client, DreamInput{
		Sessions: []SessionDigest{{ID: "s1", Turns: []SessionTurn{{Role: "user", Text: "hi"}}}},
	})
	if err != nil || res.Ran || client.calls != 0 {
		t.Fatalf("locked Dream = (%+v, %v) calls=%d, want silent skip", res, err, client.calls)
	}
}

func TestDreamErrorDoesNotStampState(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	s := NewStore(t.TempDir())
	client := &stubClient{err: errors.New("network down")}

	_, err := s.Dream(context.Background(), client, DreamInput{
		Sessions: []SessionDigest{{ID: "s1", Turns: []SessionTurn{{Role: "user", Text: "hi"}}}},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !s.LastDream().IsZero() {
		t.Fatalf("LastDream stamped on error: %v", s.LastDream())
	}
}

func TestDreamEmptyInputsSkipsLLM(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	s := NewStore(t.TempDir())
	client := &stubClient{reply: `{"save":[],"delete":[]}`}

	res, err := s.Dream(context.Background(), client, DreamInput{})
	if err != nil || res.Ran || client.calls != 0 {
		t.Fatalf("empty Dream = (%+v, %v) calls=%d", res, err, client.calls)
	}
}
