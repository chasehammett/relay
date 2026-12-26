package notes

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	src := "---\ntitle: \"Say hello\"\ntags: [relay/item, \"status/done\"]\nstatus: done\naliases:\n  - hi\n  - hello\n---\n" +
		"# Ignored heading\n\nSee [[line]], [[items/x/01-spec-1|the spec]] and [[01-build#Result]].\n" +
		"Also [design](docs/DESIGN.md#goals), ![img](img/a.png), [site](https://x.dev), [top](#top).\n" +
		"Inline `[[not-a-link]]` and a #todo tag, not an issue #12.\n" +
		"```\n[[also-not]]\n#nope\n```\n"
	n := Parse("items/x/x.md", src)
	if n.Title != "Say hello" || n.Properties["status"] != "done" || n.Properties["aliases"] != "hi, hello" {
		t.Errorf("properties: %+v", n)
	}
	if want := []string{"relay/item", "status/done", "todo"}; !reflect.DeepEqual(n.Tags, want) {
		t.Errorf("tags %q, want %q", n.Tags, want)
	}
	want := []string{"line", "items/x/01-spec-1", "01-build", "docs/DESIGN.md", "img/a.png"}
	if !reflect.DeepEqual(n.Links, want) {
		t.Errorf("links %q, want %q", n.Links, want)
	}
	if got := Parse("notes/plain.md", "no heading").Title; got != "plain" {
		t.Errorf("title falls back to the file name: %q", got)
	}
	if got := Parse("a.md", "| [[id\\|Title]] |").Links; !reflect.DeepEqual(got, []string{"id"}) {
		t.Errorf("a wikilink escaped for a table: %q", got)
	}
}

func TestResolve(t *testing.T) {
	ix := NewIndex([]string{"README.md", "docs/DESIGN.md", "docs/img/a.png", "line/01-spec.md", "deep/x/line.md", "line.md"})
	cases := []struct{ from, target, want string }{
		{"README.md", "docs/DESIGN.md", "docs/DESIGN.md"},
		{"README.md", "docs/DESIGN", "docs/DESIGN.md"},
		{"docs/HARNESS.md", "img/a.png", "docs/img/a.png"},
		{"docs/HARNESS.md", "DESIGN.md", "docs/DESIGN.md"},
		{"anywhere.md", "01-spec", "line/01-spec.md"},
		{"anywhere.md", "line", "line.md"}, // the shortest path wins
		{"anywhere.md", "LINE", "line.md"},
		{"docs/a.md", "../../etc/passwd", ""},
		{"a.md", "missing", ""},
	}
	for _, c := range cases {
		if got := ix.Resolve(c.from, c.target); got != c.want {
			t.Errorf("%s -> %s: got %q, want %q", c.from, c.target, got, c.want)
		}
	}
}
