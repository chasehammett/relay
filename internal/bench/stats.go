package bench

import (
	"math"
	"sort"
	"strings"
	"time"
)

// Wilson returns the 95% Wilson score interval for k successes in n trials.
// Unlike the normal approximation it stays inside [0,1] and behaves at small n,
// which is where agent evals live.
func Wilson(k, n int) (lo, hi float64) {
	if n == 0 {
		return 0, 1
	}
	const z = 1.959963984540054
	p := float64(k) / float64(n)
	nf := float64(n)
	den := 1 + z*z/nf
	center := (p + z*z/(2*nf)) / den
	half := z * math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf)) / den
	return math.Max(0, center-half), math.Min(1, center+half)
}

// McNemarExact is the two-sided exact McNemar test on paired outcomes, where
// b counts pairs only A resolved and c pairs only B resolved. Pairs both
// resolved or both missed carry no information about which is better.
func McNemarExact(b, c int) float64 {
	n := b + c
	if n == 0 {
		return 1
	}
	k := b
	if c < k {
		k = c
	}
	// P(X <= k) for X ~ Binomial(n, 0.5), computed in log space for stability.
	var p float64
	for i := 0; i <= k; i++ {
		lg, _ := math.Lgamma(float64(n + 1))
		li, _ := math.Lgamma(float64(i + 1))
		lni, _ := math.Lgamma(float64(n - i + 1))
		p += math.Exp(lg - li - lni - float64(n)*math.Ln2)
	}
	return math.Min(1, 2*p)
}

// SolverSummary aggregates one solver across instances and seeds.
type SolverSummary struct {
	Solver          string
	Attempts        int
	Resolved        int
	Rate, Lo, Hi    float64
	CostUSD         float64
	CostPerResolved float64 // +Inf when nothing resolved
	MedianSolve     time.Duration
	Statuses        map[string]int
	Overrides       int // attempts that edited hidden test files
	Aborted         int // runs that ended with a solver error
	Errors          []string
}

func Summarize(recs []Record) []SolverSummary {
	by := map[string][]Record{}
	for _, r := range recs {
		by[r.Solver] = append(by[r.Solver], r)
	}
	var out []SolverSummary
	for name, rs := range by {
		s := SolverSummary{Solver: name, Attempts: len(rs), Statuses: map[string]int{}}
		var durs []int64
		for _, r := range rs {
			if r.Resolved {
				s.Resolved++
			}
			s.CostUSD += r.CostUSD
			s.Statuses[r.Status]++
			durs = append(durs, r.SolveMS)
			if len(r.Overridden) > 0 {
				s.Overrides++
			}
			if r.SolveError != "" || r.Status == HarnessError {
				s.Aborted++
				msg := r.SolveError
				if msg == "" {
					msg = r.Error
				}
				msg = firstLineOf(msg)
				if len(s.Errors) < 3 && !contains(s.Errors, msg) {
					s.Errors = append(s.Errors, msg)
				}
			}
		}
		s.Rate = float64(s.Resolved) / float64(s.Attempts)
		s.Lo, s.Hi = Wilson(s.Resolved, s.Attempts)
		s.CostPerResolved = math.Inf(1)
		if s.Resolved > 0 {
			s.CostPerResolved = s.CostUSD / float64(s.Resolved)
		}
		sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
		s.MedianSolve = time.Duration(durs[len(durs)/2]) * time.Millisecond
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rate != out[j].Rate {
			return out[i].Rate > out[j].Rate
		}
		return out[i].Solver < out[j].Solver
	})
	return out
}

// Pairwise compares two solvers on the (instance, seed) pairs both attempted.
type Pairwise struct {
	A, B          string
	Pairs         int
	OnlyA, OnlyB  int
	Both, Neither int
	P             float64
}

func Compare(recs []Record, a, b string) Pairwise {
	type k struct {
		id   string
		seed int
	}
	ra, rb := map[k]bool{}, map[k]bool{}
	for _, r := range recs {
		switch r.Solver {
		case a:
			ra[k{r.InstanceID, r.Seed}] = r.Resolved
		case b:
			rb[k{r.InstanceID, r.Seed}] = r.Resolved
		}
	}
	pw := Pairwise{A: a, B: b}
	for key, va := range ra {
		vb, ok := rb[key]
		if !ok {
			continue
		}
		pw.Pairs++
		switch {
		case va && vb:
			pw.Both++
		case va:
			pw.OnlyA++
		case vb:
			pw.OnlyB++
		default:
			pw.Neither++
		}
	}
	pw.P = McNemarExact(pw.OnlyA, pw.OnlyB)
	return pw
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "..."
	}
	return s
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
