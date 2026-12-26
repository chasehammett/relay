package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func call(t *testing.T, h http.Handler, method, path, body string, out any) int {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Host = "127.0.0.1:7070"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %v in %s", path, err, rec.Body)
		}
	}
	return rec.Code
}

func TestSkillsPage(t *testing.T) {
	_, f, _ := setup(t, "")
	h := (&Server{F: f}).Handler()
	var list []struct{ Name, Pack, Path, Ref string }
	if code := call(t, h, "GET", "/api/skills", "", &list); code != 200 || len(list) < 129 {
		t.Fatalf("%d, %d skills", code, len(list))
	}
	var one struct{ Text string }
	if code := call(t, h, "GET", "/api/skill?path="+url.QueryEscape("bundled:pstack/tdd"), "", &one); code != 200 || one.Text == "" {
		t.Fatalf("%d %q", code, one.Text)
	}
	if code := call(t, h, "GET", "/api/skill?path=/etc/passwd", "", nil); code != 404 {
		t.Fatalf("a path that is not a listed skill must be refused, got %d", code)
	}
}
