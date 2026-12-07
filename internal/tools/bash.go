package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	// Capture cap (silent). Higher than maxToolBytes so spill can retain more than the preview.
	maxBashBytes         = 200 * 1024
	defaultBashTimeoutMs = 120_000
	maxBashTimeoutMs     = 600_000
)

type bashTool struct{}

// Bash is the tool name for shell commands.
const Bash = "bash"

func (bashTool) Name() string { return Bash }
func (bashTool) Description() string {
	return "Run a shell command via the user's default shell ($SHELL). " +
		"Working directory defaults to the workspace root; optional workdir must exist inside it " +
		"(cwd convenience only — the command is not sandboxed and can reach the rest of the host). " +
		"Prefer read/edit/grep for file ops; use bash for tests, builds, and process work."
}
func (bashTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "Shell command to execute",
			},
			"description": map[string]any{
				"type":        "string",
				"description": "Short phrase (3-10 words) saying what this command does, shown to the user in the transcript and approval prompt.",
			},
			"workdir": map[string]any{
				"type":        "string",
				"description": "Working directory relative to the workspace root (optional, default \".\"; must exist)",
			},
			"timeout_ms": map[string]any{
				"type":        "integer",
				"description": "Max runtime in milliseconds (optional, default 120000, max 600000)",
			},
			"prefix_rule": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "string",
				},
				"description": "Optional leading words of `command` that would be enough of a rule to cover it, " +
					"for example [\"git\", \"pull\"]. Offered as a \"don't ask again\" choice only when it would cover " +
					"every part of the command and is not a shell or interpreter; otherwise the choice falls back to " +
					"the first part that needs approval. Omit it rather than guessing.",
			},
		},
		"required": []string{"command", "description"},
	}
}

func (bashTool) Summary(raw json.RawMessage) string {
	cmd := ArgCommand(raw)
	if cmd == "" {
		return Bash
	}
	return Bash + " " + cmd
}

type bashArgs struct {
	Command   string `json:"command"`
	Workdir   string `json:"workdir"`
	TimeoutMs int    `json:"timeout_ms"`
}

func (bashTool) Run(ctx context.Context, root string, raw json.RawMessage) (string, error) {
	var args bashArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(args.Command) == "" {
		return "", fmt.Errorf("command is required")
	}

	workdir := strings.TrimSpace(args.Workdir)
	if workdir == "" {
		workdir = "."
	}
	dir, _, err := resolveConfinedPath(root, workdir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("workdir %q does not exist", workdir)
		}
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workdir %q is not a directory", workdir)
	}

	timeout := time.Duration(defaultBashTimeoutMs) * time.Millisecond
	if args.TimeoutMs > 0 {
		ms := args.TimeoutMs
		if ms > maxBashTimeoutMs {
			ms = maxBashTimeoutMs
		}
		timeout = time.Duration(ms) * time.Millisecond
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	shell := userShell()
	buf := &cappedBuffer{limit: maxBashBytes, onUpdate: progressFrom(ctx)}
	cmd := exec.CommandContext(runCtx, shell, "-c", args.Command)
	cmd.Dir = dir
	cmd.Stdout = buf
	cmd.Stderr = buf
	err = cmd.Run()

	out := buf.String()

	status := "exit: 0"
	if runCtx.Err() == context.DeadlineExceeded {
		status = fmt.Sprintf("exit: timeout after %s", timeout)
	} else if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			status = fmt.Sprintf("exit: %d", ee.ExitCode())
		} else {
			return "", err
		}
	}
	return withExit(out, status), nil
}

// userShell returns $SHELL when it looks usable, else bash, else sh.
func userShell() string {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		if filepath.IsAbs(s) {
			if _, err := os.Stat(s); err == nil {
				return s
			}
		} else if p, err := exec.LookPath(s); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return "sh"
}

func withExit(out, status string) string {
	if out != "" {
		return out + "\n" + status
	}
	return status
}

// cappedBuffer keeps at most limit bytes; further writes are discarded.
// onUpdate, if set, is called with the buffer snapshot when a write contains a newline.
type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
	onUpdate  func(string)
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.truncated {
		return len(p), nil
	}
	remain := c.limit - c.buf.Len()
	if remain <= 0 {
		c.truncated = true
		return len(p), nil
	}
	notify := c.onUpdate != nil && bytes.Contains(p, []byte{'\n'})
	if len(p) <= remain {
		_, _ = c.buf.Write(p)
	} else {
		_, _ = c.buf.Write(p[:remain])
		c.truncated = true
	}
	if notify {
		c.onUpdate(c.String())
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	return c.buf.String()
}
