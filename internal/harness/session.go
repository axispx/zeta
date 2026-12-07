package harness

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/codex"
	"github.com/axispx/zeta/internal/compact"
	"github.com/axispx/zeta/internal/config"
	"github.com/axispx/zeta/internal/image"
	"github.com/axispx/zeta/internal/memory"
	"github.com/axispx/zeta/internal/permission"
	"github.com/axispx/zeta/internal/prompt"
	"github.com/axispx/zeta/internal/session"
	"github.com/axispx/zeta/internal/todo"
	"github.com/axispx/zeta/internal/tools"
	"github.com/axispx/zeta/internal/workspace"
)

// Session is one conversation's harness state. It holds no UI state and no
// bubbletea import, so a TUI, a daemon, or a test can all drive the same
// Session.
type Session struct {
	WS            workspace.Context
	Cfg           config.Config
	Client        *ai.Client
	Usage         Usage
	Rules         *permission.Rules
	Grants        *permission.Session
	Todos         *todo.Store
	History       []ai.Message
	Log           *session.Session
	ContextTokens int64
	ContextMsgs   int
	Compacting    bool
	AuthRetrying  bool
	AuthRetried   bool
	TitlePending  bool
	Streamed      bool
	Effects       bool
	// HoldCompact turns off the loop's budget check for the rest of the turn.
	// Set when a mid-turn compaction freed nothing (it failed, or there was
	// nothing older to summarize), so the loop is not handed back every round to
	// try again. Cleared by BeginTurn.
	HoldCompact bool
	// Plan is the provider's subscription quota as last reported, for providers
	// that meter by ChatGPT-style plan windows. Live state, not session
	// history: it is not persisted, and a resumed session refills it from the
	// next response or /usage.
	Plan *codex.PlanUsage
}

// RefreshWorkspace re-reads the volatile workspace fields at a turn boundary:
// the git branch, which the agent changes itself by checking out. AGENTS.md is
// deliberately not reloaded — it heads the request prefix providers cache, so
// reloading it every turn would invalidate the transcript whenever the file
// changed, including when the agent edits it. That snapshot moves only at a
// session boundary; see ReloadAgents.
//
// Branch is safe to refresh per turn because it feeds the trailing environment
// block (prompt.Environment, appended by RequestMsgs after the history), not
// the prefix. Only the last message of the request moves, so the system prompt
// and durable history stay byte-identical and keep their cache hit.
func (s *Session) RefreshWorkspace() {
	s.WS.RefreshBranch()
}

// ReloadAgents re-reads AGENTS.md for the project-instructions half of the
// system prompt. Call only at a session boundary — /clear, /resume, compaction
// — never per turn. See workspace.Context.ReloadAgents for why: the file heads
// the cached request prefix, so reloading it mid-session would invalidate the
// transcript on every turn the agent touched it.
func (s *Session) ReloadAgents() {
	s.WS.ReloadAgents()
}

// ReloadMemory re-reads the project memory directory and index snapshot for
// this session, honoring Cfg.Memory.Enabled(). Call at session boundaries
// (/clear, /resume, compaction) or when the memory setting toggles — never per
// turn, for the same prompt-cache reason as ReloadAgents.
func (s *Session) ReloadMemory() {
	s.WS.ReloadMemory(s.Cfg.Memory.Enabled())
}

// MemoryStore returns the backing project memory store when project memory is
// enabled and the workspace is trusted, or nil otherwise.
func (s *Session) MemoryStore() *memory.Store {
	if !s.Cfg.Memory.Enabled() || s.WS.MemoryDir == "" {
		return nil
	}
	return memory.NewStore(s.WS.MemoryDir)
}

// RequestMsgs builds the next model request from this session's state.
func (s *Session) RequestMsgs() []ai.Message {
	return RequestMsgs(s.WS, s.History, s.Todos)
}

// Tools returns the tool set for the session.
func (s *Session) Tools() []tools.Tool {
	var sid string
	if s.Log != nil {
		sid = s.Log.ID
	}
	return TurnTools(s.Todos, s.MemoryStore(), sid)
}

// Gate reports whether the harness must decide before a tool runs, over this
// session's live rules and grants.
func (s *Session) Gate() func(name string, args json.RawMessage) bool {
	return Gate(s.Rules, s.Grants, s.WS.Abs)
}

// Persist appends one durable record to the on-disk log. No-op when the
// session has no log yet.
func (s *Session) Persist(rec session.Record) error {
	if s.Log == nil {
		return nil
	}
	return s.Log.Append(rec)
}

// CommitUserPrompt accepts a user turn into the session: it appends the turn to
// the API history and the durable log. Returns the persist error, if any.
func (s *Session) CommitUserPrompt(text string, imgs []image.Ref) error {
	s.History = append(s.History, ai.Message{Role: ai.RoleUser, Text: text, Images: imgs})
	return s.Persist(session.Record{Role: session.RoleUser, Text: text, Images: imgs})
}

// CommitAssistant records a completed assistant turn: it appends the message to
// the API history, banks the provider's token accounting, and persists the
// durable record. The measurement is taken against the history as it now stands
// — the provider billed this request for that history, and the completion
// tokens stand in for the assistant message they became, which was just
// appended — so the auto-compact budget check can use it instead of a chars/4
// guess. Returns the persist error, if any.
//
// Usage is attributed to the model that answered, not the currently active one:
// a /model switch mid-turn must not relabel the previous model's spend.
func (s *Session) CommitAssistant(m ai.Message, usage ai.Usage, plan *codex.PlanUsage) error {
	s.History = append(s.History, m)
	if plan != nil {
		s.Plan = plan
	}
	if n := usage.ContextTokens(); n > 0 {
		s.ContextTokens = n
		s.ContextMsgs = len(s.History)
	}
	s.Usage.Add(s.Cfg.ModelName(), usage)

	rec := RecordFromAPI(m)
	// Persisted next to the turn it belongs to, so /usage totals survive
	// /resume. Nil when the provider reported nothing.
	rec.Usage = UsageOrNil(usage)
	if rec.Usage != nil {
		rec.Model = s.Cfg.ModelName()
	}
	return s.Persist(rec)
}

// CommitTool records a finished tool call: the result joins the API history and
// the durable record carries the row fields the transcript needs. Returns the
// persist error, if any.
func (s *Session) CommitTool(m ai.Message, label, name, intent string, denied bool) error {
	s.History = append(s.History, m)
	return s.Persist(ToolRecord(m, label, name, intent, denied))
}

// PolicyDenyReason is the reason recorded when a policy rule rejects a call.
const PolicyDenyReason = "denied by permission policy"

// NeedsReasonReason tells the model how to retry a call that needs a stated
// reason (an outside read, an edit or a write) and gave none.
const NeedsReasonReason = `reads outside the workspace and every edit or write need a "reason" saying why; retry with one`

// AutoReply returns the reply the harness sends for a call it settles without
// the user, if any.
func AutoReply(kind WaitKind) (Reply, bool) {
	switch kind {
	case WaitAutoDeny:
		return DenyToolReason(PolicyDenyReason), true
	case WaitNeedsReason:
		return DenyToolReason(NeedsReasonReason), true
	}
	return Reply{}, false
}

// Run starts one turn's tool loop over this session's state. Composed here so
// every client runs the same wiring — this session's tools, root, gate, and
// request assembly — with d answering gated calls.
func (s *Session) Run(ctx context.Context, d Decider, steer func() []ai.Message) <-chan Event {
	cfg := Config{
		Client:  s.Client,
		Tools:   s.Tools(),
		Root:    s.WS.Abs,
		Decider: d,
		Gate:    s.Gate(),
		Steer:   steer,
	}
	if !s.HoldCompact {
		cfg.Budget = compact.Config{ContextWindow: s.Cfg.ContextWindow()}.Budget()
	}
	return cfg.Run(ctx, s.RequestMsgs())
}

// ResetContext drops the last provider measurement. Call whenever the request
// prefix changes (model or session switch): the measurement described a
// request this session will no longer send.
func (s *Session) ResetContext() {
	s.ContextTokens = 0
	s.ContextMsgs = 0
}

// Busy reports whether the session will not accept new input. turnActive is
// the caller's own turn, which the session does not track.
func (s *Session) Busy(turnActive bool) bool {
	return turnActive || s.Compacting || s.AuthRetrying
}

// Exclusive reports whether the in-flight job freezes the composer. An OAuth
// recover is busy but still accepts queued input.
func (s *Session) Exclusive() bool { return s.Compacting }

// BeginTurn resets the per-turn progress facts and the provider's per-turn
// routing state, which must not outlive the turn it was issued for.
func (s *Session) BeginTurn() {
	s.Streamed, s.Effects, s.HoldCompact = false, false, false
	if s.Client != nil {
		s.Client.NewTurn()
	}
}

// MarkStreamed records visible output from the current turn.
func (s *Session) MarkStreamed() { s.Streamed = true }

// MarkEffects records that a tool ran, or began running, this turn.
func (s *Session) MarkEffects() { s.Effects = true }

// CanReplay reports whether the current turn may be re-run. Output or a tool
// effect makes a replay unsafe: it would repeat the message, or worse, the
// side effect.
func (s *Session) CanReplay() bool { return !s.Streamed && !s.Effects }

// WantsTitle reports whether this session should ask for a generated name: it
// has a log, no name yet, and no request already in flight.
func (s *Session) WantsTitle() bool {
	return s.Log != nil && !s.TitlePending && s.Log.Name == ""
}

// ApplyTitle persists a generated session name. Blank names are a no-op.
func (s *Session) ApplyTitle(name string) error {
	if s.Log == nil || strings.TrimSpace(name) == "" {
		return nil
	}
	return s.Log.SetName(name)
}

// CompactConfig builds the compaction thresholds from this session's prompt
// overhead and active model context window.
func (s *Session) CompactConfig() compact.Config {
	overhead := compact.Estimate([]ai.Message{
		{Role: ai.RoleSystem, Text: prompt.System(s.WS)},
		{Role: ai.RoleDeveloper, Text: prompt.Environment(s.WS)},
	})
	return compact.Config{
		ContextWindow: s.Cfg.ContextWindow(),
		Overhead:      overhead + compact.DefaultToolsOverhead,
		// The provider's own count for the last request in this session, when
		// we have one, so the budget check is exact instead of chars/4.
		Measured:     int(s.ContextTokens),
		MeasuredMsgs: s.ContextMsgs,
	}
}

// CompactPrefix is the request head the summarizer must reuse. Same system
// prompt and tool definitions as a live turn, so the summarizer's request
// prefix is byte-identical to the conversation's and the provider serves the
// history it is summarizing from cache instead of charging full uncached input
// for it. A model change between the turn and the compaction would
// forfeit that, which is why compaction snapshots this at the turn boundary.
func (s *Session) CompactPrefix() compact.Prefix {
	return compact.Prefix{
		Messages: RequestPrefix(s.WS),
		Tools:    tools.Defs(s.Tools()),
	}
}

// ShouldAutoCompact reports whether the next turn should compact first.
func (s *Session) ShouldAutoCompact() bool {
	if s.Client == nil || len(s.History) == 0 {
		return false
	}
	c := s.CompactConfig()
	if c.ContextWindow <= 0 {
		return false
	}
	if s.Client.NativeCompaction() {
		// The provider compacts the whole history, so there is no head to find:
		// being over budget is enough.
		return compact.OverBudget(s.History, c)
	}
	return compact.Needed(s.History, c)
}

// NativeModel is the model whose provider checkpoints this session can use, or
// "" when the active provider has none.
func (s *Session) NativeModel() string {
	if s.Client != nil && s.Client.NativeCompaction() {
		return s.Client.Model()
	}
	return ""
}

// ReconcileCompaction replaces history that holds a provider checkpoint the
// active model cannot use. Call it after the client changes.
//
// A checkpoint is opaque and tied to the model that made it, so nothing can
// translate it. The durable log still has every record, though, so the history
// is rebuilt from it with that checkpoint skipped: the covered turns come back
// raw, and the normal budget check compacts them again if they do not fit.
func (s *Session) ReconcileCompaction() {
	native := s.NativeModel()
	if !holdsForeignCompaction(s.History, native) {
		return
	}
	if s.Log != nil && s.Log.Persisted() {
		if _, recs, err := session.OpenID(s.Log.Cwd, s.Log.ID); err == nil {
			s.History = compact.RebuildAPIHistory(recs, native)
			return
		}
	}
	// No log to rebuild from: the checkpoint is unusable, so drop it and keep
	// the user messages that rode alongside it.
	kept := s.History[:0:0]
	for _, m := range s.History {
		if m.Role != ai.RoleCompaction {
			kept = append(kept, m)
		}
	}
	s.History = kept
}

func holdsForeignCompaction(history []ai.Message, model string) bool {
	for _, m := range history {
		if m.Role == ai.RoleCompaction && (m.Compaction == nil || m.Compaction.Model != model) {
			return true
		}
	}
	return false
}
