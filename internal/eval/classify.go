// Deciding which tests grade a task: FAIL_TO_PASS, PASS_TO_PASS, or dropped as flaky.

package eval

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
	for _, t := range testNames(post) {
		switch classifyTest(t, base, pre, post) {
		case classFailToPass:
			f2p = append(f2p, t)
		case classPassToPass:
			p2p = append(p2p, t)
		case classFlaky:
			flaky = append(flaky, t)
		}
	}
	return f2p, p2p, flaky
}

type testClass int

const (
	classUnusable testClass = iota // never passed after the fix, or skipped before it
	classFailToPass
	classPassToPass
	classFlaky
)

// classifyTest applies the table in Classify's comment to one test.
func classifyTest(t string, base map[string]Status, pre, post []map[string]Status) testClass {
	if !passesEveryRun(post, t) {
		if passesSomeRun(post, t) {
			return classFlaky
		}
		return classUnusable
	}
	if !consistent(pre, t) {
		return classFlaky
	}
	preStatus, ran := pre[0][t]
	switch {
	case ran && preStatus == Pass:
		return classPassToPass
	case ran && preStatus == Skip:
		return classUnusable // skipped before the fix: no signal either way
	case ran:
		return classFailToPass
	case base[t] == Pass:
		return classPassToPass // absent only because its package stopped compiling
	default:
		return classFailToPass // a new test
	}
}

// testNames lists every test seen in any run, sorted.
func testNames(runs []map[string]Status) []string {
	seen := map[string]bool{}
	for _, run := range runs {
		for t := range run {
			seen[t] = true
		}
	}
	names := make([]string, 0, len(seen))
	for t := range seen {
		names = append(names, t)
	}
	sort.Strings(names)
	return names
}

func passesEveryRun(runs []map[string]Status, t string) bool {
	for _, r := range runs {
		if r[t] != Pass {
			return false
		}
	}
	return true
}

func passesSomeRun(runs []map[string]Status, t string) bool {
	for _, r := range runs {
		if r[t] == Pass {
			return true
		}
	}
	return false
}

// consistent reports whether t had the same status, or was absent, in every run.
func consistent(runs []map[string]Status, t string) bool {
	first, ran := runs[0][t]
	for _, r := range runs[1:] {
		if s, ok := r[t]; s != first || ok != ran {
			return false
		}
	}
	return true
}
