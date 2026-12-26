package config

// The software factory: a blueprint of stages that every work item moves
// through. relay run is one stage (kind "relay"); the others are single
// agent calls, shell gates, or human approvals. See internal/factory.

import (
	"fmt"
	"strings"
)

// Stage kinds.
const (
	StageAgent = "agent" // one agent call with a playbook; produces a document or a verdict
	StageRelay = "relay" // the full planner -> workers -> verifier pipeline on the repo
	StageGate  = "gate"  // a shell command on the item's branch; exit 0 passes
	StageHuman = "human" // waits for an operator to approve or reject
	// StagePublish pushes the item, opens a pull or merge request and waits
	// for CI; with merge it merges once CI passes.
	StagePublish = "publish"
)

// Panel quorums.
const (
	QuorumAll      = "all"
	QuorumMajority = "majority"
	QuorumAny      = "any"
)

// Pass rules for agent stages.
const (
	PassOutput  = "output"  // any non-empty answer passes
	PassVerdict = "verdict" // the answer must end with VERDICT: PASS
)

// Factory is the blueprint plus the line's limits.
type Factory struct {
	// PlaybooksDir is a checkout of a skills repo (for example zstack). A
	// playbook "zstack:review" is read from <dir>/.../review/SKILL.md; when
	// it is missing relay uses its own short built-in playbook.
	PlaybooksDir string `json:"playbooks_dir,omitempty"`
	// WIP is how many items may be in a stage at once across the line. Default 2.
	WIP int `json:"wip,omitempty"`
	// StopAfterFailures stops the line (andon) after this many items fail in
	// a row, so a broken model or gate does not burn through the queue.
	// Default 3; 0 keeps the default, a negative value disables it.
	StopAfterFailures int `json:"stop_after_failures,omitempty"`
	// Lessons keeps a running list of what sent items back (the reviewers'
	// specific points) and shows a station the recent ones about its own
	// work, so the line stops repeating a mistake it was already told about.
	Lessons bool `json:"lessons,omitempty"`
	// Intake queues tracker issues that carry a label.
	Intake *Intake `json:"intake,omitempty"`
	Stages []Stage `json:"stages"`
}

// Intake watches the repository's issues on GitHub or GitLab. Adding the
// label to an issue is the decision to build it, and only people the
// repository trusts can add labels.
type Intake struct {
	Label        string `json:"label"`
	EveryMinutes int    `json:"every_minutes,omitempty"` // default 2
}

// Stage is one station on the line.
type Stage struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Agent does the work in agent stages. For relay stages it replaces the
	// worker role; leave it empty to use roles.worker.
	Agent string `json:"agent,omitempty"`
	// Cascade lists agents for later visits: the first visit uses Agent (or
	// Cascade[0] when Agent is empty), each rework uses the next entry, and
	// the last one is reused. Cheap open-weight model first, stronger later.
	Cascade []string `json:"cascade,omitempty"`
	// Panel runs the stage with several agents at once, each in its own
	// checkout, and combines their verdicts by Quorum. Different models catch
	// different problems. A panel stage always uses pass "verdict"; it
	// replaces Agent and Cascade.
	Panel    []string `json:"panel,omitempty"`
	Quorum   string   `json:"quorum,omitempty"`   // all (default), majority or any
	Playbook string   `json:"playbook,omitempty"` // "zstack:spec", a file path, or empty for the built-in one
	// Skills are added to the station's instructions beside its playbook, on
	// agent and relay stages: "pstack:tdd", "zstack:my-skill".
	Skills []string `json:"skills,omitempty"`
	Run    string   `json:"run,omitempty"`  // gate command; {branch}, {base} and {item} are filled in
	Pass   string   `json:"pass,omitempty"` // agent stages: output (default) or verdict
	// Env names extra environment variables a gate's command may see. It runs
	// code an agent wrote, so by default it gets no keys or tokens.
	Env []string `json:"env,omitempty"`
	// MinCoverage makes a gate read the total test coverage its command
	// prints and fail under this percentage.
	MinCoverage float64 `json:"min_coverage,omitempty"`
	// Merge lets a publish stage merge the change after CI passes.
	Merge bool `json:"merge,omitempty"`
	// OnFail sends a failed item back to an earlier stage with the failure as
	// feedback. Empty: the item fails.
	OnFail         string `json:"on_fail,omitempty"`
	MaxRework      int    `json:"max_rework,omitempty"`      // how many times OnFail may be taken. Default 2
	WIP            int    `json:"wip,omitempty"`             // overrides Factory.WIP for this stage
	TimeoutMinutes int    `json:"timeout_minutes,omitempty"` // gates (default 30) and publish (default 60)
}

// StageWIP is the limit for one stage.
func (f *Factory) StageWIP(s Stage) int {
	if s.WIP > 0 {
		return s.WIP
	}
	if f.WIP > 0 {
		return f.WIP
	}
	return 2
}

// Andon returns how many failures in a row stop the line, or 0 for never.
func (f *Factory) Andon() int {
	switch {
	case f.StopAfterFailures < 0:
		return 0
	case f.StopAfterFailures == 0:
		return 3
	}
	return f.StopAfterFailures
}

// Rework returns the stage's rework limit.
func (s Stage) Rework() int {
	if s.MaxRework <= 0 {
		return 2
	}
	return s.MaxRework
}

// AgentFor is the agent for a stage's nth visit (0-based); "" means the
// default for the kind (roles.worker for relay stages).
func (s Stage) AgentFor(visit int) string {
	list := s.Cascade
	if s.Agent != "" {
		list = append([]string{s.Agent}, s.Cascade...)
	}
	if len(list) == 0 {
		return ""
	}
	return list[min(visit, len(list)-1)]
}

// Index returns the position of the named stage, or -1.
func (f *Factory) Index(name string) int {
	for i, s := range f.Stages {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// validateFactory checks the blueprint against the config's agents.
func (c *Config) validateFactory() error {
	f := c.Factory
	if f == nil {
		return nil
	}
	if len(f.Stages) == 0 {
		return fmt.Errorf("factory: a blueprint needs at least one stage")
	}
	if f.Intake != nil && strings.TrimSpace(f.Intake.Label) == "" {
		return fmt.Errorf("factory: intake needs a label")
	}
	seen := map[string]bool{}
	for i, s := range f.Stages {
		where := fmt.Sprintf("factory stage %d (%s)", i+1, s.Name)
		if s.Name == "" || strings.ContainsAny(s.Name, "/\\ ") {
			return fmt.Errorf("%s: a name is required and may not contain spaces or slashes", where)
		}
		if seen[s.Name] {
			return fmt.Errorf("%s: duplicate stage name", where)
		}
		seen[s.Name] = true
		if err := c.validateStage(s, i); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
	}
	return nil
}

// validateWorkflow checks the fields that belong to one kind of station.
func (s Stage) validateWorkflow() error {
	if s.MinCoverage != 0 && (s.Kind != StageGate || s.MinCoverage < 0 || s.MinCoverage > 100) {
		return fmt.Errorf("min_coverage is a percentage for gate stages")
	}
	if s.Merge && s.Kind != StagePublish {
		return fmt.Errorf("merge is for publish stages")
	}
	return nil
}

// validateStage checks one stage's kind, agents and rework target.
func (c *Config) validateStage(s Stage, i int) error {
	if err := c.validatePanel(s); err != nil {
		return err
	}
	if err := validateKind(s); err != nil {
		return err
	}
	for _, a := range append(append([]string{s.Agent}, s.Cascade...), s.Panel...) {
		if _, ok := c.Agents[a]; a != "" && !ok {
			return fmt.Errorf("unknown agent %q", a)
		}
	}
	if s.OnFail == "" {
		return nil
	}
	switch j := c.Factory.Index(s.OnFail); {
	case j < 0:
		return fmt.Errorf("on_fail names unknown stage %q", s.OnFail)
	case j > i:
		return fmt.Errorf("on_fail must point back to an earlier stage, not %q", s.OnFail)
	}
	return nil
}

// validateKind checks what a stage's kind requires, and its pass rule.
func validateKind(s Stage) error {
	switch s.Kind {
	case StageAgent:
		if s.AgentFor(0) == "" && len(s.Panel) == 0 {
			return fmt.Errorf("agent stages need an agent or a panel")
		}
	case StageRelay, StageHuman, StagePublish:
	case StageGate:
		if strings.TrimSpace(s.Run) == "" {
			return fmt.Errorf("gate stages need run")
		}
	default:
		return fmt.Errorf("unknown kind %q (want agent, relay, gate, human or publish)", s.Kind)
	}
	if err := s.validateWorkflow(); err != nil {
		return err
	}
	if len(s.Skills) > 0 && s.Kind != StageAgent && s.Kind != StageRelay {
		return fmt.Errorf("skills are for agent and relay stages")
	}
	if s.Pass != "" && s.Pass != PassOutput && s.Pass != PassVerdict {
		return fmt.Errorf("pass %q is not output or verdict", s.Pass)
	}
	return nil
}

// validatePanel checks a panel stage's shape.
func (c *Config) validatePanel(s Stage) error {
	if len(s.Panel) == 0 {
		if s.Quorum != "" {
			return fmt.Errorf("quorum needs a panel")
		}
		return nil
	}
	switch {
	case s.Kind != StageAgent:
		return fmt.Errorf("panels are for agent stages")
	case s.Agent != "" || len(s.Cascade) > 0:
		return fmt.Errorf("a panel replaces agent and cascade; set one or the other")
	case len(s.Panel) < 2:
		return fmt.Errorf("a panel needs at least two agents")
	case s.Pass != "" && s.Pass != PassVerdict:
		return fmt.Errorf("a panel combines verdicts, so pass must be verdict")
	}
	switch s.Quorum {
	case "", QuorumAll, QuorumMajority, QuorumAny:
	default:
		return fmt.Errorf("quorum %q is not all, majority or any", s.Quorum)
	}
	seen := map[string]bool{}
	for _, a := range s.Panel {
		if seen[a] {
			return fmt.Errorf("panel lists %q twice", a)
		}
		seen[a] = true
	}
	return nil
}

// PassRule is the stage's pass rule with the default filled in; panels
// always judge by verdict.
func (s Stage) PassRule() string {
	if len(s.Panel) > 0 || s.Pass == PassVerdict {
		return PassVerdict
	}
	return PassOutput
}

// QuorumRule is the panel's quorum with the default filled in.
func (s Stage) QuorumRule() string {
	if s.Quorum == "" {
		return QuorumAll
	}
	return s.Quorum
}

// Decide applies the quorum to a panel's votes.
func (s Stage) Decide(pass, fail int) bool {
	switch s.QuorumRule() {
	case QuorumAny:
		return pass > 0
	case QuorumMajority:
		return pass > fail
	}
	return fail == 0 && pass > 0
}
