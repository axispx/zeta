package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/axispx/zeta/internal/image"
)

type readTool struct{}

// Read is the tool name for reading files and listing directories.
const Read = "read"

func (readTool) Name() string { return Read }
func (readTool) Description() string {
	return "Read a file or list a directory. " +
		"Paths are relative to the workspace root; absolute paths, ~ (the home directory) and ../ escapes are allowed. " +
		"Reads outside the workspace require approval for that directory (a session grant covers later reads there), " +
		"and must include a reason saying why you need that path. " +
		".env / .env.* files also require approval (.env.example does not). " +
		"For directories, returns immediate children (one per line; trailing / for subdirs). " +
		"For files, optionally slice by 1-based line offset and limit. " +
		"Image files (png, jpg, gif, webp) are shown to you as images instead of text."
}
func (readTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "Path relative to the workspace root. Absolute paths, ~/ (home directory) and ../ escapes are allowed; reads outside the workspace require approval.",
			},
			"reason": map[string]any{
				"type":        "string",
				"description": "Why you need this path. Required when the path is outside the workspace; shown to the user when asking for access.",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "1-based line number to start from when reading a file (optional)",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Max number of lines to return when reading a file (optional)",
			},
		},
		"required": []string{"path"},
	}
}

func (readTool) Summary(raw json.RawMessage) string {
	if p := ArgPath(raw); p != "" {
		return Read + " " + p
	}
	return Read
}

type readArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (t readTool) Run(ctx context.Context, root string, raw json.RawMessage) (string, error) {
	res, err := t.RunResult(ctx, root, raw)
	return res.Text, err
}

func (readTool) RunResult(_ context.Context, root string, raw json.RawMessage) (Result, error) {
	var args readArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{}, fmt.Errorf("invalid arguments: %w", err)
	}
	abs, _, _, err := resolvePath(root, args.Path)
	if err != nil {
		return Result{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Result{}, err
	}
	if info.IsDir() {
		if args.Offset > 0 || args.Limit > 0 {
			return Result{}, fmt.Errorf("offset and limit apply only to files, not directories")
		}
		out, err := listDirImmediate(abs)
		return Result{Text: out}, err
	}
	if _, ok := image.Sniff(abs); ok {
		data, err := image.ReadBytes(abs)
		if err != nil {
			return Result{}, err
		}
		f, err := image.FitBytes(data, filepath.Base(abs))
		if err != nil {
			return Result{}, err
		}
		// Say so when the pixels changed: coordinates the model reads off the
		// image are in the scaled size.
		desc := fmt.Sprintf("%s (%dx%d)", f.Ref.Name, f.W, f.H)
		if f.Resized() {
			desc = fmt.Sprintf("%s, resized from %dx%d to %dx%d", f.Ref.Name, f.SrcW, f.SrcH, f.W, f.H)
		}
		return Result{Text: "[image " + desc + " attached below]", Images: []image.Ref{f.Ref}}, nil
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		return Result{}, err
	}

	text := string(data)
	lines := strings.Split(text, "\n")
	// Split keeps a trailing empty element when file ends with \n; drop it for numbering.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	start := 0
	if args.Offset > 0 {
		start = args.Offset - 1
		if start > len(lines) {
			start = len(lines)
		}
	}
	end := len(lines)
	if args.Limit > 0 && start+args.Limit < end {
		end = start + args.Limit
	}

	if end-start > maxReadLines {
		end = start + maxReadLines
	}

	var b strings.Builder
	nbytes := 0
	for i := start; i < end; i++ {
		// Cap per-line before the capture budget so one minified line cannot
		// exhaust maxReadBytes alone. limitToolOutput also cuts lines for the model.
		line := fmt.Sprintf("%6d|%s\n", i+1, cutLine(lines[i]))
		if nbytes+len(line) > maxReadBytes {
			break
		}
		b.WriteString(line)
		nbytes += len(line)
	}
	out := strings.TrimSuffix(b.String(), "\n")
	if out == "" && len(lines) == 0 {
		out = "[empty file]"
	}
	return Result{Text: out}, nil
}

func listDirImmediate(abs string) (string, error) {
	ents, err := os.ReadDir(abs)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		name := e.Name()
		if name == ".git" {
			continue
		}
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "[empty directory]", nil
	}
	sort.Slice(names, func(i, j int) bool {
		di, dj := strings.HasSuffix(names[i], "/"), strings.HasSuffix(names[j], "/")
		if di != dj {
			return di
		}
		return names[i] < names[j]
	})
	return strings.Join(names, "\n"), nil
}
