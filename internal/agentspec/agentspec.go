// Package agentspec exports a relay configuration as an Oracle Open Agent
// Specification (Agent Spec) Flow: a declarative, framework-agnostic
// description of the pipeline that other Agent Spec tools can load, inspect
// and render.
//
// The flow mirrors relay's control loop:
//
//	start → plan → implement → run_gates → gates_ok?
//	                   ▲            ▲          │ pass → verify → verdict_ok? ── pass → end
//	                   │            │          └ fail → escalate ─┘   │
//	                   └────────────┴──────────────────────── fail ───┘ (next round)
//
// Relay settings that Agent Spec has no field for (attempt counts,
// parallelism, gate commands, fallbacks, CLI commands) are kept under
// metadata["relay"], which Agent Spec reserves for runtime-specific data.
// Per-model retry behaviour maps onto Agent Spec's own retry_policy.
//
// IDs are derived from names, so the same config always exports the same
// document and diffs stay readable.
package agentspec

import (
	"bytes"
	"encoding/json"
	"math"

	"github.com/chasehammett/relay/internal/config"
)

// Version is the Agent Spec version written to the document.
const Version = "26.1.2"

type obj = map[string]any

func ref(id string) obj { return obj{"$component_ref": id} }

func prop(title string) obj { return obj{"title": title, "type": "string"} }

func props(titles ...string) []obj {
	out := make([]obj, 0, len(titles))
	for _, t := range titles {
		out = append(out, prop(t))
	}
	return out
}

// builder collects referenced components and edges.
type builder struct {
	refs      obj
	nodes     []obj
	control   []obj
	dataFlow  []obj
	agentRefs map[string]bool
}

func (b *builder) component(kind, id, name, desc string, fields obj) obj {
	c := obj{"component_type": kind, "id": id, "name": name, "description": nilIfEmpty(desc), "metadata": obj{}}
	for k, v := range fields {
		c[k] = v
	}
	return c
}

func (b *builder) node(kind, name, desc string, fields obj) string {
	id := "node-" + name
	b.refs[id] = b.component(kind, id, name, desc, fields)
	b.nodes = append(b.nodes, ref(id))
	return id
}

func (b *builder) edge(from, branch, to string) {
	name := from + "->" + to
	if branch != "" {
		name = from + "[" + branch + "]->" + to
	}
	b.control = append(b.control, b.component("ControlFlowEdge", "control-"+name, name, "", obj{
		"from_node": ref(from), "from_branch": nilIfEmpty(branch), "to_node": ref(to),
	}))
}

func (b *builder) data(from, out, to, in string) {
	name := from + "." + out + "->" + to + "." + in
	b.dataFlow = append(b.dataFlow, b.component("DataFlowEdge", "data-"+name, name, "", obj{
		"source_node": ref(from), "source_output": out, "destination_node": ref(to), "destination_input": in,
	}))
}

// llm registers one model config per relay agent, shared by every role that uses it.
func (b *builder) llm(cfg *config.Config, name string) obj {
	id := "llm-" + name
	if !b.agentRefs[id] {
		b.agentRefs[id] = true
		spec := cfg.Agents[name]
		meta := obj{"agent_type": spec.Type}
		fields := obj{"model_id": name, "provider": nil, "api_provider": nil, "api_type": nil,
			"url": nil, "api_key": nil, "default_generation_parameters": nil}
		switch spec.Type {
		case "bedrock":
			fields["model_id"] = spec.ModelID
			fields["provider"] = "aws.bedrock"
			if spec.Region != "" {
				meta["region"] = spec.Region
			}
		case "openai":
			fields["model_id"] = spec.ModelID
			fields["provider"] = spec.Provider
			if spec.Provider == "" {
				fields["provider"] = "openai"
			}
			url := spec.BaseURL
			if url == "" {
				url = config.DefaultOpenAIURL
			}
			fields["url"] = url
		case "cli":
			meta["command"] = spec.Command
		}
		fields["retry_policy"] = retryPolicy(cfg.Resilience)
		c := b.component("LlmConfig", id, name, "", fields)
		c["metadata"] = obj{"relay": meta}
		b.refs[id] = c
	}
	return ref(id)
}

// retryPolicy maps relay's resilience settings onto Agent Spec's retry policy.
func retryPolicy(r config.Resilience) obj {
	retries := r.Retries()
	return obj{
		"max_attempts":        retries + 1,
		"initial_retry_delay": r.Backoff(),
		"max_retry_delay":     r.Backoff() * math.Pow(2, float64(max(0, retries-1))),
		"backoff_factor":      2.0,
	}
}

func (b *builder) agentNode(cfg *config.Config, name, agentName, role, prompt string, in []string, out string) string {
	agent := b.component("Agent", "agent-"+name, role, "", obj{
		"inputs": props(in...), "outputs": props(out),
		"llm_config": b.llm(cfg, agentName), "system_prompt": prompt, "tools": []obj{},
	})
	return b.node("AgentNode", name, role+" ("+agentName+")", obj{
		"inputs": props(in...), "outputs": props(out), "branches": []string{"next"}, "agent": agent,
	})
}

func (b *builder) branch(name, desc string) string {
	return b.node("BranchingNode", name, desc, obj{
		"inputs": props("branching_mapping_key"), "outputs": []obj{},
		"branches": []string{"default", "pass"}, "mapping": obj{"pass": "pass"},
	})
}

// Export renders cfg as an Agent Spec Flow document.
func Export(cfg *config.Config) ([]byte, error) {
	b := &builder{refs: obj{}, agentRefs: map[string]bool{}}
	r := cfg.Roles

	start := b.node("StartNode", "start", "The goal handed to relay", obj{
		"inputs": props("goal"), "outputs": props("goal"), "branches": []string{"next"},
	})
	plan := b.agentNode(cfg, "plan", r.Planner, "planner",
		"Break {{goal}} into small, independently verifiable tasks with dependencies. Reply with a JSON plan.",
		[]string{"goal"}, "plan")
	implement := b.agentNode(cfg, "implement", r.Worker, "worker",
		"Implement one task from {{plan}} toward {{goal}} in an isolated git worktree. Do not weaken tests.",
		[]string{"goal", "plan"}, "changes")
	var gateNames []string
	for _, g := range cfg.Gates {
		gateNames = append(gateNames, g.Name)
	}
	gatesNode := b.node("ToolNode", "run_gates", "Deterministic checks; they decide whether work passes", obj{
		"inputs": props("changes"), "outputs": props("gate_result"), "branches": []string{"next"},
		"tool": b.component("ServerTool", "tool-run_gates", "run_gates",
			"Runs the configured build/test/lint commands and returns pass or fail", obj{
				"inputs": props("changes"), "outputs": props("gate_result"),
			}),
	})
	gatesOK := b.branch("gates_ok", "Did every gate pass?")
	verify := b.agentNode(cfg, "verify", r.Verifier, "verifier",
		"Judge whether {{changes}} fully and correctly achieve {{goal}}. Reply with a JSON verdict.",
		[]string{"goal", "changes"}, "verdict")
	verdictOK := b.branch("verdict_ok", "Did the verifier pass the merged result?")
	end := b.node("EndNode", "end", "Integration branch ready for human review", obj{
		"inputs": props("verdict"), "outputs": props("verdict"), "branches": []string{}, "branch_name": "next",
	})

	b.edge(start, "", plan)
	b.edge(plan, "", implement)
	b.edge(implement, "", gatesNode)
	b.edge(gatesNode, "", gatesOK)
	b.edge(gatesOK, "pass", verify)
	if r.Escalation != "" && cfg.EscalationAttempts > 0 {
		escalate := b.agentNode(cfg, "escalate", r.Escalation, "escalation",
			"The cheaper worker could not finish a task from {{plan}} toward {{goal}}. Finish it.",
			[]string{"goal", "plan"}, "changes")
		b.edge(gatesOK, "default", escalate)
		b.edge(escalate, "", gatesNode)
		b.data(start, "goal", escalate, "goal")
		b.data(plan, "plan", escalate, "plan")
		b.data(escalate, "changes", gatesNode, "changes")
	} else {
		b.edge(gatesOK, "default", implement)
	}
	b.edge(verify, "", verdictOK)
	b.edge(verdictOK, "pass", end)
	b.edge(verdictOK, "default", implement)

	b.data(start, "goal", plan, "goal")
	b.data(start, "goal", implement, "goal")
	b.data(plan, "plan", implement, "plan")
	b.data(implement, "changes", gatesNode, "changes")
	b.data(gatesNode, "gate_result", gatesOK, "branching_mapping_key")
	b.data(start, "goal", verify, "goal")
	b.data(implement, "changes", verify, "changes")
	b.data(verify, "verdict", verdictOK, "branching_mapping_key")
	b.data(verify, "verdict", end, "verdict")

	fallbacks := obj{}
	for k, v := range cfg.Resilience.Fallbacks {
		fallbacks[k] = v
	}
	flow := obj{
		"component_type": "Flow",
		"id":             "relay",
		"name":           "relay",
		"description":    "Planner, parallel workers checked by deterministic gates, escalation, and a verifier, looping until the change passes.",
		"metadata": obj{"relay": obj{
			"roles":               r,
			"gates":               cfg.Gates,
			"max_attempts":        cfg.MaxAttempts,
			"escalation_attempts": cfg.EscalationAttempts,
			"parallel":            cfg.Parallel,
			"max_rounds":          cfg.MaxRounds,
			"budget_usd":          cfg.BudgetUSD,
			"breaker_threshold":   cfg.Resilience.Threshold(),
			"fallbacks":           fallbacks,
			"routing":             cfg.Routing,
			"gate_names":          gateNames,
		}},
		"inputs":                   props("goal"),
		"outputs":                  props("verdict"),
		"start_node":               ref(start),
		"nodes":                    b.nodes,
		"control_flow_connections": b.control,
		"data_flow_connections":    b.dataFlow,
		"$referenced_components":   b.refs,
		"agentspec_version":        Version,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // keep "->" in edge names readable
	enc.SetIndent("", "  ")
	if err := enc.Encode(flow); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// NodeNames lists the flow's node names in order, for tests and docs.
func NodeNames(doc []byte) ([]string, error) {
	var d struct {
		Nodes []struct {
			Ref string `json:"$component_ref"`
		} `json:"nodes"`
		Refs map[string]struct {
			Name string `json:"name"`
		} `json:"$referenced_components"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, err
	}
	var out []string
	for _, n := range d.Nodes {
		out = append(out, d.Refs[n.Ref].Name)
	}
	return out, nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
