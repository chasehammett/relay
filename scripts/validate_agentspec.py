#!/usr/bin/env python3
"""Validate relay's Agent Spec export with Oracle's own SDK (pyagentspec).

Usage: relay spec -c relay.json | python3 scripts/validate_agentspec.py

The document must deserialize into a Flow, every node and edge must resolve,
and re-serializing it must preserve the graph. Exits non-zero otherwise.
"""
import json
import sys

from pyagentspec.flows.flow import Flow
from pyagentspec.serialization import AgentSpecDeserializer, AgentSpecSerializer

doc = sys.stdin.read()
flow = AgentSpecDeserializer().from_json(doc)
if not isinstance(flow, Flow):
    sys.exit(f"expected a Flow, got {type(flow).__name__}")

names = [n.name for n in flow.nodes]
edges = sorted(
    f"{e.from_node.name}[{e.from_branch or ''}]->{e.to_node.name}" for e in flow.control_flow_connections
)
data = sorted(
    f"{e.source_node.name}.{e.source_output}->{e.destination_node.name}.{e.destination_input}"
    for e in flow.data_flow_connections
)

# Round trip: Oracle's serializer must reproduce the same graph.
again = AgentSpecDeserializer().from_json(AgentSpecSerializer().to_json(flow))
edges2 = sorted(
    f"{e.from_node.name}[{e.from_branch or ''}]->{e.to_node.name}" for e in again.control_flow_connections
)
if edges != edges2 or [n.name for n in again.nodes] != names:
    sys.exit("round trip through pyagentspec changed the graph")

agents = {
    n.name: n.agent.llm_config.name for n in flow.nodes if type(n).__name__ == "AgentNode"
}
print(json.dumps({"ok": True, "flow": flow.name, "nodes": names, "agents": agents,
                  "control_edges": len(edges), "data_edges": len(data)}, indent=1))
