// Pulling structured JSON out of free-form model replies.

package pipeline

import (
	"encoding/json"
	"errors"
	"strings"
)

// decodeJSON pulls the first JSON object that decodes into v out of model
// output, tolerating prose and ```json fences around it.
func decodeJSON(s string, v any) error {
	candidates := []string{}
	if i := strings.Index(s, "```json"); i >= 0 {
		rest := s[i+len("```json"):]
		if j := strings.Index(rest, "```"); j >= 0 {
			candidates = append(candidates, rest[:j])
		}
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '{' {
			candidates = append(candidates, s[i:])
		}
	}
	var lastErr error = errors.New("no JSON object found in agent output")
	for _, c := range candidates {
		dec := json.NewDecoder(strings.NewReader(c))
		if err := dec.Decode(v); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}
