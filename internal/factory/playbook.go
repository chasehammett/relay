package factory

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/chasehammett/relay/internal/skills"
)

// Playbook is a stage's standing instructions and where they came from.
type Playbook struct {
	Text   string
	Source string // a file path, or "built-in:<name>"
}

// ResolvePlaybook finds a stage's instructions.
//
//	"zstack:review" looks for a skill folder named review under dir, then the
//	                repo's and the user's .claude/skills and .agents/skills;
//	                failing that, relay's own short playbook of that name, then
//	                the skill packs bundled in relay.
//	"pstack:tdd"    names a bundled pack (gstack, pstack, astack, mstack or
//	                icm) and takes that pack's skill.
//	"path/to/x.md"  reads that file (relative to the repo).
//	""              the built-in playbook named after the stage, if any.
func ResolvePlaybook(ref, stage, dir, repo string) Playbook {
	if ref == "" {
		ref = stage
	}
	pack, name, named := strings.Cut(ref, ":")
	if !named {
		pack, name = "", ref
		if strings.ContainsAny(ref, "/\\") || strings.HasSuffix(ref, ".md") {
			p := ref
			if !filepath.IsAbs(p) {
				p = filepath.Join(repo, p)
			}
			if b, err := os.ReadFile(p); err == nil {
				return Playbook{Text: skills.Body(string(b)), Source: p}
			}
		}
	}
	name = strings.TrimPrefix(name, "/")
	if pack != "" && pack != "zstack" && skills.IsPack(pack) {
		if s, ok := skills.Bundled(pack, name); ok {
			return fromSkill(s)
		}
	}
	if s, ok := skills.OnDisk(skills.Roots(dir, repo), name); ok {
		return fromSkill(s)
	}
	if t, ok := builtinPlaybooks[name]; ok {
		return Playbook{Text: t, Source: "built-in:" + name}
	}
	if s, ok := skills.Bundled("", name); ok {
		return fromSkill(s)
	}
	return Playbook{Text: builtinPlaybooks["generic"], Source: "built-in:generic"}
}

// maxSkill keeps one skill from filling a small model's context.
const maxSkill = 24000

func fromSkill(s skills.Skill) Playbook {
	text := truncate(s.Text(), maxSkill)
	if s.NeedsTools {
		text += "\n\nThis skill mentions its pack's own command-line tools. They are not available here: follow the method and skip those commands."
	}
	return Playbook{Text: text, Source: s.Path}
}

// extraSkills are a station's skills beside its playbook, as prompt text.
func extraSkills(refs []string, dir, repo string) string {
	var b strings.Builder
	for _, r := range refs {
		pb := ResolvePlaybook(r, "", dir, repo)
		if pb.Source != "built-in:generic" {
			b.WriteString("\n\n## Skill: " + r + "\n\n" + truncate(pb.Text, maxSkill/2))
		}
	}
	return b.String()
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

	// From pstack's blast-radius: what the change breaks beyond the diff.
	"blast-radius": `# Blast radius

Find what this change could break somewhere else, beyond the diff. Listing the callers is not the job; anyone can grep those. The job is the breakage grep will not show.

1. Say what the change does, including the part the diff does not spell out.
2. Find the one fact it is safe because of (for example "this only drops entries that are already dead"). Say how sure you are: you said so, you pointed at the line, you showed the bad case cannot happen, or you ran it.
3. Look where grep stops: the library code it calls, when things run (teardown, retries, concurrency), config and data it reads, other services that depend on its output.
4. For each risk: how it breaks, the file and line, how likely, how bad, and how to check.
5. List what you checked and cleared, separately.

Fail when a confirmed risk would reach a user or the one fact is unproven and the change is not small.`,

	// From pstack's interrogate: adversarial review where only proven
	// findings count. Best as a panel stage, so different models attack.
	"interrogate": `# Interrogate

Try to break this change. A finding counts only when you can show it: a failing case you walked step by step through the real code, a command and its output, or the exact input that produces the wrong result.

- State the change's intent in one sentence first.
- For each finding: the input or sequence, what happens, what should happen, the file and line.
- Drop anything you cannot show. Say "no verified findings" if none survive.

Fail when any verified finding breaks the intent.`,

	// From astack's compound: the durable lesson after the work.
	"compound": `# Compound

The work is done. Capture what the next change in this repository should know, so the lesson is not paid for twice.

- The standing rule this work revealed, if any, and where it belongs (AGENTS.md, a doc, a test, a lint).
- A decision that was made and why, in two sentences.
- Docs that now contradict the code.

Say "nothing to record" when nothing generalizes. Do not restate the change.`,

	"generic": `# Station

Do this station's job for the work item below, using the repository and the earlier stations' documents. Be concrete and brief.`,
}
