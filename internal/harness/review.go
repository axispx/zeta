package harness

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/axispx/zeta/internal/ai"
	"github.com/axispx/zeta/internal/classifier"
	"github.com/axispx/zeta/internal/policy"
	"github.com/axispx/zeta/internal/tools"
)

// Reviewer returns the session's auto reviewer, or nil when review is off or no
// backend is available. It is built from the live config and client each call,
// so /config and /model changes apply to the next command without a restart.
func (s *Session) Reviewer() *classifier.Reviewer {
	var client classifier.Completer
	if s.Client != nil {
		client = s.Client
	}
	return classifier.New(s.Cfg.Review, client)
}

// ReviewRequest reports what to ask the reviewer about a gated tool call, or
// false when the call must go straight to the user. Only a shell command is
// reviewed, and the reviewer is asked about the parts no rule covers. A command
// that cannot be split (file redirect, here-doc, substitution, subshell) is
// asked about whole: its text is all there is to judge, and the reviewer still
// has to be sure. Anything that names a dotenv secret or a path outside the
// workspace keeps its prompt, since the command's text does not settle whether
// that read is wanted.
func (s *Session) ReviewRequest(name string, args json.RawMessage) (classifier.Request, bool) {
	if name != tools.Bash {
		return classifier.Request{}, false
	}
	command := tools.ArgCommand(args)
	if strings.TrimSpace(command) == "" {
		return classifier.Request{}, false
	}
	pol := s.Rules.Policy()
	pending, protected, ok := pol.ReviewParts(tools.Bash, command, s.WS.Abs)
	switch {
	case !ok:
		// Nothing splits it, so the whole command is the one thing to judge.
		if policy.ProtectedText(command, s.WS.Abs) {
			return classifier.Request{}, false
		}
		pending = []string{strings.TrimSpace(command)}
	case len(pending) == 0 || protected:
		return classifier.Request{}, false
	}
	workdir := tools.ArgWorkdir(args)
	cwd := s.WS.Abs
	if cwd != "" && workdir != "" {
		cwd = filepath.Join(cwd, workdir)
	}
	return classifier.Request{
		Command: command,
		Pending: pending,
		Cwd:     cwd,
		Workdir: workdir,
		Branch:  s.WS.Branch,

		UserRequest: s.recentUserText(),
	}, true
}

// recentUserText returns up to the last 3 non-empty user messages (chronological,
// newline-separated, fitting within 1000 bytes without clipping the latest one).
// This keeps short follow-ups like "ok" or "try again" grounded in what the user
// asked for, using only text the user wrote.
func (s *Session) recentUserText() string {
	const maxLen = 1000
	const maxMsgs = 3
	var picked []string
	total := 0
	for i := len(s.History) - 1; i >= 0 && len(picked) < maxMsgs; i-- {
		m := s.History[i]
		if m.Role != ai.RoleUser {
			continue
		}
		text := strings.TrimSpace(m.Text)
		if text == "" {
			continue
		}
		if len(picked) > 0 && total+1+len(text) > maxLen {
			break
		}
		picked = append(picked, text)
		total += len(text)
		if len(picked) > 1 {
			total++ // separating newline
		}
	}
	for i, j := 0, len(picked)-1; i < j; i, j = i+1, j-1 {
		picked[i], picked[j] = picked[j], picked[i]
	}
	return strings.Join(picked, "\n")
}
