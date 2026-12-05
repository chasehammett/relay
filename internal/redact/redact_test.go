package redact

import "testing"

func TestBuild(t *testing.T) {
	r := Build([]string{"GITHUB_TOKEN=ghp_FAKE_SECRET_123", "AWS_SECRET_ACCESS_KEY=abcd1234efgh", "PATH=/usr/bin:/bin",
		"DEBUG_KEY=1", "MY_PASSWORD=hunter22hunter"})
	got := r.Replace("token ghp_FAKE_SECRET_123 key abcd1234efgh pw hunter22hunter path /usr/bin:/bin debug 1")
	want := "token [REDACTED] key [REDACTED] pw [REDACTED] path /usr/bin:/bin debug 1"
	if got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}
