package server

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// Every theme the picker offers must be defined in the stylesheet, and must
// set every colour the default theme sets, or it would silently fall back.
func TestEveryThemeIsComplete(t *testing.T) {
	read := func(name string) string {
		b, err := uiFiles.ReadFile("ui/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	css := read("style.css")
	list := regexp.MustCompile(`const THEMES = \{([^}]*)\}`).FindStringSubmatch(read("explore.js"))
	if list == nil {
		t.Fatal("THEMES not found in explore.js")
	}
	token := regexp.MustCompile(`--([a-z0-9-]+):`)
	block := func(theme string) map[string]bool {
		i := strings.Index(css, `:root[data-theme="`+theme+`"] {`)
		if i < 0 {
			t.Fatalf("theme %q has no block in style.css", theme)
		}
		got := map[string]bool{}
		for _, m := range token.FindAllStringSubmatch(css[i:i+strings.Index(css[i:], "\n}")], -1) {
			got[m[1]] = true
		}
		return got
	}
	want := block("void")
	if len(want) < 20 {
		t.Fatalf("void sets only %d tokens", len(want))
	}
	names := regexp.MustCompile(`(\w+): "`).FindAllStringSubmatch(list[1], -1)
	if len(names) < 6 {
		t.Fatalf("found %d themes, want at least 6", len(names))
	}
	for _, n := range names {
		got := block(n[1])
		for k := range want {
			if !got[k] {
				t.Errorf("theme %q does not set --%s", n[1], k)
			}
		}
	}
}

// The panel must work offline: fonts, stars and icon come from the binary.
func TestPanelAssetsAreEmbedded(t *testing.T) {
	ui, err := fs.Sub(uiFiles, "ui")
	if err != nil {
		t.Fatal(err)
	}
	h := http.FileServerFS(ui)
	for path, typ := range map[string]string{
		"/fonts/mona-sans.woff2": "font/woff2", "/fonts/geist-mono.woff2": "font/woff2",
		"/stars.svg": "image/svg+xml", "/favicon.svg": "image/svg+xml",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != typ {
			t.Errorf("%s: %d %q, want 200 %q", path, rec.Code, rec.Header().Get("Content-Type"), typ)
		}
	}
}

// Every script, stylesheet and icon the page asks for must be in the binary.
func TestPageReferencesResolve(t *testing.T) {
	b, err := uiFiles.ReadFile("ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	refs := regexp.MustCompile(`(?:src|href)="([^":]+)"`).FindAllStringSubmatch(string(b), -1)
	if len(refs) < 5 {
		t.Fatalf("found %d references, want at least 5", len(refs))
	}
	for _, r := range refs {
		if _, err := uiFiles.ReadFile("ui/" + r[1]); err != nil {
			t.Errorf("index.html asks for %q: %v", r[1], err)
		}
	}
}
