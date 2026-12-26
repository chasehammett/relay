// The graph page: the line, the notes or the folders as a map you can fly
// through. Zoomed out it sums each region up, zoomed in every node opens
// into a small card, and whatever is being worked on right now glows, with
// light running along the links that carry the work.
// Loaded after explore.js and before app.js; shares their helpers.
"use strict";

const GROUPS = {
  stage: ["Station", "--accent"], agent: ["Agent", "--gate"], item: ["Item", "--run"], file: ["File", "--muted"], visit: ["Visit", "--wait"],
  note: ["Note", "--ink2"], catalog: ["Catalog", "--human"], ghost: ["Unresolved", "--line2"], folder: ["Folder", "--accent"],
};

const countText = (d) => `${d.nodes.length} nodes · ${d.edges.length} links`;
const calm = () => matchMedia("(prefers-reduced-motion: reduce)").matches;

async function fetchGraph() {
  const G = X.graph;
  if (G.kind === "folders") return folderGraph((await loadTree(G.root)).files);
  return api("GET", G.kind === "line" ? "/api/graph?kind=line" : "/api/graph?kind=notes&root=" + G.root);
}
async function loadGraph() {
  try { X.graph.data = await fetchGraph(); } catch (e) { X.graph.data = { nodes: [], edges: [], error: e.message }; }
  if (S.view === "graph") paint();
}
// liveGraph follows the line while the page is open: what works now glows at
// once, and new items, files and notes join without moving the camera.
async function liveGraph() {
  const G = X.graph;
  if (G.view) G.view.work();
  if (!G.stale || G.loading) return;
  G.loading = true; G.stale = false;
  const was = G.kind + G.root;
  try {
    const d = await fetchGraph();
    if (was !== G.kind + G.root || S.view !== "graph") return;
    const first = !G.data || !G.data.nodes.length;
    G.data = d;
    if (first || !G.view) { paint(); return; }
    const shown = graphFiltered();
    G.view.setData(shown); G.view.work();
    const c = document.querySelector(".gcount"); if (c) c.textContent = countText(shown);
  } catch (_) { G.stale = true; } finally { G.loading = false; }
}
function saveGraph() { const v = X.graph.view; if (v) { X.graph.positions = v.positions(); X.graph.cam = v.camera(); } }
function repaintGraph() { saveGraph(); paint(); }

// folderGraph draws the file structure: folders link to what they hold.
function folderGraph(files) {
  const nodes = new Map([["dir:", { id: "dir:", label: "/", group: "folder" }]]), edges = [];
  for (const p of files.slice(0, 4000)) {
    const parts = p.split("/");
    let parent = "dir:";
    for (let i = 0; i < parts.length - 1; i++) {
      const id = "dir:" + parts.slice(0, i + 1).join("/");
      if (!nodes.has(id)) { nodes.set(id, { id, label: parts[i], group: "folder" }); edges.push({ from: parent, to: id, kind: "holds" }); }
      parent = id;
    }
    const ext = extOf(p);
    nodes.set("f:" + p, { id: "f:" + p, label: parts[parts.length - 1], group: ext === "md" ? "note" : "file", path: p, root: X.graph.root, meta: ext });
    edges.push({ from: parent, to: "f:" + p, kind: "holds" });
  }
  return { nodes: [...nodes.values()], edges, truncated: files.length > 4000 };
}

function graphFiltered() {
  const G = X.graph, d = G.data;
  if (!d) return { nodes: [], edges: [] };
  const q = G.q.toLowerCase();
  let nodes = d.nodes.filter((n) => (G.ghosts || n.group !== "ghost") && (G.files || n.group !== "file" || G.kind === "folders"));
  if (q) nodes = nodes.filter((n) => (n.label + " " + (n.path || "") + " " + (n.meta || "")).toLowerCase().includes(q));
  const ids = new Set(nodes.map((n) => n.id));
  const edges = d.edges.filter((e) => ids.has(e.from) && ids.has(e.to));
  if (!G.orphans) {
    const linked = new Set(); edges.forEach((e) => { linked.add(e.from); linked.add(e.to); });
    nodes = nodes.filter((n) => linked.has(n.id));
  }
  return { nodes, edges };
}

function zoomBar() {
  const v = () => X.graph.view;
  const b = (label, title, fn, attrs) => h("button", Object.assign({ title, "aria-label": title, onclick: () => v() && fn(v()) }, attrs), label);
  return h("div", { class: "gzoom panel" },
    b("−", "Zoom out (-)", (g) => g.zoomBy(1 / 1.6)),
    h("div", { class: "seg" }, b("Summary", "Zoom out to a summary of each region", (g) => g.goLevel("summary"), { "data-level": "summary" }),
      b("Map", "Fit the whole map (0)", (g) => g.goLevel("map"), { "data-level": "map" }),
      b("Detail", "Zoom in until every node shows its details", (g) => g.goLevel("detail"), { "data-level": "detail" })),
    b("+", "Zoom in (+)", (g) => g.zoomBy(1.6)));
}

function viewGraph() {
  const G = X.graph;
  if (!G.data) loadGraph();
  bar("Graph", { line: "The line: stations, the agents that work them, items, and the files they changed.", notes: "Notes and the links between them, like Obsidian's graph view.", folders: "The folder and file structure." }[G.kind],
    h("button", { class: "ghost", onclick: () => loadGraph() }, "↻ Refresh"));
  const data = graphFiltered();
  const canvas = h("canvas", { class: "graph" });
  const seg = (val, opts, key) => h("div", { class: "seg" }, opts.map(([v, l]) => h("button", { class: G[key] === v ? "on" : "", onclick: () => { G[key] = v; G.data = null; G.cam = null; if (G.view) G.view.stop(); G.view = null; paint(); } }, l)));
  const tog = (key, label) => h("label", { class: "check" }, h("input", { type: "checkbox", checked: G[key], onchange: (e) => { G[key] = e.target.checked; repaintGraph(); } }), label);
  const slider = (key, label, min, max, step) => h("div", { class: "sl" }, h("label", {}, label), h("input", { type: "range", min, max, step, value: G[key],
    oninput: (e) => { G[key] = Number(e.target.value); if (G.view) G.view.forces(G); } }));
  const wide = innerWidth > 760; // a phone starts with the panel folded
  const present = new Set(data.nodes.map((n) => n.group));
  const controls = h("div", { class: "gctl panel" },
    seg(G.kind, [["line", "Line"], ["notes", "Notes"], ["folders", "Folders"]], "kind"),
    G.kind !== "line" ? seg(G.root, [["vault", "Vault"], ["repo", "Repository"]], "root") : null,
    h("input", { class: "gsearch", placeholder: "Search nodes…", value: G.q, oninput: (e) => { G.q = e.target.value; later(function gq() { repaintGraph(); const el = document.querySelector(".gsearch"); if (el) { el.focus(); el.setSelectionRange(el.value.length, el.value.length); } }, 200); } }),
    h("details", { open: wide }, h("summary", {}, "Filters"), tog("orphans", "Orphans"), G.kind === "notes" ? tog("ghosts", "Unresolved links") : null, G.kind === "line" ? tog("files", "Changed files") : null),
    h("details", { open: wide }, h("summary", {}, "Groups"), h("div", { class: "legend" }, Object.entries(GROUPS).filter(([k]) => present.has(k)).map(([k, [label]]) => h("span", {}, h("span", { class: "gdot g-" + k }), label)))),
    h("details", {}, h("summary", {}, "Forces"), slider("repel", "Repel", 40, 800, 10), slider("link", "Link distance", 20, 200, 5), slider("center", "Center", 0, 0.2, 0.005), slider("labels", "Label zoom", 0.3, 3, 0.1)),
    h("div", { class: "hint" }, h("span", { class: "gcount" }, countText(data)), G.data && G.data.truncated ? " · truncated" : "", G.data && G.data.error ? " · " + G.data.error : ""));
  const zoom = zoomBar();
  const wrap = h("div", { class: "graphwrap" }, canvas, h("div", { class: "gcard panel", hidden: true }), zoom, controls, G.data ? (data.nodes.length ? null : h("div", { class: "gempty" }, G.kind === "notes" ? "No notes here yet." : "Nothing to draw yet.")) : h("div", { class: "gempty" }, "Loading…"));
  requestAnimationFrame(() => {
    if (G.view) G.view.stop();
    G.view = new GraphView(canvas, data, { forces: G, onOpen: openNode, prev: G.positions, cam: G.cam, kind: G.kind, card: wrap.querySelector(".gcard"), onLevel: (l) => zoom.querySelectorAll("[data-level]").forEach((b) => { b.classList.toggle("on", b.dataset.level === l); b.setAttribute("aria-pressed", b.dataset.level === l); }) });
    G.view.work();
  });
  return wrap;
}
function openNode(n) {
  if (n.path) return openFile(n.root || "repo", n.path);
  if (n.id.startsWith("item:")) return openItem(n.id.slice(5));
  if (n.id.startsWith("stage:")) return go("blueprint");
  if (n.id.startsWith("agent:")) return go("models");
}


// ---------- what a node is, and what it says ----------
// ref names the thing behind a node: the line graph and the vault's notes
// both draw the same stations, agents and items.
function ref(n) {
  const i = n.id.indexOf(":"), kind = n.id.slice(0, i), key = n.id.slice(i + 1);
  if (["item", "stage", "agent"].includes(kind)) return [kind, key];
  if (n.id === "end") return ["end", ""];
  if (n.root === "vault" && n.path) {
    let m;
    if ((m = n.path.match(/^items\/([^/]+)\/([^/]+)\.md$/))) return m[1] === m[2] ? ["item", m[1]] : ["visit", m[1]];
    if ((m = n.path.match(/^agents\/agent-(.+)\.md$/))) return ["agent", m[1]];
    if ((m = n.path.match(/^line\/\d+-(.+)\.md$/))) return ["stage", m[1]];
  }
  return [n.group, n.path || key];
}
const lastStep = (it) => (it.history || [])[(it.history || []).length - 1];
// jobs lists what runs now: the item, its station and the agents on it.
function jobs() {
  if (!S.state) return [];
  return S.state.items.filter((i) => i.status === "running").map((it) => {
    const st = lastStep(it), names = new Set(((st && st.agent) || "").split(/[^\w.@/-]+/));
    return { item: it.id, stage: it.stage, agents: S.state.agents.map((a) => a.name).filter((a) => names.has(a)) };
  });
}
const plural = (n, one, many) => `${n} ${n === 1 ? one : many || one + "s"}`;

// nodeFacts is the text of a node's card: rows are [label, value].
function nodeFacts(n, view) {
  const [kind, key] = ref(n), st = S.state, rows = [], out = { kind: (GROUPS[n.group] || ["Node"])[0], title: n.label, state: "", dot: "", rows, live: "" };
  const row = (k, v) => { if (v !== "" && v != null) rows.push([k, String(v)]); };
  const near = (g) => [...(view.adj.get(n.id) || [])].map((id) => view.by.get(id)).filter((x) => x && x.group === g);
  if (kind === "item") {
    const it = st && st.items.find((x) => x.id === key);
    if (!it) return out;
    const step = lastStep(it), back = (it.history || []).filter((x) => ["fail", "rejected"].includes(base(x.result))).length;
    out.title = it.title; out.dot = it.status;
    out.state = { running: "working", waiting: "needs your decision", done: "shipped" }[it.status] || it.status;
    if (active(it)) row("Station", it.stage);
    if (it.status === "running" && step) row("Agent", `${step.agent || "working"}, ${stepDur(step)}`);
    if (it.reason) row("Reason", trunc(it.reason, 80));
    if (back) row("Sent back", plural(back, "time"));
    if (n.group === "item" && near("file").length) row("Files", plural(near("file").length, "file") + " changed");
    if (it.cost_usd) row("Cost", money(it.cost_usd));
    if (!active(it)) row("Updated", since(it.updated) + " ago");
    const l = S.last[it.id]; if (l && it.status === "running" && l.stage === it.stage) out.live = l.text;
  } else if (kind === "stage" && st) {
    const c = st.factory.stages.find((x) => x.name === key), x = st.stats.stages.find((y) => y.stage === key) || {};
    const here = st.items.filter((i) => i.stage === key && active(i)), run = here.filter((i) => i.status === "running").length;
    if (!c) return out;
    out.title = key; out.kind = c.kind + " station"; out.dot = run ? "running" : here.some((i) => i.status === "waiting") ? "waiting" : "queued";
    const wait = here.filter((i) => i.status === "waiting").length;
    out.state = run ? `${run} working` : wait ? `${wait} waiting for you` : here.length ? `${here.length} queued` : "clear";
    row("Worked by", who(c));
    if (here.length) row("Here now", here.slice(0, 2).map((i) => trunc(i.title, 28)).join(", ") + (here.length > 2 ? ` and ${here.length - 2} more` : ""));
    if (x.visits) { row("Pass rate", `${pct(x.pass_rate)} of ${plural(x.visits, "visit")}`); row("Average", dur(x.avg_ns)); }
    if (x.sent_back) row("Sent back", plural(x.sent_back, "time"));
  } else if (kind === "end" && st) {
    out.kind = "End of the line"; row("Shipped", st.stats.done); if (st.stats.failed) row("Failed", st.stats.failed); row("Spend", money(st.stats.total_cost_usd));
  } else if (kind === "agent" && st) {
    const a = st.agents.find((x) => x.name === key), on = jobs().filter((j) => j.agents.includes(key));
    if (!a) return out;
    const by = (st.stats.by_agent || []).filter((x) => x.agent === key), v = by.reduce((t, x) => t + x.visits, 0), p = by.reduce((t, x) => t + x.passed, 0), f = by.reduce((t, x) => t + x.failed, 0);
    out.title = key; out.dot = on.length ? "running" : "queued"; out.state = on.length ? `${on.length} working` : "idle";
    row("Model", a.model_id || a.type);
    on.slice(0, 2).forEach((j) => { const it = st.items.find((i) => i.id === j.item); row("Working on", `${trunc(it.title, 28)} at ${j.stage}`); });
    if (v) row("Visits", v + (p + f ? `, ${pct(p / (p + f))} passed` : ""));
    if (n.group === "agent" && n.id === "agent:" + key) row("Stations", near("stage").map((x) => x.label.replace(/^\d+ /, "")).join(", "));
  } else if (n.group === "file" || n.group === "folder") {
    if (n.path) row("Path", n.path);
    const items = near("item"); if (items.length) row("Changed by", items.slice(0, 3).map((i) => trunc(i.label, 24)).join(", ") + (items.length > 3 ? ` and ${items.length - 3} more` : ""));
    if (n.group === "folder") row("Holds", [plural(near("file").length + near("note").length, "file"), near("folder").length > 1 ? plural(near("folder").length - (n.id === "dir:" ? 0 : 1), "folder") : ""].filter(Boolean).join(", "));
  } else if (n.group === "ghost") {
    out.state = "not written yet"; row("Linked from", [...view.adj.get(n.id)].slice(0, 3).map((id) => view.by.get(id).label).join(", "));
  } else {
    if (n.meta) row(n.meta[0] === "#" ? "Tag" : "Status", n.meta);
    row("Links", n.deg); if (n.path) row("Path", n.path);
  }
  return out;
}
// snippet is the first sentence or two of a note, fetched once when a card
// first needs it.
function snippet(n) {
  if (n.snip === undefined) {
    n.snip = "";
    if (n.path && extOf(n.path) === "md") fetchNote(n.root || "repo", n.path).then((d) => {
      if (d.error || !d.text) return;
      const body = d.text.replace(/^---\n[\s\S]*?\n---\n?/, "").split("\n").map((l) => l.trim()).filter((l) => l && !/^(#|\||```|---|>|!\[)/.test(l)).slice(0, 4).join(" ");
      n.snip = trunc(body.replace(/\[\[([^\]|]+\|)?([^\]]+)\]\]/g, "$2").replace(/\[([^\]]+)\]\([^)]*\)/g, "$1").replace(/[*_`]/g, ""), 170);
    });
  }
  return n.snip;
}

// regions groups the nodes for the zoomed-out summary: by role on the line,
// by top folder for notes and files.
function regions(nodes, kind) {
  const m = new Map(), put = (key, label, color, n) => { if (!m.has(key)) m.set(key, { key, label, color, nodes: [] }); m.get(key).nodes.push(n); };
  const status = new Map(((S.state && S.state.items) || []).map((i) => ["item:" + i.id, i.status]));
  for (const n of nodes) {
    if (kind === "line") {
      if (n.group === "stage") put("stage", "Stations", "--accent", n);
      else if (n.group === "agent") put("agent", "Agents", "--gate", n);
      else if (n.group === "file") put("file", "Changed files", "--muted", n);
      else if (["queued", "running", "waiting"].includes(status.get(n.id) || n.meta)) put("line", "On the line", "--run", n);
      else put("done", "Finished", "--ok", n);
    } else if (n.group === "ghost") put("?", "Unresolved", "--muted", n);
    else {
      const p = n.path || n.id.replace(/^\w+:/, ""), top = p.includes("/") || n.group === "folder" ? p.split("/")[0] : "";
      put("dir:" + top, top || "Top level", "", n);
    }
  }
  let list = [...m.values()].sort((a, b) => b.nodes.length - a.nodes.length);
  if (list.length > 9) { const rest = list.splice(8); list.push({ key: "+", label: `${rest.length} more folders`, color: "--muted", nodes: rest.flatMap((r) => r.nodes) }); }
  const wheel = ["--accent", "--run", "--gate", "--human", "--wait", "--flare", "--ok"];
  list.forEach((r, i) => { if (!r.color) r.color = wheel[i % wheel.length]; });
  return list;
}
function regionLines(r, view) {
  const st = S.state, n = r.nodes.length;
  const top = () => { const b = r.nodes.reduce((a, x) => (x.deg > a.deg ? x : a)); return "most linked: " + trunc(b.label, 22); };
  if (r.key === "stage" && st) {
    const busy = st.stats.stages.filter((x) => x.in_stage).sort((a, b) => b.in_stage - a.in_stage)[0], v = st.stats.stages.reduce((t, x) => t + x.passed + x.failed, 0), p = st.stats.stages.reduce((t, x) => t + x.passed, 0);
    return [plural(st.factory.stages.length, "station") + (v ? `, ${pct(p / v)} pass rate` : ""), busy ? `busiest: ${busy.stage} (${busy.in_stage})` : "all clear"];
  }
  if (r.key === "agent") { const on = [...new Set(jobs().flatMap((j) => j.agents))]; return [plural(n, "agent"), on.length ? "working: " + trunc(on.join(", "), 28) : "all idle"]; }
  if (r.key === "line" && st) {
    const c = (s) => st.items.filter((i) => i.status === s).length;
    return [plural(n, "item"), [c("running") ? c("running") + " working" : "", c("waiting") ? c("waiting") + " waiting for you" : "", c("queued") ? c("queued") + " queued" : ""].filter(Boolean).join(", ")];
  }
  if (r.key === "done" && st) return [`${st.stats.done} shipped` + (st.stats.failed ? `, ${st.stats.failed} failed` : ""), money(st.stats.total_cost_usd) + " spent"];
  if (r.key === "file") return [plural(n, "file"), "most shared: " + trunc(r.nodes.reduce((a, x) => (x.deg > a.deg ? x : a)).label, 22)];
  return [plural(n, view.o.kind === "folders" ? "entry" : "note", view.o.kind === "folders" ? "entries" : "notes"), top()];
}

// GraphView is a force-directed graph on a canvas: Barnes-Hut repulsion,
// spring links, a pull to the center, pan, zoom, pinch, drag, and a hover
// that opens a node, lights its neighbors and dims the rest.
//
// How much it says depends on the zoom. this.sum runs 0 to 1 as nodes gather
// into regions; this.det runs 0 to 1 as nodes open into cards.
const FONT = '"Mona Sans", Inter, system-ui, sans-serif';
const ramp = (x, a, b) => { const t = Math.max(0, Math.min(1, (x - a) / (b - a))); return t * t * (3 - 2 * t); };
class GraphView {
  constructor(canvas, data, opts) {
    this.c = canvas; this.o = opts || {}; this.ctx = canvas.getContext("2d");
    this.f = Object.assign({ link: 60, repel: 260, center: 0.04, labels: 1.1 }, this.o.forces || {});
    if (this.o.small) Object.assign(this.f, { link: 40, repel: 160, center: 0.08, labels: 0.4 });
    this.by = new Map(); this.jobs = []; this.flights = []; this.at = null; this.facts = new Map(); this.factsAt = 0;
    this.k = 1; this.tx = 0; this.ty = 0; this.to = null; this.fitK = 0; this.sum = 0; this.det = 0;
    this.hover = null; this.region = null; this.drag = null; this.touches = new Map(); this.moved = false;
    this.setData(data, this.o.prev || {});
    this.alpha = this.nodes.length ? 1 : 0;
    this.colors(); this.resize(); this.bind();
    if (this.o.cam) { Object.assign(this, this.o.cam); this.moved = true; }
    const loop = () => { if (this.dead) return; this.tick(); this.draw(); this.raf = requestAnimationFrame(loop); };
    this.raf = requestAnimationFrame(loop);
  }
  // setData takes a new set of nodes and links. Nodes already on the map
  // keep their place, and new ones appear beside something they link to.
  setData(data, prev) {
    const old = this.by, had = old.size, links = (this.edges || []).length, beside = new Map();
    for (const e of data.edges) { if (old.has(e.to)) beside.set(e.from, old.get(e.to)); if (old.has(e.from)) beside.set(e.to, old.get(e.from)); }
    let fresh = 0;
    this.nodes = data.nodes.map((d, i) => {
      const o = old.get(d.id);
      if (o) return Object.assign(o, { meta: "", path: "" }, d, { deg: 0 });
      fresh++;
      const p = (prev || {})[d.id], b = beside.get(d.id), a = i * 2.399963, r = b ? 24 : 12 * Math.sqrt(i + 1);
      return Object.assign({}, d, { x: p ? p.x : (b ? b.x : 0) + Math.cos(a) * r, y: p ? p.y : (b ? b.y : 0) + Math.sin(a) * r, vx: 0, vy: 0, deg: 0, grow: 0, born: had ? performance.now() : 0 });
    });
    this.by = new Map(this.nodes.map((x) => [x.id, x]));
    this.edges = data.edges.map((e) => ({ s: this.by.get(e.from), t: this.by.get(e.to), kind: e.kind })).filter((e) => e.s && e.t);
    this.adj = new Map(this.nodes.map((x) => [x.id, new Set()]));
    for (const e of this.edges) { e.s.deg++; e.t.deg++; this.adj.get(e.s.id).add(e.t.id); this.adj.get(e.t.id).add(e.s.id); }
    for (const n of this.nodes) { n.px = n.x; n.py = n.y; }
    if (had && (fresh || links !== this.edges.length || had !== this.nodes.length)) this.alpha = Math.max(this.alpha, 0.25);
    if (this.hover && !this.by.has(this.hover.id)) this.setHover(null);
    this.regions = this.o.small ? [] : regions(this.nodes, this.o.kind);
    this.facts.clear();
  }
  // work marks what is being worked on now, and sends a light down the line
  // for every item that has just moved to another station.
  work() {
    if (this.o.small) return;
    const find = (kind, key) => this.nodes.find((n) => { const r = ref(n); return r[0] === kind && r[1] === key; });
    this.jobs = jobs().map((j) => new Set([find("item", j.item), find("stage", j.stage), ...j.agents.map((a) => find("agent", a))].filter(Boolean)));
    for (const n of this.nodes) n.busy = this.jobs.some((j) => j.has(n));
    for (const e of this.edges) e.busy = this.jobs.some((j) => j.has(e.s) && j.has(e.t));
    const at = new Map(((S.state && S.state.items) || []).map((i) => [i.id, i.status === "done" ? "" : i.stage]));
    const order = S.state ? S.state.factory.stages.map((x) => x.name) : [];
    if (this.at) for (const [id, stage] of at) {
      const from = this.at.get(id);
      if (from === undefined || from === stage) continue;
      const a = find("stage", from), b = stage ? find("stage", stage) : this.by.get("end");
      if (a && b) this.flights.push({ a, b, t0: performance.now(), back: stage !== "" && order.indexOf(stage) < order.indexOf(from) });
    }
    this.at = at;
    this.regions = regions(this.nodes, this.o.kind);
    this.facts.clear();
  }
  colors() {
    const cs = getComputedStyle(document.documentElement);
    this.css = (name) => { const v = cs.getPropertyValue(name).trim(); return /^#[0-9a-f]{6}$/i.test(v) ? v : name === "--flare" ? this.css("--accent") : "#888888"; };
    this.col = {}; for (const [g, [, c]] of Object.entries(GROUPS)) this.col[g] = this.css(c);
    Object.assign(this, { ink: this.css("--ink"), ink2: this.css("--ink2"), muted: this.css("--muted"), line: this.css("--line2"), accent: this.css("--accent"), bad: this.css("--bad"),
      bg: this.css("--bg"), panel: this.css("--panel"), flare: this.css("--flare"), run: this.css("--run"), wait: this.css("--wait") });
  }
  // halo is a soft disc in one colour, drawn once and reused for every node.
  halo(color) {
    this.halos = this.halos || {};
    if (this.halos[color]) return this.halos[color];
    const c = document.createElement("canvas"); c.width = c.height = 96;
    const x = c.getContext("2d"), g = x.createRadialGradient(48, 48, 8, 48, 48, 48);
    g.addColorStop(0, color); g.addColorStop(0.35, color + "55"); g.addColorStop(1, color + "00");
    x.fillStyle = g; x.fillRect(0, 0, 96, 96);
    return (this.halos[color] = c);
  }
  forces(f) { Object.assign(this.f, { link: f.link, repel: f.repel, center: f.center, labels: f.labels }); this.alpha = Math.max(this.alpha, 0.5); }
  positions() { const p = {}; for (const n of this.nodes) p[n.id] = { x: n.x, y: n.y }; return p; }
  camera() { return { k: this.k, tx: this.tx, ty: this.ty, fitK: this.fitK }; }
  stop() { this.dead = true; cancelAnimationFrame(this.raf); if (this.ro) this.ro.disconnect(); }
  resize() {
    const r = this.c.getBoundingClientRect(), dpr = window.devicePixelRatio || 1;
    this.w = Math.max(50, r.width); this.h = Math.max(50, r.height);
    this.c.width = this.w * dpr; this.c.height = this.h * dpr;
    this.ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  }

  // ---- camera ----
  detailK() { return Math.max(1.8, Math.min(3.4, (this.fitK || 1) * 1.7)); }
  level() { return this.o.small ? "map" : this.sum > 0.5 ? "summary" : this.det > 0.5 ? "detail" : "map"; }
  bounds(ns) {
    let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
    for (const n of ns) { x0 = Math.min(x0, n.x); y0 = Math.min(y0, n.y); x1 = Math.max(x1, n.x); y1 = Math.max(y1, n.y); }
    return { x: (x0 + x1) / 2, y: (y0 + y1) / 2, w: Math.max(1, x1 - x0), h: Math.max(1, y1 - y0), ok: isFinite(x0) };
  }
  // room is the part of the canvas the controls leave free.
  room() { const s = this.o.small, r = !s && this.w > 700 ? 276 : 0, b = s ? 0 : 74, t = !s && !r ? 150 : 0; return { w: this.w - r, h: this.h - b - t, x: -r / 2, y: (t - b) / 2, right: this.w - r }; }
  frame(k, x, y, now) { const m = this.room(); this.fly({ k, tx: m.x - x * k, ty: m.y - y * k }, now); }
  fly(to, now) { if (now || calm()) { Object.assign(this, to); this.to = null; } else this.to = to; }
  fit(now) {
    const b = this.bounds(this.nodes);
    if (!b.ok) return;
    const pad = this.o.small ? 0.62 : 0.78, m = this.room();
    this.fitK = Math.min(2, pad * Math.min(m.w / b.w, m.h / b.h));
    if (!this.moved) this.frame(this.fitK, b.x, b.y, now);
  }
  zoomAt(f, mx, my, now) {
    const c = this.to || this, k = Math.min(Math.max(6, this.detailK() * 2), Math.max(Math.min(0.1, (this.fitK || 1) * 0.3), c.k * f));
    this.moved = true;
    this.fly({ k, tx: mx - (mx - c.tx) * k / c.k, ty: my - (my - c.ty) * k / c.k }, now);
  }
  zoomBy(f) { const m = this.room(); this.zoomAt(f, m.x, m.y); }
  goLevel(l) {
    const b = this.bounds(this.nodes);
    if (!b.ok) return;
    this.moved = true;
    if (l === "map") { this.moved = false; this.fit(); this.moved = true; return; }
    if (l === "summary") { this.frame(this.fitK * 0.42, b.x, b.y); return; }
    // Detail lands on what matters: the node pointed at, else work in progress, else the best linked.
    const n = this.hover || this.nodes.find((x) => x.busy) || this.nodes.reduce((a, x) => (x.deg > a.deg ? x : a));
    this.frame(this.detailK() * 1.1, n.x, n.y);
  }
  openRegion(r) {
    const b = this.bounds(r.nodes);
    this.moved = true;
    this.frame(Math.max(this.fitK * 0.95, Math.min(this.detailK() * 1.1, 0.75 * Math.min(this.room().w / b.w, this.room().h / b.h))), b.x, b.y);
  }

  // ---- pointer ----
  pick(p) {
    let best = null, bd = Infinity;
    for (const n of this.nodes) { const d = (n.px - p.x) ** 2 + (n.py - p.y) ** 2, r = this.radius(n) + 5 / this.k; if (d < r * r && d < bd) { best = n; bd = d; } }
    return best;
  }
  pickRegion(p) { return this.regions.find((r) => Math.hypot(r.x - p.x, (r.y + 24 / this.k) - p.y) < 78 / this.k) || null; }
  setHover(n) {
    if (n === this.hover) return;
    this.hover = n; this.cardFor = null;
    if (this.o.card) this.o.card.hidden = !n;
  }
  bind() {
    this.ro = new ResizeObserver(() => this.resize()); this.ro.observe(this.c);
    const mid = (e) => { const r = this.c.getBoundingClientRect(); return [e.clientX - r.left - this.w / 2, e.clientY - r.top - this.h / 2]; };
    const pt = (e) => { const [mx, my] = mid(e); return { x: (mx - this.tx) / this.k, y: (my - this.ty) / this.k }; };
    const on = (t, f, o) => this.c.addEventListener(t, f, o);
    const spread = () => { const [a, b] = [...this.touches.values()]; return { d: Math.hypot(a[0] - b[0], a[1] - b[1]) || 1, x: (a[0] + b[0]) / 2, y: (a[1] + b[1]) / 2 }; };
    on("pointerdown", (e) => {
      this.c.setPointerCapture(e.pointerId);
      this.touches.set(e.pointerId, mid(e));
      if (this.touches.size === 2) { this.drag = null; this.pinch = spread(); return; }
      const n = this.sum > 0.5 ? null : this.pick(pt(e));
      this.to = null;
      this.drag = { node: n, sx: e.clientX, sy: e.clientY, tx: this.tx, ty: this.ty, moved: false };
    });
    on("pointermove", (e) => {
      if (this.touches.has(e.pointerId)) this.touches.set(e.pointerId, mid(e));
      if (this.pinch && this.touches.size === 2) {
        const s = spread(); this.zoomAt(s.d / this.pinch.d, s.x, s.y, true);
        this.tx += s.x - this.pinch.x; this.ty += s.y - this.pinch.y; this.pinch = s;
        return;
      }
      const p = pt(e), d = this.drag;
      if (d) {
        if (!d.moved && Math.hypot(e.clientX - d.sx, e.clientY - d.sy) < 4) return;
        d.moved = true; this.moved = true;
        if (d.node) { d.node.x = p.x; d.node.y = p.y; d.node.vx = d.node.vy = 0; this.alpha = Math.max(this.alpha, 0.3); }
        else { this.tx = d.tx + e.clientX - d.sx; this.ty = d.ty + e.clientY - d.sy; }
        return;
      }
      if (this.sum > 0.5) { this.setHover(null); this.region = this.pickRegion(p); } else { this.region = null; this.setHover(this.pick(p)); }
      this.c.style.cursor = this.hover || this.region ? "pointer" : "grab";
    });
    const up = (e) => {
      this.touches.delete(e.pointerId);
      if (this.pinch) { if (!this.touches.size) this.pinch = null; return; }
      const d = this.drag; this.drag = null;
      if (!d || d.moved || e.type === "pointercancel") return;
      if (this.sum > 0.5) { const r = this.pickRegion(pt(e)); if (r) { this.region = null; this.openRegion(r); } return; }
      // A finger cannot hover: the first tap opens the card, the second the page.
      if (e.pointerType === "touch" && d.node !== this.hover) { this.setHover(d.node); return; }
      if (d.node && this.o.onOpen) this.o.onOpen(d.node);
    };
    on("pointerup", up); on("pointercancel", up);
    on("pointerleave", (e) => { if (e.pointerType !== "touch") { this.setHover(null); this.region = null; } });
    on("wheel", (e) => { e.preventDefault(); const [mx, my] = mid(e); this.zoomAt(Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.0015)), mx, my); }, { passive: false });
  }

  // ---- motion ----
  // radius is in map units. It follows the zoom, but stays between a speck
  // and a coin on screen, so zooming in makes room for words, not for dots.
  radius(n) {
    const r = (this.o.small ? 3 : 4) + Math.min(14, Math.sqrt(n.deg) * 2.2) + (n.id === this.o.focus ? 3 : 0);
    const px = this.o.small ? r * this.k : Math.max(2.5, Math.min(24, r * this.k));
    return (px * (1 + 0.45 * (n.grow || 0)) + 5 * (n.grow || 0)) / this.k;
  }
  tick() {
    const ease = calm() ? 1 : 0.2;
    if (this.to) {
      const t = this.to, e = 0.18;
      this.k *= Math.pow(t.k / this.k, e); this.tx += (t.tx - this.tx) * e; this.ty += (t.ty - this.ty) * e;
      if (Math.abs(t.k / this.k - 1) < 0.002 && Math.abs(t.tx - this.tx) + Math.abs(t.ty - this.ty) < 0.5) { Object.assign(this, t); this.to = null; }
    }
    if (!this.o.small && this.fitK) { this.sum = 1 - ramp(this.k, this.fitK * 0.5, this.fitK * 0.72); this.det = ramp(this.k, this.detailK() * 0.8, this.detailK()); }
    const near = this.hover ? this.adj.get(this.hover.id) : null;
    for (const n of this.nodes) { const g = n === this.hover ? 1 : near && near.has(n.id) ? 0.22 : 0; n.grow += (g - n.grow) * ease; }
    if (this.alpha >= 0.002) this.settle();
    this.place();
  }
  settle() {
    const ns = this.nodes, a = this.alpha, f = this.f;
    // Barnes-Hut repulsion.
    const tree = quad(ns);
    for (const n of ns) repel(tree, n, f.repel * a);
    for (const e of this.edges) {
      const dx = e.t.x - e.s.x, dy = e.t.y - e.s.y, d = Math.sqrt(dx * dx + dy * dy) || 0.01;
      const str = 0.06 * a * (d - f.link) / d / Math.max(1, Math.min(e.s.deg, e.t.deg) * 0.4);
      e.s.vx += dx * str; e.s.vy += dy * str; e.t.vx -= dx * str; e.t.vy -= dy * str;
    }
    for (const n of ns) {
      if (this.drag && this.drag.node === n) continue;
      n.vx -= n.x * f.center * a; n.vy -= n.y * f.center * a;
      n.vx *= 0.6; n.vy *= 0.6;
      n.x += Math.max(-40, Math.min(40, n.vx)); n.y += Math.max(-40, Math.min(40, n.vy));
    }
    const was = this.alpha;
    this.alpha *= 0.985;
    if (!this.fitK && this.alpha < 0.35) this.fit(true);
    else for (const at of [0.1, 0.02]) if (was >= at && this.alpha < at) this.fit(); // again as it settles
  }
  // place sets where each node is drawn. Zooming out folds every region into
  // a small copy of itself, spaced so that the summaries never overlap.
  place() {
    if (this.sum <= 0) { for (const n of this.nodes) { n.px = n.x; n.py = n.y; } return; }
    const k = this.k, R = this.regions, all = this.bounds(this.nodes);
    for (const r of R) {
      let x = 0, y = 0; for (const n of r.nodes) { x += n.x; y += n.y; }
      r.mx = x / r.nodes.length; r.my = y / r.nodes.length;
      r.far = Math.max(1, ...r.nodes.map((n) => Math.hypot(n.x - r.mx, n.y - r.my)));
      r.sx = (r.mx - all.x) * k; r.sy = (r.my - all.y) * k;
    }
    const W = Math.min(270, this.w * 0.46), H = 196;
    for (let i = 0; i < 60; i++) for (let a = 0; a < R.length; a++) for (let b = a + 1; b < R.length; b++) {
      const p = R[a], q = R[b], dx = q.sx - p.sx || (b - a) * 0.5, dy = q.sy - p.sy || 0.5, ox = W - Math.abs(dx), oy = H - Math.abs(dy);
      if (ox <= 0 || oy <= 0) continue;
      if (ox / W < oy / H) { const s = Math.sign(dx) * ox / 2; p.sx -= s; q.sx += s; } else { const s = Math.sign(dy) * oy / 2; p.sy -= s; q.sy += s; }
    }
    for (const r of R) {
      r.x = all.x + r.sx / k; r.y = all.y + r.sy / k;
      const s = 34 / k / r.far;
      for (const n of r.nodes) { const x = r.x + (n.x - r.mx) * s, y = r.y + (n.y - r.my) * s; n.px = n.x + (x - n.x) * this.sum; n.py = n.y + (y - n.y) * this.sum; }
    }
  }

  // ---- drawing ----
  glow(x, y, r, color, a) { this.ctx.globalAlpha = a; this.ctx.drawImage(this.halo(color), x - r, y - r, r * 2, r * 2); }
  // comet is a light with a fading tail, t of the way from one point to another.
  comet(x0, y0, x1, y1, t, color, width) {
    const ctx = this.ctx, k = this.k, L = Math.hypot(x1 - x0, y1 - y0) || 1, len = Math.min(0.45, 90 / k / L), b = Math.min(1, t), a = Math.max(0, t - len);
    if (a >= 1) return;
    const X0 = x0 + (x1 - x0) * a, Y0 = y0 + (y1 - y0) * a, X1 = x0 + (x1 - x0) * b, Y1 = y0 + (y1 - y0) * b;
    const g = ctx.createLinearGradient(X0, Y0, X1, Y1); g.addColorStop(0, color + "00"); g.addColorStop(1, color);
    ctx.globalAlpha = 1; ctx.strokeStyle = g; ctx.lineWidth = width / k; ctx.lineCap = "round";
    ctx.beginPath(); ctx.moveTo(X0, Y0); ctx.lineTo(X1, Y1); ctx.stroke(); ctx.lineCap = "butt";
    if (t <= 1) { this.glow(X1, Y1, width * 4.5 / k, color, 0.9); ctx.globalAlpha = 1; ctx.fillStyle = this.ink; ctx.beginPath(); ctx.arc(X1, Y1, width * 0.7 / k, 0, Math.PI * 2); ctx.fill(); }
  }
  // beam is a link that carries work: lit along its length, with comets.
  beam(a, b, color, seed, alpha, now) {
    const ctx = this.ctx, k = this.k;
    ctx.strokeStyle = color;
    ctx.globalAlpha = 0.16 * alpha; ctx.lineWidth = 9 / k; ctx.beginPath(); ctx.moveTo(a.px, a.py); ctx.lineTo(b.px, b.py); ctx.stroke();
    ctx.globalAlpha = 0.75 * alpha; ctx.lineWidth = 1.6 / k; ctx.beginPath(); ctx.moveTo(a.px, a.py); ctx.lineTo(b.px, b.py); ctx.stroke();
    if (now && alpha > 0.3) for (const o of [0, 0.5]) this.comet(a.px, a.py, b.px, b.py, ((now / 1700 + seed * 0.37 + o) % 1) * 1.15, color, 2.4);
  }
  factsOf(n) {
    if (!this.facts.has(n.id)) this.facts.set(n.id, nodeFacts(n, this));
    return this.facts.get(n.id);
  }
  draw() {
    const ctx = this.ctx, k = this.k, now = calm() ? 0 : performance.now(), sum = this.sum;
    if (performance.now() - this.factsAt > 700) { this.facts.clear(); this.factsAt = performance.now(); this.cardFor = null; }
    ctx.clearRect(0, 0, this.w, this.h);
    ctx.save(); ctx.translate(this.w / 2 + this.tx, this.h / 2 + this.ty); ctx.scale(k, k);
    const hv = this.hover, near = hv ? this.adj.get(hv.id) : null;
    const lit = (n) => !hv || n === hv || near.has(n.id) || n.id === this.o.focus;
    const ek = 1 - sum;
    if (sum > 0) this.drawRegions(now);
    if (ek > 0.02) {
      for (const e of this.edges) {
        const on = hv && (e.s === hv || e.t === hv);
        ctx.globalAlpha = (hv ? (on ? 0.95 : 0.08) : 0.45) * ek;
        ctx.strokeStyle = e.kind === "rework" ? this.bad : on ? this.accent : this.line;
        ctx.lineWidth = (e.kind === "rework" ? 1.6 : on ? 1.4 : 1) / Math.sqrt(k);
        ctx.setLineDash(e.kind === "rework" ? [5 / k, 4 / k] : []);
        ctx.beginPath();
        if (e.s === e.t) { ctx.arc(e.s.px, e.s.py - 14, 10, 0, Math.PI * 2); }
        else { ctx.moveTo(e.s.px, e.s.py); ctx.lineTo(e.t.px, e.t.py); }
        ctx.stroke();
        if (!this.o.small && (e.kind === "pass" || e.kind === "rework") && e.s !== e.t) arrow(ctx, { x: e.s.px, y: e.s.py }, { x: e.t.px, y: e.t.py }, this.radius(e.t), k);
      }
      ctx.setLineDash([]);
      this.edges.forEach((e, i) => { if (e.busy) this.beam(e.s, e.t, this.run, i, (hv && e.s !== hv && e.t !== hv ? 0.35 : 1) * ek, now); });
      this.flights = this.flights.filter((f) => performance.now() - f.t0 < 1800);
      if (now) for (const f of this.flights) this.comet(f.a.px, f.a.py, f.b.px, f.b.py, (now - f.t0) / 1300, f.back ? this.bad : this.flare, 5);
    }
    const beat = now ? 0.5 + 0.5 * Math.sin(now / 420) : 0.6;
    for (const n of this.nodes) {
      const c = this.col[n.group] || this.muted, r = this.radius(n) * (1 - 0.55 * sum), dim = lit(n) ? 1 : 0.18, x = n.px, y = n.py;
      const pop = now && n.born ? Math.max(0, 1 - (now - n.born) / 1200) : 0;
      if (n.group !== "ghost") this.glow(x, y, r * (3.2 + (n.busy ? 1.3 + 0.7 * beat : 0) + 3 * pop), c, (n.busy ? 0.8 + 0.2 * beat : n === hv ? 0.85 : 0.45) * (lit(n) ? 1 : 0.14) * (1 - 0.5 * sum));
      if (n.busy && now && sum < 0.5) for (const o of [0, 0.5]) { // rings travel out from a node at work
        const t = (now / 2600 + o) % 1;
        ctx.globalAlpha = (1 - t) * 0.6 * dim; ctx.strokeStyle = c; ctx.lineWidth = 1.5 / k; ctx.beginPath(); ctx.arc(x, y, r + t * 26 / k, 0, Math.PI * 2); ctx.stroke();
      }
      ctx.globalAlpha = dim; ctx.fillStyle = c;
      ctx.beginPath(); ctx.arc(x, y, r, 0, Math.PI * 2); ctx.fill();
      if (n.busy) { ctx.globalAlpha = 0.85 * dim; ctx.fillStyle = this.ink; ctx.beginPath(); ctx.arc(x, y, r * 0.38, 0, Math.PI * 2); ctx.fill(); }
      if (n.group === "ghost") { ctx.strokeStyle = this.muted; ctx.lineWidth = 1 / k; ctx.stroke(); }
      if (n.meta === "waiting" && sum < 0.5) { ctx.globalAlpha = dim; ctx.strokeStyle = this.wait; ctx.lineWidth = 2 / k; ctx.beginPath(); ctx.arc(x, y, r + 4 / k, 0, Math.PI * 2); ctx.stroke(); }
      if (n === hv || n.id === this.o.focus) { ctx.globalAlpha = 1; ctx.strokeStyle = n === hv ? this.ink : this.accent; ctx.lineWidth = 2 / k; ctx.beginPath(); ctx.arc(x, y, r, 0, Math.PI * 2); ctx.stroke(); }
    }
    ctx.restore();
    this.drawWords(lit, near); this.drawCard();
    ctx.globalAlpha = 1;
    const l = this.level(); if (l !== this.shown) { this.shown = l; if (this.o.onLevel) this.o.onLevel(l); }
  }
  screen(x, y) { return [this.w / 2 + this.tx + x * this.k, this.h / 2 + this.ty + y * this.k]; }
  // drawWords writes labels, and the cards of a close zoom, in screen pixels.
  // Boxes are placed in order of importance and never overlap.
  drawWords(lit, near) {
    const ctx = this.ctx, k = this.k, hv = this.hover, taken = [], ek = 1 - ramp(this.sum, 0, 0.6);
    if (ek <= 0.02) return;
    const free = (b) => !taken.some((t) => b[0] < t[2] && b[2] > t[0] && b[1] < t[3] && b[3] > t[1]);
    const showAll = k >= this.f.labels, rank = (n) => (n === hv ? 1e6 : 0) + (n.busy ? 1e5 : 0) + (n.meta === "waiting" ? 1e4 : 0) + (n.group === "stage" ? 1e3 : 0) + n.deg;
    const seen = [];
    for (const n of this.nodes) { const [x, y] = this.screen(n.px, n.py); if (x > -120 && x < this.w + 120 && y > -90 && y < this.h + 40) seen.push([n, x, y, this.radius(n) * k]); }
    seen.sort((a, b) => rank(b[0]) - rank(a[0]));
    if (this.det > 0.02) for (const [, x, y, r] of seen) taken.push([x - r, y - r, x + r, y + r]);
    ctx.textBaseline = "top";
    let cards = 0;
    for (const [n, x, y, r] of seen) {
      if (n === hv && this.o.card) continue; // its card carries the name
      const top = y + r + 5;
      if (this.det > 0.02 && n !== hv && cards < 40) {
        const f = this.factsOf(n), rows = f.rows.filter(([l]) => l !== "Path" || n.group === "file").slice(0, 3), sn = ["note", "visit", "catalog", "item", "stage", "agent"].includes(n.group) && n.path ? snippet(n) : "";
        const lines = sn && rows.length < 3 ? this.wrap(sn, 178, 3) : [];
        const w = 200, hh = 30 + (f.state ? 16 : 0) + rows.length * 16 + (lines.length ? lines.length * 15 + 4 : 0) + 6, b = [x - w / 2, top, x + w / 2, top + hh];
        if (free(b)) { cards++; taken.push(b); this.wordCard(n, f, rows, lines, b, this.det * (lit(n) ? 1 : 0.2)); if (this.det > 0.98) continue; }
      }
      const big = n.deg >= 6 || n.group === "stage" || n.busy;
      if (!(n === hv || (hv && near.has(n.id)) || showAll || (big && k > this.f.labels * 0.55) || n.id === this.o.focus)) continue;
      ctx.font = `${n === hv ? 600 : 400} ${n === hv ? 13 : 12}px ${FONT}`; ctx.textAlign = "center";
      const text = trunc(n.label, 32), w = ctx.measureText(text).width / 2 + 3, b = [x - w, top, x + w, top + 14];
      if (!this.o.small && n !== hv && !free(b)) continue;
      if (!this.o.small) taken.push(b);
      ctx.globalAlpha = (lit(n) ? (n === hv || n.busy ? 1 : 0.85) : 0.15) * ek; ctx.fillStyle = this.ink;
      ctx.fillText(text, x, top);
    }
  }
  wrap(text, w, max) {
    const ctx = this.ctx, out = []; let l = "";
    ctx.font = `400 11.5px ${FONT}`;
    for (const word of text.split(/\s+/)) {
      if (l && ctx.measureText(l + " " + word).width > w) { out.push(l); l = word; if (out.length === max) { out[max - 1] = out[max - 1].replace(/[.,;:]?$/, "…"); return out; } } else l = l ? l + " " + word : word;
    }
    if (l) out.push(l);
    return out;
  }
  clip(text, w) { const ctx = this.ctx; if (ctx.measureText(text).width <= w) return text; while (text.length > 1 && ctx.measureText(text + "…").width > w) text = text.slice(0, -1); return text + "…"; }
  wordCard(n, f, rows, lines, b, a) {
    const ctx = this.ctx, c = n.busy ? this.run : n.meta === "waiting" ? this.wait : this.line, x = b[0] + 11, w = b[2] - b[0] - 22;
    ctx.globalAlpha = 0.93 * a; ctx.fillStyle = this.panel; ctx.beginPath(); ctx.roundRect(b[0], b[1], b[2] - b[0], b[3] - b[1], 9); ctx.fill();
    ctx.globalAlpha = a; ctx.strokeStyle = c; ctx.lineWidth = 1; ctx.stroke();
    ctx.textAlign = "left"; ctx.fillStyle = this.ink; ctx.font = `600 12.5px ${FONT}`; ctx.fillText(this.clip(f.title, w), x, b[1] + 9);
    let y = b[1] + 27; ctx.font = `400 11.5px ${FONT}`;
    if (f.state) { ctx.fillStyle = { running: this.run, waiting: this.wait, failed: this.bad }[f.dot] || this.ink2; ctx.fillText(this.clip(f.state, w), x, y); y += 16; }
    for (const [label, v] of rows) { ctx.fillStyle = this.muted; ctx.fillText(label, x, y); const lw = ctx.measureText(label).width + 8; ctx.fillStyle = this.ink2; ctx.fillText(this.clip(v, w - lw), x + lw, y); y += 16; }
    y += 3; ctx.fillStyle = this.ink2; for (const l of lines) { ctx.fillText(l, x, y); y += 15; }
  }
  drawRegions(now) {
    const ctx = this.ctx, k = this.k, a = ramp(this.sum, 0.35, 1), of = new Map();
    for (const r of this.regions) for (const n of r.nodes) of.set(n.id, r);
    const links = new Map();
    for (const e of this.edges) {
      const p = of.get(e.s.id), q = of.get(e.t.id);
      if (!p || !q || p === q) continue;
      const key = p.key < q.key ? p.key + "\n" + q.key : q.key + "\n" + p.key, l = links.get(key) || { p, q, n: 0, busy: false };
      l.n++; l.busy = l.busy || e.busy; links.set(key, l);
    }
    let i = 0;
    for (const { p, q, n, busy } of links.values()) {
      ctx.globalAlpha = 0.55 * a; ctx.strokeStyle = this.line; ctx.lineWidth = Math.min(7, 1 + Math.log2(n)) / k; ctx.beginPath(); ctx.moveTo(p.x, p.y); ctx.lineTo(q.x, q.y); ctx.stroke();
      if (busy) this.beam({ px: p.x, py: p.y }, { px: q.x, py: q.y }, this.run, i, a, now);
      i++;
    }
    for (const r of this.regions) {
      const c = this.css(r.color), hot = r === this.region, busy = r.nodes.some((n) => n.busy), R = (hot ? 52 : 46) / k;
      ctx.globalAlpha = a; ctx.fillStyle = this.bg; ctx.beginPath(); ctx.arc(r.x, r.y, R, 0, Math.PI * 2); ctx.fill();
      this.glow(r.x, r.y, R * (busy ? 2.2 + (now ? 0.25 * Math.sin(now / 420) : 0) : 1.8), c, (busy ? 0.6 : 0.3) * a);
      ctx.globalAlpha = (hot ? 1 : 0.6) * a; ctx.strokeStyle = c; ctx.lineWidth = (hot ? 2 : 1.3) / k; ctx.beginPath(); ctx.arc(r.x, r.y, R, 0, Math.PI * 2); ctx.stroke();
      const px = 1 / k, words = regionLines(r, this), y0 = r.y + R + 5 * px;
      ctx.font = `400 ${12 * px}px ${FONT}`;
      const half = Math.max(...words.map((t) => ctx.measureText(t).width), 90 * px) / 2 + 9 * px;
      ctx.globalAlpha = 0.86 * a; ctx.fillStyle = this.bg; ctx.beginPath(); ctx.roundRect(r.x - half, y0, half * 2, (28 + words.length * 16) * px, 8 * px); ctx.fill();
      ctx.textAlign = "center"; ctx.textBaseline = "top"; ctx.globalAlpha = a;
      ctx.fillStyle = this.ink; ctx.font = `620 ${15 * px}px ${FONT}`; ctx.fillText(trunc(r.label, 26), r.x, r.y + R + 9 * px);
      ctx.fillStyle = this.ink2; ctx.font = `400 ${12 * px}px ${FONT}`; words.forEach((t, j) => ctx.fillText(t, r.x, r.y + R + (30 + j * 16) * px));
    }
  }
  // drawCard keeps the open card beside the node under the pointer.
  drawCard() {
    const el = this.o.card, n = this.hover;
    if (!el || !n) return;
    if (this.cardFor !== n) {
      const f = this.factsOf(n), sn = n.path ? snippet(n) : "";
      el.replaceChildren(...[h("div", { class: "gk" }, h("span", { class: "gdot g-" + n.group }), f.kind, f.state ? h("span", { class: "gs " + f.dot }, f.state) : null), h("div", { class: "gt" }, f.title),
        f.rows.length ? h("dl", {}, f.rows.map(([a, b]) => [h("dt", {}, a), h("dd", {}, b)])) : null, sn ? h("p", {}, sn) : null, f.live ? h("div", { class: "tick" }, "› " + f.live) : null].filter(Boolean));
      this.cardFor = n;
      if (sn === "" && n.path) setTimeout(() => { if (this.hover === n) this.cardFor = null; }, 250);
    }
    el.hidden = false;
    const [x, y] = this.screen(n.px, n.py), r = this.radius(n) * this.k + 14, w = el.offsetWidth, hh = el.offsetHeight;
    const edge = this.room().right, right = x + r + w < edge - 10, left = x - r - w > 10;
    const cx = right ? x + r : left ? x - r - w : Math.max(10, Math.min(edge - w - 10, x - w / 2)), cy = right || left ? y - hh / 2 : y + r + hh < this.h ? y + r : y - r - hh;
    el.style.transform = `translate(${Math.round(cx)}px, ${Math.round(Math.max(10, Math.min(this.h - hh - 10, cy)))}px) scale(${(0.7 + 0.3 * n.grow).toFixed(3)})`;
    el.style.transformOrigin = right ? "left center" : left ? "right center" : "center top"; el.style.opacity = Math.min(1, n.grow * 1.3).toFixed(2);
  }
}
function arrow(ctx, s, t, r, k) {
  const a = Math.atan2(t.y - s.y, t.x - s.x), x = t.x - Math.cos(a) * (r + 2), y = t.y - Math.sin(a) * (r + 2), L = 7 / Math.sqrt(k);
  ctx.beginPath(); ctx.moveTo(x, y); ctx.lineTo(x - L * Math.cos(a - 0.4), y - L * Math.sin(a - 0.4)); ctx.lineTo(x - L * Math.cos(a + 0.4), y - L * Math.sin(a + 0.4)); ctx.closePath();
  ctx.fillStyle = ctx.strokeStyle; ctx.fill();
}
// quad builds a Barnes-Hut quadtree of the nodes.
function quad(ns) {
  let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
  for (const n of ns) { x0 = Math.min(x0, n.x); y0 = Math.min(y0, n.y); x1 = Math.max(x1, n.x); y1 = Math.max(y1, n.y); }
  const size = Math.max(x1 - x0, y1 - y0, 1);
  const root = { x: x0, y: y0, s: size, m: 0, cx: 0, cy: 0, kids: null, n: null };
  const insert = (q, n, depth) => {
    if (!q.kids && !q.n && q.m === 0) { q.n = n; q.m = 1; q.cx = n.x; q.cy = n.y; return; }
    if (!q.kids) {
      q.kids = [null, null, null, null];
      const old = q.n; q.n = null;
      if (old && depth < 24) put(q, old, depth);
    }
    q.cx = (q.cx * q.m + n.x) / (q.m + 1); q.cy = (q.cy * q.m + n.y) / (q.m + 1); q.m++;
    if (depth < 24) put(q, n, depth);
  };
  const put = (q, n, depth) => {
    const h2 = q.s / 2, i = (n.x >= q.x + h2 ? 1 : 0) + (n.y >= q.y + h2 ? 2 : 0);
    if (!q.kids[i]) q.kids[i] = { x: q.x + (i & 1 ? h2 : 0), y: q.y + (i & 2 ? h2 : 0), s: h2, m: 0, cx: 0, cy: 0, kids: null, n: null };
    insert(q.kids[i], n, depth + 1);
  };
  for (const n of ns) insert(root, n, 0);
  return root;
}
function repel(q, n, strength) {
  if (!q || q.m === 0 || q.n === n) return;
  const dx = q.cx - n.x, dy = q.cy - n.y, d2 = dx * dx + dy * dy + 0.01;
  if (!q.kids || q.s * q.s / d2 < 0.81) {
    const f = strength * q.m / d2;
    n.vx -= dx * f; n.vy -= dy * f;
    return;
  }
  for (const k of q.kids) repel(k, n, strength);
}
