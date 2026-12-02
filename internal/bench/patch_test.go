package bench

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplitAndFilterPatch(t *testing.T) {
	model := "diff --git a/calc.go b/calc.go\n+fix\ndiff --git a/calc_test.go b/calc_test.go\n+cheat\ndiff --git a/other_test.go b/other_test.go\n+weaken\n"
	hidden := "diff --git a/calc_test.go b/calc_test.go\n+real test\n"
	kept, dropped := FilterHiddenTests(model, hidden)
	if !reflect.DeepEqual(dropped, []string{"calc_test.go"}) || strings.Contains(kept, "cheat") ||
		!strings.Contains(kept, "+fix") || !strings.Contains(kept, "+weaken") {
		t.Fatalf("kept=%q dropped=%v", kept, dropped)
	}
}
