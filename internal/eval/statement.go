// Choosing the task text a solver sees.

package eval

import (
	"context"
	"strings"
)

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

// statementFor picks the task text for a commit: an override from
// Statements if one exists (full or short SHA), else the commit subject or
// message as configured.
func (o *MineOptions) statementFor(ctx context.Context, repo, commit string) (text, source string, err error) {
	if s, ok := o.Statements[commit]; ok {
		return s, "file", nil
	}
	if s, ok := o.Statements[short(commit)]; ok {
		return s, "file", nil
	}
	msg, err := git(ctx, repo, "log", "-1", "--format=%B", commit)
	if err != nil {
		return "", "", err
	}
	return statement(msg, o.Statement), o.statementMode(), nil
}
