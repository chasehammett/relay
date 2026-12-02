package bench

import (
	"reflect"
	"testing"
)

func TestClassify(t *testing.T) {
	base := map[string]Status{"old": Pass, "changed": Pass, "collateral": Pass}
	pre := []map[string]Status{
		{"old": Pass, "changed": Fail, "skipped": Skip, "flakyPre": Pass},
		{"old": Pass, "changed": Fail, "skipped": Skip, "flakyPre": Fail},
	}
	post := []map[string]Status{
		{"old": Pass, "changed": Pass, "collateral": Pass, "new": Pass, "skipped": Pass, "flakyPost": Pass, "flakyPre": Pass, "broken": Fail},
		{"old": Pass, "changed": Pass, "collateral": Pass, "new": Pass, "skipped": Pass, "flakyPost": Fail, "flakyPre": Pass, "broken": Fail},
	}
	f2p, p2p, flaky := Classify(base, pre, post)
	if !reflect.DeepEqual(f2p, []string{"changed", "new"}) {
		t.Errorf("f2p %v", f2p)
	}
	// collateral: absent before the fix only because its package stopped compiling
	if !reflect.DeepEqual(p2p, []string{"collateral", "old"}) {
		t.Errorf("p2p %v", p2p)
	}
	if !reflect.DeepEqual(flaky, []string{"flakyPost", "flakyPre"}) {
		t.Errorf("flaky %v", flaky)
	}
}
