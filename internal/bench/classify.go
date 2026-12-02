// Deciding which tests grade a task: FAIL_TO_PASS, PASS_TO_PASS, or dropped as flaky.

package bench

import "sort"

// Classify derives the grading lists from the three test states SWE-bench
// construction uses, extended with the base state so that Go build
// collateral is handled correctly:
//
//	base: parent commit, original tests
//	pre:  parent commit + hidden test patch (expected to fail)
//	post: fix commit (expected to pass)
//
// A test is usable only if it passes in every post run, and its pre status
// is identical across pre runs. Then:
//
//	pre pass                     -> PASS_TO_PASS
//	pre fail                     -> FAIL_TO_PASS
//	pre absent, passed at base   -> PASS_TO_PASS (its package just stopped compiling)
//	pre absent, not at base      -> FAIL_TO_PASS (a new test)
//
// Tests whose status varies between runs are returned as flaky and dropped.
func Classify(base map[string]Status, pre, post []map[string]Status) (f2p, p2p, flaky []string) {
	if len(post) == 0 || len(pre) == 0 {
		return nil, nil, nil
	}
	seen := map[string]bool{}
	for _, run := range post {
		for t := range run {
			seen[t] = true
		}
	}
	names := make([]string, 0, len(seen))
	for t := range seen {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		stablePass := true
		for _, run := range post {
			if run[t] != Pass {
				stablePass = false
			}
		}
		preSt, ok := pre[0][t]
		preStable := true
		for _, run := range pre[1:] {
			if s, ok2 := run[t]; s != preSt || ok2 != ok {
				preStable = false
			}
		}
		if !stablePass {
			if anyPass(post, t) {
				flaky = append(flaky, t) // passed in some runs, not others
			}
			continue // never passed after the fix: not a usable test
		}
		if !preStable {
			flaky = append(flaky, t)
			continue
		}
		switch {
		case ok && preSt == Pass:
			p2p = append(p2p, t)
		case ok && preSt == Skip:
			// skipped before the fix: no signal either way
		case ok:
			f2p = append(f2p, t)
		case base[t] == Pass:
			p2p = append(p2p, t)
		default:
			f2p = append(f2p, t)
		}
	}
	return f2p, p2p, flaky
}

func anyPass(runs []map[string]Status, t string) bool {
	for _, r := range runs {
		if r[t] == Pass {
			return true
		}
	}
	return false
}
