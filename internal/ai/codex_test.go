package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/axispx/zeta/internal/codex"
	"github.com/axispx/zeta/internal/config"
)

// codexTestProvider is a Codex-backed provider with OAuth credentials.
func codexTestProvider(baseURL string) config.Provider {
	return config.Provider{
		BaseURL: baseURL,
		OAuth: &config.OAuthCredential{
			AccessToken:  "token-1",
			RefreshToken: "refresh-1",
			AccountID:    "acct-1",
		},
		Models: map[string]config.ModelDef{"gpt-5.5": {ContextWindow: 272000}},
	}
}

// sse writes one server-sent event frame.
func sse(w http.ResponseWriter, payload string) {
	fmt.Fprintf(w, "event: x\ndata: %s\n\n", payload)
}

// codexClientFor builds a Responses client for base. Tests reach past New's
// base-URL dispatch, which TestNewTransport covers on its own.
func codexClientFor(base string) *Client {
	return &Client{api: newCodexClient(codexTestProvider(base)), model: "gpt-5.5"}
}

func TestCodexRequestShape(t *testing.T) {
	t.Parallel()
	msgs := []Message{
		{Role: RoleSystem, Text: "you are zeta"},
		{Role: RoleDeveloper, Text: "build mode"},
		{Role: RoleUser, Text: "hi"},
		{Role: RoleAssistant, Text: "let me look", ToolCalls: []ToolCall{
			{ID: "call_1", Name: "read", Arguments: `{"path":"a.go"}`},
			// An empty arguments object must survive as "{}", not be omitted.
			{ID: "call_2", Name: "todo", Arguments: ""},
		}},
		{Role: RoleTool, Text: "contents", ToolCallID: "call_1"},
		// A tool that printed nothing must still send "output":"" — the API
		// rejects a function_call_output without the field.
		{Role: RoleTool, Text: "", ToolCallID: "call_2"},
	}
	tools := []Tool{{Name: "read", Description: "read a file", Parameters: map[string]any{
		"type":       "object",
		"properties": map[string]any{"path": map[string]any{"type": "string"}},
	}}}

	c := newCodexClient(codexTestProvider("https://chatgpt.com/backend-api/codex"))
	req, err := c.requestBody("gpt-5.5", "high", msgs, tools, true)
	if err != nil {
		t.Fatal(err)
	}
	if req.Instructions != "you are zeta\n\nbuild mode" {
		t.Fatalf("instructions = %q", req.Instructions)
	}
	if req.Store || !req.Stream || req.ToolChoice != "auto" {
		t.Fatalf("request = %#v", req)
	}
	if req.Reasoning == nil || req.Reasoning.Effort != "high" || req.Reasoning.Summary != "auto" {
		t.Fatalf("reasoning = %#v", req.Reasoning)
	}
	// Raw JSON keeps the pointer-encoded arguments and the item order.
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, want := range []string{
		`"type":"function_call"`, `"call_id":"call_1"`, `"arguments":"{\"path\":\"a.go\"}"`,
		`"arguments":""`, `"type":"function_call_output"`, `"output":"contents"`, `"call_id":"call_2","output":""`,
		`"type":"input_text"`, `"output_text"`, `"store":false`, `"stream":true`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s:\n%s", want, body)
		}
	}
	// System/developer must not also appear as input items.
	if strings.Contains(body, `"role":"system"`) || strings.Contains(body, `"role":"developer"`) {
		t.Fatalf("system/developer belong in instructions:\n%s", body)
	}
}

// A non-streaming request sends the conversation's tools with tool_choice none
// and no reasoning summary, matching the Chat Completions summarizer.
func TestCodexRequestBody(t *testing.T) {
	t.Parallel()
	c := newCodexClient(codexTestProvider("https://chatgpt.com/backend-api/codex"))
	tools := []Tool{{Name: "read"}}
	req, err := c.requestBody("m", "", []Message{{Role: RoleUser, Text: "hi"}}, tools, false)
	if err != nil {
		t.Fatal(err)
	}
	if req.Stream || req.ToolChoice != "none" {
		t.Fatalf("request = %#v", req)
	}
	if req.Reasoning == nil || req.Reasoning.Summary != "" || req.Reasoning.Effort != "" {
		t.Fatalf("reasoning = %#v", req.Reasoning)
	}
	// A tool-less streaming request omits tool_choice entirely.
	req, err = c.requestBody("m", "", []Message{{Role: RoleUser, Text: "hi"}}, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if req.ToolChoice != "" || len(req.Tools) != 0 {
		t.Fatalf("request = %#v", req)
	}

	if _, err := c.requestBody("m", "", []Message{{Role: "bogus"}}, nil, true); err == nil {
		t.Fatal("expected unknown-role error")
	}
}

func TestCodexInputImages(t *testing.T) {
	t.Parallel()
	msgs := []Message{{Role: RoleUser, Images: []Image{{URL: "data:image/png;base64,AAA"}}}}
	_, input, err := codexInput(msgs)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"type":"input_image"`) {
		t.Fatalf("images must map to input_image: %s", raw)
	}
}

// streamCodex runs one streaming turn against a handler and returns the events.
func streamCodex(t *testing.T, handler http.HandlerFunc, msgs []Message, tools []Tool) []Event {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	var out []Event
	for evt := range codexClientFor(srv.URL).Stream(context.Background(), msgs, tools) {
		out = append(out, evt)
	}
	return out
}

func TestCodexStreamTextAndToolCalls(t *testing.T) {
	var gotPath, gotAuth, gotAccount, gotOriginator string
	events := streamCodex(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccount = r.Header.Get("chatgpt-account-id")
		gotOriginator = r.Header.Get("originator")
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("x-codex-primary-used-percent", "42.5")
		w.Header().Set("x-codex-primary-window-minutes", "300")
		w.Header().Set("x-codex-primary-reset-at", "1704069000")
		w.Header().Set("x-codex-secondary-used-percent", "10")
		w.Header().Set("x-codex-secondary-window-minutes", "10080")
		sse(w, `{"type":"response.output_text.delta","delta":"hel"}`)
		sse(w, `{"type":"response.output_text.delta","delta":"lo"}`)
		sse(w, `{"type":"response.reasoning_summary_text.delta","delta":"thinking"}`)
		// Unknown event types must be ignored, not fatal.
		sse(w, `{"type":"response.some_future_event","delta":"ignored"}`)
		sse(w, `{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":"{\"path\":\"a\"}"}}`)
		// Non-function items (messages, reasoning) are not tool calls.
		sse(w, `{"type":"response.output_item.done","item":{"type":"message","id":"msg_1"}}`)
		sse(w, `{"type":"response.completed","response":{"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":80}}}}`)
	}, []Message{{Role: RoleUser, Text: "hi"}}, nil)

	var text, reasoning string
	var done *Event
	for i := range events {
		switch events[i].Type {
		case EventDelta:
			text += events[i].Text
		case EventReasoning:
			reasoning += events[i].Text
		case EventDone:
			done = &events[i]
		case EventErr:
			t.Fatalf("unexpected error: %v", events[i].Err)
		}
	}
	if text != "hello" || reasoning != "thinking" {
		t.Fatalf("text=%q reasoning=%q", text, reasoning)
	}
	if gotPath != codex.ResponsesPath || gotAuth != "Bearer token-1" || gotAccount != "acct-1" || gotOriginator == "" {
		t.Fatalf("path=%q auth=%q account=%q originator=%q", gotPath, gotAuth, gotAccount, gotOriginator)
	}
	if done == nil {
		t.Fatal("no done event")
	}
	if done.Message.Text != "hello" || len(done.Message.ToolCalls) != 1 {
		t.Fatalf("message = %#v", done.Message)
	}
	if tc := done.Message.ToolCalls[0]; tc.ID != "call_1" || tc.Name != "read" || tc.Arguments != `{"path":"a"}` {
		t.Fatalf("tool call = %#v", tc)
	}
	if done.Usage != (Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, CachedTokens: 80, CacheReported: true}) {
		t.Fatalf("usage = %#v", done.Usage)
	}
	// The quota rides the same response as the completion.
	plan := done.Plan
	if plan.Empty() || plan.Primary == nil || plan.Primary.UsedPercent != 42.5 {
		t.Fatalf("plan = %#v", plan)
	}
	if plan.Primary.WindowMinutes != 300 || plan.Primary.ResetsAt != 1704069000 {
		t.Fatalf("primary window = %#v", plan.Primary)
	}
	if plan.Secondary == nil || plan.Secondary.WindowMinutes != 10080 {
		t.Fatalf("secondary window = %#v", plan.Secondary)
	}
}

func TestCodexStreamErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		status  int
		body    string
		wantSub string
		auth    bool
	}{
		{"unauthorized", http.StatusUnauthorized, `{"error":"bad token"}`, "status 401", true},
		{"forbidden", http.StatusForbidden, `{"error":"no plan"}`, "no plan", false},
		{"empty body", http.StatusBadGateway, "", "status 502", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			events := streamCodex(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}, []Message{{Role: RoleUser, Text: "hi"}}, nil)
			if len(events) != 1 || events[0].Type != EventErr {
				t.Fatalf("events = %#v", events)
			}
			err := events[0].Err
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want %q", err, tc.wantSub)
			}
			// A 401 must stay recoverable by the OAuth retry path.
			if got := errors.Is(err, ErrAuth); got != tc.auth {
				t.Fatalf("ErrAuth = %v, want %v (%v)", got, tc.auth, err)
			}
		})
	}
}

func TestCodexStreamFailureEvents(t *testing.T) {
	t.Parallel()
	// response.failed carries the error under response.error.
	events := streamCodex(t, func(w http.ResponseWriter, _ *http.Request) {
		sse(w, `{"type":"response.failed","response":{"error":{"code":"usage_limit_reached","message":"quota spent"}}}`)
	}, []Message{{Role: RoleUser, Text: "hi"}}, nil)
	if len(events) != 1 || events[0].Type != EventErr {
		t.Fatalf("events = %#v", events)
	}
	if !strings.Contains(events[0].Err.Error(), "usage_limit_reached") {
		t.Fatalf("err = %v", events[0].Err)
	}

	// A bare error event reports its own error object.
	events = streamCodex(t, func(w http.ResponseWriter, _ *http.Request) {
		sse(w, `{"type":"error","error":{"message":"boom"}}`)
	}, []Message{{Role: RoleUser, Text: "hi"}}, nil)
	if len(events) != 1 || events[0].Type != EventErr || !strings.Contains(events[0].Err.Error(), "boom") {
		t.Fatalf("events = %#v", events)
	}
}

func TestCodexStreamMalformedFrame(t *testing.T) {
	t.Parallel()
	// A frame zeta cannot parse is skipped; the rest of the turn still lands.
	events := streamCodex(t, func(w http.ResponseWriter, _ *http.Request) {
		sse(w, `{not json`)
		sse(w, `{"type":"response.output_text.delta","delta":"ok"}`)
		sse(w, `{"type":"response.completed","response":{}}`)
	}, []Message{{Role: RoleUser, Text: "hi"}}, nil)
	if len(events) != 2 || events[0].Type != EventDelta || events[0].Text != "ok" || events[1].Type != EventDone {
		t.Fatalf("events = %#v", events)
	}
}

func TestCodexStreamCancelled(t *testing.T) {
	t.Parallel()
	// The handler holds the response open like a slow turn would. It must not
	// outlive the test: srv.Close waits for handlers, and the request context
	// alone is not a reliable signal that the client went away.
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		sse(w, `{"type":"response.output_text.delta","delta":"partial"}`)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())
	ch := codexClientFor(srv.URL).Stream(ctx, []Message{{Role: RoleUser, Text: "hi"}}, nil)
	<-ch // first delta
	cancel()
	// The stream must terminate (with Done, not Err) rather than hang.
	for evt := range ch {
		if evt.Type == EventErr {
			t.Fatalf("cancellation must not surface an error: %v", evt.Err)
		}
	}
}

// The quota rides the streaming response's headers. The transport must not
// fetch anything itself: a slow usage endpoint would otherwise delay the first
// token. /usage reads the fallback endpoint on demand instead.
func TestCodexNoPlanFetchDuringStream(t *testing.T) {
	t.Parallel()
	var paths []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "text/event-stream")
		sse(w, `{"type":"response.completed","response":{}}`)
	})

	events := streamCodex(t, handler, []Message{{Role: RoleUser, Text: "hi"}}, nil)
	done := events[len(events)-1]
	if done.Type != EventDone {
		t.Fatalf("events = %#v", events)
	}
	if done.Plan != nil {
		t.Fatalf("no headers means no quota on the response: %#v", done.Plan)
	}
	if len(paths) != 1 || paths[0] != codex.ResponsesPath {
		t.Fatalf("stream must make exactly one request, got %v", paths)
	}
}

func TestCodexComplete(t *testing.T) {
	t.Parallel()
	var gotStream bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotStream = body.Stream
		_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"a \"}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"title\"}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{}}\n\n"))
	}))
	t.Cleanup(srv.Close)

	c := codexClientFor(srv.URL)
	got, err := c.Complete(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil, 32)
	if err != nil {
		t.Fatal(err)
	}
	if got != "a title" {
		t.Fatalf("completion = %q", got)
	}
	if !gotStream {
		t.Fatal("the backend rejects stream:false, so Complete must request a stream")
	}

	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("data: {\"type\":\"error\",\"error\":{\"message\":\"nope\"}}\n\n"))
	}))
	t.Cleanup(srvErr.Close)
	c = codexClientFor(srvErr.URL)
	if _, err := c.Complete(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil, 32); err == nil {
		t.Fatal("expected error body to surface")
	}

	c = codexClientFor("http://127.0.0.1:1")
	if _, err := c.Complete(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil, 32); err == nil {
		t.Fatal("expected transport error")
	}
}

// New must route the Codex backend to the Responses transport and everything
// else to Chat Completions.
func TestNewTransport(t *testing.T) {
	t.Parallel()
	codexProvider := codexTestProvider("https://chatgpt.com/backend-api/codex")
	if _, ok := New(codexProvider, "gpt-5.5").api.(*codexClient); !ok {
		t.Fatal("codex backend must use the Responses transport")
	}
	// A platform API-key endpoint is Chat Completions, even on the same host.
	apiProvider := config.Provider{
		BaseURL: "https://api.openai.com/v1",
		APIKey:  "sk-x",
		Models:  map[string]config.ModelDef{"gpt-5.5": {ContextWindow: 272000}},
	}
	if _, ok := New(apiProvider, "gpt-5.5").api.(*chatClient); !ok {
		t.Fatal("api.openai.com must stay on Chat Completions")
	}
}

func TestSSEFrames(t *testing.T) {
	t.Parallel()
	body := strings.Join([]string{
		": keep-alive",
		"event: response.output_text.delta",
		"data: {\"a\":1}",
		"",
		"data: line one",
		"data: line two",
		"",
		"data: no trailing blank line",
	}, "\n")
	f := newSSEFrames(strings.NewReader(body))
	want := []string{`{"a":1}`, "line oneline two", "no trailing blank line"}
	for i, w := range want {
		got, ok, err := f.next()
		if err != nil || !ok {
			t.Fatalf("frame %d: ok=%v err=%v", i, ok, err)
		}
		if string(got) != w {
			t.Fatalf("frame %d = %q, want %q", i, got, w)
		}
	}
	if _, ok, err := f.next(); ok || err != nil {
		t.Fatalf("expected clean EOF, got ok=%v err=%v", ok, err)
	}
}

// dropConn closes the connection without answering, the way a dead socket
// looks to the client.
func dropConn(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	_ = conn.Close()
}

// A connection that dies before any response is resent; the caller sees only
// the eventual success.
func TestCodexResendsDroppedConnection(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) <= codexSendRetries {
			dropConn(t, w)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		sse(w, `{"type":"response.output_text.delta","delta":"ok"}`)
		sse(w, `{"type":"response.completed","response":{}}`)
	}))
	t.Cleanup(srv.Close)

	cc := newCodexClient(codexTestProvider(srv.URL))
	cc.backoff = time.Millisecond
	c := &Client{api: cc, model: "gpt-5.5"}
	var text strings.Builder
	for ev := range c.Stream(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil) {
		switch ev.Type {
		case EventErr:
			t.Fatalf("unexpected error: %v", ev.Err)
		case EventDelta:
			text.WriteString(ev.Text)
		}
	}
	if text.String() != "ok" {
		t.Fatalf("text = %q", text.String())
	}
	if got := calls.Load(); got != codexSendRetries+1 {
		t.Fatalf("calls = %d, want %d", got, codexSendRetries+1)
	}
}

// Retries are bounded, and an HTTP error status is never resent.
func TestCodexResendLimits(t *testing.T) {
	t.Parallel()
	var drops, rejects atomic.Int32
	dropper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		drops.Add(1)
		dropConn(t, w)
	}))
	t.Cleanup(dropper.Close)
	rejecter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rejects.Add(1)
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	t.Cleanup(rejecter.Close)

	for _, srv := range []*httptest.Server{dropper, rejecter} {
		cc := newCodexClient(codexTestProvider(srv.URL))
		cc.backoff = time.Millisecond
		c := &Client{api: cc, model: "gpt-5.5"}
		if _, err := c.Complete(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil, 32); err == nil {
			t.Fatal("expected error")
		}
	}
	if got := drops.Load(); got != codexSendRetries+1 {
		t.Fatalf("dropped attempts = %d, want %d", got, codexSendRetries+1)
	}
	if got := rejects.Load(); got != 1 {
		t.Fatalf("rejected attempts = %d, want 1", got)
	}
}

func TestTransientNetErr(t *testing.T) {
	t.Parallel()
	wrap := func(err error) error {
		return &url.Error{Op: "Post", URL: "https://x", Err: &net.OpError{Op: "read", Err: os.NewSyscallError("read", err)}}
	}
	for _, err := range []error{syscall.ETIMEDOUT, syscall.ECONNRESET, syscall.EPIPE} {
		if !transientNetErr(wrap(err)) {
			t.Errorf("%v should be transient", err)
		}
	}
	for _, err := range []error{syscall.ECONNREFUSED, context.Canceled, context.DeadlineExceeded} {
		if transientNetErr(wrap(err)) {
			t.Errorf("%v should not be transient", err)
		}
	}
	if !transientNetErr(fmt.Errorf("Post: %w", io.EOF)) {
		t.Error("EOF should be transient")
	}
}

// Fast mode rides every request as service_tier, and is absent otherwise.
func TestCodexRequestServiceTier(t *testing.T) {
	t.Parallel()
	c := newCodexClient(codexTestProvider("https://chatgpt.com/backend-api/codex"))
	msgs := []Message{{Role: RoleUser, Text: "hi"}}
	req, err := c.requestBody("m", "", msgs, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := json.Marshal(req); strings.Contains(string(body), "service_tier") {
		t.Fatalf("default request carries a tier: %s", body)
	}
	c.serviceTier = "priority"
	for _, stream := range []bool{true, false} {
		req, err := c.requestBody("m", "", msgs, nil, stream)
		if err != nil {
			t.Fatal(err)
		}
		if body, _ := json.Marshal(req); !strings.Contains(string(body), `"service_tier":"priority"`) {
			t.Fatalf("stream=%v request missing tier: %s", stream, body)
		}
	}
}

// A native compaction is a live-shaped request plus a trailing
// compaction_trigger item; the reply's compaction item is the checkpoint.
func TestCodexCompactNative(t *testing.T) {
	t.Parallel()
	var body struct {
		Model        string           `json:"model"`
		Instructions string           `json:"instructions"`
		Input        []map[string]any `json:"input"`
		Tools        []map[string]any `json:"tools"`
		ToolChoice   string           `json:"tool_choice"`
		Stream       bool             `json:"stream"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		sse(w, `{"type":"response.output_item.done","item":{"type":"message","role":"assistant"}}`)
		sse(w, `{"type":"response.output_item.done","item":{"type":"compaction","id":"cmp_1","encrypted_content":"ENC-1"}}`)
		sse(w, `{"type":"response.completed","response":{"usage":{"input_tokens":900,"output_tokens":40,"total_tokens":940}}}`)
	}))
	t.Cleanup(srv.Close)

	c := codexClientFor(srv.URL)
	if !c.NativeCompaction() {
		t.Fatal("a Codex client must report native compaction")
	}
	msgs := []Message{
		{Role: RoleSystem, Text: "sys"},
		{Role: RoleUser, Text: "hi"},
		{Role: RoleAssistant, Text: "hello"},
	}
	tools := []Tool{{Name: "read", Description: "read a file"}}
	got, usage, err := c.CompactNative(context.Background(), msgs, tools)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "ENC-1" || got.Model != "gpt-5.5" {
		t.Fatalf("compaction = %+v", got)
	}
	if usage.TotalTokens != 940 {
		t.Fatalf("usage = %+v", usage)
	}
	if !body.Stream || body.Instructions != "sys" || len(body.Tools) != 1 || body.ToolChoice != "auto" {
		t.Fatalf("request is not live-shaped: %+v", body)
	}
	if n := len(body.Input); n != 3 || body.Input[n-1]["type"] != "compaction_trigger" {
		t.Fatalf("input = %v, want history then compaction_trigger", body.Input)
	}
}

func TestCodexCompactNativeNoItem(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sse(w, `{"type":"response.completed","response":{}}`)
	}))
	t.Cleanup(srv.Close)
	_, _, err := codexClientFor(srv.URL).CompactNative(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "no compaction item") {
		t.Fatalf("err = %v", err)
	}
}

// A checkpoint goes back verbatim to the model that made it, and to no other:
// the backend rejects a foreign one.
func TestCodexInputCompaction(t *testing.T) {
	t.Parallel()
	c := newCodexClient(codexTestProvider("http://x"))
	msgs := []Message{
		{Role: RoleUser, Text: "keep me"},
		{Role: RoleCompaction, Compaction: &Compaction{Content: "ENC-A", Model: "gpt-5.5"}},
		{Role: RoleCompaction, Compaction: &Compaction{Content: "ENC-B", Model: "other-model"}},
		{Role: RoleUser, Text: "next"},
	}
	req, err := c.requestBody("gpt-5.5", "", msgs, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(req.Input)
	s := string(raw)
	if !strings.Contains(s, `"type":"compaction","encrypted_content":"ENC-A"`) {
		t.Fatalf("own compaction missing: %s", s)
	}
	if strings.Contains(s, "ENC-B") {
		t.Fatalf("another model's compaction was sent: %s", s)
	}
	if !strings.Contains(s, "keep me") || !strings.Contains(s, "next") {
		t.Fatalf("user messages lost: %s", s)
	}
}

// Chat Completions has no compaction: the client says so, and the transport
// skips a checkpoint instead of failing on an unknown role.
func TestChatHasNoNativeCompaction(t *testing.T) {
	t.Parallel()
	c := New(config.Provider{BaseURL: "https://api.example.com/v1", APIKey: "k"}, "m")
	if c.NativeCompaction() {
		t.Fatal("a Chat Completions client must not report native compaction")
	}
	if _, _, err := c.CompactNative(context.Background(), nil, nil); !errors.Is(err, ErrNoNativeCompaction) {
		t.Fatalf("err = %v", err)
	}
	out, err := toAPIMessages([]Message{
		{Role: RoleUser, Text: "hi"},
		{Role: RoleCompaction, Compaction: &Compaction{Content: "ENC", Model: "m"}},
	})
	if err != nil || len(out) != 1 {
		t.Fatalf("out=%d err=%v", len(out), err)
	}
}

// The conversation's cache key rides every request body, whatever builds it:
// streaming turns, summarizer completions and native compaction share
// requestBody. An unset key is omitted rather than sent empty.
func TestCodexPromptCacheKey(t *testing.T) {
	t.Parallel()
	c := &Client{api: newCodexClient(codexTestProvider("https://chatgpt.com/backend-api/codex")), model: "m"}
	cc := c.api.(*codexClient)
	msgs := []Message{{Role: RoleUser, Text: "hi"}}

	raw := func(stream bool) string {
		req, err := cc.requestBody("m", "", msgs, nil, stream)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	if body := raw(true); strings.Contains(body, "prompt_cache_key") {
		t.Fatalf("no key set, body = %s", body)
	}

	c.SetCacheKey("  20261007-210927726263000 ")
	if got := c.CacheKey(); got != "20261007-210927726263000" {
		t.Fatalf("CacheKey = %q", got)
	}
	for _, stream := range []bool{true, false} {
		if body := raw(stream); !strings.Contains(body, `"prompt_cache_key":"20261007-210927726263000"`) {
			t.Fatalf("stream=%v body missing key:\n%s", stream, body)
		}
	}
}

// Chat Completions providers take no cache key; setting one is a no-op rather
// than an unknown body field some gateways reject.
func TestChatClientIgnoresCacheKey(t *testing.T) {
	t.Parallel()
	c := New(config.Provider{BaseURL: "https://api.example.com/v1", APIKey: "k"}, "m")
	c.SetCacheKey("s1")
	if got := c.CacheKey(); got != "" {
		t.Fatalf("CacheKey = %q", got)
	}
}

// The harness appends volatile developer blocks (environment, todos) after the
// history. They must stay behind it as input items: folded into instructions
// they would head the request, and a todo update would re-bill the transcript.
func TestCodexTailDeveloperBlocksStayInInput(t *testing.T) {
	t.Parallel()
	head := []Message{
		{Role: RoleSystem, Text: "you are zeta"},
		{Role: RoleDeveloper, Text: "agent instructions"},
	}
	history := []Message{
		{Role: RoleUser, Text: "fix it"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Name: "read", Arguments: `{}`}}},
		{Role: RoleTool, Text: "contents", ToolCallID: "c1"},
	}
	build := func(tail ...string) (string, []codexInputItem) {
		msgs := append(append([]Message(nil), head...), history...)
		for _, text := range tail {
			msgs = append(msgs, Message{Role: RoleDeveloper, Text: text})
		}
		instructions, input, err := codexInput(msgs)
		if err != nil {
			t.Fatal(err)
		}
		return instructions, input
	}

	instrA, inputA := build("# Environment\n- Date: 2026-10-07", "# Session todos\n- [ ] a")
	instrB, inputB := build("# Environment\n- Date: 2026-10-08", "# Session todos\n- [~] a")

	if instrA != "you are zeta\n\nagent instructions" || instrA != instrB {
		t.Fatalf("instructions must hold only the head and not move with the tail: %q vs %q", instrA, instrB)
	}
	// Everything up to the tail is byte-identical, which is what the cache needs.
	n := len(history)
	if len(inputA) != n+2 || len(inputB) != n+2 {
		t.Fatalf("input lens = %d, %d; want %d", len(inputA), len(inputB), n+2)
	}
	rawA, _ := json.Marshal(inputA[:n])
	rawB, _ := json.Marshal(inputB[:n])
	if string(rawA) != string(rawB) {
		t.Fatalf("history prefix differs:\n%s\n%s", rawA, rawB)
	}
	// The tail follows the history, in order, as developer messages.
	tail, _ := json.Marshal(inputA[n:])
	want := `[{"type":"message","role":"developer","content":[{"type":"input_text","text":"# Environment\n- Date: 2026-10-07"}]},` +
		`{"type":"message","role":"developer","content":[{"type":"input_text","text":"# Session todos\n- [ ] a"}]}]`
	if string(tail) != want {
		t.Fatalf("tail =\n%s\nwant\n%s", tail, want)
	}
}

// The backend pins a client to a replica (and so to that replica's prompt
// cache) by an infrastructure cookie, the session-id header and, within a turn,
// the sticky-routing token its first response returned. A client that drops
// them is re-balanced every request and its history misses.
func TestCodexRoutingAffinity(t *testing.T) {
	t.Parallel()

	var (
		mu   sync.Mutex
		seen []http.Header
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		n := len(seen)
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "__oailb", Value: "lb1"})
		http.SetCookie(w, &http.Cookie{Name: "sessionid", Value: "secret"})
		// A different token on every response: the turn must keep the first.
		w.Header().Set("x-codex-turn-state", fmt.Sprintf("turn-%d", n))
		w.Header().Set("Content-Type", "text/event-stream")
		sse(w, `{"type":"response.completed","response":{}}`)
	}))
	t.Cleanup(srv.Close)

	c := codexClientFor(srv.URL)
	cc := c.api.(*codexClient)
	jar := newRoutingJar() // not the process-wide jar: tests run in parallel
	cc.http.Jar, cc.streaming.Jar = jar, jar
	c.SetCacheKey("sess-1")

	run := func() http.Header {
		t.Helper()
		for evt := range c.Stream(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil) {
			if evt.Type == EventErr {
				t.Fatal(evt.Err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		return seen[len(seen)-1]
	}

	r1 := run()
	if r1.Get("x-codex-turn-state") != "" || r1.Get("Cookie") != "" {
		t.Fatalf("first request of a turn carries no routing state: %v", r1)
	}
	if r1.Get("session-id") != "sess-1" {
		t.Fatalf("session-id = %q", r1.Get("session-id"))
	}

	r2 := run()
	if got := r2.Get("x-codex-turn-state"); got != "turn-1" {
		t.Fatalf("turn state = %q, want the token the turn started with", got)
	}
	if cookie := r2.Get("Cookie"); !strings.Contains(cookie, "__oailb=lb1") || strings.Contains(cookie, "sessionid") {
		t.Fatalf("cookie = %q, want the routing cookie only", cookie)
	}

	if got := run().Get("x-codex-turn-state"); got != "turn-1" {
		t.Fatalf("a later response's token replaced the turn's: %q", got)
	}

	// A new turn starts clean, then keeps its own first token. The cookie is the
	// edge's pin and is not turn-scoped.
	c.NewTurn()
	r4 := run()
	if r4.Get("x-codex-turn-state") != "" {
		t.Fatalf("turn state crossed a turn boundary: %q", r4.Get("x-codex-turn-state"))
	}
	if !strings.Contains(r4.Get("Cookie"), "__oailb=lb1") {
		t.Fatalf("routing cookie lost at the turn boundary: %q", r4.Get("Cookie"))
	}
	if got := run().Get("x-codex-turn-state"); got != "turn-4" {
		t.Fatalf("turn state = %q, want turn-4", got)
	}
}

// With no session there is nothing to name: no session-id header is sent.
func TestCodexNoSessionIDWithoutKey(t *testing.T) {
	t.Parallel()
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		sse(w, `{"type":"response.completed","response":{}}`)
	}))
	t.Cleanup(srv.Close)
	for range codexClientFor(srv.URL).Stream(context.Background(), []Message{{Role: RoleUser, Text: "hi"}}, nil) {
	}
	if v := got.Get("session-id"); v != "" {
		t.Fatalf("session-id = %q, want none", v)
	}
}

func TestCodexInputToolImages(t *testing.T) {
	t.Parallel()
	msgs := []Message{
		{Role: RoleTool, ToolCallID: "a", Text: "shot", Images: []Image{{URL: "data:image/png;base64,AAA"}}},
		{Role: RoleTool, ToolCallID: "b", Text: "plain"},
	}
	_, input, err := codexInput(msgs)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if !strings.Contains(got, `"output":[{"type":"input_text","text":"shot"},{"type":"input_image","image_url":"data:image/png;base64,AAA"}]`) {
		t.Fatalf("image output must be content parts: %s", got)
	}
	if !strings.Contains(got, `"output":"plain"`) {
		t.Fatalf("text output must stay a string: %s", got)
	}
}
