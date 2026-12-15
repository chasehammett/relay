package factory

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Playbook is a stage's standing instructions and where they came from.
type Playbook struct {
	Text   string
	Source string // a file path, or "built-in:<name>"
}

// ResolvePlaybook finds a stage's instructions.
//
//	"zstack:review" (any prefix) looks for a folder named review holding a
//	                SKILL.md under dir, then the repo's and the user's
//	                .claude/skills and .agents/skills, where zstack installs
//	                its skills; failing that, relay's built-in "review".
//	"path/to/x.md"  reads that file (relative to the repo).
//	""              the built-in playbook named after the stage, if any.
func ResolvePlaybook(ref, stage, dir, repo string) Playbook {
	if ref == "" {
		ref = stage
	}
	name := ref
	if i := strings.Index(ref, ":"); i >= 0 {
		name = ref[i+1:]
	} else if strings.ContainsAny(ref, "/\\") || strings.HasSuffix(ref, ".md") {
		p := ref
		if !filepath.IsAbs(p) {
			p = filepath.Join(repo, p)
		}
		if b, err := os.ReadFile(p); err == nil {
			return Playbook{Text: stripFrontmatter(string(b)), Source: p}
		}
	}
	name = strings.TrimPrefix(name, "/")
	{
		home, _ := os.UserHomeDir()
		roots := []string{expandHome(dir)}
		if repo != "" {
			roots = append(roots, filepath.Join(repo, ".claude", "skills"), filepath.Join(repo, ".agents", "skills"))
		}
		if home != "" {
			roots = append(roots, filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".agents", "skills"))
		}
		for _, root := range roots {
			if p := findSkill(root, name); p != "" {
				if b, err := os.ReadFile(p); err == nil {
					return Playbook{Text: stripFrontmatter(string(b)), Source: p}
				}
			}
		}
	}
	if t, ok := builtinPlaybooks[name]; ok {
		return Playbook{Text: t, Source: "built-in:" + name}
	}
	return Playbook{Text: builtinPlaybooks["generic"], Source: "built-in:generic"}
}

// findSkill returns the first <root>/**/<name>/SKILL.md within four levels.
func findSkill(root, name string) string {
	if root == "" || name == "" {
		return ""
	}
	if _, err := os.Stat(root); err != nil {
		return ""
	}
	var found string
	base := strings.Count(filepath.Clean(root), string(filepath.Separator))
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found != "" {
			return fs.SkipDir
		}
		if d.IsDir() {
			if strings.Count(p, string(filepath.Separator))-base > 4 || (strings.HasPrefix(d.Name(), ".") && p != root) || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			if d.Name() == name {
				if _, err := os.Stat(filepath.Join(p, "SKILL.md")); err == nil {
					found = filepath.Join(p, "SKILL.md")
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	return found
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// stripFrontmatter drops a leading --- YAML block: it describes when a
// harness should load the skill, which means nothing to a factory stage.
func stripFrontmatter(s string) string {
	if !strings.HasPrefix(s, "---\n") {
		return strings.TrimSpace(s)
	}
	if end := strings.Index(s[4:], "\n---"); end >= 0 {
		return strings.TrimSpace(s[4+end+4:])
	}
	return strings.TrimSpace(s)
}

// builtinPlaybooks are relay's own short stage instructions, used when no
// skills repo is installed. They follow the zstack stage order.
var builtinPlaybooks = map[string]string{
	"office-hours": `# Office hours

Decide whether this work item is worth building, and in what form.

1. Restate the problem in one sentence, and who has it.
2. Name the smallest version that would be useful, and what is out of scope.
3. List the open questions and the assumptions you are making about each.
4. Point to the parts of the repository this will touch.

Write a short brief under these headings: Problem, Smallest useful version, Out of scope, Assumptions, Touches.`,

	"spec": `# Spec

Turn the brief into a spec someone else could build and check without asking you anything.

- Acceptance criteria: numbered, each one checkable by running something (a command, a request, a test).
- Holdout scenarios: two or three cases a correct build must handle that the builder should not be told how to special-case.
- Files: a table of files to add or change and why.
- Rollback: how to undo it.

Keep it under a page. No code.`,

	"autoplan": `# Plan review

Review the spec as a skeptical senior engineer before any code is written.

- Risks: what is most likely to go wrong, and how the plan should change for each.
- Slices: break the work into slices that each leave the build green and can be verified alone.
- Gaps: anything the acceptance criteria miss.

If the spec is not buildable as written, say exactly what must change.`,

	"review": `# Review

Review the change against the spec's acceptance criteria and holdout scenarios.

For each criterion, say whether the diff meets it and point to the lines. Then list real defects only: wrong behaviour, missing cases, security problems, broken error handling. Skip style.

Pass only if every criterion is met and no defect would reach a user.`,

	"qa": `# QA

Exercise the change the way a user would. Write the pass criteria first, then check each one by reading the code and the tests in the repository, and report each as pass or fail with the evidence.`,

	"ship": `# Ship

Check the change is ready to merge: the summary of what changed, the risks, how to roll it back, and anything the operator must do after merging.`,

	"generic": `# Station

Do this station's job for the work item below, using the repository and the earlier stations' documents. Be concrete and brief.`,
}
