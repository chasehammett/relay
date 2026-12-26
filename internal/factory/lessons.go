package factory

// Lessons are the line's memory of why work was sent back. Each rework
// records the reviewer's specific points against the station the item went
// back to; that station's prompt then lists the recent ones. A mistake the
// line was told about once is not paid for again on the next item. They are
// kept in lessons.jsonl and mirrored as LESSONS.md in the vault.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Lesson is one rework's reasons.
type Lesson struct {
	Time   time.Time `json:"time"`
	From   string    `json:"from"` // the station that failed the item
	To     string    `json:"to"`   // the station it went back to
	Item   string    `json:"item"`
	Points []string  `json:"points"`
}

const lessonsKeep = 500

var (
	bulletRE  = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+(.+)$`)
	verdictLn = regexp.MustCompile(`(?i)^\W*verdict\W*:?`)
)

// lessonPoints pulls the specific points out of a failure: its list items,
// or its first sentence when it has none. Headings, the verdict line and
// the panel's own tally are left out. At most five points of 200 bytes.
func lessonPoints(summary string) []string {
	var out []string
	var first string
	for _, l := range strings.Split(summary, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") || verdictLn.MatchString(t) || strings.HasPrefix(t, "Panel ") || strings.HasPrefix(t, "From ") {
			continue
		}
		if m := bulletRE.FindStringSubmatch(t); m != nil {
			p := strings.Trim(strings.TrimSpace(m[1]), "*_` ")
			if p != "" {
				out = append(out, clip(p, 200))
			}
		} else if first == "" {
			first = clip(t, 200)
		}
		if len(out) == 5 {
			break
		}
	}
	if len(out) == 0 && first != "" {
		out = []string{first}
	}
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

func (s *Store) lessonsPath() string { return filepath.Join(s.Dir, "lessons.jsonl") }

// AddLesson records a rework's reasons. Lessons with no points are dropped.
func (s *Store) AddLesson(l Lesson) {
	if len(l.Points) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all := s.loadLessonsLocked()
	all = append(all, l)
	if len(all) > lessonsKeep {
		all = all[len(all)-lessonsKeep:]
	}
	var b strings.Builder
	for _, x := range all {
		line, _ := json.Marshal(x)
		b.Write(line)
		b.WriteByte('\n')
	}
	tmp := s.lessonsPath() + ".tmp"
	if os.WriteFile(tmp, []byte(b.String()), 0o644) == nil {
		_ = os.Rename(tmp, s.lessonsPath())
	}
	s.emitLocked(Event{Kind: "lesson", Item: l.Item, Stage: l.To, Detail: strings.Join(l.Points, "; ")})
}

func (s *Store) loadLessonsLocked() []Lesson {
	f, err := os.Open(s.lessonsPath())
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var out []Lesson
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var l Lesson
		if json.Unmarshal(sc.Bytes(), &l) == nil {
			out = append(out, l)
		}
	}
	return out
}

// AllLessons returns every kept lesson, oldest first.
func (s *Store) AllLessons() []Lesson {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLessonsLocked()
}

// Lessons returns up to n distinct recent points for work sent back to a
// station, newest first.
func (s *Store) Lessons(stage string, n int) []string {
	all := s.AllLessons()
	seen := map[string]bool{}
	var out []string
	for i := len(all) - 1; i >= 0 && len(out) < n; i-- {
		if all[i].To != stage {
			continue
		}
		for _, p := range all[i].Points {
			key := strings.ToLower(p)
			if seen[key] || len(out) >= n {
				continue
			}
			seen[key] = true
			out = append(out, p+" (from "+all[i].From+")")
		}
	}
	return out
}
