// Package term provides terminal protocol helpers, including Program Status
// Protocol (OSC 7501) escape sequence encoding.
//
// Wire format for OSC 7501:
//
//	ESC ] 7501 ; key=value:key=value ... ESC \
//
// Reports replace their addressed record completely, so callers that want app
// or title preserved include them in every report. Free-text fields (title and
// msg) are sanitized to single-line UTF-8 without control characters and
// standard-base64 encoded within the protocol's hard byte limits.
package term

import (
	"encoding/base64"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// State is the required state key of an OSC 7501 status report.
type State string

const (
	StateIdle    State = "idle"
	StateWorking State = "working"
	StateDone    State = "done"
	StateBlocked State = "blocked"
	StateError   State = "error"
	StateClear   State = "clear"
)

// Kind qualifies why a program is blocked (valid only with StateBlocked).
type Kind string

const (
	KindPermission Kind = "permission"
	KindQuestion   Kind = "question"
	KindAuth       Kind = "auth"
)

// OSC 7501 protocol limits enforced by compliant terminals. Reports exceeding
// any limit are discarded whole by terminals, so Encode clamps or drops fields
// to stay strictly within these bounds.
const (
	MaxSequenceBytes = 4096
	MaxMsgBytes      = 2048
	MaxTitleBytes    = 192
	MaxAppBytes      = 32
	MaxIDBytes       = 128
	MaxIDSegBytes    = 32
	MaxIDDepth       = 8
)

const (
	osc7501Prefix = "\x1b]7501;"
	oscST         = "\x1b\\"
)

// Status is one OSC 7501 program status report. It is comparable so callers
// can deduplicate consecutive identical reports.
type Status struct {
	State       State
	Kind        Kind   // emitted only when State == StateBlocked
	ID          string // optional slash-delimited path; empty addresses the root record
	App         string // optional stable identifier ([A-Za-z0-9_.+-]{1,32})
	Title       string // optional single-line label (base64 UTF-8, max 192 decoded bytes)
	Msg         string // optional single-line status message (base64 UTF-8, max 2048 decoded bytes)
	Progress    int    // 0..100; emitted only when HasProgress && (StateWorking || StateBlocked)
	HasProgress bool
}

// ClearStatus returns a status report that removes the addressed record and
// its subtree. Passing an empty id removes every record on the terminal.
func ClearStatus(id string) Status {
	return Status{State: StateClear, ID: id}
}

// Encode serializes s as a complete OSC 7501 escape sequence terminated with
// ST (ESC \). Returns "" if State is unrecognized or ID violates the protocol
// grammar.
func (s Status) Encode() string {
	if !validState(s.State) {
		return ""
	}
	if s.ID != "" && !validID(s.ID) {
		return ""
	}

	var b strings.Builder
	b.Grow(128)
	b.WriteString(osc7501Prefix)
	b.WriteString("state=")
	b.WriteString(string(s.State))

	if s.ID != "" {
		b.WriteString(":id=")
		b.WriteString(s.ID)
	}

	if s.State == StateClear {
		b.WriteString(oscST)
		return b.String()
	}

	if s.State == StateBlocked && validKind(s.Kind) {
		b.WriteString(":kind=")
		b.WriteString(string(s.Kind))
	}

	if s.HasProgress && (s.State == StateWorking || s.State == StateBlocked) && s.Progress >= 0 && s.Progress <= 100 {
		b.WriteString(":progress=")
		b.WriteString(strconv.Itoa(s.Progress))
	}

	if validIdent(s.App, MaxAppBytes) {
		b.WriteString(":app=")
		b.WriteString(s.App)
	}

	if title := sanitizeText(s.Title, MaxTitleBytes); title != "" {
		b.WriteString(":title=")
		b.WriteString(base64.StdEncoding.EncodeToString([]byte(title)))
	}

	if msg := sanitizeText(s.Msg, MaxMsgBytes); msg != "" {
		b.WriteString(":msg=")
		b.WriteString(base64.StdEncoding.EncodeToString([]byte(msg)))
	}

	b.WriteString(oscST)
	seq := b.String()
	if len(seq) > MaxSequenceBytes {
		return ""
	}
	return seq
}

// WriteStatus encodes s and writes it to w. Invalid reports are ignored.
func WriteStatus(w io.Writer, s Status) error {
	if w == nil {
		return nil
	}
	seq := s.Encode()
	if seq == "" {
		return nil
	}
	_, err := io.WriteString(w, seq)
	return err
}

// WriteStatusTTY writes s to w only when w is an interactive terminal (not a
// pipe, file, or dumb terminal).
func WriteStatusTTY(w io.Writer, s Status) error {
	if !IsTerminal(w) {
		return nil
	}
	return WriteStatus(w, s)
}

// IsTerminal reports whether w is a character-device *os.File and TERM is not
// "dumb".
func IsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

func validState(s State) bool {
	switch s {
	case StateIdle, StateWorking, StateDone, StateBlocked, StateError, StateClear:
		return true
	default:
		return false
	}
}

func validKind(k Kind) bool {
	switch k {
	case KindPermission, KindQuestion, KindAuth:
		return true
	default:
		return false
	}
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > MaxIDBytes {
		return false
	}
	segs := strings.Split(id, "/")
	if len(segs) > MaxIDDepth {
		return false
	}
	for _, seg := range segs {
		if !validIdent(seg, MaxIDSegBytes) {
			return false
		}
	}
	return true
}

// validIdent checks [A-Za-z0-9_.+-]{1,maxLen}.
func validIdent(s string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '+' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// sanitizeText turns free-form text into a single-line UTF-8 string free of
// ANSI escapes and C0/DEL/C1 control characters (U+0000–U+001F, U+007F,
// U+0080–U+009F), collapsing whitespace and truncating cleanly on UTF-8 rune
// boundaries to at most maxBytes bytes.
func sanitizeText(s string, maxBytes int) string {
	if s == "" || maxBytes <= 0 {
		return ""
	}
	if strings.ContainsRune(s, '\x1b') {
		s = ansi.Strip(s)
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))

	pendingSpace := false
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		if r == utf8.RuneError && size == 1 {
			continue
		}
		if r == '\n' || r == '\r' || r == '\t' || (!isControl(r) && unicode.IsSpace(r)) {
			if b.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if isControl(r) {
			continue
		}
		need := utf8.RuneLen(r)
		if pendingSpace {
			need++
		}
		if b.Len()+need > maxBytes {
			break
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isControl(r rune) bool {
	return (r >= 0x0000 && r <= 0x001F) || r == 0x007F || (r >= 0x0080 && r <= 0x009F)
}
