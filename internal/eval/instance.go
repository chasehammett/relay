package eval

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// Instance is one task. Field names match SWE-bench so datasets and
// predictions move between relay and the official harness without
// translation. The relay-only fields describe how to run the tests.
type Instance struct {
	InstanceID       string   `json:"instance_id"`
	Repo             string   `json:"repo"` // local path to the source repository
	BaseCommit       string   `json:"base_commit"`
	Patch            string   `json:"patch"`      // the human fix (gold), never shown to solvers
	TestPatch        string   `json:"test_patch"` // the hidden tests, never shown to solvers
	ProblemStatement string   `json:"problem_statement"`
	FailToPass       []string `json:"FAIL_TO_PASS"`
	PassToPass       []string `json:"PASS_TO_PASS"`
	CreatedAt        string   `json:"created_at"`

	FixCommit       string   `json:"fix_commit,omitempty"`
	StatementSource string   `json:"statement_source,omitempty"` // subject, message, or file
	TestCmd         []string `json:"test_cmd,omitempty"`
	Parser          string   `json:"parser,omitempty"`
}

func (in *Instance) testCmd() []string {
	if len(in.TestCmd) > 0 {
		return in.TestCmd
	}
	return DefaultGoTestCmd
}

func (in *Instance) parser() string {
	if in.Parser != "" {
		return in.Parser
	}
	return ParserGoTest
}

// ReadJSONL decodes one value per line into a slice of T.
func ReadJSONL[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 256*1024*1024)
	for n := 1; sc.Scan(); n++ {
		if len(sc.Bytes()) == 0 {
			continue
		}
		var v T
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, n, err)
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

// WriteJSONL writes one JSON value per line.
func WriteJSONL[T any](w io.Writer, vs []T) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, v := range vs {
		if err := enc.Encode(v); err != nil {
			return err
		}
	}
	return nil
}
