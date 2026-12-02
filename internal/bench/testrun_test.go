package bench

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseGoTestJSON(t *testing.T) {
	out := `# example.com/x [build failed]
{"Action":"run","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"p","Test":"TestA"}
{"Action":"fail","Package":"p","Test":"TestB"}
{"Action":"skip","Package":"p","Test":"TestC"}
{"Action":"pass","Package":"p","Test":"TestB/sub"}
{"Action":"fail","Package":"p"}
not json at all`
	got := ParseGoTestJSON(strings.NewReader(out))
	want := map[string]Status{"p::TestA": Pass, "p::TestB": Fail, "p::TestC": Skip, "p::TestB/sub": Pass}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}
