package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/codex"
	"github.com/axispx/zeta/internal/compact"
	"github.com/axispx/zeta/internal/tools"
)

// EventKind identifies a turn event.
type EventKind int

const (
	// KindDelta is streamed assistant text.
	KindDelta EventKind = iota
	// KindToolStart is a tool call beginning (Text=label, Name=tool).
	// Path/Detail carry an optional preview for the shell. When Gate asks
	// for a decision, the loop waits on Decide before running the tool.
	// Args is the raw tool JSON (used by interactive tools like ask_user).
	KindToolStart
	// KindToolOut is live tool output so far (Text=snapshot, Name=tool). May be dropped if the UI is behind.
	KindToolOut
	// KindTool is a finished tool call; Message is the tool result for the API transcript.
	// Denied is set when the call was rejected (permission deny or cancel).
	KindTool
	// KindAssistant is a completed assistant message (may include tool calls).
	KindAssistant
	// KindDone means the turn finished successfully.
	KindDone
	// KindErr means the turn failed.
	KindErr
	// KindReasoning is streamed reasoning / thinking tokens (UI only; not answer text).
	KindReasoning
	// KindSteer is a user message the loop took in mid-turn (Message). The
	// caller records it; the loop has already added it to the request.
	KindSteer
	// KindCompact means the loop stopped at a tool boundary because the next
	// request would not fit the window. The turn is unfinished: the caller
	// compacts the history it has recorded so far and runs the loop again.
	KindCompact
)

// eventBuffer absorbs bursts of KindToolOut without stalling tool I/O.
const eventBuffer = 32

// Event is one item from a tool-using completion turn.
type Event struct {
	Kind    EventKind
	Text    string     // delta text, tool UI label, or KindToolOut snapshot
	Name    string     // tool name for KindToolStart / KindToolOut / KindTool
	Message ai.Message // set for KindAssistant / KindTool
	Usage   ai.Usage   // set for KindAssistant when the provider reports usage
	// Plan is the provider's subscription quota for the account, set for
	// KindAssistant when it meters by plan rather than per token.
	Plan   *codex.PlanUsage
	Err    error
	Path   string          // KindToolStart: workspace path when relevant
	Detail string          // KindToolStart: side-effect preview (diff); empty when unused
	Intent string          // KindToolStart / KindTool: model's description or reason for the call
	Args   json.RawMessage // KindToolStart: raw tool arguments
	Gated  bool            // KindToolStart: loop evaluated Gate=true and is awaiting Decider
	Denied bool            // KindTool: rejected by harness deny or cancel
}

// ReplyKind is an explicit harness decision after a gated KindToolStart.
type ReplyKind int

const (
	// ReplyRun allows the tool and executes Tool.Run (zero value; skip-wait default).
	ReplyRun ReplyKind = iota
	// ReplyDeny rejects without running.
	ReplyDeny
	// ReplyInject skips Tool.Run and uses Result as the tool output (ask_user answers).
	ReplyInject
)

// Reply is one harness decision after a gated KindToolStart.
type Reply struct {
	Kind   ReplyKind
	Result string // only for ReplyInject
	Reason string // only for ReplyDeny; shown in the tool result
}

// RunTool allows the tool to execute normally.
func RunTool() Reply { return Reply{Kind: ReplyRun} }

// DenyTool rejects the tool call.
func DenyTool() Reply { return DenyToolReason("the user denied this call") }

// DenyToolReason rejects the tool call with a harness-supplied reason. The
// reason reaches the model as "rejected: <reason>".
func DenyToolReason(reason string) Reply {
	return Reply{Kind: ReplyDeny, Reason: reason}
}

// InjectResult supplies tool output without calling Tool.Run.
func InjectResult(result string) Reply {
	return Reply{Kind: ReplyInject, Result: result}
}

// Request is one gated tool call the loop is waiting on.
type Request struct {
	Name   string
	Args   json.RawMessage
	Label  string
	Path   string
	Detail string
}

// Decider answers gated tool calls. It is the shell's plug-in point — internal/tui
// implements it — so it stays an interface even though the loop could call the
// runtime directly. Decide may block a long time — an approval can arrive from
// another device — and must respect ctx.
type Decider interface {
	Decide(ctx context.Context, req Request) (Reply, error)
}

// Config runs a streaming completion with a tool loop.
type Config struct {
	Client *ai.Client
	Tools  []tools.Tool
	Root   string
	// Decider answers gated tool calls. Nil skips waiting.
	Decider Decider
	// Gate reports whether the harness must decide before this tool runs.
	// Nil means never wait. Ignored when Decider is nil.
	Gate func(name string, args json.RawMessage) bool
	// Steer, when set, is polled between completions. Messages it returns are
	// added to the request as user turns and the loop keeps going, even when
	// the model had no tool calls left to make.
	Steer func() []ai.Message
	// Budget is how many tokens a request may carry. When the next one would
	// exceed it, the loop ends with KindCompact instead of sending it. Zero
	// disables the check. See compact.Config.Budget.
	Budget int
	// streamFn replaces Client.Stream when set (tests).
	streamFn func(context.Context, []ai.Message, []ai.Tool) <-chan ai.Event
}

// Run executes completions and tools until the model stops calling tools
// or ctx is cancelled. history is the durable API transcript
// (user/assistant/tool only); system/developer must already be prepended by the caller.
func (c Config) Run(ctx context.Context, history []ai.Message) <-chan Event {
	out := make(chan Event, eventBuffer)
	go func() {
		defer close(out)
		c.run(ctx, history, out)
	}()
	return out
}

func (c Config) run(ctx context.Context, history []ai.Message, out chan<- Event) {
	defs := tools.Defs(c.Tools)
	// The provider's count for the latest request, and where in history it
	// stops: everything after mark is what the next request adds.
	var measured int64
	mark := 0

	for turn := 0; ; turn++ {
		if ctx.Err() != nil {
			out <- Event{Kind: KindDone}
			return
		}
		// Not before the first request: submit already ran the budget check, and
		// stopping here would hand back a loop that has done nothing.
		if turn > 0 && c.overBudget(history, measured, mark) {
			out <- Event{Kind: KindCompact}
			return
		}

		asst, usage, plan, ok := c.streamOnce(ctx, history, defs, out)
		if !ok {
			return
		}
		history = append(history, asst)
		measured, mark = usage.ContextTokens(), len(history)
		out <- Event{Kind: KindAssistant, Message: asst, Usage: usage, Plan: plan}

		if len(asst.ToolCalls) == 0 {
			var more bool
			if history, more = c.takeSteers(ctx, history, out); !more {
				out <- Event{Kind: KindDone}
				return
			}
			continue
		}
		for _, call := range asst.ToolCalls {
			if ctx.Err() != nil {
				out <- Event{Kind: KindDone}
				return
			}
			label, intent, result, denied := c.execTool(ctx, call, out)
			history = append(history, result)
			out <- Event{Kind: KindTool, Text: label, Name: call.Name, Intent: intent, Message: result, Denied: denied}
		}
		history, _ = c.takeSteers(ctx, history, out)
	}
}

// overBudget reports whether the next request would exceed Budget. A provider
// count for the last request is exact for history[:mark] — it covers the whole
// envelope, so nothing is added to it — and only what came after is estimated.
// Without one, the whole request is estimated.
func (c Config) overBudget(history []ai.Message, measured int64, mark int) bool {
	if c.Budget <= 0 {
		return false
	}
	if measured > 0 && mark <= len(history) {
		return int(measured)+compact.Estimate(history[mark:]) > c.Budget
	}
	return compact.DefaultToolsOverhead+compact.Estimate(history) > c.Budget
}

// takeSteers appends any waiting steer messages to the request and reports
// whether there were any.
func (c Config) takeSteers(ctx context.Context, history []ai.Message, out chan<- Event) ([]ai.Message, bool) {
	if c.Steer == nil || ctx.Err() != nil {
		return history, false
	}
	msgs := c.Steer()
	for _, m := range msgs {
		history = append(history, m)
		out <- Event{Kind: KindSteer, Message: m}
	}
	return history, len(msgs) > 0
}

func (c Config) stream(ctx context.Context, history []ai.Message, defs []ai.Tool) <-chan ai.Event {
	if c.streamFn != nil {
		return c.streamFn(ctx, history, defs)
	}
	return c.Client.Stream(ctx, history, defs)
}

func (c Config) streamOnce(ctx context.Context, history []ai.Message, defs []ai.Tool, out chan<- Event) (ai.Message, ai.Usage, *codex.PlanUsage, bool) {
	ch := c.stream(ctx, history, defs)
	var asst ai.Message
	var usage ai.Usage
	var plan *codex.PlanUsage
	for evt := range ch {
		switch evt.Type {
		case ai.EventDelta:
			if evt.Text != "" {
				out <- Event{Kind: KindDelta, Text: evt.Text}
			}
		case ai.EventReasoning:
			if evt.Text != "" {
				out <- Event{Kind: KindReasoning, Text: evt.Text}
			}
		case ai.EventDone:
			asst = evt.Message
			usage = evt.Usage
			plan = evt.Plan
			if asst.Role == "" {
				asst.Role = ai.RoleAssistant
			}
		case ai.EventErr:
			if ctx.Err() != nil {
				out <- Event{Kind: KindDone}
				return ai.Message{}, ai.Usage{}, nil, false
			}
			out <- Event{Kind: KindErr, Err: evt.Err}
			return ai.Message{}, ai.Usage{}, nil, false
		}
	}
	// Cancelled with empty accumulator.
	if asst.Role == "" && asst.Text == "" && len(asst.ToolCalls) == 0 {
		out <- Event{Kind: KindDone}
		return ai.Message{}, ai.Usage{}, nil, false
	}
	return asst, usage, plan, true
}

func (c Config) execTool(ctx context.Context, call ai.ToolCall, ev chan<- Event) (label, intent string, result ai.Message, denied bool) {
	args := json.RawMessage(call.Arguments)
	label = toolLabel(c.Tools, c.Root, call.Name, args)
	intent = tools.ArgIntent(call.Name, args)

	req := Request{
		Name:   call.Name,
		Args:   args,
		Label:  label,
		Path:   tools.ArgPath(args),
		Detail: tools.Preview(c.Tools, call.Name, c.Root, args),
	}
	gated := c.Decider != nil && c.Gate != nil && c.Gate(req.Name, req.Args)
	ev <- Event{
		Kind:   KindToolStart,
		Text:   req.Label,
		Name:   req.Name,
		Path:   req.Path,
		Detail: req.Detail,
		Intent: intent,
		Args:   req.Args,
		Gated:  gated,
	}
	reply, err := c.awaitReply(ctx, req, gated)
	if err != nil {
		return label, intent, denialResult(call, denyReason(reply, err)), true
	}

	var res tools.Result
	if reply.Kind == ReplyInject {
		res.Text = reply.Result
	} else {
		ctx = tools.WithProgress(ctx, func(s string) {
			emitToolOut(ev, call.Name, s)
		})
		if !json.Valid(args) {
			res.Text = "error: invalid JSON arguments"
		} else {
			res = tools.RunResult(ctx, c.Tools, c.Root, call.Name, args)
		}
	}
	return label, intent, ai.Message{
		Role:       ai.RoleTool,
		Text:       res.Text,
		Images:     res.Images,
		ToolCallID: call.ID,
	}, false
}

// awaitReply waits for a harness decision when gated is true.
// Ungated calls skip the wait (ReplyRun → execute tool). ReplyDeny / cancel reject.
func (c Config) awaitReply(ctx context.Context, req Request, gated bool) (Reply, error) {
	if !gated {
		return RunTool(), nil
	}
	r, err := c.Decider.Decide(ctx, req)
	switch {
	case err != nil && ctx.Err() != nil:
		return Reply{}, errCancelled
	case err != nil:
		return Reply{}, err
	case r.Kind == ReplyDeny:
		return r, errUserDenied
	default:
		return r, nil
	}
}

// denyReason prefers the harness-supplied deny reason, falling back to the
// await error (cancel, or a bare ReplyDeny with no reason).
func denyReason(r Reply, err error) string {
	if r.Kind == ReplyDeny && r.Reason != "" {
		return r.Reason
	}
	return err.Error()
}

var (
	errUserDenied = errors.New("the user denied this call")
	errCancelled  = errors.New("cancelled")
)

func toolLabel(ts []tools.Tool, root, name string, args json.RawMessage) string {
	t, ok := tools.ByName(ts, name)
	if !ok {
		return name
	}
	label := t.Summary(args)
	if name == tools.Edit || name == tools.Write {
		// Summary is "<verb> <path>"; show the path relative to the workspace.
		if verb, path, found := strings.Cut(label, " "); found {
			label = verb + " " + tools.DisplayTarget(root, path)
		}
	}
	return label
}

func denialResult(call ai.ToolCall, reason string) ai.Message {
	return ai.Message{
		Role:       ai.RoleTool,
		Text:       fmt.Sprintf("rejected: %s", reason),
		ToolCallID: call.ID,
	}
}

// emitToolOut sends live output without blocking the tool when the UI is behind.
// KindTool always carries the final snapshot.
func emitToolOut(ev chan<- Event, name, s string) {
	evt := Event{Kind: KindToolOut, Text: s, Name: name}
	select {
	case ev <- evt:
	default:
	}
}
