package tui

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/classifier"
	"github.com/axispx/zeta/internal/compact"
	"github.com/axispx/zeta/internal/harness"
	"github.com/axispx/zeta/internal/oauth"
	"github.com/axispx/zeta/internal/permission"
	zterm "github.com/axispx/zeta/internal/term"
	"github.com/axispx/zeta/internal/tools"
)

// collectCmdMsgs executes a Bubble Tea command tree (single, BatchMsg, or
// sequenceMsg) and returns every produced tea.Msg in order.
func collectCmdMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range batch {
			out = append(out, collectCmdMsgs(c)...)
		}
		return out
	}
	// tea.Sequence returns an unexported []tea.Cmd slice type (sequenceMsg).
	v := reflect.ValueOf(msg)
	if v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeOf((tea.Cmd)(nil)) {
		var out []tea.Msg
		for i := 0; i < v.Len(); i++ {
			c, _ := v.Index(i).Interface().(tea.Cmd)
			out = append(out, collectCmdMsgs(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func rawStrings(cmd tea.Cmd) []string {
	var out []string
	for _, msg := range collectCmdMsgs(cmd) {
		if r, ok := msg.(tea.RawMsg); ok {
			if s, ok := r.Msg.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func expectRaw(t *testing.T, cmd tea.Cmd, want zterm.Status) {
	t.Helper()
	wantSeq := want.Encode()
	got := rawStrings(cmd)
	for _, s := range got {
		if s == wantSeq {
			return
		}
	}
	t.Fatalf("emitted raw sequences = %q, want %q", got, wantSeq)
}

func expectNoRaw(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if got := rawStrings(cmd); len(got) > 0 {
		t.Fatalf("unexpected raw sequences emitted: %q", got)
	}
}

type fakeOAuthFlow struct {
	url  string
	code string
}

func (f fakeOAuthFlow) URL() string                                        { return f.url }
func (f fakeOAuthFlow) UserCode() string                                   { return f.code }
func (f fakeOAuthFlow) Wait(context.Context) (*oauth.TokenResponse, error) { return nil, nil }
func (f fakeOAuthFlow) Close()                                             {}

func TestTermStatusInitEmitsIdle(t *testing.T) {
	m := testModel()
	cmd := m.Init()
	if !m.term.status.inited {
		t.Fatal("expected Init to mark terminal status initialized")
	}
	want := zterm.Status{State: zterm.StateIdle, App: statusApp}
	if m.term.status.last != want {
		t.Fatalf("last = %+v, want %+v", m.term.status.last, want)
	}
	if cmd == nil {
		t.Fatal("expected Init cmd")
	}
	expectRaw(t, emitTerminalStatus(m.term.status.last), want)
}

func TestTermStatusTurnLifecycleAndDedup(t *testing.T) {
	m := testModelWithClient()
	m.term.status.inited = true
	m.term.status.last = zterm.Status{State: zterm.StateIdle, App: statusApp}

	replies := make(chan harness.Reply, 1)
	m.turn.current = &turnSession{
		id:         1,
		cancel:     func() {},
		ch:         closedAgentEvents(),
		reply:      replies,
		activeTool: -1,
		steers:     &steerBox{},
	}

	// Thinking phase.
	_, cmd := m.Update(turnReasoningMsg{id: 1, text: "first thought"})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusThinking})

	// Second reasoning delta must not re-emit the identical report.
	_, cmd = m.Update(turnReasoningMsg{id: 1, text: " more"})
	expectNoRaw(t, cmd)

	// Streaming answer tokens -> Working.
	_, cmd = m.Update(turnDeltaMsg{id: 1, text: "## Summary\nAll tests pass."})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusWorking})

	// Further deltas must not re-emit.
	_, cmd = m.Update(turnDeltaMsg{id: 1, text: " Ready."})
	expectNoRaw(t, cmd)

	// Gated bash tool starts auto-review (still working/Running) before opening
	// the permission prompt when review declines.
	start := turnToolStartMsg{
		id:    1,
		label: "$ rm -rf build",
		name:  tools.Bash,
		args:  json.RawMessage(`{"command":"rm -rf build"}`),
	}
	_, cmd = m.Update(start)
	expectRaw(t, cmd, zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusRunning})

	_, cmd = m.Update(reviewDoneMsg{
		id:      1,
		start:   start,
		verdict: classifier.Verdict{Approved: false},
	})
	expectRaw(t, cmd, zterm.Status{
		State: zterm.StateBlocked,
		Kind:  zterm.KindPermission,
		App:   statusApp,
		Msg:   "Run rm -rf build",
	})

	// Navigating options inside the prompt does not re-emit.
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	expectNoRaw(t, cmd)

	// Esc denies the permission prompt -> back to working (Running).
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusRunning})

	// Turn finishes -> done with first summary line of agent reply.
	_, cmd = m.Update(turnDoneMsg{id: 1})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateDone, App: statusApp, Msg: "Summary"})

	// Non-interactive events must preserve the done state.
	_, cmd = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	expectNoRaw(t, cmd)
	_, cmd = m.Update(tea.BlurMsg{})
	expectNoRaw(t, cmd)
	_, cmd = m.Update(sessionTitleMsg{name: "Refactor build"})
	expectNoRaw(t, cmd)

	// Focusing the terminal acknowledges done -> idle.
	_, cmd = m.Update(tea.FocusMsg{})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateIdle, App: statusApp})
}

func TestTermStatusAskUserMultiQuestion(t *testing.T) {
	m := testModel()
	m.term.status.inited = true
	m.term.status.last = zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusWaiting}

	replies := make(chan harness.Reply, 1)
	m.turn.current = &turnSession{
		id:         1,
		cancel:     func() {},
		ch:         closedAgentEvents(),
		reply:      replies,
		activeTool: -1,
		steers:     &steerBox{},
	}

	args := json.RawMessage(`{"questions":[
		{"id":"q1","header":"DB","question":"Which database?","options":[{"label":"Postgres"},{"label":"SQLite"}]},
		{"id":"q2","header":"Auth","question":"Enable OAuth?","options":[{"label":"Yes"},{"label":"No"}]}
	]}`)
	_, cmd := m.Update(turnToolStartMsg{id: 1, name: tools.AskUser, args: args})
	expectRaw(t, cmd, zterm.Status{
		State: zterm.StateBlocked,
		Kind:  zterm.KindQuestion,
		App:   statusApp,
		Msg:   "(1/2) Which database?",
	})

	// Advance to question 2 updates the message.
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	expectRaw(t, cmd, zterm.Status{
		State: zterm.StateBlocked,
		Kind:  zterm.KindQuestion,
		App:   statusApp,
		Msg:   "(2/2) Enable OAuth?",
	})

	// Answer final question -> back to working (Waiting for next model step).
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	expectRaw(t, cmd, zterm.Status{
		State: zterm.StateWorking,
		App:   statusApp,
		Msg:   statusWaiting,
	})
}

func TestTermStatusPermissionMessages(t *testing.T) {
	tests := []struct {
		name string
		p    *permissionPrompt
		want string
	}{
		{
			name: "bash",
			p:    &permissionPrompt{name: tools.Bash, command: "go test ./...\n  -count=1"},
			want: "Run go test ./... -count=1",
		},
		{
			name: "edit",
			p:    &permissionPrompt{name: tools.Edit, path: "internal/tui/view.go"},
			want: "Edit internal/tui/view.go",
		},
		{
			name: "write",
			p:    &permissionPrompt{name: tools.Write, path: "README.md"},
			want: "Write README.md",
		},
		{
			name: "read env",
			p:    &permissionPrompt{name: tools.Read, path: ".env.local", appr: harness.Approval{Env: true}},
			want: "Read .env.local",
		},
		{
			name: "read outside dir",
			p: &permissionPrompt{
				name: tools.Read,
				path: "/etc/hosts",
				appr: harness.Approval{Call: permission.Call{Dir: "/etc", Outside: true}},
			},
			want: "Access /etc",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := permStatusMsg(tt.p); got != tt.want {
				t.Fatalf("permStatusMsg() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTermStatusOAuthAuthBlocked(t *testing.T) {
	m := testModel()
	m.term.status.inited = true
	m.term.status.last = zterm.Status{State: zterm.StateIdle, App: statusApp}
	m.config.active = true
	m.config.focusID = "xai"
	m.config.view = configAuth
	m.config.oauth = &oauthSession{gen: 1, cancel: func() {}}

	// Before flow begins -> working ("Starting sign-in").
	if got := m.terminalStatus(); got != (zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: "Starting sign-in"}) {
		t.Fatalf("pre-flow status = %+v", got)
	}

	// Flow started with device code -> blocked (kind=auth).
	_, cmd := m.Update(oauthStartedMsg{
		gen:  1,
		ctx:  context.Background(),
		flow: fakeOAuthFlow{url: "https://example.test/device", code: "ABCD-1234"},
	})
	expectRaw(t, cmd, zterm.Status{
		State: zterm.StateBlocked,
		Kind:  zterm.KindAuth,
		App:   statusApp,
		Msg:   "Sign in to xai (code ABCD-1234)",
	})

	// Esc cancels OAuth -> idle.
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateIdle, App: statusApp})
}

func TestTermStatusErrorAndCancelAndQueuedFollowup(t *testing.T) {
	// Error reported and cleared by next key press.
	m := testModel()
	m.term.status.inited = true
	m.term.status.last = zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusWaiting}
	m.turn.current = &turnSession{id: 1, cancel: func() {}, ch: closedAgentEvents(), activeTool: -1, steers: &steerBox{}}

	_, cmd := m.Update(turnErrMsg{id: 1, err: errors.New("upstream 503")})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateError, App: statusApp, Msg: "upstream 503"})

	_, cmd = m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateIdle, App: statusApp})

	// Interrupting an active turn reports idle (never done/error).
	m.turn.current = &turnSession{id: 2, cancel: func() {}, ch: closedAgentEvents(), activeTool: -1, steers: &steerBox{}}
	m.term.status.last = zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusWaiting}
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateIdle, App: statusApp})

	// Queued follow-up on turnDone keeps status working without flashing done.
	m2 := testModelWithClient()
	m2.term.status.inited = true
	m2.term.status.last = zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusWaiting}
	m2.turn.current = &turnSession{id: 1, cancel: func() {}, ch: closedAgentEvents(), activeTool: -1, steers: &steerBox{}}
	m2.queue.prompts = []queuedPrompt{qp("follow up")}

	_, cmd = m2.Update(turnDoneMsg{id: 1})
	if m2.term.status.last.State != zterm.StateWorking {
		t.Fatalf("state after queued follow-up = %q, want working", m2.term.status.last.State)
	}
	expectNoRaw(t, cmd)
	m2.finishTurn()
}

func TestTermStatusManualCompactOutcomes(t *testing.T) {
	m := testModel()
	m.term.status.inited = true
	m.session.Compacting = true
	m.term.status.last = zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusCompacting}

	_, cmd := m.Update(compactDoneMsg{
		kind: compactManual,
		result: compact.Result{
			Compacted: true,
			History:   []ai.Message{{Role: ai.RoleUser, Text: "hi"}},
		},
	})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateDone, App: statusApp, Msg: compactDividerText})

	// Manual compact error -> error state.
	m.session.Compacting = true
	m.term.status.last = zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusCompacting}
	_, cmd = m.Update(compactDoneMsg{kind: compactManual, err: errors.New("boom")})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateError, App: statusApp, Msg: "boom"})

	// Manual compact cancel -> idle.
	m.session.Compacting = true
	m.term.status.last = zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: statusCompacting}
	_, cmd = m.Update(compactDoneMsg{kind: compactManual, err: context.Canceled})
	expectRaw(t, cmd, zterm.Status{State: zterm.StateIdle, App: statusApp})
}

func TestTermStatusQuitSequencesClearBeforeQuit(t *testing.T) {
	m := testModel()
	m.term.status.inited = true
	m.term.status.last = zterm.Status{State: zterm.StateIdle, App: statusApp}

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl, Text: "ctrl+c"})
	msgs := collectCmdMsgs(cmd)
	if len(msgs) < 2 {
		t.Fatalf("expected sequenced RawMsg + QuitMsg, got %#v", msgs)
	}
	raw, ok := msgs[0].(tea.RawMsg)
	if !ok || raw.Msg != zterm.ClearStatus("").Encode() {
		t.Fatalf("first msg = %#v, want RawMsg(%q)", msgs[0], zterm.ClearStatus("").Encode())
	}
	if _, ok := msgs[1].(tea.QuitMsg); !ok {
		t.Fatalf("second msg = %#v, want tea.QuitMsg", msgs[1])
	}

	// RawMsg fed back to Update must be a clean no-op.
	_, noop := m.Update(raw)
	if noop != nil {
		t.Fatalf("expected nil cmd on RawMsg, got %v", noop)
	}
}

func TestTermStatusUpdateCommandEmitsWorkingBeforeQuit(t *testing.T) {
	m := testModel()
	m.term.status.inited = true
	m.term.status.last = zterm.Status{State: zterm.StateIdle, App: statusApp}
	m.composer.textarea.SetValue("/update")

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	msgs := collectCmdMsgs(cmd)
	want := zterm.Status{State: zterm.StateWorking, App: statusApp, Msg: "Updating zeta"}.Encode()
	if len(msgs) < 2 {
		t.Fatalf("expected sequenced RawMsg + QuitMsg, got %#v", msgs)
	}
	raw, ok := msgs[0].(tea.RawMsg)
	if !ok || raw.Msg != want {
		t.Fatalf("first msg = %#v, want RawMsg(%q)", msgs[0], want)
	}
	if _, ok := msgs[1].(tea.QuitMsg); !ok {
		t.Fatalf("second msg = %#v, want tea.QuitMsg", msgs[1])
	}
}

func TestClipStatusMsg(t *testing.T) {
	long := strings.Repeat("word ", 50)
	got := clipStatusMsg(long)
	if len([]rune(got)) > statusMsgMaxRunes {
		t.Fatalf("len=%d > %d: %q", len([]rune(got)), statusMsgMaxRunes, got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected ellipsis suffix: %q", got)
	}
}
