package factory

import (
	"testing"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/gates"
)

// A gate runs tests an agent wrote. Printing the environment must not hand
// them the operator's keys, on the line or inside a build.
func TestGatesCannotReadKeys(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "secret-token")
	t.Setenv("OPENAI_API_KEY", "secret-key")
	t.Setenv("DATABASE_URL", "postgres://local")
	check := `test -z "$GITHUB_TOKEN$OPENAI_API_KEY" && test -n "$DATABASE_URL"`
	r := newRig(t, config.Factory{Stages: []config.Stage{{Name: "tests", Kind: config.StageGate, Run: check, Env: []string{"DATABASE_URL"}}}}, map[string]*scripted{})
	it, _ := r.f.Add("Feature", "")
	if err := r.idle(t); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.f.Store.Get(it.ID); got.Status != Done {
		t.Fatalf("station: %s", got.Status)
	}
	if res, ok := gates.Run(t.Context(), t.TempDir(), []config.Gate{{Name: "tests", Run: check, Env: []string{"DATABASE_URL"}}}); !ok {
		t.Fatalf("build gate: %+v", res)
	}
}
