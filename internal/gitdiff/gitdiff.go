// Package gitdiff reads the working tree's changes against HEAD: a per-file
// summary and, on demand, one file's diff parsed into hunks with real line
// numbers. It backs the /diff panel.
package gitdiff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// maxUntrackedBytes caps how much of an untracked file is read to count or
// show its lines. Larger files are listed as binary rather than slurped.
const maxUntrackedBytes = 1 << 20

// Status is how a file changed relative to HEAD.
type Status byte

const (
	Modified  Status = 'M'
	Added     Status = 'A' // new to git and staged
	Deleted   Status = 'D'
	Renamed   Status = 'R'
	Untracked Status = '?'
)

// File is one changed path with its line counts.
type File struct {
	Path    string // repo-root relative, slash separated
	OldPath string // set for renames
	Status  Status
	Added   int
	Deleted int
	Binary  bool
}

// LineKind classifies a diff row.
type LineKind int

const (
	Context LineKind = iota
	Add
	Del
	Meta // "\ No newline at end of file"
)

// Line is one row of a hunk. Old and New are 1-based line numbers in the
// respective file, or 0 when the row has none (an added row has no Old).
type Line struct {
	Kind LineKind
	Text string
	Old  int
	New  int
}

// Hunk is one @@ block.
type Hunk struct {
	OldStart, NewStart int
	Lines              []Line
}

// Diff is a single file's diff.
type Diff struct {
	Hunks  []Hunk
	Binary bool
}

// Repo is a git work tree.
type Repo struct {
	Root string // absolute path of the work tree root
	base string // HEAD, or the empty tree in a repo with no commits
}

// ErrNotRepo means dir is not inside a git work tree.
var ErrNotRepo = errors.New("not a git repository")

// Open finds the work tree containing dir.
func Open(ctx context.Context, dir string) (*Repo, error) {
	out, err := run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, ErrNotRepo
	}
	r := &Repo{Root: strings.TrimSpace(string(out))}
	if _, err := run(ctx, r.Root, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		r.base = "HEAD"
	} else {
		// No commits yet: everything tracked is an addition over the empty tree.
		tree, err := run(ctx, r.Root, "hash-object", "-t", "tree", os.DevNull)
		if err != nil {
			return nil, err
		}
		r.base = strings.TrimSpace(string(tree))
	}
	return r, nil
}

// diffArgs are the flags every diff read carries: no external diff driver or
// textconv (they run configured programs), no color, rename detection on.
func (r *Repo) diffArgs(extra ...string) []string {
	args := []string{"diff", r.base, "--no-color", "--no-ext-diff", "--no-textconv", "-M"}
	return append(args, extra...)
}

// Files lists every changed path: tracked changes (staged and unstaged
// together, against HEAD) plus untracked files that .gitignore does not hide.
func (r *Repo) Files(ctx context.Context) ([]File, error) {
	status, err := run(ctx, r.Root, r.diffArgs("--name-status", "-z")...)
	if err != nil {
		return nil, err
	}
	numstat, err := run(ctx, r.Root, r.diffArgs("--numstat", "-z")...)
	if err != nil {
		return nil, err
	}
	files := parseNameStatus(status)
	counts := parseNumstat(numstat)
	for i := range files {
		if c, ok := counts[files[i].Path]; ok {
			files[i].Added, files[i].Deleted, files[i].Binary = c.added, c.deleted, c.binary
		}
	}

	others, err := run(ctx, r.Root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	for _, p := range splitZ(others) {
		if strings.HasSuffix(p, "/") { // a nested repository, not a file
			continue
		}
		content, binary, missing := r.readUntracked(p)
		if missing {
			continue
		}
		f := File{Path: p, Status: Untracked, Binary: binary}
		if !binary {
			f.Added = countLines(content)
		}
		files = append(files, f)
	}

	sort.SliceStable(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// Diff returns f's diff against the base.
func (r *Repo) Diff(ctx context.Context, f File) (Diff, error) {
	if f.Binary {
		return Diff{Binary: true}, nil
	}
	if f.Status == Untracked {
		content, binary, missing := r.readUntracked(f.Path)
		if missing {
			return Diff{}, nil
		}
		if binary {
			return Diff{Binary: true}, nil
		}
		return addedFile(content), nil
	}
	// A rename is only recognised when both sides are in the pathspec.
	paths := []string{f.Path}
	if f.OldPath != "" {
		paths = append(paths, f.OldPath)
	}
	out, err := run(ctx, r.Root, r.diffArgs(append([]string{"-U3", "--"}, paths...)...)...)
	if err != nil {
		return Diff{}, err
	}
	raw := string(out)
	if f.OldPath != "" {
		raw = selectFileDiff(raw, f.Path)
	}
	return Parse(raw), nil
}

// readUntracked reads an untracked file's text. missing is true when the file
// vanished before it could be read; binary is true when it is not a regular
// file, is too large, or looks binary.
func (r *Repo) readUntracked(rel string) (content string, binary, missing bool) {
	abs := filepath.Join(r.Root, filepath.FromSlash(rel))
	info, err := os.Lstat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, true
		}
		return "", true, false
	}
	if !info.Mode().IsRegular() || info.Size() > maxUntrackedBytes {
		return "", true, false
	}
	fh, err := os.Open(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, true
		}
		return "", true, false
	}
	defer fh.Close()
	data, err := io.ReadAll(io.LimitReader(fh, maxUntrackedBytes))
	if err != nil || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return "", true, false
	}
	return string(data), false, false
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// addedFile is the diff of a file that is entirely new.
func addedFile(content string) Diff {
	if content == "" {
		return Diff{}
	}
	body := strings.TrimSuffix(content, "\n")
	rows := strings.Split(body, "\n")
	h := Hunk{OldStart: 0, NewStart: 1, Lines: make([]Line, 0, len(rows)+1)}
	for i, text := range rows {
		h.Lines = append(h.Lines, Line{Kind: Add, Text: strings.TrimSuffix(text, "\r"), New: i + 1})
	}
	if !strings.HasSuffix(content, "\n") {
		h.Lines = append(h.Lines, Line{Kind: Meta, Text: `\ No newline at end of file`})
	}
	return Diff{Hunks: []Hunk{h}}
}

func splitZ(b []byte) []string {
	var out []string
	for s := range strings.SplitSeq(string(b), "\x00") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// parseNameStatus reads `git diff --name-status -z`: "M\0path\0" and, for a
// rename, "R100\0old\0new\0".
func parseNameStatus(b []byte) []File {
	fields := splitZ(b)
	var files []File
	for i := 0; i < len(fields); {
		code := fields[i][0]
		i++
		switch code {
		case 'R', 'C':
			if i+1 >= len(fields) {
				return files
			}
			files = append(files, File{OldPath: fields[i], Path: fields[i+1], Status: Renamed})
			i += 2
		default:
			if i >= len(fields) {
				return files
			}
			st := Status(code)
			if st != Added && st != Deleted {
				st = Modified // M, T and anything unforeseen
			}
			files = append(files, File{Path: fields[i], Status: st})
			i++
		}
	}
	return files
}

type count struct {
	added, deleted int
	binary         bool
}

// parseNumstat reads `git diff --numstat -z`, keyed by the new path:
// "A\tD\tpath\0" and, for a rename, "A\tD\t\0old\0new\0". Binary files report
// "-" for both counts.
func parseNumstat(b []byte) map[string]count {
	out := map[string]count{}
	// Not splitZ: a rename's first record ends in "\t" and an empty field
	// marks it.
	fields := strings.Split(string(b), "\x00")
	for i := 0; i < len(fields); i++ {
		rec := fields[i]
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		var c count
		if parts[0] == "-" || parts[1] == "-" {
			c.binary = true
		} else {
			c.added, _ = strconv.Atoi(parts[0])
			c.deleted, _ = strconv.Atoi(parts[1])
		}
		path := parts[2]
		if path == "" { // rename: the next two fields are old, new
			if i+2 >= len(fields) {
				break
			}
			path = fields[i+2]
			i += 2
		}
		out[path] = c
	}
	return out
}

// selectFileDiff picks the section for targetPath out of a multi-file git diff.
// Needed when a rename's old path was also reused for another file, so passing
// both paths as pathspecs returns two concatenated diffs.
func selectFileDiff(diff, targetPath string) string {
	var sections []string
	start := 0
	for i := 0; i < len(diff); i++ {
		if i > 0 && diff[i-1] == '\n' && strings.HasPrefix(diff[i:], "diff --git ") {
			sections = append(sections, diff[start:i])
			start = i
		}
	}
	sections = append(sections, diff[start:])
	if len(sections) <= 1 {
		return diff
	}
	wantSuffix := " b/" + targetPath
	wantRename := "rename to " + targetPath
	wantPlus := "+++ b/" + targetPath
	for _, sec := range sections {
		firstLine, _, _ := strings.Cut(sec, "\n")
		if strings.HasSuffix(firstLine, wantSuffix) {
			return sec
		}
		for line := range strings.SplitSeq(sec, "\n") {
			if line == wantRename || line == wantPlus {
				return sec
			}
			if strings.HasPrefix(line, "@@ ") {
				break
			}
		}
	}
	return sections[0]
}

// Parse reads one file's unified diff. File headers are skipped; each @@
// block becomes a Hunk whose rows carry old/new line numbers.
func Parse(diff string) Diff {
	var d Diff
	var cur *Hunk
	var oldN, newN int
	for raw := range strings.SplitSeq(strings.TrimRight(diff, "\n"), "\n") {
		raw = strings.TrimSuffix(raw, "\r")
		if strings.HasPrefix(raw, "diff --git ") {
			cur = nil
			continue
		}
		if oldStart, newStart, ok := parseHunkHeader(raw); ok {
			d.Hunks = append(d.Hunks, Hunk{OldStart: oldStart, NewStart: newStart})
			cur = &d.Hunks[len(d.Hunks)-1]
			oldN, newN = oldStart, newStart
			continue
		}
		if cur == nil {
			if strings.HasPrefix(raw, "Binary files ") || strings.HasPrefix(raw, "GIT binary patch") {
				d.Binary = true
			}
			continue // header lines: diff --git, index, ---, +++
		}
		switch {
		case strings.HasPrefix(raw, `\`):
			cur.Lines = append(cur.Lines, Line{Kind: Meta, Text: raw})
		case strings.HasPrefix(raw, "+"):
			cur.Lines = append(cur.Lines, Line{Kind: Add, Text: raw[1:], New: newN})
			newN++
		case strings.HasPrefix(raw, "-"):
			cur.Lines = append(cur.Lines, Line{Kind: Del, Text: raw[1:], Old: oldN})
			oldN++
		default:
			text := strings.TrimPrefix(raw, " ")
			cur.Lines = append(cur.Lines, Line{Kind: Context, Text: text, Old: oldN, New: newN})
			oldN++
			newN++
		}
	}
	return d
}

// parseHunkHeader reads "@@ -a[,b] +c[,d] @@ …".
func parseHunkHeader(line string) (oldStart, newStart int, ok bool) {
	if !strings.HasPrefix(line, "@@ -") {
		return 0, 0, false
	}
	rest := line[len("@@ -"):]
	ranges, _, found := strings.Cut(rest, " @@")
	if !found {
		return 0, 0, false
	}
	oldPart, newPart, found := strings.Cut(ranges, " +")
	if !found {
		return 0, 0, false
	}
	o, err1 := strconv.Atoi(strings.SplitN(oldPart, ",", 2)[0])
	n, err2 := strconv.Atoi(strings.SplitN(newPart, ",", 2)[0])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return o, n, true
}

func run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.quotepath=off"}, args...)...)
	cmd.Dir = dir
	// A read-only view must not contend with the agent's own git commands for
	// the index lock.
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
