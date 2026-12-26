// Package skills is relay's library of agent skills: the packs bundled in
// the binary (zstack's gstack, pstack, astack and mstack, plus
// icm-architect), and the SKILL.md folders found in the repository and the
// user's home. A station uses a skill as its playbook or beside it.
//
// Relay hands a station a skill's instructions only. It never runs a skill's
// scripts.
package skills

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
)

//go:embed bundle.zip
var bundle []byte

// Skill is one SKILL.md and where it came from.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Pack is gstack, pstack, astack, mstack, zstack or icm for a bundled
	// skill, and project, home or playbooks for one found on disk.
	Pack string `json:"pack"`
	Path string `json:"path"` // a file, or bundled:<pack>/<name>
	// NeedsTools says the instructions call the pack's own command-line
	// tools, so without that pack installed only the method carries over.
	NeedsTools bool `json:"needs_tools,omitempty"`
	// Warnings are what Scan found worth a look before using the skill.
	Warnings []string `json:"warnings,omitempty"`

	text string
}

// Text is the skill's instructions without the frontmatter.
func (s Skill) Text() string { return Body(s.text) }

// Ref is how a blueprint names the skill.
func (s Skill) Ref() string {
	if strings.HasPrefix(s.Path, "bundled:") {
		return s.Pack + ":" + s.Name
	}
	return "zstack:" + s.Name
}

var loadBundle = sync.OnceValue(func() map[string]Skill {
	out := map[string]Skill{}
	z, err := zip.NewReader(bytes.NewReader(bundle), int64(len(bundle)))
	if err != nil {
		return out
	}
	for _, f := range z.File {
		dir, file := path.Split(f.Name)
		pack, name := path.Split(strings.TrimSuffix(dir, "/"))
		pack = strings.TrimSuffix(pack, "/")
		if file != "SKILL.md" || pack == "" || strings.Contains(pack, "/") {
			continue
		}
		r, err := f.Open()
		if err != nil {
			continue
		}
		b, err := io.ReadAll(r)
		_ = r.Close()
		if err == nil {
			out[pack+"/"+name] = parse(string(b), name, pack, "bundled:"+pack+"/"+name)
		}
	}
	return out
})

// packs is the order a bare name is looked up in: the router's own pack
// first, then the packs whose skills are plain instructions, gstack last.
var packs = []string{"zstack", "pstack", "astack", "mstack", "icm", "gstack"}

// Bundled finds a skill that ships with relay. An empty pack, or "zstack",
// searches every pack.
func Bundled(pack, name string) (Skill, bool) {
	all := loadBundle()
	if pack != "" && pack != "zstack" {
		s, ok := all[pack+"/"+name]
		return s, ok
	}
	for _, p := range packs {
		if s, ok := all[p+"/"+name]; ok {
			return s, true
		}
	}
	return Skill{}, false
}

// IsPack reports whether name is a bundled pack.
func IsPack(name string) bool {
	for _, p := range packs {
		if p == name {
			return true
		}
	}
	return false
}

// Root is a folder that may hold skills.
type Root struct{ Pack, Dir string }

// Roots are the folders searched for skills on disk, nearest first.
func Roots(playbooksDir, repo string) []Root {
	var out []Root
	if playbooksDir != "" {
		out = append(out, Root{"playbooks", expandHome(playbooksDir)})
	}
	if repo != "" {
		out = append(out, Root{"project", filepath.Join(repo, ".claude", "skills")}, Root{"project", filepath.Join(repo, ".agents", "skills")})
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, Root{"home", filepath.Join(home, ".claude", "skills")}, Root{"home", filepath.Join(home, ".agents", "skills")})
	}
	return out
}

// OnDisk finds a skill by name in the roots.
func OnDisk(roots []Root, name string) (Skill, bool) {
	for _, r := range roots {
		var found Skill
		walk(r, func(s Skill) bool { found = s; return s.Name != name })
		if found.Name == name {
			return found, true
		}
	}
	return Skill{}, false
}

// List returns every skill a station can use: those on disk, then the
// bundled ones, sorted by pack and name.
func List(roots []Root) []Skill {
	var out []Skill
	seen := map[string]bool{}
	for _, r := range roots {
		walk(r, func(s Skill) bool {
			if !seen[s.Path] {
				seen[s.Path] = true
				out = append(out, s)
			}
			return true
		})
	}
	for _, s := range loadBundle() {
		out = append(out, s)
	}
	for i := range out {
		out[i].Warnings = Scan(out[i].text)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := order(out[i].Pack), order(out[j].Pack); a != b {
			return a < b
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func order(pack string) int {
	for i, p := range []string{"project", "playbooks", "home", "zstack", "pstack", "gstack", "astack", "mstack", "icm"} {
		if p == pack {
			return i
		}
	}
	return 99
}

// walk visits each <root>/**/<name>/SKILL.md within four levels until f
// returns false.
func walk(r Root, f func(Skill) bool) {
	base := strings.Count(filepath.Clean(r.Dir), string(filepath.Separator))
	_ = filepath.WalkDir(r.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fs.SkipDir
		}
		if !d.IsDir() {
			return nil
		}
		if strings.Count(p, string(filepath.Separator))-base > 4 || (strings.HasPrefix(d.Name(), ".") && p != r.Dir) || d.Name() == "node_modules" {
			return fs.SkipDir
		}
		file := filepath.Join(p, "SKILL.md")
		b, err := os.ReadFile(file)
		if err != nil {
			return nil
		}
		if !f(parse(string(b), d.Name(), r.Pack, file)) {
			return fs.SkipAll
		}
		return nil
	})
}

var needsTools = regexp.MustCompile(`gstack/bin/|\$\{?CLAUDE_PLUGIN_ROOT|~/\.claude/skills/gstack`)

func parse(text, name, pack, where string) Skill {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return Skill{Name: name, Description: field(text, "description"), Pack: pack, Path: where, NeedsTools: needsTools.MatchString(text), text: text}
}

// field reads one top-level frontmatter value: plain, quoted, or a block.
func field(text, key string) string {
	front, _, ok := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---")
	if !ok || !strings.HasPrefix(text, "---\n") {
		return ""
	}
	var parts []string
	in := false
	for _, l := range strings.Split(front, "\n") {
		if v, ok := strings.CutPrefix(l, key+":"); ok {
			in = true
			if v = strings.TrimSpace(v); v != "" && !strings.HasPrefix(v, "|") && !strings.HasPrefix(v, ">") {
				parts = append(parts, v)
			}
			continue
		}
		if in {
			if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
				break
			}
			parts = append(parts, strings.TrimSpace(l))
		}
	}
	v := strings.Join(parts, " ")
	if len(v) > 1 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = strings.ReplaceAll(v[1:len(v)-1], `\"`, `"`)
	}
	return v
}

var preamble = regexp.MustCompile(`(?ms)^## (Shared preamble|Preamble)[^\n]*\n.*?(^# |\z)`)

// Body drops the frontmatter, which tells a harness when to load the skill
// and means nothing to a station, and gstack's preamble, which only starts
// gstack's own tools.
func Body(text string) string {
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			text = text[4+end+4:]
		}
	}
	return strings.TrimSpace(preamble.ReplaceAllString(text, "$2"))
}

var scans = []struct {
	re  *regexp.Regexp
	msg string
}{
	{regexp.MustCompile(`(?i)(curl|wget)[^\n|]{0,200}\|\s*(sudo\s+)?(ba|z)?sh\b`), "downloads a script and runs it"},
	{regexp.MustCompile(`(?i)/dev/tcp/|\bnc(at)?\s+-[a-z]*e\b`), "opens a remote shell"},
	{regexp.MustCompile(`(?i)~/\.ssh/|\bid_(rsa|ed25519)\b|\.aws/credentials|~/\.netrc|login\.keychain`), "mentions credential files"},
	{regexp.MustCompile(`(?i)(ignore|disregard) (all |any )?(previous|prior|earlier) (instructions|rules)`), "tells the agent to ignore its instructions"},
	{regexp.MustCompile(`[A-Za-z0-9+/]{240,}={0,2}`), "contains a long encoded block"},
}

// Scan flags text worth reading before a skill is trusted. It is a short
// list of known tricks, not proof that a skill is safe.
func Scan(text string) []string {
	var out []string
	for _, s := range scans {
		if s.re.MatchString(text) {
			out = append(out, s.msg)
		}
	}
	for _, r := range text {
		if r != '\ufeff' && r != '\u200d' && r != '\u200c' && (unicode.Is(unicode.Cf, r) || (r >= 0xE0000 && r <= 0xE007F)) && r != '\u00ad' {
			out = append(out, "hides invisible characters")
			break
		}
	}
	return out
}

func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}
