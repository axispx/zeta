package gitdiff

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false",
	}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	return dir
}

func byPath(files []File) map[string]File {
	m := map[string]File{}
	for _, f := range files {
		m[f.Path] = f
	}
	return m
}

func TestParseNumbersRows(t *testing.T) {
	d := Parse(strings.Join([]string{
		"diff --git a/x.go b/x.go",
		"index 111..222 100644",
		"--- a/x.go",
		"+++ b/x.go",
		"@@ -3,4 +3,3 @@ func f() {",
		" keep",
		"-gone",
		"-gone2",
		"+new",
		" tail",
		`\ No newline at end of file`,
		"@@ -20 +19,2 @@",
		" a",
		"+b",
	}, "\n"))
	if len(d.Hunks) != 2 {
		t.Fatalf("hunks = %d, want 2", len(d.Hunks))
	}
	want := []Line{
		{Context, "keep", 3, 3},
		{Del, "gone", 4, 0},
		{Del, "gone2", 5, 0},
		{Add, "new", 0, 4},
		{Context, "tail", 6, 5},
		{Meta, `\ No newline at end of file`, 0, 0},
	}
	if !reflect.DeepEqual(d.Hunks[0].Lines, want) {
		t.Errorf("hunk 0 = %+v\nwant %+v", d.Hunks[0].Lines, want)
	}
	if h := d.Hunks[1]; h.OldStart != 20 || h.NewStart != 19 || h.Lines[1].New != 20 {
		t.Errorf("hunk 1 = %+v", h)
	}
}

func TestParseBinary(t *testing.T) {
	if d := Parse("diff --git a/i.png b/i.png\nBinary files a/i.png and b/i.png differ\n"); !d.Binary {
		t.Error("binary marker not detected")
	}
}

func TestParseHunkHeaderRejectsJunk(t *testing.T) {
	for _, s := range []string{"@@", "@@ -x +1 @@", "@@ -1 +y @@", "plain"} {
		if _, _, ok := parseHunkHeader(s); ok {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestNotARepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(t.TempDir()))
	if _, err := Open(context.Background(), t.TempDir()); err != ErrNotRepo {
		t.Fatalf("err = %v, want ErrNotRepo", err)
	}
}

func TestFilesAgainstHead(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "mod.txt", "a\nb\nc\n")
	write(t, dir, "del.txt", "x\ny\n")
	write(t, dir, "old.txt", "one\ntwo\nthree\nfour\nfive\nsix\n")
	write(t, dir, "sub/staged.txt", "s\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "init")

	write(t, dir, "mod.txt", "a\nB\nc\nd\n") // +2 -1, unstaged
	if err := os.Remove(filepath.Join(dir, "del.txt")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "mv", "old.txt", "new.txt") // staged rename
	write(t, dir, "sub/staged.txt", "s\nt\n")
	git(t, dir, "add", "sub/staged.txt") // staged edit
	write(t, dir, "fresh.txt", "1\n2\n3")
	write(t, dir, ".gitignore", "ignored.txt\n")
	write(t, dir, "ignored.txt", "nope\n")
	write(t, dir, "blob.bin", "a\x00b")

	repo, err := Open(context.Background(), filepath.Join(dir, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	if repo.Root != dir {
		t.Fatalf("root = %q, want %q", repo.Root, dir)
	}
	files, err := repo.Files(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(files)

	if _, ok := got["ignored.txt"]; ok {
		t.Error("ignored file listed")
	}
	check := func(path string, st Status, add, del int) {
		t.Helper()
		f, ok := got[path]
		if !ok {
			t.Fatalf("%s missing from %+v", path, files)
		}
		if f.Status != st || f.Added != add || f.Deleted != del {
			t.Errorf("%s = %c +%d -%d, want %c +%d -%d", path, f.Status, f.Added, f.Deleted, st, add, del)
		}
	}
	check("mod.txt", Modified, 2, 1)
	check("del.txt", Deleted, 0, 2)
	check("sub/staged.txt", Modified, 1, 0)
	check("fresh.txt", Untracked, 3, 0)
	check(".gitignore", Untracked, 1, 0)
	check("new.txt", Renamed, 0, 0)
	if got["new.txt"].OldPath != "old.txt" {
		t.Errorf("rename old path = %q", got["new.txt"].OldPath)
	}
	if !got["blob.bin"].Binary {
		t.Error("NUL-bearing untracked file not flagged binary")
	}
	for i := 1; i < len(files); i++ {
		if files[i-1].Path > files[i].Path {
			t.Errorf("not sorted: %s before %s", files[i-1].Path, files[i].Path)
		}
	}

	d, err := repo.Diff(context.Background(), got["mod.txt"])
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Hunks) != 1 {
		t.Fatalf("mod.txt hunks = %d", len(d.Hunks))
	}
	var adds, dels int
	for _, l := range d.Hunks[0].Lines {
		switch l.Kind {
		case Add:
			adds++
		case Del:
			dels++
		}
	}
	if adds != 2 || dels != 1 {
		t.Errorf("mod.txt diff +%d -%d", adds, dels)
	}

	fresh, err := repo.Diff(context.Background(), got["fresh.txt"])
	if err != nil {
		t.Fatal(err)
	}
	rows := fresh.Hunks[0].Lines
	if len(rows) != 4 || rows[2].New != 3 || rows[3].Kind != Meta {
		t.Errorf("untracked diff rows = %+v", rows)
	}

	if d, _ := repo.Diff(context.Background(), got["blob.bin"]); !d.Binary {
		t.Error("binary diff not flagged")
	}
}

func TestFilesBeforeFirstCommit(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "1\n2\n")
	write(t, dir, "b.txt", "x\n")
	git(t, dir, "add", "a.txt")

	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Files(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(files)
	if f := got["a.txt"]; f.Status != Added || f.Added != 2 {
		t.Errorf("a.txt = %+v", f)
	}
	if f := got["b.txt"]; f.Status != Untracked || f.Added != 1 {
		t.Errorf("b.txt = %+v", f)
	}
}

func TestCleanTree(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "1\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "init")
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Files(context.Background())
	if err != nil || len(files) != 0 {
		t.Fatalf("files = %+v, err = %v", files, err)
	}
}

func TestParseStripsCRLF(t *testing.T) {
	d := Parse("diff --git a/w.txt b/w.txt\r\n--- a/w.txt\r\n+++ b/w.txt\r\n@@ -1,2 +1,2 @@\r\n keep\r\n-old\r\n+new\r\n")
	if len(d.Hunks) != 1 || len(d.Hunks[0].Lines) != 3 {
		t.Fatalf("hunks = %+v", d.Hunks)
	}
	for _, l := range d.Hunks[0].Lines {
		if strings.Contains(l.Text, "\r") {
			t.Errorf("line %q still contains CR", l.Text)
		}
	}
	added := addedFile("one\r\ntwo\r\n")
	if len(added.Hunks) != 1 || added.Hunks[0].Lines[0].Text != "one" || added.Hunks[0].Lines[1].Text != "two" {
		t.Fatalf("addedFile CRLF = %+v", added.Hunks)
	}
}

func TestRenameWithReusedOldPath(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "line1\nline2\nline3\nline4\nline5\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "init")

	// Rename a.txt -> b.txt with a small edit, and create a brand-new a.txt.
	git(t, dir, "mv", "a.txt", "b.txt")
	write(t, dir, "b.txt", "line1\nline2\nline3\nline4\nline5\nline6\n")
	write(t, dir, "a.txt", "completely different\n")
	git(t, dir, "add", "a.txt", "b.txt")

	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repo.Files(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := byPath(files)
	bf, ok := got["b.txt"]
	if !ok {
		t.Fatalf("b.txt missing from %+v", files)
	}
	d, err := repo.Diff(context.Background(), bf)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range d.Hunks {
		for _, l := range h.Lines {
			if strings.Contains(l.Text, "completely different") || strings.HasPrefix(l.Text, "++ b/") || strings.HasPrefix(l.Text, "-- a/") {
				t.Errorf("b.txt diff leaked another file: %+v", l)
			}
		}
	}
}

func TestVanishedUntrackedFileNotMarkedBinary(t *testing.T) {
	dir := newRepo(t)
	repo, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	d, err := repo.Diff(context.Background(), File{Path: "gone.txt", Status: Untracked})
	if err != nil {
		t.Fatal(err)
	}
	if d.Binary || len(d.Hunks) != 0 {
		t.Fatalf("vanished untracked diff = %+v, want empty non-binary", d)
	}
}
