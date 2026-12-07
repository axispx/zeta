package policy

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// safePrograms are programs that only read and report: no flag turns one into a
// write, a delete, or a runner of something named in its arguments, so a command
// built from them has nothing for a human to approve. What is absent matters as
// much — `sort` writes with -o, `rg` runs a command with --pre, `find` runs one
// with -exec, and `python` runs whatever it is handed.
var safePrograms = map[string]bool{
	"basename": true, "cat": true, "cd": true, "cmp": true, "cut": true,
	"df": true, "diff": true, "dirname": true, "du": true, "echo": true,
	"expr": true, "false": true, "grep": true, "head": true, "id": true, "jq": true, "ls": true, "md5": true, "md5sum": true, "nl": true,
	"paste": true, "printf": true, "pwd": true, "readlink": true,
	"realpath": true, "rev": true, "seq": true, "sha1sum": true,
	"sha256sum": true, "shasum": true, "sleep": true, "stat": true,
	"strings": true, "sw_vers": true, "tail": true, "test": true, "tr": true,
	"true": true, "type": true, "uname": true, "uniq": true, "wc": true, "which": true,
	"whoami": true, "[": true,
}

// shellWord is one shell-tokenized word with quoting metadata.
type shellWord struct {
	text        string
	fullyQuoted bool // true when every byte came from quotes or backslash escapes
}

// shellWords splits one simple sub-command on unquoted blanks, honoring single
// quotes, double quotes, and backslash escapes. ok is false on unbalanced quotes
// or a trailing backslash.
func shellWords(s string) ([]shellWord, bool) {
	var words []shellWord
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		var b strings.Builder
		unquoted := false
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			switch s[i] {
			case '\'':
				j := strings.IndexByte(s[i+1:], '\'')
				if j < 0 {
					return nil, false
				}
				b.WriteString(s[i+1 : i+1+j])
				i += j + 2
			case '"':
				i++
				closed := false
				for i < len(s) {
					if s[i] == '"' {
						i++
						closed = true
						break
					}
					if s[i] == '\\' && i+1 < len(s) {
						next := s[i+1]
						// Inside double quotes POSIX sh only escapes \, ", $, `.
						if next == '\\' || next == '"' || next == '$' || next == '`' {
							b.WriteByte(next)
							i += 2
							continue
						}
					}
					b.WriteByte(s[i])
					i++
				}
				if !closed {
					return nil, false
				}
			case '\\':
				if i+1 >= len(s) {
					return nil, false
				}
				b.WriteByte(s[i+1])
				i += 2
			default:
				unquoted = true
				b.WriteByte(s[i])
				i++
			}
		}
		words = append(words, shellWord{text: b.String(), fullyQuoted: !unquoted})
	}
	return words, true
}

func wordTexts(words []shellWord) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = w.text
	}
	return out
}

// SafeCommand reports whether one sub-command can run without approval: every
// program it names only reads, it does not name a dotenv secret, and it does not
// reach outside the workspace. A command it rejects is not dangerous, only
// unproven — the caller asks as usual.
//
// This is a guardrail, not a sandbox. It says what a command cannot do; it does
// not consider whether the output is safe to show, so it must never be widened
// to a program whose flags can write or execute.
//
// root is the workspace root; paths inside it are not "outside". Empty means
// only the scratch locations (see ScratchPath) are exempt.
func SafeCommand(command, root string) bool {
	return safeCommandAt(command, root, root)
}

func safeCommandAt(command, root, cwd string) bool {
	words, ok := shellWords(command)
	if !ok || len(words) == 0 {
		return false
	}
	return safeWords(wordTexts(words)) && !crossesProtectedPath(words, root, cwd)
}

// safeWords applies the program list and the per-program option checks.
func safeWords(words []string) bool {
	name := programName(words[0])
	// Both exist on Linux only; elsewhere the bare name is not a program known
	// to read.
	if name == "numfmt" || name == "tac" {
		return runtime.GOOS == "linux"
	}
	if safePrograms[name] {
		return true
	}
	switch name {
	case "base64":
		// -o writes a file, which is the one thing base64 cannot be trusted not
		// to do.
		return !slices.ContainsFunc(words, func(a string) bool {
			return a == "-o" || a == "--output" ||
				strings.HasPrefix(a, "--output=") || (strings.HasPrefix(a, "-o") && a != "-o")
		})
	case "file":
		// -C/--compile writes a compiled magic file; -z/-Z/--uncompress invokes
		// a decompressor.
		return !slices.ContainsFunc(words[1:], func(a string) bool {
			if strings.HasPrefix(a, "--") {
				return a == "--compile" || a == "--uncompress" || a == "--uncompress-noreport"
			}
			return strings.HasPrefix(a, "-") && strings.ContainsAny(a[1:], "CzZ")
		})
	case "find":
		// Options that execute a command, delete a match, or write path names
		// to a file.
		return !slices.ContainsFunc(words, func(a string) bool {
			return slices.Contains([]string{
				"-exec", "-execdir", "-ok", "-okdir", "-delete",
				"-fls", "-fprint", "-fprint0", "-fprintf",
			}, a)
		})
	case "rg":
		return !slices.ContainsFunc(words, func(a string) bool {
			// --pre and --hostname-bin take a command to run; --search-zip and
			// -z call out to a decompressor.
			if a == "--search-zip" || a == "-z" {
				return true
			}
			for _, opt := range []string{"--pre", "--hostname-bin"} {
				if a == opt || strings.HasPrefix(a, opt+"=") {
					return true
				}
			}
			return false
		})
	case "git":
		return safeGitCommand(words)
	case "sed":
		// Only `sed -n {N|M,N}p`: a line range to print, with no script to run.
		return len(words) > 2 && len(words) <= 4 && words[1] == "-n" && validSedRange(words[2])
	case "sort":
		// -o writes a file and --compress-program runs one; a short-flag cluster
		// containing o (-ro) is -o too.
		return !slices.ContainsFunc(words[1:], func(a string) bool {
			if strings.HasPrefix(a, "--") {
				return a == "--output" || strings.HasPrefix(a, "--output=") ||
					strings.HasPrefix(a, "--compress-program")
			}
			return strings.HasPrefix(a, "-") && strings.Contains(a, "o")
		})
	case "command":
		// `command -v name` looks a program up; `command name` runs it.
		return len(words) > 2 && (words[1] == "-v" || words[1] == "-V")
	case "go":
		return safeGoCommand(words)
	}
	return false
}

// safeGoCommand reports whether a go invocation only reports: its version,
// docs, the package graph, or the environment. `go env -w` writes the config and
// `go list -toolexec` runs a program.
func safeGoCommand(words []string) bool {
	if len(words) < 2 {
		return false
	}
	args := words[2:]
	switch words[1] {
	case "version", "doc":
		return true
	case "env":
		return !slices.ContainsFunc(args, func(a string) bool {
			return a == "-w" || a == "-u" || a == "-changed"
		})
	case "list":
		return !slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "-toolexec") || strings.HasPrefix(a, "-exec") ||
				strings.HasPrefix(a, "-overlay")
		})
	}
	return false
}

// safeGitCommand reports whether a git invocation is a read-only query. Global
// options come first because they redirect what git reads (--git-dir, -C) or run
// something (-c), which would make any subcommand a gate on the wrong thing.
func safeGitCommand(words []string) bool {
	idx, sub, ok := findGitSubcommand(words, gitReadOnlySubcommands)
	if !ok {
		return false
	}
	if slices.ContainsFunc(words[1:idx], gitUnsafeGlobalOption) {
		return false
	}
	args := words[idx+1:]
	if slices.ContainsFunc(args, gitUnsafeSubcommandOption) {
		return false
	}
	switch sub {
	case "branch":
		return gitBranchIsReadOnly(args)
	case "tag":
		return gitTagIsListing(args)
	case "remote":
		return gitRemoteIsListing(args)
	case "config":
		return gitConfigIsReadOnly(args)
	case "grep":
		// -O / --open-files-in-pager runs a command on the matching files.
		return !slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "-O") || strings.HasPrefix(a, "--open-files-in-pager")
		})
	}
	return true
}

// gitReadOnlySubcommands are the git subcommands that only query the
// repository. branch, tag, remote and config also mutate, so their flags are
// checked separately.
var gitReadOnlySubcommands = []string{
	"status", "log", "diff", "show", "branch", "tag", "remote", "config", "ls-files",
	"ls-tree", "for-each-ref", "rev-parse", "rev-list", "blame", "grep",
	"describe", "merge-base", "shortlog", "cat-file",
}

// gitConfigIsReadOnly reports whether `git config` is strictly querying config
// (explicit --list/-l/--get/--get-all/--get-regexp/--get-urlmatch) with only
// read-only flags and no --file/-f redirect to an arbitrary file.
func gitConfigIsReadOnly(args []string) bool {
	mode := ""
	positional := 0
	for _, arg := range args {
		switch {
		case arg == "-l" || arg == "--list":
			if mode != "" && mode != "list" {
				return false
			}
			mode = "list"
		case arg == "--get" || arg == "--get-all" || arg == "--get-regexp":
			if mode != "" {
				return false
			}
			mode = "get"
		case arg == "--get-urlmatch":
			if mode != "" {
				return false
			}
			mode = "urlmatch"
		case slices.Contains([]string{
			"--show-origin", "--show-scope", "--name-only", "--null", "-z",
			"--includes", "--no-includes", "--local", "--global", "--system", "--worktree",
			"--bool", "--int", "--bool-or-int", "--path", "--expiry-date", "--fixed-value",
		}, arg):
		case strings.HasPrefix(arg, "--type=") || strings.HasPrefix(arg, "--default="):
		case strings.HasPrefix(arg, "-"):
			return false
		default:
			positional++
		}
	}
	switch mode {
	case "list":
		return positional == 0
	case "get":
		return positional == 1 || positional == 2
	case "urlmatch":
		return positional == 2
	default:
		return false
	}
}

// gitTagIsListing reports whether `git tag` is listing rather than creating or
// deleting: it names -l/--list and nothing but listing options.
func gitTagIsListing(args []string) bool {
	listing := false
	for _, arg := range args {
		switch {
		case arg == "-l" || arg == "--list":
			listing = true
		case !strings.HasPrefix(arg, "-"):
			// A pattern or the commit a filter names; harmless next to --list.
		case slices.Contains([]string{
			"-i", "--ignore-case", "--contains", "--no-contains", "--merged",
			"--no-merged", "--points-at", "--column", "--no-column",
		}, arg):
		case arg == "-n" || strings.HasPrefix(arg, "--sort=") || strings.HasPrefix(arg, "--format="):
		case strings.HasPrefix(arg, "-n") && strings.Trim(arg[2:], "0123456789") == "":
		default:
			return false
		}
	}
	return listing
}

// gitRemoteIsListing reports whether `git remote` only lists remotes or prints
// one's URL.
func gitRemoteIsListing(args []string) bool {
	if len(args) == 0 {
		return true
	}
	if args[0] == "get-url" {
		return true
	}
	for _, arg := range args {
		if arg != "-v" && arg != "--verbose" {
			return false
		}
	}
	return true
}

// findGitSubcommand finds a wanted subcommand, skipping the global options that
// may precede it. git's first non-option word is the subcommand, so anything
// else ends the scan rather than being mistaken for a later argument.
func findGitSubcommand(words, wanted []string) (int, string, bool) {
	skipNext := false
	for i := 1; i < len(words); i++ {
		if skipNext {
			skipNext = false
			continue
		}
		arg := words[i]
		if gitGlobalOptionWithInlineValue(arg) {
			continue
		}
		if gitGlobalOptionWithValue(arg) {
			skipNext = true
			continue
		}
		if arg == "--" || strings.HasPrefix(arg, "-") {
			continue
		}
		if slices.Contains(wanted, arg) {
			return i, arg, true
		}
		return 0, "", false
	}
	return 0, "", false
}

// gitUnsafeGlobalOption reports an option that changes which repository is read
// or runs a command before the subcommand.
func gitUnsafeGlobalOption(arg string) bool {
	return arg == "-p" || arg == "--paginate" ||
		gitGlobalOptionWithValue(arg) || gitGlobalOptionWithInlineValue(arg)
}

// gitGlobalOptionWithValue reports a global option whose value is the next word,
// so a scan for the subcommand has to skip that word too.
func gitGlobalOptionWithValue(arg string) bool {
	return slices.Contains([]string{
		"-C", "-c", "--config-env", "--exec-path", "--git-dir",
		"--namespace", "--super-prefix", "--work-tree",
	}, arg)
}

// gitGlobalOptionWithInlineValue reports a global option carrying its value in
// the same word.
func gitGlobalOptionWithInlineValue(arg string) bool {
	if (strings.HasPrefix(arg, "-C") || strings.HasPrefix(arg, "-c")) && len(arg) > 2 {
		return true
	}
	for _, p := range []string{
		"--config-env=", "--exec-path=", "--git-dir=", "--namespace=",
		"--super-prefix=", "--work-tree=",
	} {
		if strings.HasPrefix(arg, p) {
			return true
		}
	}
	return false
}

// gitUnsafeSubcommandOption reports an option that makes a read-only-looking
// subcommand write to a file or run an external tool.
func gitUnsafeSubcommandOption(arg string) bool {
	if slices.Contains([]string{"--output", "--ext-diff", "--textconv", "--exec", "--filters"}, arg) {
		return true
	}
	return strings.HasPrefix(arg, "--output=") || strings.HasPrefix(arg, "--exec=")
}

// gitBranchIsReadOnly reports whether `git branch` is listing rather than
// creating, renaming, or deleting.
func gitBranchIsReadOnly(args []string) bool {
	if len(args) == 0 {
		return true // `git branch` alone lists.
	}
	sawReadOnlyFlag := false
	for _, arg := range args {
		switch {
		case slices.Contains([]string{
			"--list", "-l", "--show-current", "-a", "--all",
			"-r", "--remotes", "-v", "-vv", "--verbose",
		}, arg):
			sawReadOnlyFlag = true
		case strings.HasPrefix(arg, "--format="):
			sawReadOnlyFlag = true
		default:
			// Any other flag or positional argument can create, rename, or
			// delete a branch.
			return false
		}
	}
	return sawReadOnlyFlag
}

// validSedRange reports whether arg is a `sed -n` address like `10` or `1,5`,
// optionally carrying the `p` command.
func validSedRange(arg string) bool {
	core, ok := strings.CutSuffix(arg, "p")
	if !ok {
		return false
	}
	parts := strings.Split(core, ",")
	if len(parts) > 2 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.IndexFunc(p, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return false
		}
	}
	return true
}

// crossesProtectedPath reports whether the command names a file the surrounding
// gates would have asked about: a dotenv secret, or a path outside the
// workspace.
//
// A read-only program is approved here without the sandbox another agent would
// be running it in, so naming one of these still has to reach the user rather
// than read a secret or escape the workspace unasked.
func crossesProtectedPath(words []shellWord, root, cwd string) bool {
	if cwd == "" {
		cwd = root
	}
	name := programName(words[0].text)
	// A bare `cd` (or `cd -`) leaves the workspace without naming a path.
	if name == "cd" && (len(words) == 1 || words[1].text == "-") {
		return true
	}
	// echo and printf never open files; fully quoted arguments cannot even
	// expand globs or tilde, so only unquoted arguments are inspected.
	if name == "echo" || name == "printf" {
		for _, w := range words[1:] {
			if w.fullyQuoted || w.text == "" || strings.HasPrefix(w.text, "-") {
				continue
			}
			if EnvFile(w.text) || escapesWorkspaceAt(w.text, root, cwd) {
				return true
			}
		}
		return false
	}
	// grep, rg, and git grep take a search regex (not a file path) as their
	// pattern argument; inspect only file arguments and -f/--file values.
	if name == "grep" || name == "rg" {
		return searchArgsCrossProtectedPath(name, words[1:], root, cwd)
	}
	if name == "git" {
		texts := wordTexts(words)
		if idx, sub, ok := findGitSubcommand(texts, []string{"grep"}); ok && sub == "grep" {
			// Still check any global options before `grep` (e.g. -C /etc).
			for _, w := range words[1:idx] {
				if w.text == "" || strings.HasPrefix(w.text, "-") {
					continue
				}
				if EnvFile(w.text) || escapesWorkspaceAt(w.text, root, cwd) {
					return true
				}
			}
			return searchArgsCrossProtectedPath("grep", words[idx+1:], root, cwd)
		}
	}
	for _, w := range words[1:] {
		arg := w.text
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		if EnvFile(arg) || escapesWorkspaceAt(arg, root, cwd) {
			return true
		}
	}
	return false
}

// searchArgsCrossProtectedPath checks only the file-path arguments of grep / rg
// (including -f/--file and rg's --ignore-file), skipping regex patterns and
// non-path option values so `grep -rn "process.env" .` or `grep -rn "/update" .`
// is not mistaken for opening `.env` or `/update`.
func searchArgsCrossProtectedPath(prog string, args []shellWord, root, cwd string) bool {
	checkPath := func(p string) bool {
		return p != "" && (EnvFile(p) || escapesWorkspaceAt(p, root, cwd))
	}
	hasPattern := false
	afterDash := false
	for i := 0; i < len(args); i++ {
		arg := args[i].text
		if !afterDash {
			if arg == "--" {
				afterDash = true
				continue
			}
			if strings.HasPrefix(arg, "--") {
				if val, ok := strings.CutPrefix(arg, "--file="); ok {
					hasPattern = true
					if checkPath(val) {
						return true
					}
					continue
				}
				if prog == "rg" {
					if val, ok := strings.CutPrefix(arg, "--ignore-file="); ok {
						if checkPath(val) {
							return true
						}
						continue
					}
				}
				if arg == "--file" {
					hasPattern = true
					if i+1 < len(args) {
						i++
						if checkPath(args[i].text) {
							return true
						}
					}
					continue
				}
				if prog == "rg" && arg == "--ignore-file" {
					if i+1 < len(args) {
						i++
						if checkPath(args[i].text) {
							return true
						}
					}
					continue
				}
				if arg == "--regexp" {
					hasPattern = true
					i++ // skip pattern value
					continue
				}
				if strings.HasPrefix(arg, "--regexp=") {
					hasPattern = true
					continue
				}
				if searchLongFlagTakesValue(prog, arg) {
					i++ // skip non-path option value
				}
				continue
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				// Handle short options and clusters like -rn, -ePAT, -fFILE, -A8.
				flags := arg[1:]
				for j := 0; j < len(flags); j++ {
					ch := flags[j]
					if ch == 'e' {
						hasPattern = true
						if j == len(flags)-1 {
							i++ // next word is the pattern
						}
						break
					}
					if ch == 'f' {
						hasPattern = true
						if j < len(flags)-1 {
							if checkPath(flags[j+1:]) {
								return true
							}
						} else if i+1 < len(args) {
							i++
							if checkPath(args[i].text) {
								return true
							}
						}
						break
					}
					if searchShortFlagTakesValue(prog, ch) {
						if j == len(flags)-1 {
							i++ // next word is the non-path option value
						}
						break
					}
				}
				continue
			}
		}
		if !hasPattern {
			hasPattern = true
			continue // first positional arg is the regex pattern
		}
		if checkPath(arg) {
			return true
		}
	}
	return false
}

func searchShortFlagTakesValue(prog string, ch byte) bool {
	switch ch {
	case 'A', 'B', 'C', 'm', 'd', 'D':
		return true
	}
	if prog == "rg" {
		switch ch {
		case 'g', 't', 'T', 'M', 'j', 'E', 'r':
			return true
		}
	}
	return false
}

func searchLongFlagTakesValue(prog, arg string) bool {
	switch arg {
	case "--max-count", "--include", "--exclude", "--exclude-dir",
		"--label", "--color", "--colour", "--directories", "--devices",
		"--binary-files", "--after-context", "--before-context", "--context":
		return true
	}
	if prog == "rg" {
		switch arg {
		case "--glob", "--iglob", "--type", "--type-not", "--type-add",
			"--max-columns", "--max-depth", "--colors", "--threads", "--encoding",
			"--context-separator", "--field-context-separator", "--field-match-separator",
			"--path-separator", "--replace", "--sort", "--sortr", "--engine":
			return true
		}
	}
	return false
}

// ProtectedPath reports whether a sub-command names a dotenv secret or a path
// outside the workspace — the reads a human always sees, whatever else approves
// the command. root is the workspace root.
func ProtectedPath(command, root string) bool {
	return protectedPathAt(command, root, root)
}

func protectedPathAt(command, root, cwd string) bool {
	words, ok := shellWords(command)
	if !ok {
		return true
	}
	return len(words) > 0 && crossesProtectedPath(words, root, cwd)
}

// tokenSplit cuts text at whitespace, quotes, and the punctuation that surrounds
// a path in code, so `open('/etc/passwd')` yields the path.
func tokenSplit(r rune) bool {
	return strings.ContainsRune(" \t\r\n'\"`()[]{},=;|&<>", r)
}

// dotenvMention matches a dotenv file name anywhere in text: `.env`, `.env.local`
// (not `.env.example`, and not `.environ`).
var dotenvMention = regexp.MustCompile(`(^|[^\w])\.env(\.[\w-]+)*([^\w.-]|$)`)

// ProtectedText is ProtectedPath for a command that cannot be split into
// sub-commands (a here-doc script, a substitution, a redirect): there is no
// argument list to read, so every word in the text is a candidate, and any
// mention of a dotenv file counts. It over-reads on purpose, never the reverse.
func ProtectedText(command, root string) bool {
	for _, m := range dotenvMention.FindAllString(command, -1) {
		if !strings.Contains(m, ".env.example") {
			return true
		}
	}
	heredocs := heredocRanges(command)
	for i := 0; i < len(command); {
		for i < len(command) && tokenSplit(rune(command[i])) {
			i++
		}
		start := i
		for i < len(command) && !tokenSplit(rune(command[i])) {
			i++
		}
		if start == i {
			break
		}
		tok := command[start:i]
		if tok == "/" || strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "//") {
			continue // an operator, a flag, or the slashes of a URL
		}
		if strings.HasPrefix(tok, "/") && !rootDirExists(tok) {
			continue // `</script>`, `x/3600`: no such directory, nothing to read
		}
		// Inside a here-doc body, a bare unquoted `..` (e.g. `"{start} .. {end}"`)
		// is prose or range syntax, not a path; `'..'`, `".."`, and `../x` still check.
		if tok == ".." && inRanges(start, heredocs) && !quotedSpan(command, start, i) {
			continue
		}
		if !isCodeEnvAccess(tok) && EnvFile(tok) {
			return true
		}
		if escapesWorkspace(tok, root) {
			return true
		}
	}
	return false
}

// isCodeEnvAccess reports runtime environment property accesses in code that end
// in `.env` (like JS `process.env` or `import.meta.env`), which are not dotenv
// filenames.
func isCodeEnvAccess(tok string) bool {
	switch tok {
	case "process.env", "import.meta.env", "Bun.env", "Deno.env", "os.env", "sys.env":
		return true
	}
	return false
}

type byteRange struct{ start, end int }

// heredocRanges locates the byte ranges of here-doc bodies in command.
func heredocRanges(command string) []byteRange {
	var ranges []byteRange
	lines := strings.SplitAfter(command, "\n")
	offset := 0
	var pending []struct {
		delim    string
		stripTab bool
	}
	for _, line := range lines {
		lineStart := offset
		offset += len(line)
		trimmedLine := strings.TrimRight(line, "\r\n")
		if len(pending) > 0 {
			cur := pending[0]
			check := trimmedLine
			if cur.stripTab {
				check = strings.TrimLeft(check, "\t")
			}
			if check == cur.delim {
				pending = pending[1:]
				continue
			}
			ranges = append(ranges, byteRange{lineStart, offset})
			continue
		}
		// Scan for `<<` / `<<-` delimiters on this shell line.
		for j := 0; j+1 < len(trimmedLine); j++ {
			if trimmedLine[j] != '<' || trimmedLine[j+1] != '<' {
				continue
			}
			if j+2 < len(trimmedLine) && trimmedLine[j+2] == '<' {
				j += 2 // here-string `<<<`, no body lines
				continue
			}
			k := j + 2
			stripTab := false
			if k < len(trimmedLine) && trimmedLine[k] == '-' {
				stripTab = true
				k++
			}
			for k < len(trimmedLine) && (trimmedLine[k] == ' ' || trimmedLine[k] == '\t') {
				k++
			}
			var delim strings.Builder
			for k < len(trimmedLine) && !strings.ContainsRune(" \t;&|<>()", rune(trimmedLine[k])) {
				if trimmedLine[k] == '\'' || trimmedLine[k] == '"' || trimmedLine[k] == '\\' {
					k++
					continue
				}
				delim.WriteByte(trimmedLine[k])
				k++
			}
			if delim.Len() > 0 {
				pending = append(pending, struct {
					delim    string
					stripTab bool
				}{delim.String(), stripTab})
			}
			j = k
		}
	}
	return ranges
}

func inRanges(pos int, ranges []byteRange) bool {
	for _, r := range ranges {
		if pos >= r.start && pos < r.end {
			return true
		}
	}
	return false
}

func quotedSpan(s string, start, end int) bool {
	if start == 0 || end >= len(s) {
		return false
	}
	return (s[start-1] == '\'' && s[end] == '\'') || (s[start-1] == '"' && s[end] == '"')
}

// rootDirExists reports whether the first component of the absolute path tok is
// a directory under /. A token in code that merely starts with a slash
// (`/script` from `</script>`, `/3600` from a division) names nothing real.
func rootDirExists(tok string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(tok, "/"), "/")
	if first == "" || strings.ContainsAny(first, "*?[") {
		return true // a glob at the top level could match anything
	}
	_, err := os.Lstat("/" + first)
	return err == nil
}

// escapesWorkspace reports whether arg names a path that leaves the workspace:
// absolute, home-relative, or climbing with `..`. root is the workspace root; a
// path that resolves inside it stays inside however it is spelled
// (`~/Developer/app/x` in the app's own workspace). ScratchPath locations never
// count as outside.
func escapesWorkspace(arg, root string) bool {
	return escapesWorkspaceAt(arg, root, root)
}

func escapesWorkspaceAt(arg, root, cwd string) bool {
	if cwd == "" {
		cwd = root
	}
	arg = expandHome(arg, cwd)
	if arg == "" {
		return true // `~other`: someone else's home
	}
	if filepath.IsAbs(arg) {
		clean := filepath.Clean(arg)
		return !within(clean, root) && !ScratchPath(clean)
	}
	if !slices.Contains(strings.Split(filepath.ToSlash(arg), "/"), "..") {
		return false
	}
	return root == "" || !within(filepath.Join(cwd, arg), root)
}

// expandHome rewrites a leading ~, $HOME, ${HOME} to the home directory, and
// $PWD to the root. It returns "" for ~name, which belongs to another user.
func expandHome(arg, root string) string {
	for _, v := range []string{"$PWD", "${PWD}"} {
		if arg == v || strings.HasPrefix(arg, v+"/") {
			if root == "" {
				return "/"
			}
			return root + arg[len(v):]
		}
	}
	rest, ok := "", false
	for _, v := range []string{"~", "$HOME", "${HOME}"} {
		if arg == v || strings.HasPrefix(arg, v+"/") {
			rest, ok = arg[len(v):], true
			break
		}
	}
	if !ok {
		if strings.HasPrefix(arg, "~") {
			return ""
		}
		return arg
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "/" // unknown home: treat as outside
	}
	return home + rest
}

// within reports whether clean (a cleaned absolute path) is dir or under it.
func within(clean, dir string) bool {
	if dir == "" {
		return false
	}
	dir = filepath.Clean(dir)
	return clean == dir || strings.HasPrefix(clean, dir+string(filepath.Separator))
}

// ScratchPath reports whether abs is somewhere a coding agent routinely reads
// and writes without it being "the user's machine": the OS temp directory, the
// null device, and the Go module cache (public dependency source). Dotenv files
// stay protected wherever they are.
func ScratchPath(abs string) bool {
	abs = filepath.Clean(abs)
	if EnvFile(abs) {
		return false
	}
	switch abs {
	case "/dev/null", "/dev/stdin", "/dev/stdout", "/dev/stderr":
		return true
	}
	for _, dir := range scratchRoots() {
		if within(abs, dir) {
			return true
		}
	}
	return false
}

// scratchOverride replaces the default scratch locations when scratchSet.
var (
	scratchOverride []string
	scratchSet      bool
)

// SetScratchRoots replaces the directories ScratchPath covers, and returns a
// function that restores the previous state. It exists for tests, which use the
// system temp directory as the "outside" place and must not find it exempt.
// Not safe to call while commands are being judged.
func SetScratchRoots(roots ...string) (restore func()) {
	prevRoots, prevSet := scratchOverride, scratchSet
	scratchOverride, scratchSet = roots, true
	return func() { scratchOverride, scratchSet = prevRoots, prevSet }
}

// scratchRoots lists the directories ScratchPath covers.
func scratchRoots() []string {
	if scratchSet {
		return scratchOverride
	}
	roots := []string{"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"}
	if dir := os.Getenv("GOMODCACHE"); dir != "" {
		roots = append(roots, dir)
	} else if gp := os.Getenv("GOPATH"); gp != "" {
		for _, p := range filepath.SplitList(gp) {
			roots = append(roots, filepath.Join(p, "pkg", "mod"))
		}
	} else if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, "go", "pkg", "mod"))
	}
	return roots
}

// programName strips the directories from a program path, so `/bin/ls -la` is
// recognised the same way as `ls -la`.
func programName(word string) string {
	if i := strings.LastIndexByte(word, '/'); i >= 0 {
		return word[i+1:]
	}
	return word
}

// EnvFile reports whether path is a dotenv secret (.env / .env.*, not
// .env.example). path is '/' -separated (workspace-relative or absolute).
func EnvFile(p string) bool {
	base := path.Base(filepath.ToSlash(p))
	if base == "" || base == "." || base == "/" || base == ".env.example" {
		return false
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	return strings.HasSuffix(base, ".env")
}
