package harness

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/config"
	"github.com/axispx/zeta/internal/memory"
	"github.com/axispx/zeta/internal/session"
	"github.com/axispx/zeta/internal/workspace"
)

type dreamClientStub struct {
	reply string
	calls int
	msgs  []ai.Message
}

func (s *dreamClientStub) Complete(_ context.Context, msgs []ai.Message, _ []ai.Tool, _ int64) (string, error) {
	s.calls++
	s.msgs = msgs
	return s.reply, nil
}

func TestRunAutoDreamEndToEnd(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	proj := t.TempDir()
	if err := workspace.Trust(proj); err != nil {
		t.Fatal(err)
	}

	ws := workspace.Context{Abs: proj, Cwd: proj, AgentsMD: "Pre-1.0 repo."}
	ws.ReloadMemory(true)

	// Create 4 sessions — still below DreamMinSessions (5).
	for i := range memory.DreamMinSessions - 1 {
		s, err := session.New(proj)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Append(session.Record{Role: session.RoleUser, Text: fmt.Sprintf("task %d", i)}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}

	stub := &dreamClientStub{
		reply: `{"save":[{"file":"feedback_fmt.md","type":"feedback","name":"Use gofmt","description":"Run gofmt before commits","content":"Always run gofmt."}],"delete":[]}`,
	}
	dc := DreamConfig{Cfg: config.Config{}, WS: ws}
	now := time.Now().UTC().Add(time.Minute)

	res, err := runAutoDream(context.Background(), dc, now, stub)
	if err != nil || res.Ran || stub.calls != 0 {
		t.Fatalf("below threshold: res=%+v err=%v calls=%d", res, err, stub.calls)
	}

	// Add the 5th session with a durable user correction.
	s5, err := session.New(proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := s5.Append(session.Record{Role: session.RoleUser, Text: "always run gofmt before committing"}); err != nil {
		t.Fatal(err)
	}
	if err := s5.Append(session.Record{Role: session.RoleAgent, Text: "Understood, I will run gofmt."}); err != nil {
		t.Fatal(err)
	}

	res, err = runAutoDream(context.Background(), dc, now, stub)
	if err != nil {
		t.Fatalf("runAutoDream: %v", err)
	}
	if !res.Ran || !res.Changed() || stub.calls != 1 {
		t.Fatalf("res=%+v calls=%d", res, stub.calls)
	}
	if !strings.Contains(stub.msgs[1].Text, "always run gofmt before committing") {
		t.Fatalf("session digest missing from dream prompt:\n%s", stub.msgs[1].Text)
	}

	// Verify saved file and that running again immediately skips (time + session gates).
	store := memory.NewStore(ws.MemoryDir)
	if _, err := store.Read("feedback_fmt.md"); err != nil {
		t.Fatalf("Read saved memory: %v", err)
	}
	res2, err := runAutoDream(context.Background(), dc, now.Add(time.Hour), stub)
	if err != nil || res2.Ran || stub.calls != 1 {
		t.Fatalf("second run should skip: res=%+v err=%v calls=%d", res2, err, stub.calls)
	}
}

func TestRunAutoDreamSkipsWhenDisabled(t *testing.T) {
	t.Setenv("ZETA_HOME", t.TempDir())
	proj := t.TempDir()
	ws := workspace.Context{Abs: proj, MemoryDir: t.TempDir()}
	var cfg config.Config
	cfg.SetMemoryEnabled(false)

	stub := &dreamClientStub{reply: `{"save":[],"delete":[]}`}
	res, err := runAutoDream(context.Background(), DreamConfig{Cfg: cfg, WS: ws}, time.Now().UTC(), stub)
	if err != nil || res.Ran || stub.calls != 0 {
		t.Fatalf("disabled dream ran: res=%+v err=%v calls=%d", res, err, stub.calls)
	}
}
