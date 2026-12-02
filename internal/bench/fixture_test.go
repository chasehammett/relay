package bench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fixture is a real Go module with a history built to exercise every mining
// rule. Commit roles:
//
//	c0 base:     Add, buggy Clamp, TestAdd, TestClamp (passing cases only), util pkg
//	c1 feature:  adds Max + TestMax (new test) + TestFlaky (alternates pass/fail)
//	c2 docs:     README only                        -> rejected: no test changes
//	c3 bugfix:   fixes Clamp, adds a failing case   -> TestClamp is FAIL_TO_PASS
//	c4 tests:    test-only change                   -> rejected: no code changes
//	c5 refactor: code + test that already passes    -> rejected: nothing fails first
type fixture struct {
	dir     string
	commits map[string]string // role -> sha
}

const calcV0 = `package calc

func Add(a, b int) int { return a + b }

// Clamp limits v to [lo, hi].
func Clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return lo // bug: should be hi
	}
	return v
}
`

const calcTestV0 = `package calc

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("add")
	}
}

func TestClamp(t *testing.T) {
	if Clamp(-1, 0, 10) != 0 || Clamp(5, 0, 10) != 5 {
		t.Fatal("clamp")
	}
}
`

const utilV0 = "package util\n\nfunc Double(x int) int { return 2 * x }\n"
const utilTestV0 = "package util\n\nimport \"testing\"\n\nfunc TestDouble(t *testing.T) {\n\tif Double(2) != 4 {\n\t\tt.Fatal(\"double\")\n\t}\n}\n"

const flakyTest = `package calc

import (
	"os"
	"testing"
)

// TestFlaky passes on odd runs and fails on even ones, counted in a file.
func TestFlaky(t *testing.T) {
	p := os.Getenv("RELAY_FLAKY_FILE")
	if p == "" {
		return
	}
	b, _ := os.ReadFile(p)
	n := len(b) + 1
	os.WriteFile(p, append(b, 'x'), 0o644)
	if n%2 == 0 {
		t.Fatal("flaky")
	}
}
`

func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv("RELAY_FLAKY_FILE", filepath.Join(t.TempDir(), "flaky-counter"))
	f := &fixture{dir: t.TempDir(), commits: map[string]string{}}
	f.git(t, "init", "-q", "-b", "main")
	f.git(t, "config", "user.name", "Maintainer")
	f.git(t, "config", "user.email", "m@example.com")

	f.write(t, "go.mod", "module example.com/calc\n\ngo 1.21\n")
	f.write(t, "calc.go", calcV0)
	f.write(t, "calc_test.go", calcTestV0)
	f.write(t, "util/util.go", utilV0)
	f.write(t, "util/util_test.go", utilTestV0)
	f.commit(t, "c0", "initial calc package")

	f.write(t, "calc.go", calcV0+"\nfunc Max(a, b int) int {\n\tif a > b {\n\t\treturn a\n\t}\n\treturn b\n}\n")
	f.write(t, "calc_test.go", calcTestV0+"\nfunc TestMax(t *testing.T) {\n\tif Max(2, 7) != 7 || Max(7, 2) != 7 {\n\t\tt.Fatal(\"max\")\n\t}\n}\n")
	f.write(t, "flaky_test.go", flakyTest)
	f.commit(t, "c1", "feat: add Max\n\nMax returns the larger of a and b, comparing with >.")

	f.write(t, "README.md", "# calc\n")
	f.commit(t, "c2", "docs: add readme")

	f.write(t, "calc.go", strings.Replace(f.read(t, "calc.go"), "return lo // bug: should be hi", "return hi", 1))
	f.write(t, "calc_test.go", strings.Replace(f.read(t, "calc_test.go"),
		"Clamp(5, 0, 10) != 5", "Clamp(5, 0, 10) != 5 || Clamp(99, 0, 10) != 10", 1))
	f.commit(t, "c3", "fix(Clamp): values above hi return hi\n\nThe upper branch returned lo.\n\nCo-authored-by: Someone <s@example.com>")

	f.write(t, "util/util_test.go", utilTestV0+"\nfunc TestDoubleZero(t *testing.T) {\n\tif Double(0) != 0 {\n\t\tt.Fatal(\"zero\")\n\t}\n}\n")
	f.commit(t, "c4", "test: cover Double(0)")

	f.write(t, "util/util.go", "package util\n\n// Double returns x doubled.\nfunc Double(x int) int { return x + x }\n")
	f.write(t, "util/util_test.go", f.read(t, "util/util_test.go")+"\nfunc TestDoubleNeg(t *testing.T) {\n\tif Double(-3) != -6 {\n\t\tt.Fatal(\"neg\")\n\t}\n}\n")
	f.commit(t, "c5", "refactor: Double via addition")
	return f
}

func (f *fixture) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = f.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(t *testing.T, name, body string) {
	t.Helper()
	p := filepath.Join(f.dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *fixture) commit(t *testing.T, role, msg string) {
	t.Helper()
	f.git(t, "add", "-A")
	f.git(t, "commit", "-q", "-m", msg)
	f.commits[role] = f.git(t, "rev-parse", "HEAD")
}
