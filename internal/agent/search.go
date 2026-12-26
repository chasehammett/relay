// edit_file, grep and find_files: the tools that let a model change one
// part of a file and find code without reading everything.

package agent

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// editFile replaces old with new in a file. old must occur exactly once
// unless all is set. When no exact match exists, a match that differs only
// in trailing whitespace or line endings is accepted if it is unique: open
// models often drop a trailing space or turn tabs at line ends into nothing.
func editFile(root, p, old, repl string, all bool) (string, error) {
	full, err := safePath(root, p)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%s does not exist; create it with write_file", p)
		}
		return "", err
	}
	if old == "" {
		return "", errors.New("old is empty; give the exact text to replace, or use write_file for a new file")
	}
	if old == repl {
		return "", errors.New("old and new are the same; nothing would change")
	}
	src := string(data)
	n := strings.Count(src, old)
	switch {
	case n == 1 || (n > 1 && all):
		out := strings.Replace(src, old, repl, -1)
		if !all {
			out = strings.Replace(src, old, repl, 1)
		}
		line := strings.Count(src[:strings.Index(src, old)], "\n") + 1
		if err := os.WriteFile(full, []byte(out), 0o644); err != nil {
			return "", err
		}
		return fmt.Sprintf("edited %s: replaced %d occurrence(s), first at line %d", p, max(1, n*boolInt(all)), line), nil
	case n > 1:
		return "", fmt.Errorf("old occurs %d times in %s; include more surrounding lines so it is unique, or set replace_all", n, p)
	}
	start, end, ok := looseMatch(src, old)
	if !ok {
		msg := fmt.Sprintf("old was not found in %s. It must match the file exactly, including indentation", p)
		if near := nearest(src, old); near != "" {
			return "", fmt.Errorf("%s. The closest lines in the file are these; copy old from them exactly (without the line numbers):\n%s", msg, near)
		}
		return "", fmt.Errorf("%s; read the file again and copy the lines", msg)
	}
	out := src[:start] + repl + src[end:]
	if err := os.WriteFile(full, []byte(out), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("edited %s at line %d (matched ignoring trailing whitespace)", p, strings.Count(src[:start], "\n")+1), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// looseMatch finds old in src comparing lines without trailing whitespace
// and \r. It returns the byte span of the single match in src.
func looseMatch(src, old string) (int, int, bool) {
	want := normLines(strings.Trim(old, "\n"))
	if len(want) == 0 || (len(want) == 1 && want[0] == "") {
		return 0, 0, false
	}
	found, ok := uniqueBlock(normLines(src), want)
	if !ok {
		return 0, 0, false
	}
	lines := strings.SplitAfter(src, "\n")
	start := 0
	for _, l := range lines[:found] {
		start += len(l)
	}
	end := start
	for _, l := range lines[found : found+len(want)] {
		end += len(l)
	}
	// Keep the final newline of the matched block if old did not end in one.
	if !strings.HasSuffix(old, "\n") && end > start && src[end-1] == '\n' {
		end--
	}
	return start, end, true
}

// normLines splits s into lines without trailing whitespace or \r.
func normLines(s string) []string {
	ls := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := range ls {
		ls[i] = strings.TrimRight(ls[i], " \t\r")
	}
	return ls
}

// uniqueBlock returns the line where want occurs in have, if exactly once.
func uniqueBlock(have, want []string) (int, bool) {
	found := -1
	for i := 0; i+len(want) <= len(have); i++ {
		if slices.Equal(have[i:i+len(want)], want) {
			if found >= 0 {
				return 0, false // ambiguous
			}
			found = i
		}
	}
	return found, found >= 0
}

// skipDir is where searches never go.
func skipDir(name string) bool {
	return name == ".git" || name == "node_modules" || name == ".relay" || name == "vendor" || name == ".venv" || name == "__pycache__"
}

// walkFiles calls f with each regular file under dir, relative to root.
func walkFiles(root, dir string, f func(rel, full string) bool) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		if d.IsDir() {
			if p != dir && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if !f(filepath.ToSlash(rel), p) {
			return filepath.SkipAll
		}
		return nil
	})
}

// globRE turns a glob into a regular expression over slash paths: ** is any
// number of directories, * and ? stay inside one path segment.
func globRE(g string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		switch c := g[i]; {
		case c == '*' && i+1 < len(g) && g[i+1] == '*':
			i++
			if i+1 < len(g) && g[i+1] == '/' {
				i++
				b.WriteString("(?:.*/)?")
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// globMatch matches a pattern with no slash against the file's base name
// (so "*.go" finds every Go file) and one with a slash against its path.
func globMatch(re *regexp.Regexp, pattern, rel string) bool {
	if !strings.Contains(pattern, "/") {
		return re.MatchString(path.Base(rel))
	}
	return re.MatchString(rel)
}

func findFiles(root, pattern string) (string, error) {
	if pattern == "" {
		return "", errors.New("pattern is required")
	}
	re, err := globRE(strings.TrimPrefix(pattern, "./"))
	if err != nil {
		return "", err
	}
	var out []string
	err = walkFiles(root, root, func(rel, _ string) bool {
		if globMatch(re, pattern, rel) {
			out = append(out, rel)
		}
		return len(out) < 500
	})
	sort.Strings(out)
	if len(out) == 0 {
		return "no files match " + pattern, err
	}
	return strings.Join(out, "\n"), err
}

func grepFiles(root, pattern, where, glob string) (string, error) {
	if pattern == "" {
		return "", errors.New("pattern is required")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("bad regular expression (RE2 syntax): %v", err)
	}
	dir, err := safePath(root, where)
	if err != nil {
		return "", err
	}
	var gre *regexp.Regexp
	if glob != "" {
		if gre, err = globRE(glob); err != nil {
			return "", err
		}
	}
	const maxMatches = 200
	var out []string
	more := false
	search := func(rel, full string) bool {
		if gre != nil && !globMatch(gre, glob, rel) {
			return true
		}
		for _, m := range grepFile(full, re, maxMatches-len(out)+1) {
			if len(out) == maxMatches {
				more = true
				return false
			}
			out = append(out, rel+":"+m)
		}
		return true
	}
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		rel, _ := filepath.Rel(root, dir)
		search(filepath.ToSlash(rel), dir)
	} else if err := walkFiles(root, dir, search); err != nil {
		return "", err
	}
	if len(out) == 0 {
		return "no matches for " + pattern, nil
	}
	if more {
		out = append(out, fmt.Sprintf("[more than %d matches; narrow the pattern, path or glob]", maxMatches))
	}
	return strings.Join(out, "\n"), nil
}

// grepFile returns "line: text" for matching lines of a text file. Binary
// files and files over 2 MB are skipped.
func grepFile(full string, re *regexp.Regexp, limit int) []string {
	info, err := os.Stat(full)
	if err != nil || info.Size() > 2<<20 {
		return nil
	}
	data, err := os.ReadFile(full)
	if err != nil || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return nil
	}
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 2<<20)
	for n := 1; sc.Scan() && len(out) < limit; n++ {
		if line := sc.Text(); re.MatchString(line) {
			if len(line) > 300 {
				line = line[:300] + "..."
			}
			out = append(out, fmt.Sprintf("%d: %s", n, line))
		}
	}
	return out
}

// nearest finds the part of src most like old, for an edit that missed: the
// window of the same number of lines whose words overlap old's the most. It
// returns those lines numbered, plus one of context each side, or "" when
// under a third of old's words match. The model can then copy text that is
// really there.
func nearest(src, old string) string {
	lines := strings.Split(src, "\n")
	want := strings.Split(strings.Trim(old, "\n"), "\n")
	if len(want) > 200 {
		return ""
	}
	target := wordSet(want)
	bestAt, best := bestWindow(lines, len(want), target)
	if bestAt < 0 || best*3 < len(target) {
		return ""
	}
	from, to := max(0, bestAt-1), min(len(lines), bestAt+len(want)+1)
	var b strings.Builder
	for i := from; i < to; i++ {
		fmt.Fprintf(&b, "%5d  %s\n", i+1, lines[i])
	}
	return strings.TrimRight(b.String(), "\n")
}

// bestWindow returns the start of the n-line window of lines sharing the
// most words with target, and that count; -1 when none shares any.
func bestWindow(lines []string, n int, target map[string]bool) (int, int) {
	bestAt, best := -1, 0
	for i := 0; i < max(1, len(lines)-n+1); i++ {
		score := 0
		for w := range wordSet(lines[i:min(len(lines), i+n)]) {
			if target[w] {
				score++
			}
		}
		if score > best {
			bestAt, best = i, score
		}
	}
	return bestAt, best
}

// wordSet is the identifiers and numbers in lines.
func wordSet(lines []string) map[string]bool {
	isWord := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	m := map[string]bool{}
	for _, l := range lines {
		for _, w := range strings.FieldsFunc(l, func(r rune) bool { return !isWord(r) }) {
			m[w] = true
		}
	}
	return m
}
