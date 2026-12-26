package server

import (
	"net/http/httptest"
	"testing"
)

// Without a token, another website open in the same browser must not be able
// to read the panel through a rebound name or press its buttons.
func TestPanelRefusesOtherSites(t *testing.T) {
	_, f, _ := setup(t, "")
	open, locked := (&Server{F: f}).Handler(), (&Server{F: f, Token: "t"}).Handler()
	for _, c := range []struct {
		name, method, host string
		head               map[string]string
		want               int
	}{
		{"own page", "POST", "localhost:7070", map[string]string{"Origin": "http://localhost:7070", "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"}, 200},
		{"command line", "POST", "[::1]:7070", map[string]string{"Content-Type": "application/json"}, 200},
		{"rebound name", "GET", "evil.example:7070", nil, 403},
		{"other site", "POST", "127.0.0.1:7070", map[string]string{"Origin": "https://evil.example", "Content-Type": "application/json"}, 403},
		{"other local port", "POST", "127.0.0.1:7070", map[string]string{"Origin": "http://127.0.0.1:3000", "Content-Type": "application/json"}, 403},
		{"fetch metadata", "POST", "127.0.0.1:7070", map[string]string{"Sec-Fetch-Site": "cross-site", "Content-Type": "application/json"}, 403},
		{"no body, no header", "POST", "127.0.0.1:7070", nil, 415},
	} {
		path := "/api/line/stop"
		if c.method == "GET" {
			path = "/api/state"
		}
		r := httptest.NewRequest(c.method, path, nil)
		r.Host = c.host
		for k, v := range c.head {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		open.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d (%s)", c.name, w.Code, c.want, w.Body)
		}
	}
	r := httptest.NewRequest("GET", "/api/state", nil)
	r.Host = "relay.example.com"
	r.Header.Set("Authorization", "Bearer t")
	w := httptest.NewRecorder()
	if locked.ServeHTTP(w, r); w.Code != 200 {
		t.Errorf("with a token any name works, got %d", w.Code)
	}
}
