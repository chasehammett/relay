// Choosing the task text a solver sees.

package bench

import "strings"

func (o *MineOptions) statementMode() string {
	if o.Statement == "message" {
		return "message"
	}
	return "subject"
}

func statement(msg, mode string) string {
	msg = strings.TrimSpace(msg)
	if mode == "message" {
		return stripTrailers(msg)
	}
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		return strings.TrimSpace(msg[:i])
	}
	return msg
}

// stripTrailers drops Co-authored-by/Signed-off-by style lines.
func stripTrailers(msg string) string {
	var keep []string
	for _, l := range strings.Split(msg, "\n") {
		low := strings.ToLower(l)
		if strings.HasPrefix(low, "co-authored-by:") || strings.HasPrefix(low, "signed-off-by:") {
			continue
		}
		keep = append(keep, l)
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}
