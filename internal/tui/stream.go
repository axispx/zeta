package tui

import (
	"context"
	"encoding/json"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/codex"
	"github.com/axispx/zeta/internal/harness"
)

// This file owns the streaming turn: the active turn (turn / turnSession), the
// events it sends back as turn*Msgs, and the paint throttle that keeps live
// redraws cheap.

// turn is the in-flight work: the agent turn, the compact job's cancel,
// and the id allocator that lets late turn events be dropped.
type turn struct {
	current       *turnSession
	nextID        int // last allocated turnSession.id
	compactCancel context.CancelFunc
	// carried holds steers the loop had not taken when it handed the turn back
	// for compaction. They join the resumed turn, or return to the queue when
	// it is cancelled.
	carried []queuedPrompt
}

// streamPaintEvery caps how often live answer/thinking/tool-out redraw the transcript.
const streamPaintEvery = 30 * time.Millisecond

// streamPaint throttles transcript redraws while tokens arrive.
// Lives on Model (not turnSession) so gen survives turn boundaries — a stale
// tick from turn N must not paint turn N+1.
type streamPaint struct {
	gen       int
	scheduled bool
}

// turnDecider delivers the UI's decisions to the loop over the turn's reply
// channel. Send-only on the turn side, so it takes a bidirectional channel.
type turnDecider struct{ reply chan harness.Reply }

func (d turnDecider) Decide(ctx context.Context, _ harness.Request) (harness.Reply, error) {
	select {
	case r := <-d.reply:
		return r, nil
	case <-ctx.Done():
		return harness.Reply{}, ctx.Err()
	}
}

// turnSession is one in-flight agent turn (stream + tool loop).
type turnSession struct {
	id         int // matches turn*Msg.id; drops late events after cancel/replace
	cancel     context.CancelFunc
	ch         <-chan harness.Event
	reply      chan<- harness.Reply // UI → loop; one decision per gated start
	streaming  bool                 // true while receiving assistant deltas
	pending    *harness.Event       // set when coalesce peeks a non-matching event
	thinking   string               // live reasoning tail; only while thinkingPhase
	activeTool int                  // index of open tool row in Model.transcript.messages; -1 if none
	steers     *steerBox            // messages sent mid-turn, waiting for the loop to take them
}

// thinkingPhase is true before answer deltas or an open tool (pre-answer reasoning).
func (t *turnSession) thinkingPhase() bool {
	return t != nil && !t.streaming && t.activeTool < 0
}

// acceptReasoning appends a reasoning delta during thinkingPhase.
// Returns whether the live tail changed (caller should schedule a paint).
func (t *turnSession) acceptReasoning(delta string) bool {
	if t == nil || !t.thinkingPhase() || delta == "" {
		return false
	}
	t.thinking = appendThinking(t.thinking, delta)
	return true
}

// beginStreaming marks answer tokens as started and drops any live reasoning tail.
func (t *turnSession) beginStreaming() {
	if t == nil {
		return
	}
	t.streaming = true
	t.thinking = ""
}

// endStreaming marks the assistant segment complete (tools may follow).
// Returns true when the live stream UI was dirty (answer and/or thinking).
func (t *turnSession) endStreaming() bool {
	if t == nil {
		return false
	}
	dirty := t.streaming || t.thinking != ""
	t.streaming = false
	t.thinking = ""
	return dirty
}

type turnDeltaMsg struct {
	id   int
	text string
}
type turnReasoningMsg struct {
	id   int
	text string
}
type turnAssistantMsg struct {
	id      int
	message ai.Message
	usage   ai.Usage
	plan    *codex.PlanUsage
}
type turnToolStartMsg struct {
	id       int
	label    string
	name     string
	path     string
	detail   string
	intent   string
	args     json.RawMessage // raw tool args (interactive tools)
	fromLoop bool            // true for harness.Run events where gated is authoritative
	gated    bool            // loop evaluated Gate=true and is awaiting a Reply
}
type turnSteerMsg struct {
	id      int
	message ai.Message
}
type turnToolOutMsg struct {
	id   int
	text string
	name string
}
type turnToolMsg struct {
	id      int
	label   string
	name    string
	intent  string
	message ai.Message
	denied  bool
}
type (
	turnDoneMsg    struct{ id int }
	turnCompactMsg struct{ id int }
	turnErrMsg     struct {
		id  int
		err error
	}
)

// streamPaintMsg fires after streamPaintEvery to paint accumulated live text.
type streamPaintMsg struct{ gen int }

// requestStreamPaint schedules a throttled transcript redraw.
// Safe on every delta/tool-out; only one tick is outstanding at a time.
func (m *Model) requestStreamPaint() tea.Cmd {
	if m.transcript.paint.scheduled {
		return nil
	}
	m.transcript.paint.scheduled = true
	gen := m.transcript.paint.gen
	return tea.Tick(streamPaintEvery, func(time.Time) tea.Msg {
		return streamPaintMsg{gen: gen}
	})
}

// cancelStreamPaint drops any pending throttled paint (gen bump invalidates in-flight ticks).
func (m *Model) cancelStreamPaint() {
	m.transcript.paint.gen++
	m.transcript.paint.scheduled = false
}

// handleStreamPaint applies a due throttled redraw.
func (m *Model) handleStreamPaint(msg streamPaintMsg) {
	if msg.gen != m.transcript.paint.gen {
		return // stale after cancel/finish/refresh
	}
	m.transcript.paint.scheduled = false
	m.repaintTranscript()
}

func waitTurn(t *turnSession) tea.Cmd {
	id := t.id
	return func() tea.Msg {
		evt, ok := recvTurnEvent(t)
		if !ok {
			return turnDoneMsg{id: id}
		}
		return turnEventMsg(id, evt)
	}
}

func recvTurnEvent(t *turnSession) (harness.Event, bool) {
	// take the pending event if it exists
	if t.pending != nil {
		evt := *t.pending
		t.pending = nil
		return evt, true
	}

	// first event is always blocking
	// or prioritize take pending one above
	evt, ok := <-t.ch
	if !ok {
		return harness.Event{}, false
	}

	// we only coalesce on delta/reasoning text
	if evt.Kind != harness.KindDelta && evt.Kind != harness.KindReasoning {
		return evt, true
	}

	for {
		select {
		case next, ok := <-t.ch:
			// channel closed; return what we have from above
			if !ok {
				return evt, true
			}

			if next.Kind == evt.Kind {
				evt.Text += next.Text
				continue
			}

			// overshoot: stash exactly one
			t.pending = &next
			return evt, true
		default:
			return evt, true
		}
	}
}

func turnEventMsg(id int, evt harness.Event) tea.Msg {
	switch evt.Kind {
	case harness.KindDelta:
		return turnDeltaMsg{id: id, text: evt.Text}
	case harness.KindReasoning:
		return turnReasoningMsg{id: id, text: evt.Text}
	case harness.KindAssistant:
		return turnAssistantMsg{id: id, message: evt.Message, usage: evt.Usage, plan: evt.Plan}
	case harness.KindToolStart:
		return turnToolStartMsg{
			id:       id,
			label:    evt.Text,
			name:     evt.Name,
			path:     evt.Path,
			detail:   evt.Detail,
			intent:   evt.Intent,
			args:     evt.Args,
			fromLoop: true,
			gated:    evt.Gated,
		}
	case harness.KindToolOut:
		return turnToolOutMsg{id: id, text: evt.Text, name: evt.Name}
	case harness.KindTool:
		return turnToolMsg{id: id, label: evt.Text, name: evt.Name, intent: evt.Intent, message: evt.Message, denied: evt.Denied}
	case harness.KindSteer:
		return turnSteerMsg{id: id, message: evt.Message}
	case harness.KindCompact:
		return turnCompactMsg{id: id}
	case harness.KindDone:
		return turnDoneMsg{id: id}
	case harness.KindErr:
		return turnErrMsg{id: id, err: evt.Err}
	default:
		return turnDoneMsg{id: id}
	}
}

func startTurn(id int, sess *harness.Session) (*turnSession, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	replies := make(chan harness.Reply, 1)
	steers := &steerBox{}
	ch := sess.Run(ctx, turnDecider{replies}, steers.take)
	t := &turnSession{
		id:         id,
		cancel:     cancel,
		ch:         ch,
		reply:      replies,
		streaming:  false, // set true on first delta; false = Waiting chrome / settled md
		activeTool: -1,
		steers:     steers,
	}
	return t, waitTurn(t)
}

// live reports whether a turn*Msg still belongs to the active turn. Late events
// from a cancelled/replaced turn must not mutate state.
func (t *turn) live(id int) bool { return t.current != nil && t.current.id == id }

// start installs a freshly started agent loop as the active turn, allocating
// the id that turn*Msgs are tagged with.
func (t *turn) start(sess *harness.Session) tea.Cmd {
	t.nextID++
	cur, cmd := startTurn(t.nextID, sess)
	t.current = cur
	return cmd
}

// cancel tears down the active turn. Late events are dropped by turn id.
func (t *turn) cancel() {
	if t.current == nil {
		return
	}
	t.current.cancel()
	t.current = nil
}

// abortCompact cancels an in-flight compact job, if any.
func (t *turn) abortCompact() {
	if t.compactCancel == nil {
		return
	}
	t.compactCancel()
	t.compactCancel = nil
}
