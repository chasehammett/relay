// Package bench is relay's evaluation harness. It answers one question with
// evidence: does the orchestration resolve real tasks, at what cost, and
// what happens when an agent fails?
//
// The method follows SWE-bench: each task is a real commit; the solver sees
// only the task text and the code before the commit; the commit's own tests
// are hidden and applied afterwards in a clean checkout. A task counts as
// resolved only if every FAIL_TO_PASS test passes and every PASS_TO_PASS
// test still passes.
//
// Files by stage:
//
//	Dataset       instance.go     task format (SWE-bench field names) and JSONL I/O
//	              mine.go         walk git history, build and validate tasks
//	              classify.go     decide FAIL_TO_PASS / PASS_TO_PASS / flaky
//	              statement.go    choose the task text (subject by default)
//
//	Grading       grade.go        apply patch + hidden tests, score the result
//	              testrun.go      run a test command, parse per-test status
//	              checkout.go     throwaway clones; solver clones carry no future history
//	              patch.go        apply, extract and split unified diffs
//	              git.go          git command helper
//
//	Solvers       solver.go       the Solver interface
//	              oracles.go      gold / empty / delete-tests: validate the harness itself
//	              solver_relay.go relay as a solver, its telemetry, ablations
//	              solver_solo.go  single-agent baseline
//	              chaos.go        fault injection and chaos scenarios
//
//	Results       eval.go         run every solver on every task; resumable JSONL
//	              stats.go        Wilson intervals, exact McNemar, summaries
//	              report.go       markdown report: harness checks, solvers, comparisons
//	              report_orchestration.go, report_resilience.go
package bench
