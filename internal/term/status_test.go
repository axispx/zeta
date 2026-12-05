package term

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestStatusEncodeBasicReports(t *testing.T) {
	tests := []struct {
		name string
		st   Status
		want string
	}{
		{
			name: "idle with app",
			st:   Status{State: StateIdle, App: "zeta"},
			want: "\x1b]7501;state=idle:app=zeta\x1b\\",
		},
		{
			name: "working with msg",
			st:   Status{State: StateWorking, App: "brew", Msg: "Installing updates"},
			want: "\x1b]7501;state=working:app=brew:msg=SW5zdGFsbGluZyB1cGRhdGVz\x1b\\",
		},
		{
			name: "blocked permission matches spec example",
			st: Status{
				State: StateBlocked,
				Kind:  KindPermission,
				App:   "terraform",
				Msg:   "Apply 3 to add, 1 to change, 0 to destroy?",
			},
			want: "\x1b]7501;state=blocked:kind=permission:app=terraform:msg=QXBwbHkgMyB0byBhZGQsIDEgdG8gY2hhbmdlLCAwIHRvIGRlc3Ryb3k/\x1b\\",
		},
		{
			name: "done matches spec example with standard base64 padding",
			st:   Status{State: StateDone, App: "brew", Msg: "Upgraded 12 packages"},
			want: "\x1b]7501;state=done:app=brew:msg=VXBncmFkZWQgMTIgcGFja2FnZXM=\x1b\\",
		},
		{
			name: "error with msg",
			st:   Status{State: StateError, App: "zeta", Msg: "request failed"},
			want: "\x1b]7501;state=error:app=zeta:msg=" + base64.StdEncoding.EncodeToString([]byte("request failed")) + "\x1b\\",
		},
		{
			name: "child record with progress and title",
			st: Status{
				State:       StateWorking,
				ID:          "us-east",
				Title:       "US East",
				Progress:    40,
				HasProgress: true,
				Msg:         "Pushing image",
			},
			want: "\x1b]7501;state=working:id=us-east:progress=40:title=VVMgRWFzdA==:msg=UHVzaGluZyBpbWFnZQ==\x1b\\",
		},
		{
			name: "clear all",
			st:   ClearStatus(""),
			want: "\x1b]7501;state=clear\x1b\\",
		},
		{
			name: "clear subtree drops other fields",
			st:   Status{State: StateClear, ID: "build/test", App: "zeta", Msg: "ignored"},
			want: "\x1b]7501;state=clear:id=build/test\x1b\\",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.st.Encode(); got != tt.want {
				t.Fatalf("Encode() =\n  %q\nwant:\n  %q", got, tt.want)
			}
		})
	}
}

func TestStatusEncodeFieldGatingAndValidation(t *testing.T) {
	// Invalid or empty state produces nothing.
	if got := (Status{}).Encode(); got != "" {
		t.Fatalf("empty state = %q, want empty", got)
	}
	if got := (Status{State: "bogus"}).Encode(); got != "" {
		t.Fatalf("unknown state = %q, want empty", got)
	}

	// Kind is only emitted for StateBlocked.
	got := Status{State: StateWorking, Kind: KindPermission, App: "zeta"}.Encode()
	if strings.Contains(got, "kind=") {
		t.Fatalf("kind must not be emitted for working: %q", got)
	}
	got = Status{State: StateBlocked, Kind: "unknown", App: "zeta"}.Encode()
	if strings.Contains(got, "kind=") {
		t.Fatalf("unknown kind must be omitted: %q", got)
	}

	// Progress is only emitted for working or blocked, and only in 0..100.
	got = Status{State: StateDone, Progress: 50, HasProgress: true, App: "zeta"}.Encode()
	if strings.Contains(got, "progress=") {
		t.Fatalf("progress must not be emitted for done: %q", got)
	}
	got = Status{State: StateWorking, Progress: 101, HasProgress: true, App: "zeta"}.Encode()
	if strings.Contains(got, "progress=") {
		t.Fatalf("out-of-range progress must be omitted: %q", got)
	}
	got = Status{State: StateWorking, Progress: 0, HasProgress: true, App: "zeta"}.Encode()
	if !strings.Contains(got, ":progress=0:") {
		t.Fatalf("progress=0 must be emitted when HasProgress=true: %q", got)
	}

	// Invalid app is omitted rather than poisoning the sequence.
	got = Status{State: StateIdle, App: "bad:app"}.Encode()
	if got != "\x1b]7501;state=idle\x1b\\" {
		t.Fatalf("invalid app = %q", got)
	}
	got = Status{State: StateIdle, App: strings.Repeat("a", MaxAppBytes+1)}.Encode()
	if got != "\x1b]7501;state=idle\x1b\\" {
		t.Fatalf("overlong app = %q", got)
	}

	// Invalid id rejects the whole report (must never fall back to root).
	badIDs := []string{
		"/leading",
		"trailing/",
		"a//b",
		"has space",
		"bad:char",
		strings.Repeat("a", MaxIDSegBytes+1),
		"a/b/c/d/e/f/g/h/i", // 9 levels > MaxIDDepth (8)
		strings.Repeat("aaaaaaaaaaaaaaa/", 8) + "a",
	}
	for _, id := range badIDs {
		if got := (Status{State: StateWorking, ID: id}).Encode(); got != "" {
			t.Fatalf("invalid id %q produced %q, want empty", id, got)
		}
	}
}

func TestStatusEncodeSanitizesControlCharsAndANSI(t *testing.T) {
	raw := "\x1b[31m  hello\r\n\tworld\x00\x07\x1f\x7f\u0085\u009f!  \x1b[0m"
	seq := Status{State: StateError, App: "zeta", Msg: raw}.Encode()
	wantMsg := "hello world!"
	want := "\x1b]7501;state=error:app=zeta:msg=" + base64.StdEncoding.EncodeToString([]byte(wantMsg)) + "\x1b\\"
	if seq != want {
		t.Fatalf("sanitized seq =\n  %q\nwant:\n  %q", seq, want)
	}

	// Control-only message is omitted altogether.
	seq = Status{State: StateIdle, App: "zeta", Msg: "\n\t\x00\x1b[32m\x1b[0m"}.Encode()
	if seq != "\x1b]7501;state=idle:app=zeta\x1b\\" {
		t.Fatalf("control-only msg not omitted: %q", seq)
	}
}

func TestStatusEncodeEnforcesByteLimitsOnUTF8(t *testing.T) {
	// Multi-byte UTF-8 rune ("é" = 2 bytes, "🚀" = 4 bytes) must truncate cleanly
	// on rune boundaries without exceeding MaxMsgBytes / MaxTitleBytes.
	bigMsg := strings.Repeat("🚀", 600)   // 2400 bytes > 2048
	bigTitle := strings.Repeat("é", 120) // 240 bytes > 192

	seq := Status{
		State: StateWorking,
		ID:    "a/b/c/d/e/f/g/h",
		App:   "zeta",
		Title: bigTitle,
		Msg:   bigMsg,
	}.Encode()
	if seq == "" {
		t.Fatal("expected valid encoded report")
	}
	if len(seq) > MaxSequenceBytes {
		t.Fatalf("sequence length %d > %d", len(seq), MaxSequenceBytes)
	}

	body := strings.TrimSuffix(strings.TrimPrefix(seq, osc7501Prefix), oscST)
	pairs := make(map[string]string)
	for _, p := range strings.Split(body, ":") {
		k, v, _ := strings.Cut(p, "=")
		pairs[k] = v
	}

	decTitle, err := base64.StdEncoding.DecodeString(pairs["title"])
	if err != nil {
		t.Fatalf("decode title: %v", err)
	}
	if len(decTitle) > MaxTitleBytes || !utf8.Valid(decTitle) {
		t.Fatalf("title len=%d valid=%v", len(decTitle), utf8.Valid(decTitle))
	}

	decMsg, err := base64.StdEncoding.DecodeString(pairs["msg"])
	if err != nil {
		t.Fatalf("decode msg: %v", err)
	}
	if len(decMsg) > MaxMsgBytes || !utf8.Valid(decMsg) {
		t.Fatalf("msg len=%d valid=%v", len(decMsg), utf8.Valid(decMsg))
	}
	if len(decMsg) != 2048 {
		t.Fatalf("expected 512 4-byte runes (2048 bytes), got %d", len(decMsg))
	}
}

func TestWriteStatusAndWriteStatusTTY(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteStatus(&buf, Status{State: StateIdle, App: "zeta"}); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "\x1b]7501;state=idle:app=zeta\x1b\\" {
		t.Fatalf("WriteStatus = %q", got)
	}

	// Non-terminal buffer must receive nothing from WriteStatusTTY.
	buf.Reset()
	if err := WriteStatusTTY(&buf, Status{State: StateIdle, App: "zeta"}); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("WriteStatusTTY wrote to non-TTY: %q", buf.String())
	}
}
