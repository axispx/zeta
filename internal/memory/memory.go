// Package memory stores per-project durable memories as plain Markdown files
// under ~/.zeta/memory/<project-key>/ with an auto-maintained MEMORY.md index.
package memory

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/axispx/zeta/internal/paths"
)

// Kind classifies a project memory so future sessions know how to weigh it.
type Kind string

// The four durable memory kinds.
const (
	KindUser      Kind = "user"
	KindFeedback  Kind = "feedback"
	KindProject   Kind = "project"
	KindReference Kind = "reference"
)

const (
	indexFileName    = "MEMORY.md"
	maxFiles         = 50
	maxFileNameLen   = 80
	maxNameRunes     = 100
	maxDescRunes     = 200
	maxContentBytes  = 8 << 10
	maxIndexLines    = 200
	maxIndexBytes    = 25 << 10
	indexTruncNotice = "\n[truncated — consolidate or delete older memories]"
)

// Entry is one project memory file.
type Entry struct {
	File        string // normalized filename, e.g. "feedback_testing.md"
	Name        string
	Description string
	Type        Kind
	SessionID   string    // origin session id, auto-stamped by the harness
	Modified    time.Time // UTC timestamp of last save, auto-stamped
	Content     string
}

// Store reads and writes project memory files in a single directory.
type Store struct {
	dir string
}

// NewStore returns a Store backed by dir, or nil when dir is empty.
func NewStore(dir string) *Store {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	return &Store{dir: filepath.Clean(dir)}
}

// ForProject returns the project memory store for target (typically the git
// root, else cwd) under $ZETA_HOME/memory/<key>. Returns nil when target or
// ZETA_HOME cannot be resolved.
func ForProject(target string) *Store {
	dir := ProjectDir(target)
	if dir == "" {
		return nil
	}
	return &Store{dir: dir}
}

// ProjectDir returns the memory directory path for target, or "".
func ProjectDir(target string) string {
	target = strings.TrimSpace(target)
	home := paths.Home()
	if target == "" || home == "" {
		return ""
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return ""
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = filepath.Clean(resolved)
	}
	return filepath.Join(home, "memory", ProjectKey(abs))
}

// ProjectKey encodes an absolute project path into a filesystem-safe directory
// name, matching ~/.zeta/sessions/ keys.
func ProjectKey(abs string) string {
	var b strings.Builder
	for _, r := range abs {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	key := strings.Trim(b.String(), "-")
	for strings.Contains(key, "--") {
		key = strings.ReplaceAll(key, "--", "-")
	}
	if key == "" {
		return "default"
	}
	return key
}

// Dir returns the backing directory path, or "".
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// Save writes or replaces one memory topic file and regenerates MEMORY.md.
func (s *Store) Save(e Entry) (Entry, error) {
	if s == nil || s.dir == "" {
		return Entry{}, fmt.Errorf("memory store unavailable")
	}
	norm, err := normalizeEntry(e)
	if err != nil {
		return Entry{}, err
	}
	if err := paths.EnsureHome(); err != nil {
		return Entry{}, fmt.Errorf("create zeta home: %w", err)
	}
	err = withDirLock(s.dir, func() error {
		target := filepath.Join(s.dir, norm.File)
		_, statErr := os.Stat(target)
		exists := statErr == nil
		if !exists && !errors.Is(statErr, fs.ErrNotExist) {
			return fmt.Errorf("stat memory: %w", statErr)
		}
		if !exists {
			existing, err := s.listUnlocked()
			if err != nil {
				return err
			}
			if len(existing) >= maxFiles {
				return fmt.Errorf("memory limit reached (%d files); update or delete an existing memory first", maxFiles)
			}
		} else if prev, err := os.ReadFile(target); err == nil {
			// Preserve the origin session id when updating an existing memory.
			if prevID := parseFile(norm.File, string(prev)).SessionID; prevID != "" {
				norm.SessionID = prevID
			}
		}
		if norm.Modified.IsZero() {
			norm.Modified = time.Now().UTC().Truncate(time.Second)
		} else {
			norm.Modified = norm.Modified.UTC().Truncate(time.Second)
		}
		data := []byte(formatFile(norm))
		if err := paths.WriteFileAtomic(target, data, 0o600); err != nil {
			return fmt.Errorf("write memory %s: %w", norm.File, err)
		}
		return s.syncIndexUnlocked()
	})
	if err != nil {
		return Entry{}, err
	}
	return norm, nil
}

// Read loads a single memory topic file by filename.
func (s *Store) Read(file string) (Entry, error) {
	if s == nil || s.dir == "" {
		return Entry{}, fmt.Errorf("memory store unavailable")
	}
	name, err := NormalizeFile(file)
	if err != nil {
		return Entry{}, err
	}
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Entry{}, fmt.Errorf("memory %q not found", name)
		}
		return Entry{}, fmt.Errorf("read memory %s: %w", name, err)
	}
	return parseFile(name, string(data)), nil
}

// Delete removes one memory topic file and regenerates MEMORY.md.
func (s *Store) Delete(file string) (string, error) {
	if s == nil || s.dir == "" {
		return "", fmt.Errorf("memory store unavailable")
	}
	name, err := NormalizeFile(file)
	if err != nil {
		return "", err
	}
	target := filepath.Join(s.dir, name)
	if _, err := os.Stat(target); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("memory %q not found", name)
	}
	err = withDirLock(s.dir, func() error {
		if err := os.Remove(target); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("memory %q not found", name)
			}
			return fmt.Errorf("delete memory %s: %w", name, err)
		}
		return s.syncIndexUnlocked()
	})
	if err != nil {
		return "", err
	}
	return name, nil
}

// List returns all memory entries in the project directory, sorted by kind then
// filename. A missing directory returns nil, nil.
func (s *Store) List() ([]Entry, error) {
	if s == nil || s.dir == "" {
		return nil, nil
	}
	return s.listUnlocked()
}

// Index renders the bounded Markdown index of all project memories for system
// prompt injection. Empty string when there are no memories.
func (s *Store) Index() (string, error) {
	entries, err := s.List()
	if err != nil {
		return "", err
	}
	return FormatIndex(entries), nil
}

func (s *Store) listUnlocked() ([]Entry, error) {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("list memories: %w", err)
	}
	var out []Entry
	for _, de := range des {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if strings.HasPrefix(name, ".") || strings.EqualFold(name, indexFileName) {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			continue
		}
		out = append(out, parseFile(name, string(data)))
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := kindOrder(out[i].Type), kindOrder(out[j].Type)
		if ri != rj {
			return ri < rj
		}
		return out[i].File < out[j].File
	})
	return out, nil
}

func (s *Store) syncIndexUnlocked() error {
	entries, err := s.listUnlocked()
	if err != nil {
		return err
	}
	indexPath := filepath.Join(s.dir, indexFileName)
	if len(entries) == 0 {
		if err := os.Remove(indexPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", indexFileName, err)
		}
		return nil
	}
	body := FormatIndex(entries) + "\n"
	if err := paths.WriteFileAtomic(indexPath, []byte(body), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", indexFileName, err)
	}
	return nil
}

// FormatIndex renders entries as concise Markdown bullet links, capped at
// maxIndexLines and maxIndexBytes so the system prompt stays bounded.
func FormatIndex(entries []Entry) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	truncated := false
	lines := 0
	for _, e := range entries {
		line := formatIndexLine(e)
		if lines >= maxIndexLines {
			truncated = true
			break
		}
		addLen := len(line)
		if lines > 0 {
			addLen++ // leading '\n'
		}
		if b.Len()+addLen > maxIndexBytes {
			truncated = true
			break
		}
		if lines > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		lines++
	}
	if truncated {
		b.WriteString(indexTruncNotice)
	}
	return b.String()
}

func formatIndexLine(e Entry) string {
	name := e.Name
	if name == "" {
		name = strings.TrimSuffix(e.File, filepath.Ext(e.File))
	}
	if e.Description == "" {
		return "- [" + name + "](" + e.File + ")"
	}
	return "- [" + name + "](" + e.File + ") — " + e.Description
}

// FormatEntry renders one Entry as readable text (frontmatter + body) for the
// model when reading a topic file.
func FormatEntry(e Entry) string {
	return strings.TrimRight(formatFile(e), "\n")
}

// ParseKind validates a memory kind string.
func ParseKind(s string) (Kind, error) {
	switch Kind(strings.ToLower(strings.TrimSpace(s))) {
	case KindUser:
		return KindUser, nil
	case KindFeedback:
		return KindFeedback, nil
	case KindProject:
		return KindProject, nil
	case KindReference:
		return KindReference, nil
	default:
		return "", fmt.Errorf("type must be user, feedback, project, or reference (got %q)", s)
	}
}

// NormalizeFile validates a topic filename slug and ensures a .md suffix.
// Rejects paths, directory traversal, non-slug characters, and MEMORY.md.
func NormalizeFile(raw string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", fmt.Errorf("file is required")
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("file %q must be a plain filename, not a path", raw)
	}
	if !strings.HasSuffix(name, ".md") {
		name += ".md"
	}
	if strings.EqualFold(name, indexFileName) {
		return "", fmt.Errorf("%s is managed automatically; save to a topic file instead", indexFileName)
	}
	if len(name) > maxFileNameLen {
		return "", fmt.Errorf("file name exceeds %d characters", maxFileNameLen)
	}
	stem := strings.TrimSuffix(name, ".md")
	if stem == "" {
		return "", fmt.Errorf("file name is empty")
	}
	for i, r := range stem {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		isSep := r == '_' || r == '-'
		if i == 0 && !isAlphaNum {
			return "", fmt.Errorf("file %q must start with a letter or digit", raw)
		}
		if !isAlphaNum && !isSep {
			return "", fmt.Errorf("file %q may only contain lowercase letters, digits, underscores, and hyphens", raw)
		}
	}
	return name, nil
}

func normalizeEntry(e Entry) (Entry, error) {
	file, err := NormalizeFile(e.File)
	if err != nil {
		return Entry{}, err
	}
	kind, err := ParseKind(string(e.Type))
	if err != nil {
		return Entry{}, err
	}
	name := collapseLine(e.Name)
	if name == "" {
		return Entry{}, fmt.Errorf("name is required")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return Entry{}, fmt.Errorf("name exceeds %d characters", maxNameRunes)
	}
	desc := collapseLine(e.Description)
	if desc == "" {
		return Entry{}, fmt.Errorf("description is required")
	}
	if utf8.RuneCountInString(desc) > maxDescRunes {
		return Entry{}, fmt.Errorf("description exceeds %d characters", maxDescRunes)
	}
	content := strings.TrimSpace(strings.ReplaceAll(e.Content, "\r\n", "\n"))
	if content == "" {
		return Entry{}, fmt.Errorf("content is required")
	}
	if len(content) > maxContentBytes {
		return Entry{}, fmt.Errorf("content exceeds %d bytes", maxContentBytes)
	}
	return Entry{
		File:        file,
		Name:        name,
		Description: desc,
		Type:        kind,
		SessionID:   collapseLine(e.SessionID),
		Modified:    e.Modified,
		Content:     content,
	}, nil
}

func formatFile(e Entry) string {
	var b strings.Builder
	b.WriteString("---\n")
	if e.Name != "" {
		b.WriteString("name: ")
		b.WriteString(formatYAMLValue(e.Name))
		b.WriteByte('\n')
	}
	if e.Description != "" {
		b.WriteString("description: ")
		b.WriteString(formatYAMLValue(e.Description))
		b.WriteByte('\n')
	}
	if e.Type != "" {
		b.WriteString("type: ")
		b.WriteString(string(e.Type))
		b.WriteByte('\n')
	}
	if e.SessionID != "" {
		b.WriteString("session_id: ")
		b.WriteString(formatYAMLValue(e.SessionID))
		b.WriteByte('\n')
	}
	if !e.Modified.IsZero() {
		b.WriteString("modified: ")
		b.WriteString(e.Modified.UTC().Format(time.RFC3339))
		b.WriteByte('\n')
	}
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimSpace(e.Content))
	b.WriteByte('\n')
	return b.String()
}

func formatYAMLValue(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, ":#\"'[]{}|>*&!%@`") || strings.HasPrefix(s, "-") || strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") {
		return strconv.Quote(s)
	}
	return s
}

func parseFile(file, raw string) Entry {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	e := Entry{File: file}
	body := raw
	if strings.HasPrefix(raw, "---\n") {
		rest := raw[len("---\n"):]
		if fm, after, ok := splitFrontmatter(rest); ok {
			for line := range strings.SplitSeq(fm, "\n") {
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				k = strings.ToLower(strings.TrimSpace(k))
				v = parseYAMLValue(strings.TrimSpace(v))
				switch k {
				case "name":
					e.Name = collapseLine(v)
				case "description":
					e.Description = collapseLine(v)
				case "type":
					if kind, err := ParseKind(v); err == nil {
						e.Type = kind
					}
				case "session_id":
					e.SessionID = collapseLine(v)
				case "modified":
					if ts, err := parseTimestamp(v); err == nil {
						e.Modified = ts
					}
				}
			}
			body = after
		}
	}
	e.Content = strings.TrimSpace(body)
	if e.Name == "" {
		e.Name = strings.TrimSuffix(file, filepath.Ext(file))
	}
	if e.Description == "" && e.Content != "" {
		e.Description = firstLinePreview(e.Content, 160)
	}
	return e
}

func splitFrontmatter(rest string) (fm, body string, ok bool) {
	if strings.HasPrefix(rest, "---\n") {
		return "", rest[len("---\n"):], true
	}
	if rest == "---" {
		return "", "", true
	}
	if before, after, cut := strings.Cut(rest, "\n---\n"); cut {
		return before, after, true
	}
	if before, cut := strings.CutSuffix(rest, "\n---"); cut {
		return before, "", true
	}
	return "", rest, false
}

func parseYAMLValue(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if unq, err := strconv.Unquote(v); err == nil {
			return unq
		}
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	return v
}

func parseTimestamp(v string) (time.Time, error) {
	if ts, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return ts.UTC(), nil
	}
	ts, err := time.Parse(time.RFC3339, v)
	return ts.UTC(), err
}

func collapseLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func firstLinePreview(s string, maxRunes int) string {
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#-* "))
		if line == "" {
			continue
		}
		line = collapseLine(line)
		r := []rune(line)
		if len(r) > maxRunes {
			return string(r[:maxRunes-1]) + "…"
		}
		return line
	}
	return ""
}

func kindOrder(k Kind) int {
	switch k {
	case KindUser:
		return 0
	case KindFeedback:
		return 1
	case KindProject:
		return 2
	case KindReference:
		return 3
	default:
		return 4
	}
}
