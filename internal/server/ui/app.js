// relay control panel. No framework and no build step: the Go binary embeds
// this file. Item, document and diff text is only ever inserted as text.
"use strict";

const seen = new Set(); // feed lines already drawn once, so only new ones animate
const fresh = (key) => { if (seen.has(key)) return ""; seen.add(key); return " new"; };
const S = {
  state: null, view: "line", err: "",
  open: null, tab: "timeline", item: null,       // the item drawer
  feed: [], last: {},                            // live activity across items; latest line per item
  hw: null, draft: null,
  cons: [], con: null, conData: null,            // console sessions
};

// ---------- helpers ----------
const SVGNS = "http://www.w3.org/2000/svg";
function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "value") el.value = v;
    else if (k === "style") el.style.cssText = v; // CSSOM: allowed by the CSP, a style attribute is not
    else el.setAttribute(k, v === true ? "" : v);
  }
  return add(el, ...kids);
}
function add(el, ...kids) {
  for (const c of kids.flat(3)) if (c != null && c !== false) el.append(c.nodeType ? c : document.createTextNode(String(c)));
  return el;
}
function s(tag, attrs, ...kids) {
  const el = document.createElementNS(SVGNS, tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null) continue;
    if (k === "style") el.style.cssText = v; else el.setAttribute(k, v);
  }
  for (const c of kids.flat()) if (c != null) el.append(c.nodeType ? c : document.createTextNode(String(c)));
  return el;
}
// icon draws one of the fixed icons below; the paths are constants.
const ICONS = {
  line: "M3 6h18M3 12h18M3 18h18M7 4v4M13 10v4M17 16v4",
  console: "M4 5h16v14H4zM7 9l3 3-3 3M12 15h5",
  blueprint: "M4 6h5v5H4zM15 6h5v5h-5zM9.5 17h5v5h-5zM6.5 11v3h11v-3M12 14v3",
  models: "M12 3l8 4.5v9L12 21l-8-4.5v-9zM12 12l8-4.5M12 12v9M12 12L4 7.5",
  stats: "M4 20V10M10 20V4M16 20v-7M22 20H2",
  files: "M4 4h6l2 2h8v14H4zM4 9h16",
  graph: "M6 6m-2.5 0a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0-5 0M18 8m-2.5 0a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0-5 0M10 18m-2.5 0a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0-5 0M8.3 7l7.3.8M7 8.3l2.2 7.4M16.4 10l-4.6 6",
  search: "M11 11m-7 0a7 7 0 1 0 14 0a7 7 0 1 0-14 0M21 21l-5-5",
  tag: "M3 12V4h8l10 10-8 8zM7.5 7.5h.01", star: "M12 3l2.8 5.7 6.2.9-4.5 4.4 1 6.2L12 17.3 6.5 20.2l1-6.2L3 9.6l6.2-.9z",
  panel: "M4 4h16v16H4zM9 4v16", panelr: "M4 4h16v16H4zM15 4v16",
  skills: "M4 5.5A2.500 2.500 0 0 1 6.500 3H20v15H6.500A2.500 2.500 0 0 0 4 20.500zM4 20.500A1.500 1.500 0 0 0 5.500 22H20M9 7.500h7M9 11.500h5",
  workflows: "M12 12m-9 0a9 9 0 1 0 18 0a9 9 0 1 0-18 0M8.500 12.200l2.500 2.500 4.800-5.200",
  repo: "M6 5m-2.500 0a2.500 2.500 0 1 0 5 0a2.500 2.500 0 1 0-5 0M6 19m-2.500 0a2.500 2.500 0 1 0 5 0a2.500 2.500 0 1 0-5 0M18 8m-2.500 0a2.500 2.500 0 1 0 5 0a2.500 2.500 0 1 0-5 0M6 7.500v9M18 10.500c0 4-6 3-11 6.500",
  theme: "M12 3a9 9 0 1 0 0 18a9 9 0 1 0 0-18M12 3a13 13 0 0 1 0 18",
  plus: "M12 5v14M5 12h14", x: "M6 6l12 12M18 6L6 18", copy: "M8 8h11v11H8zM5 16V5h11",
};
function icon(name, size) {
  return s("svg", { viewBox: "0 0 24 24", width: size || 20, height: size || 20, fill: "none", stroke: "currentColor", "stroke-width": "1.8", "stroke-linecap": "round", "stroke-linejoin": "round" }, s("path", { d: ICONS[name] }));
}
const $ = (q) => document.querySelector(q);
const token = () => sessionStorage.getItem("relay-token") || "";
async function api(method, path, body) {
  const opt = { method, headers: {} };
  if (token()) opt.headers.Authorization = "Bearer " + token();
  if (method !== "GET") opt.headers["Content-Type"] = "application/json";
  if (body !== undefined) opt.body = JSON.stringify(body);
  const r = await fetch(path, opt);
  if (r.status === 401) { askToken(); throw new Error("a token is required"); }
  const data = (r.headers.get("Content-Type") || "").includes("json") ? await r.json() : await r.text();
  if (!r.ok) throw new Error((data && data.error) || r.statusText);
  return data;
}
function toast(msg, err) {
  const t = $("#toast");
  t.textContent = msg; t.className = "toast" + (err ? " err" : ""); t.hidden = false;
  clearTimeout(toast.t); toast.t = setTimeout(() => (t.hidden = true), err ? 6000 : 2400);
}
async function act(fn, ok) {
  try { const r = await fn(); if (ok) toast(ok); await refresh(); return r; } catch (e) { toast(e.message, true); }
}
const money = (v) => (v ? "$" + v.toFixed(v < 1 ? 3 : 2) : "$0");
function dur(ns) {
  const t = Math.max(0, Math.round(ns / 1e9));
  if (t < 60) return t + "s";
  if (t < 3600) return Math.floor(t / 60) + "m " + (t % 60) + "s";
  return Math.floor(t / 3600) + "h " + Math.floor((t % 3600) / 60) + "m";
}
const zero = (t) => !t || t.startsWith("0001");
const since = (t) => dur((Date.now() - new Date(t)) * 1e6);
const stepDur = (st) => dur(((zero(st.ended) ? new Date() : new Date(st.ended)) - new Date(st.started)) * 1e6);
const pct = (x) => Math.round(x * 100) + "%";
const clock = (t) => new Date(t).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
const trunc = (x, n) => { x = x || ""; return x.length > n ? x.slice(0, n - 1) + "…" : x; };
const active = (i) => ["queued", "running", "waiting"].includes(i.status);
const base = (r) => (r || "").replace("-retried", "");

// ---------- data ----------
async function refresh() {
  try { S.state = await api("GET", "/api/state"); S.err = ""; } catch (e) { S.err = e.message; }
  render();
}
let pending = null;
function later(fn, ms) { clearTimeout(later[fn.name]); later[fn.name] = setTimeout(fn, ms || 150); }

async function stream() {
  for (;;) {
    try {
      const r = await fetch("/api/events", { headers: token() ? { Authorization: "Bearer " + token() } : {} });
      if (!r.ok) throw new Error(r.statusText);
      const rd = r.body.getReader(); const dec = new TextDecoder(); let buf = "";
      for (;;) {
        const { value, done } = await rd.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        let i;
        while ((i = buf.indexOf("\n\n")) >= 0) {
          const chunk = buf.slice(0, i); buf = buf.slice(i + 2);
          if (chunk.startsWith("data:")) onEvent(JSON.parse(chunk.slice(5)));
        }
      }
    } catch (_) { /* reconnect */ }
    await new Promise((r) => setTimeout(r, 2000));
  }
}

function onEvent(e) {
  if (e.kind === "activity") {
    const a = { time: e.time, item: e.item, stage: e.stage, text: e.detail, err: /^(fail|error)|!!|FAIL/.test(e.detail || "") };
    S.last[e.item] = a;
    S.feed.unshift(a); S.feed.length = Math.min(S.feed.length, 120);
    if (S.view === "line") later(function liveLine() { if (S.view === "line") paint(); }, 200);
    if (S.open === e.item && S.tab === "live") later(function liveItem() { loadItem(S.open, true); }, 300);
    return;
  }
  if (e.kind === "console") {
    later(function cons() { loadConsoles(); if (S.con === e.item) loadConsole(e.item); }, 120);
    return;
  }
  if (["stage", "status", "created", "lesson"].includes(e.kind)) { delete X.files.vault; delete X.notes.vault; if (X.graph.kind === "line" || X.graph.root === "vault") X.graph.stale = true; }
  later(function ref() { refresh(); if (S.open) loadItem(S.open, true); }, 150);
}

// ---------- shell ----------
// The rail in three groups: do the work, look at it, set the line up.
const NAV = [
  [["line", "Line"], ["console", "Console"], ["repo", "Repo"]],
  [["files", "Files"], ["graph", "Graph"], ["stats", "Stats"]],
  [["blueprint", "Blueprint"], ["workflows", "Workflows"], ["skills", "Skills"], ["models", "Models"]],
];
const VIEWS = NAV.flat();
function go(v) {
  if (S.view === "graph" && v !== "graph" && X.graph.view) { saveGraph(); X.graph.view.stop(); X.graph.view = null; }
  if (v !== "files" && X.local) { X.local.stop(); X.local = null; }
  S.view = v; if (v !== "blueprint") { S.draft = null; S.edit = null; } if (v === "console") loadConsoles();
  if (v === "stats") loadLessons();
  if (v === "skills") loadSkills();
  if (v === "repo") loadRepo();
  if (v === "workflows") loadWorkflows();
  $("#view").dataset.view = ""; render();
}

function renderShell() {
  const st = S.state;
  const waiting = st ? st.items.filter((i) => i.status === "waiting").length : 0;
  $("#nav").replaceChildren(...NAV.flatMap((group) => group.map(([id, label], i) => h("button", { class: "navbtn" + (S.view === id ? " on" : "") + (i ? "" : " first"), onclick: () => go(id), title: label },
    icon(id), label, id === "line" && waiting ? h("span", { class: "badge" }, waiting) : null))));
  add($("#nav"), h("button", { class: "navbtn cmdk", onclick: () => palette("commands"), title: "Command palette (⌘K)" }, icon("search"), "⌘K"));
  add($("#nav"), h("button", { class: "navbtn", onclick: () => palette("themes"), title: "Change the theme" }, icon("theme"), "Theme"));
  const lamp = $("#lamp");
  if (!st) { lamp.replaceChildren(h("div", { class: "bulb" }), S.err ? "offline" : "…"); return; }
  const running = st.items.filter((i) => i.status === "running").length;
  lamp.className = "lamp" + (st.stopped ? " stopped" : running ? "" : " idle");
  lamp.title = st.stopped ? "Line stopped: click to start" : "Line running: click to stop";
  lamp.replaceChildren(h("div", { class: "bulb" }), st.stopped ? "stopped" : running ? running + " at work" : "idle");
  lamp.onclick = () => act(() => api("POST", st.stopped ? "/api/line/start" : "/api/line/stop"), st.stopped ? "Line started" : "Line stopped");
  const andon = $("#andon");
  andon.hidden = !st.stopped;
  andon.replaceChildren(h("strong", {}, "Line stopped."), h("span", {}, st.why || ""), h("button", { onclick: () => act(() => api("POST", "/api/line/start"), "Line started") }, "Start the line"));
}

function bar(title, sub, ...actions) {
  $("#bar").replaceChildren();
  add($("#bar"), h("div", {}, h("h1", {}, title), sub ? h("div", { class: "sub" }, sub) : null), h("div", { class: "grow" }), actions);
}

function render() {
  renderShell();
  const v = $("#view");
  if (!S.state) { bar("relay"); v.replaceChildren(h("p", { class: "muted" }, S.err ? "Cannot reach relay: " + S.err : "Loading…")); return; }
  if (S.view === "blueprint" && v.dataset.view === "blueprint" && S.draft) { lightFlow(); return; } // keep a form being typed
  if (S.view === "graph" && v.dataset.view === "graph" && X.graph.data) { liveGraph(); return; }
  if ((S.view === "graph" || S.view === "files") && v.dataset.view === S.view) return; // these refresh on their own
  if (["skills", "repo", "workflows"].includes(S.view) && v.dataset.view === S.view) return; // these load their own data
  if (S.view === "models" && v.dataset.view === "models" && v.contains(document.activeElement) && document.activeElement.tagName !== "BUTTON") return;
  if (S.view === "console" && v.dataset.view === "console" && v.contains(document.activeElement) && document.activeElement.tagName === "TEXTAREA") { paintConsoleRight(); return; }
  paint();
}
// moreBelow shows a fade and an arrow while a page continues past the window,
// so a long page never looks cut off.
function moreBelow() {
  const v = $("#view");
  $(".main").classList.toggle("more", v.scrollHeight - v.clientHeight - v.scrollTop > 24);
}
function paint() {
  const v = $("#view");
  v.dataset.view = S.view;
  const views = { line: viewLine, console: viewConsole, files: viewFiles, graph: viewGraph, blueprint: viewBlueprint, models: viewModels, skills: viewSkills, repo: viewRepo, workflows: viewWorkflows, stats: viewStats };
  // A redraw must not move what someone is reading: keep the page's place,
  // the board's, and the activity list's (unless it is at the newest line).
  const keep = v.scrollTop, inner = [".board", ".feed ol"], at = inner.map((q) => { const el = v.querySelector(q); return el && [el.scrollLeft, el.scrollTop, el.scrollHeight]; });
  v.replaceChildren(views[S.view]());
  v.scrollTop = keep;
  inner.forEach((q, i) => {
    const el = at[i] && v.querySelector(q);
    if (el) { el.scrollLeft = at[i][0]; if (at[i][1] > 4) el.scrollTop = at[i][1] + el.scrollHeight - at[i][2]; }
  });
  moreBelow();
}

// ---------- line ----------
function who(stage) {
  if ((stage.panel || []).length) return "panel: " + stage.panel.join(", ") + " (" + (stage.quorum || "all") + ")";
  const list = [stage.agent, ...(stage.cascade || [])].filter(Boolean);
  if (stage.kind === "relay" && !list.length) return "roles.worker";
  if (stage.kind === "gate") return "$ " + stage.run;
  if (stage.kind === "human") return "you";
  if (stage.kind === "publish") return stage.merge ? "CI, then merge" : "CI, then you merge";
  return list.join(" → ");
}

function viewLine() {
  const st = S.state, bp = st.factory, stats = st.stats;
  const waiting = st.items.filter((i) => i.status === "waiting");
  const running = st.items.filter((i) => i.status === "running");
  const today = st.items.filter((i) => i.status === "done" && new Date(i.updated).toDateString() === new Date().toDateString());
  bar("Line", `${bp.stages.length} stations · ${st.config_path}`,
    h("span", { class: "muted", style: "font-size:12px" }, h("kbd", {}, "N"), " new item"),
    h("button", { class: "primary", onclick: newItem }, "New work item"));
  const kpi = (v, l, c, alert) => h("div", { class: "panel kpi" + (alert ? " alert" : ""), style: `--c: var(${c})` }, h("div", { class: "v" }, v), h("div", { class: "l" }, l));
  // The page is redrawn every second while agents work. Starting every
  // animation this far in keeps them running instead of restarting.
  const wrap = h("div", { class: "linepage", style: `--sync: -${(performance.now() / 1000 % 24).toFixed(2)}s` },
    h("div", { class: "kpis" },
      kpi(running.length, "at work now", "--run"),
      kpi(waiting.length, "waiting for you", "--wait", waiting.length > 0),
      kpi(st.items.filter((i) => i.status === "queued").length, "queued", "--muted"),
      kpi(today.length, "shipped today", "--ok"),
      kpi(stats.done ? pct(stats.first_pass_rate) : "–", "done with no rework", "--accent"),
      kpi(money(stats.total_cost_usd), "metered spend", "--gate")));
  if (waiting.length) add(wrap, h("div", { class: "inbox" }, h("strong", {}, `${waiting.length === 1 ? "1 item needs" : waiting.length + " items need"} your decision`),
    waiting.map((i) => h("span", { class: "chip", onclick: () => openItem(i.id) }, h("span", { class: "dot waiting" }), `${trunc(i.title, 40)} · ${i.stage}`))));
  if (!st.items.length) {
    add(wrap, h("div", { class: "panel section" }, h("h2", {}, "The line is ready"),
      h("p", { class: "muted" }, `Add a work item and it walks through ${bp.stages.length} stations: ${bp.stages.map((x) => x.name).join(" → ")}. Shape the stations on Blueprint, pick models on Models, or try one agent on the Console.`),
      h("button", { class: "primary", onclick: newItem }, "New work item")));
  }
  const board = h("div", { class: "board" });
  const byStage = Object.fromEntries(stats.stages.map((x) => [x.stage, x]));
  for (const stage of bp.stages) {
    const items = st.items.filter((i) => i.stage === stage.name && active(i));
    const busy = items.filter((i) => i.status === "running").length;
    const wip = stage.wip || bp.wip || 2;
    const ss = byStage[stage.name] || {};
    add(board, h("section", { class: "col" + (items.length ? "" : " idle") + (busy ? " busy" : "") + landed(stage.name, items) },
      h("div", { class: "colhead" },
        h("div", { class: "name" }, h("span", {}, stage.name), h("span", { class: "tag k-" + stage.kind }, KIND_NAME[stage.kind])),
        h("div", { class: "who", title: who(stage) }, who(stage)),
        stage.kind === "human" ? null : h("div", { class: "meter" + (busy >= wip ? " full" : ""), title: `${busy} of ${wip} slots in use` }, Array.from({ length: wip }, (_, k) => h("i", { class: k < busy ? "on" : "" }))),
        ss.visits ? h("div", { class: "colstats" }, h("span", {}, `pass ${pct(ss.pass_rate)}`), h("span", {}, `${dur(ss.avg_ns)} avg`), ss.sent_back ? h("span", { class: "rework" }, `↩ ${ss.sent_back}`) : null) : null),
      h("div", { class: "cards" }, items.length ? items.map(card) : h("div", { class: "empty" }, "clear"))));
  }
  const done = st.items.filter((i) => i.status === "done");
  const stopped = st.items.filter((i) => ["failed", "canceled"].includes(i.status));
  add(board, h("section", { class: "col end" },
    h("div", { class: "colhead" }, h("div", { class: "name" }, "Finished",
      h("span", { class: "chips" }, h("span", { class: "tag", style: "color: var(--ok)" }, done.length + " shipped"), stopped.length ? h("span", { class: "tag", style: "color: var(--bad)" }, stopped.length + " stopped") : null))),
    h("div", { class: "cards" }, done.length || stopped.length ? [...stopped, ...done].slice(0, 50).map(card) : h("div", { class: "empty" }, "nothing yet"))));
  add(wrap, h("div", { class: "floor" }, board, feedPanel()));
  return wrap;
}

function feedPanel() {
  const titles = Object.fromEntries((S.state.items || []).map((i) => [i.id, i.title]));
  return h("div", { class: "panel feed" },
    h("div", { class: "fh" }, h("h3", {}, "Floor activity"), h("span", { class: "live" }, h("span", { class: "dot done" }), "live")),
    S.feed.length ? h("ol", {}, S.feed.slice(0, 80).map((a) => h("li", { class: (a.err ? "err" : "") + fresh("f" + a.time + a.item + a.text), onclick: () => openItem(a.item, "live") },
      h("div", { class: "w" }, h("span", {}, clock(a.time)), h("span", {}, "·"), h("span", {}, trunc(titles[a.item] || a.item, 26)), a.stage ? h("span", {}, "· " + a.stage) : null),
      h("div", { class: "x" }, a.text))))
      : h("div", { class: "empty", style: "margin: 14px" }, "Tool calls, gates and merges from every station show up here as they happen."));
}

function pips(it) {
  const names = S.state.factory.stages.map((x) => x.name);
  const at = names.indexOf(it.stage);
  return h("div", { class: "pips" }, names.map((_, k) => {
    let c = "";
    if (it.status === "done" || k < at) c = "done";
    else if (k === at) c = it.status === "running" ? "now" : it.status === "waiting" ? "wait" : ["failed", "canceled"].includes(it.status) ? "bad" : "";
    return h("i", { class: c });
  }));
}

// landed marks a station for a moment after an item arrives, so the handoff
// shows on the line.
const lands = { at: null, when: {} };
function landed(stage, items) {
  const t = performance.now(), first = !lands.at;
  if (first) lands.at = new Map(S.state.items.map((i) => [i.id, i.stage]));
  for (const i of items) if (lands.at.get(i.id) !== stage) { lands.at.set(i.id, stage); lands.when[stage] = t; }
  return t - (lands.when[stage] || -1e9) < 1600 ? " landed" : "";
}
function card(it) {
  const hist = it.history || []; // a queued item has none yet
  const reworks = hist.filter((x) => ["fail", "rejected"].includes(base(x.result))).length;
  const last = hist[hist.length - 1];
  const live = S.last[it.id];
  const c = h("div", { class: "card " + it.status, onclick: () => openItem(it.id) },
    h("div", { class: "t" }, it.title),
    h("div", { class: "m" },
      h("span", { class: "status" }, h("span", { class: "dot " + it.status }),
        it.status === "running" && last ? `${last.agent || "working"} · ${stepDur(last)}` : it.status === "waiting" ? "needs your decision" : it.status),
      reworks ? h("span", { class: "rework", title: "sent back for rework" }, `↩ ${reworks}`) : null,
      it.cost_usd ? h("span", {}, money(it.cost_usd)) : null,
      !active(it) ? h("span", {}, since(it.updated) + " ago") : null),
    it.status === "running" && live && live.stage === it.stage ? h("div", { class: "tick" + (live.err ? " err" : ""), title: live.text }, "› " + live.text) : null,
    it.status === "failed" ? h("div", { class: "m err" }, trunc(it.reason, 90)) : null,
    pips(it));
  if (it.status === "waiting") {
    add(c, h("div", { class: "acts" },
      h("button", { class: "small primary", onclick: (e) => { e.stopPropagation(); act(() => api("POST", `/api/items/${it.id}/approve`, {}), "Approved"); } }, "Approve"),
      h("button", { class: "small", onclick: (e) => { e.stopPropagation(); reject(it); } }, "Send back")));
  }
  return c;
}

function reject(it) {
  const note = h("textarea", { placeholder: "What has to change? This becomes the rework feedback." });
  modal("Send back: " + it.title, [h("div", { class: "row" }, note)], "Send back", async () => {
    await api("POST", `/api/items/${it.id}/reject`, { note: note.value }); toast("Sent back"); refresh();
  });
  note.focus();
}

function newItem() {
  const title = h("input", { placeholder: "Add rate limiting to the public API" });
  const desc = h("textarea", { placeholder: "What and why. Acceptance criteria help every station." });
  modal("New work item", [
    h("div", { class: "row" }, h("label", {}, "Title"), title),
    h("div", { class: "row" }, h("label", {}, "Description"), desc),
    h("p", { class: "hint" }, "It starts at the first station, from the repository's current commit. ⌘/Ctrl+Enter adds it.")],
    "Add to the line", async () => {
      if (!title.value.trim()) throw new Error("A title is required");
      await api("POST", "/api/items", { title: title.value, description: desc.value }); toast("Queued"); refresh();
    });
  title.focus();
}

function modal(title, body, okText, onOk) {
  const m = $("#modal"), err = h("div", { class: "err" });
  const close = () => { m.hidden = true; m.replaceChildren(); };
  const ok = async () => { try { await onOk(); close(); } catch (e) { err.textContent = e.message; } };
  m.replaceChildren(h("div", { class: "box" }, h("h2", {}, title), ...body, err,
    h("div", { class: "btns" }, h("button", { class: "ghost", onclick: close }, "Cancel"), h("button", { class: "primary", onclick: ok }, okText))));
  m.hidden = false;
  m.onclick = (e) => { if (e.target === m) close(); };
  m.onkeydown = (e) => { if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) ok(); };
}

// ---------- item drawer ----------
async function openItem(id, tab) { S.open = id; S.tab = tab || "timeline"; S.item = null; await loadItem(id); }
function closeDrawer() { S.open = null; S.item = null; $("#drawer").hidden = true; }
async function loadItem(id, quiet) {
  try {
    const it = await api("GET", "/api/items/" + encodeURIComponent(id));
    const extra = {};
    if (S.tab === "live") extra.activity = await api("GET", `/api/items/${encodeURIComponent(id)}/activity`);
    if (S.tab === "diff") extra.diff = (await api("GET", `/api/items/${encodeURIComponent(id)}/diff`)).diff;
    if (S.tab === "docs") {
      const latest = (it.history || []).filter((x) => x.artifact).slice(-1)[0];
      const name = (S.item && S.item.doc) || (latest && latest.artifact) || (it.files || []).slice(-1)[0];
      if (name) extra.doc = name, extra.docText = await api("GET", `/api/items/${encodeURIComponent(id)}/artifacts/${encodeURIComponent(name)}`);
    }
    if (S.open !== id) return;
    S.item = Object.assign({}, it, extra);
    drawItem();
  } catch (e) { if (!quiet) toast(e.message, true); }
}
async function showDoc(name) {
  S.item.doc = name;
  S.item.docText = await api("GET", `/api/items/${encodeURIComponent(S.item.id)}/artifacts/${encodeURIComponent(name)}`);
  drawItem();
}

function drawItem() {
  const it = S.item, d = $("#drawer");
  const acts = [];
  if (it.status === "waiting") acts.push(h("button", { class: "primary", onclick: () => act(() => api("POST", `/api/items/${it.id}/approve`, {}), "Approved") }, "Approve"), h("button", { onclick: () => reject(it) }, "Send back"));
  if (["failed", "canceled"].includes(it.status)) acts.push(h("button", { class: "primary", onclick: () => act(() => api("POST", `/api/items/${it.id}/retry`), "Back in the queue") }, "Retry"));
  if (active(it)) acts.push(h("button", { class: "danger", onclick: () => act(() => api("POST", `/api/items/${it.id}/cancel`), "Canceled") }, "Cancel"));
  if (it.change) acts.push(h("a", { class: "btn", href: it.change, target: "_blank", rel: "noreferrer" }, "Open the change ↗"));
  else if (it.branch && !active(it)) acts.push(h("button", { onclick: () => openChange(it) }, "Send to GitHub or GitLab"));
  const tab = (id, label, n) => h("button", { class: S.tab === id ? "on" : "", onclick: () => { S.tab = id; loadItem(it.id); } }, label, n ? h("span", { class: "n" }, n) : null);
  let body;
  if (S.tab === "timeline") body = timeline(it);
  else if (S.tab === "docs") body = docsView(it);
  else if (S.tab === "diff") body = it.diff ? diffView(it.diff) : h("div", { class: "empty" }, it.branch ? "No changes on " + it.branch : "No code yet: the build station has not run.");
  else body = liveView(it.activity || []);
  d.replaceChildren(
    h("div", { class: "dhead" },
      h("div", { class: "top" }, h("div", {}, h("h2", {}, it.title), h("span", { class: "status" }, h("span", { class: "dot " + it.status }), `${it.status} at ${it.stage}`)),
        h("button", { class: "ghost", onclick: closeDrawer, "aria-label": "Close" }, icon("x", 16))),
      it.reason ? h("p", { class: "err" }, it.reason) : null,
      pips(it),
      h("div", { class: "kv" },
        h("span", {}, "Item"), h("code", {}, it.id),
        h("span", {}, "Cost"), h("span", {}, money(it.cost_usd)),
        h("span", {}, "From"), h("code", {}, (it.base || "").slice(0, 12)),
        it.branch ? [h("span", {}, "Code on"), h("code", {}, it.branch)] : null,
        it.issue ? [h("span", {}, "Issue"), h("a", { class: "wl", href: it.issue.url, target: "_blank", rel: "noreferrer" }, "#" + it.issue.number + " ↗")] : null,
        it.description ? [h("span", {}, "Brief"), h("span", { style: "white-space: pre-wrap" }, it.description)] : null),
      h("div", { class: "chips", style: "margin-top: 10px" }, acts, h("button", { class: "ghost", title: "This item's notes in .relay/vault", onclick: () => { closeDrawer(); openFile("vault", `items/${it.id}/${it.id}.md`); } }, "Open in vault")),
      h("div", { class: "tabs" }, tab("timeline", "Timeline", (it.history || []).length), tab("docs", "Documents", (it.files || []).length), tab("diff", "Diff"), tab("live", "Live"))),
    h("div", { class: "dbody" }, body));
  d.hidden = false;
  if (S.tab === "live") { const t = d.querySelector(".term"); if (t) t.scrollTop = t.scrollHeight; }
}

function timeline(it) {
  if (!(it.history || []).length) return h("div", { class: "empty" }, "Waiting for its first station.");
  return h("ol", { class: "timeline" }, (it.history || []).slice().reverse().map((x) => h("li", { class: zero(x.ended) ? "open" : base(x.result) },
    h("div", { class: "s" }, x.stage, h("span", { class: "muted", style: "font-weight:400" }, "visit " + x.visit), x.harness ? h("span", { class: "tag k-agent" }, x.harness) : null),
    h("div", { class: "d" }, [zero(x.ended) ? (it.status === "waiting" ? "waiting for your decision" : "in progress") : x.result, x.agent, stepDur(x), x.cost_usd ? money(x.cost_usd) : null, x.tokens ? x.tokens.toLocaleString() + " tokens" : null].filter(Boolean).join(" · ")),
    x.summary ? h("div", { class: "sum" }, x.summary.replace(/^#+\s*/gm, "").replace(/\n{2,}/g, "\n")) : null,
    x.artifact ? h("button", { class: "small", style: "margin-top:6px", onclick: () => { S.tab = "docs"; S.item.doc = x.artifact; loadItem(it.id); } }, "Open " + x.artifact) : null)));
}

function docsView(it) {
  if (!(it.files || []).length) return h("div", { class: "empty" }, "No documents yet.");
  return h("div", {},
    h("div", { class: "chips", style: "margin-bottom: 14px" }, it.files.map((f) => h("span", { class: "chip" + (f === it.doc ? " on" : ""), onclick: () => showDoc(f) }, f))),
    it.docText != null ? markdown(it.docText) : null);
}

function liveView(lines) {
  if (!lines.length) return h("div", { class: "empty" }, "Nothing live right now. Steps appear here while a station works.");
  return h("div", { class: "term", style: "max-height: 70vh" }, lines.map((a) => h("div", { class: "ln" + (a.err ? " err" : "") },
    h("span", { class: "dim" }, clock(a.time)), h("span", { class: "dim" }, trunc(a.stage + (a.source ? " · " + a.source : ""), 28)), h("span", { class: "tx" }, a.text))),
    S.item && S.item.status === "running" ? h("span", { class: "cursor" }) : null);
}

// ---------- markdown (a small, safe subset: everything becomes text nodes) ----------
function inline(text, ctx) {
  const out = [];
  const re = /(`[^`]+`|\[\[[^\]\n]+\]\]|\[[^\]\n]+\]\([^)\s]+\)|\*\*[^*]+\*\*|\*[^*\s][^*]*\*|~~[^~]+~~|==[^=]+==|VERDICT:\s*(?:PASS|FAIL)|(?:^|(?<=\s))#[A-Za-z][\w/-]*)/g;
  let last = 0, m;
  while ((m = re.exec(text))) {
    if (m.index > last) out.push(text.slice(last, m.index));
    const t = m[0];
    if (t.startsWith("`")) out.push(h("code", {}, t.slice(1, -1)));
    else if (t.startsWith("[[")) out.push(wikilink(t.slice(2, -2), ctx));
    else if (t.startsWith("[")) out.push(mdlink(t, ctx));
    else if (t.startsWith("**")) out.push(h("strong", {}, inline(t.slice(2, -2), ctx)));
    else if (t.startsWith("~~")) out.push(h("del", {}, t.slice(2, -2)));
    else if (t.startsWith("==")) out.push(h("mark", {}, t.slice(2, -2)));
    else if (t.startsWith("VERDICT")) out.push(h("span", { class: "verdict " + (/PASS/.test(t) ? "pass" : "fail") }, t));
    else if (t.startsWith("#")) out.push(h("span", { class: "ptag" }, t));
    else out.push(h("em", {}, t.slice(1, -1)));
    last = m.index + t.length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}
// wikilink renders [[target|alias]]; it opens in Files when it resolves.
function wikilink(raw, ctx) {
  const [target, alias] = raw.replace(/\\$/, "").split(/\\?\|/);
  const label = (alias || target.split("#")[0].split("/").pop()).trim();
  if (!ctx || !ctx.root) return h("span", { class: "wl" }, label);
  const to = resolveLink(ctx.root, ctx.from, target.split("#")[0]);
  return h("a", { class: "wl" + (to ? "" : " unresolved"), href: "#", title: to ? null : target + " (not found)",
    onmouseenter: (e) => to && hoverPreview(e.currentTarget, ctx.root, to, target.split("#")[1]), onmouseleave: hoverLeave,
    onclick: (e) => { e.preventDefault(); if (to) openFile(ctx.root, to, { newTab: e.metaKey || e.ctrlKey }); } }, label);
}
function mdlink(t, ctx) {
  const m = /^\[([^\]]*)\]\(([^)\s]+)\)$/.exec(t);
  const url = m[2];
  if (/^https?:\/\//.test(url)) return h("a", { href: url, target: "_blank", rel: "noopener noreferrer" }, m[1]);
  if (!ctx || !ctx.root || /^[a-z]+:/i.test(url) || url.startsWith("#")) return h("span", { class: "wl" }, m[1]);
  const to = resolveLink(ctx.root, ctx.from, decodeURIComponent(url.split("#")[0]));
  return h("a", { class: "wl" + (to ? "" : " unresolved"), href: "#", title: to || url, onclick: (e) => { e.preventDefault(); if (to) openFile(ctx.root, to); } }, m[1]);
}
const CALLOUT = { note: "ℹ", info: "ℹ", tip: "✦", warning: "⚠", caution: "⚠", danger: "⛔", error: "⛔", bug: "🐞", success: "✓", check: "✓", question: "?", quote: "❝", example: "▸", todo: "☐", abstract: "≡", summary: "≡" };
function markdown(src, ctx) {
  const root = h("div", { class: "md" });
  const inl = (t) => inline(t, ctx);
  let note = null;
  src = src.replace(/<!--\s*playbook:\s*(.*?)\s*-->/g, (_, p) => { note = p; return ""; });
  const lines = src.split("\n");
  let list = null, para = [];
  const flush = () => { if (para.length) { add(root, h("p", {}, inl(para.join(" ")))); para = []; } list = null; };
  for (let i = 0; i < lines.length; i++) {
    const l = lines[i];
    if (/^```/.test(l)) {
      flush();
      const code = [];
      const lang = l.slice(3).trim();
      for (i++; i < lines.length && !/^```/.test(lines[i]); i++) code.push(lines[i]);
      add(root, h("pre", { "data-lang": lang || null }, lang ? h("span", { class: "lang" }, lang) : null, h("code", {}, code.join("\n"))));
      continue;
    }
    let m;
    if ((m = l.match(/^\s*!\[\[([^\]\n]+)\]\]\s*$/)) && ctx && ctx.root && typeof embedBlock === "function") { flush(); add(root, embedBlock(m[1], ctx)); continue; }
    if (/^\s*\|.*\|\s*$/.test(l) && i + 1 < lines.length && /^\s*\|[\s:|-]+\|\s*$/.test(lines[i + 1])) {
      flush();
      const cells = (row) => row.trim().replace(/^\||\|$/g, "").split(/(?<!\\)\|/).map((c) => c.trim());
      const head = cells(l), body = [];
      for (i += 2; i < lines.length && /^\s*\|.*\|\s*$/.test(lines[i]); i++) body.push(cells(lines[i]));
      i--;
      add(root, h("table", { class: "t" }, h("thead", {}, h("tr", {}, head.map((c) => h("th", {}, inl(c))))),
        h("tbody", {}, body.map((r) => h("tr", {}, r.map((c) => h("td", {}, inl(c))))))));
      continue;
    }
    if ((m = l.match(/^(#{1,6})\s+(.*)/))) { flush(); add(root, h("h" + Math.min(m[1].length, 4), {}, inl(m[2]))); continue; }
    if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(l)) { flush(); add(root, h("hr")); continue; }
    if ((m = l.match(/^(\s*)([-*+]|\d+[.)])\s+(.*)/))) {
      if (para.length) { add(root, h("p", {}, inl(para.join(" ")))); para = []; }
      const tag = /\d/.test(m[2]) ? "ol" : "ul";
      if (!list || list.tagName.toLowerCase() !== tag) { list = h(tag, {}); add(root, list); }
      const task = m[3].match(/^\[([ xX])\]\s+(.*)/);
      const li = task ? h("li", { class: "task" + (task[1] !== " " ? " done" : "") }, h("span", { class: "box" }, task[1] !== " " ? "✓" : ""), inl(task[2])) : h("li", {}, inl(m[3]));
      if (m[1].length >= 2) li.classList.add("sub");
      add(list, li);
      continue;
    }
    if ((m = l.match(/^>\s?(.*)/))) {
      flush();
      const quote = [m[1]];
      while (i + 1 < lines.length && /^>/.test(lines[i + 1])) quote.push(lines[++i].replace(/^>\s?/, ""));
      const c = quote[0].match(/^\[!(\w+)\][+-]?\s*(.*)/);
      if (c) {
        const kind = c[1].toLowerCase();
        add(root, h("div", { class: "callout c-" + kind }, h("div", { class: "ctitle" }, h("span", { class: "cicon" }, CALLOUT[kind] || "ℹ"), c[2] || kind[0].toUpperCase() + kind.slice(1)),
          quote.length > 1 ? markdown(quote.slice(1).join("\n"), ctx) : null));
      } else add(root, h("blockquote", {}, markdown(quote.join("\n"), ctx)));
      continue;
    }
    if (!l.trim()) { flush(); continue; }
    if (list && /^\s{2,}\S/.test(l) && list.lastChild) { add(list.lastChild, " ", inl(l.trim())); continue; }
    if (list) list = null;
    para.push(l.trim());
  }
  flush();
  if (note) add(root, h("p", { class: "hint" }, "playbook: " + note));
  return root;
}

// ---------- diff ----------
function diffView(text) {
  const files = [];
  let f = null;
  for (const l of text.split("\n")) {
    if (l.startsWith("diff --git")) { f = { name: l.replace(/^diff --git a\/(.*?) b\/.*$/, "$1"), lines: [], adds: 0, dels: 0 }; files.push(f); continue; }
    if (!f) continue;
    if (l.startsWith("+++ ") || l.startsWith("--- ") || l.startsWith("index ") || l.startsWith("new file") || l.startsWith("deleted file")) continue;
    f.lines.push(l);
    if (l.startsWith("+")) f.adds++; else if (l.startsWith("-")) f.dels++;
  }
  if (!files.length) return h("pre", { class: "cmd" }, text);
  const total = files.reduce((a, x) => [a[0] + x.adds, a[1] + x.dels], [0, 0]);
  return h("div", {},
    h("p", { class: "muted", style: "margin-top:0" }, `${files.length} file${files.length > 1 ? "s" : ""} changed · `, h("span", { style: "color: var(--ok)" }, `+${total[0]}`), " ", h("span", { style: "color: var(--bad)" }, `−${total[1]}`)),
    files.map((x) => {
      const rows = [];
      let a = 0, b = 0;
      for (const l of x.lines) {
        const m = l.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)/);
        if (m) { a = +m[1]; b = +m[2]; rows.push(h("tr", { class: "hunk" }, h("td", { colspan: 3 }, l))); continue; }
        if (l.startsWith("+")) rows.push(h("tr", { class: "add" }, h("td", { class: "ln" }, ""), h("td", { class: "ln" }, b++), h("td", { class: "c" }, l)));
        else if (l.startsWith("-")) rows.push(h("tr", { class: "del" }, h("td", { class: "ln" }, a++), h("td", { class: "ln" }, ""), h("td", { class: "c" }, l)));
        else if (l.startsWith("\\")) rows.push(h("tr", { class: "hunk" }, h("td", { colspan: 3 }, l)));
        else if (l !== "" || a) rows.push(h("tr", {}, h("td", { class: "ln" }, a++), h("td", { class: "ln" }, b++), h("td", { class: "c" }, l)));
      }
      const table = h("table", {}, h("tbody", {}, rows));
      return h("div", { class: "diff" },
        h("div", { class: "fh", onclick: () => { table.hidden = !table.hidden; } }, h("span", {}, x.name), h("span", {}, h("span", { class: "adds" }, "+" + x.adds), " ", h("span", { class: "dels" }, "−" + x.dels))),
        table);
    }));
}

// ---------- console ----------
async function loadConsoles() { try { S.cons = await api("GET", "/api/console"); if (S.view === "console") paintConsoleLeftList(); } catch (_) { /* shown elsewhere */ } }
async function loadConsole(id) {
  try { S.conData = await api("GET", "/api/console/" + encodeURIComponent(id)); if (S.view === "console") paintConsoleRight(); } catch (e) { toast(e.message, true); }
}
function harnessOf(name) { const a = S.state.agents.find((x) => x.name === name); return !a ? "" : a.type === "cli" ? "cli" : a.harness || "relay"; }

function viewConsole() {
  const st = S.state;
  bar("Console", "One agent, one task, through the same harness as relay agent. Each run gets its own branch.");
  const agentSel = h("select", { id: "con-agent" }, st.agents.map((a) => h("option", { value: a.name, selected: a.name === (S.conAgent || st.roles.worker) }, `${a.name} · ${harnessOf(a.name)}`)));
  agentSel.onchange = () => { S.conAgent = agentSel.value; };
  const task = h("textarea", { id: "con-task", placeholder: "Fix the off-by-one in pagination and add a test for the last page.", style: "min-height: 130px" });
  task.value = S.conTask || "";
  task.oninput = () => { S.conTask = task.value; };
  const gatesBox = h("input", { type: "checkbox", checked: true });
  const shellBox = h("input", { type: "checkbox" });
  const run = async () => {
    if (!task.value.trim()) { toast("Describe the task first", true); return; }
    try {
      const sess = await api("POST", "/api/console", { agent: agentSel.value, task: task.value, check: gatesBox.checked ? "gates" : "none", shell: shellBox.checked });
      S.con = sess.id; S.conData = sess; S.conTask = ""; task.value = "";
      await loadConsoles(); paintConsoleRight();
    } catch (e) { toast(e.message, true); }
  };
  task.onkeydown = (e) => { if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) run(); };
  const left = h("div", {},
    h("div", { class: "panel section" },
      h("div", { class: "row", style: "margin-top:0" }, h("label", {}, "Agent"), agentSel),
      h("div", { class: "row" }, h("label", {}, "Task"), task),
      h("div", { class: "chips", style: "justify-content: space-between" },
        h("div", { class: "chips" }, h("label", { class: "check" }, gatesBox, "run the gates before it finishes"), h("label", { class: "check" }, shellBox, "allow shell")),
        h("button", { class: "primary", onclick: run }, "Run")),
      h("p", { class: "hint" }, "Runs on a new branch from HEAD in its own worktree: your checkout and the line are untouched. ⌘/Ctrl+Enter runs it.")),
    h("div", { class: "panel section", id: "con-list" }));
  const right = h("div", { id: "con-right" });
  setTimeout(() => { paintConsoleLeftList(); paintConsoleRight(); }, 0);
  return h("div", { class: "console" }, left, right);
}

function paintConsoleLeftList() {
  const el = $("#con-list");
  if (!el) return;
  el.replaceChildren(h("h2", { style: "margin-bottom: 8px" }, "Sessions"), S.cons.length
    ? h("ul", { class: "sessions" }, S.cons.map((c) => h("li", { class: c.id === S.con ? "on" : "", onclick: () => { S.con = c.id; loadConsole(c.id); paintConsoleLeftList(); } },
      h("div", { class: "tt" }, c.task),
      h("div", { class: "mm" }, h("span", { class: "dot " + (c.status === "running" ? "running" : c.status === "done" ? "done" : "failed") }), `${c.status} · ${c.agent} · ${since(c.started)} ago`))))
    : h("div", { class: "empty" }, "No sessions yet."));
}

const TOOL_ICON = { tool: "›", repair: "⚙", compact: "≡", check: "✓", truncated: "…", info: "●" };
function paintConsoleRight() {
  const el = $("#con-right");
  if (!el) return;
  const c = S.conData;
  if (!c) {
    el.replaceChildren(h("div", { class: "panel section" }, h("h2", {}, "Watch an agent work"),
      h("p", { class: "muted" }, "Pick an agent and give it a task. Every tool call, repaired call, compaction and gate check streams here live, then you get its answer, the diff and the harness stats."),
      h("div", { class: "term", style: "margin-top: 12px" },
        h("div", { class: "ln" }, h("span", { class: "ic" }, "›"), h("span", { class: "tool" }, "grep"), h("span", {}, "func Paginate")),
        h("div", { class: "ln repair" }, h("span", { class: "ic" }, "⚙"), h("span", {}, "repair 1 tool call(s) written as text")),
        h("div", { class: "ln" }, h("span", { class: "ic" }, "›"), h("span", { class: "tool" }, "edit_file"), h("span", {}, "pager.go")),
        h("div", { class: "ln check" }, h("span", { class: "ic" }, "✓"), h("span", {}, "check ### gate test: PASS")), h("span", { class: "cursor" }))));
    return;
  }
  const running = c.status === "running";
  const stats = c.stats || {};
  const term = h("div", { class: "term", style: "max-height: 46vh; min-height: 160px" },
    c.events.map((e) => {
      const kind = e.err ? "err" : e.kind;
      return h("div", { class: "ln " + kind + fresh("c" + c.id + e.time + (e.detail || "")) }, h("span", { class: "dim" }, clock(e.time)), h("span", { class: "ic" }, e.err ? "✗" : TOOL_ICON[e.kind] || "·"),
        e.kind === "tool" ? [h("span", { class: "tool" }, e.tool), h("span", { class: "tx" }, e.detail || "")] : h("span", { class: "tx" }, (e.kind === "info" ? "" : e.kind + " ") + (e.detail || "")));
    }),
    running ? h("span", { class: "cursor" }) : null);
  el.replaceChildren(h("div", { class: "panel section" },
    h("div", { class: "lead" },
      h("div", {}, h("h2", {}, trunc(c.task, 90)), h("div", { class: "status", style: "margin-top: 4px" }, h("span", { class: "dot " + (running ? "running" : c.status === "done" ? "done" : "failed") }), `${c.status} · ${c.agent}`, h("span", { class: "tag k-agent" }, c.harness))),
      running ? h("button", { class: "danger", onclick: () => act(() => api("POST", `/api/console/${c.id}/stop`), "Stopping") }, "Stop") : null),
    term,
    h("div", { class: "statchips" },
      h("span", {}, "branch ", h("b", {}, c.branch)),
      stats.turns != null ? [h("span", {}, h("b", {}, stats.turns), " turns"), h("span", {}, h("b", {}, stats.tool_calls), " tools"), h("span", {}, h("b", {}, stats.edits), " edits"),
        stats.repaired ? h("span", {}, h("b", {}, stats.repaired), " repaired") : null, stats.compactions ? h("span", {}, h("b", {}, stats.compactions), " compactions") : null,
        stats.checks ? h("span", {}, "checks ", h("b", {}, `${stats.checks - stats.checks_failed}/${stats.checks}`), " passed") : null] : null,
      c.tokens ? h("span", {}, h("b", {}, c.tokens.toLocaleString()), " tokens") : null,
      !running ? h("span", {}, h("b", {}, money(c.cost_usd))) : null,
      !zero(c.ended) ? h("span", {}, h("b", {}, dur((new Date(c.ended) - new Date(c.started)) * 1e6))) : null),
    c.error ? h("p", { class: "err" }, c.error) : null,
    c.output ? [h("h3", {}, "Answer"), markdown(c.output)] : null,
    !running ? [h("h3", {}, c.committed ? "Changes committed to " + c.branch : "No changes"), c.diff ? diffView(c.diff) : null,
      c.committed ? h("pre", { class: "cmd" }, `git diff ${c.base.slice(0, 10)}..${c.branch}\ngit merge ${c.branch}`) : null] : null));
  term.scrollTop = term.scrollHeight;
}

// ---------- blueprint ----------
// KIND_NAME is what the panel calls each kind of station in relay.json.
const KIND_NAME = { agent: "agent", relay: "build", gate: "check", human: "approval", publish: "publish" };
const KIND_COLOR = { agent: "--run", relay: "--accent", gate: "--gate", human: "--human", publish: "--flare" };
function flowDiagram(bp) {
  const W = 150, H = 58, G = 40, top = 64, n = bp.stages.length;
  const width = n * W + (n - 1) * G + 20, height = top + H + 24;
  const svg = s("svg", { width: "100%", viewBox: `0 0 ${width} ${height}`, style: `max-width: ${width}px` },
    s("defs", {}, s("marker", { id: "ah", viewBox: "0 0 10 10", refX: "9", refY: "5", markerWidth: "7", markerHeight: "7", orient: "auto-start-reverse" },
      s("path", { d: "M0 0L10 5L0 10z", fill: "var(--muted)" })),
      s("marker", { id: "ahr", viewBox: "0 0 10 10", refX: "9", refY: "5", markerWidth: "7", markerHeight: "7", orient: "auto-start-reverse" },
        s("path", { d: "M0 0L10 5L0 10z", fill: "var(--accent)" }))));
  const x = (i) => 10 + i * (W + G);
  bp.stages.forEach((st, i) => {
    const j = bp.stages.findIndex((o) => o.name === st.on_fail);
    if (j >= 0) {
      const x1 = x(i) + W / 2 - 10, x2 = x(j) + W / 2 + 10, lift = Math.min(54, 22 + (i - j) * 10);
      svg.append(s("path", { d: `M${x1} ${top} C ${x1} ${top - lift}, ${x2} ${top - lift}, ${x2} ${top - 2}`, fill: "none", stroke: "var(--accent)", "stroke-width": "1.6", "stroke-dasharray": "5 4", "marker-end": "url(#ahr)", opacity: ".85" }));
      svg.append(s("text", { x: x1 + 6, y: top - 8, "font-size": "10.5", fill: "var(--accent)" }, `fail ↩ ×${st.max_rework || 2}`));
    }
    if (i < n - 1) svg.append(s("line", { x1: x(i) + W + 2, y1: top + H / 2, x2: x(i + 1) - 4, y2: top + H / 2, stroke: "var(--muted)", "stroke-width": "1.6", "marker-end": "url(#ah)" }),
      s("line", { class: "feedline", "data-stage": bp.stages[i + 1].name, x1: x(i) + W + 2, y1: top + H / 2, x2: x(i + 1) - 4, y2: top + H / 2 }));
    const col = `var(${KIND_COLOR[st.kind] || "--muted"})`;
    svg.append(s("g", { class: "fstation", "data-stage": st.name, style: `--c: ${col}` },
      s("rect", { x: x(i), y: top, width: W, height: H, rx: 11, fill: "var(--panel2)", stroke: col, "stroke-width": "1.4" }),
      s("rect", { x: x(i), y: top, width: 4, height: H, rx: 2, fill: col }),
      s("text", { x: x(i) + 14, y: top + 23, "font-size": "13", "font-weight": "700", fill: "var(--ink)" }, trunc(st.name || "(unnamed)", 17)),
      s("text", { x: x(i) + 14, y: top + 41, "font-size": "11", fill: "var(--muted)" }, trunc(KIND_NAME[st.kind] + " · " + who(st), 22))));
  });
  requestAnimationFrame(lightFlow);
  return h("div", { class: "flowwrap" }, svg);
}
// lightFlow lights the stations at work and the links that feed them. It only
// touches classes, so a form being edited below is left alone.
function lightFlow() {
  if (!S.state) return;
  const on = new Set(S.state.items.filter((i) => i.status === "running").map((i) => i.stage));
  document.querySelectorAll(".flowwrap [data-stage]").forEach((g) => g.classList.toggle("on", on.has(g.dataset.stage)));
}

function viewBlueprint() {
  const st = S.state;
  if (!S.draft) S.draft = JSON.parse(JSON.stringify(st.factory));
  const bp = S.draft;
  const agents = st.agents.map((a) => a.name);
  const errBox = h("div", { class: "err" });
  const dirty = JSON.stringify(bp) !== JSON.stringify(st.factory);
  const rerender = () => { $("#view").replaceChildren(viewBlueprint()); };
  const save = async () => {
    try {
      const clean = JSON.parse(JSON.stringify(bp));
      for (const x of clean.stages) for (const k of Object.keys(x)) if (x[k] === undefined || x[k] === "" || x[k] === null) delete x[k];
      await api("PUT", "/api/config/factory", clean);
      S.draft = null; toast("Blueprint saved"); refresh();
    } catch (e) { errBox.textContent = e.message; }
  };
  bar("Blueprint", "The stations every work item walks through, in order.",
    h("button", { class: "ghost", title: "Copy the saved blueprint as a Mermaid flowchart", onclick: () => navigator.clipboard.writeText(st.mermaid).then(() => toast("Mermaid copied")) }, "Copy Mermaid"),
    dirty ? h("button", { class: "ghost", onclick: () => { S.draft = null; rerender(); } }, "Discard") : null,
    h("button", { class: "primary", onclick: save, disabled: !dirty }, dirty ? "Save blueprint" : "Saved"));
  const field = (label, input, hint) => h("div", {}, h("label", {}, label), input, hint ? h("div", { class: "hint" }, hint) : null);
  const text = (obj, key, ph, num) => h("input", { value: obj[key] ?? "", placeholder: ph || "", type: num ? "number" : "text",
    oninput: (e) => { obj[key] = num ? (e.target.value === "" ? undefined : Number(e.target.value)) : e.target.value || undefined; }, onchange: rerender });
  const select = (obj, key, options, blank, names = {}) => h("select", { onchange: (e) => { obj[key] = e.target.value || undefined; rerender(); } },
    blank != null ? h("option", { value: "" }, blank) : null, options.map((o) => h("option", { value: o, selected: obj[key] === o }, names[o] || o)));
  const rows = bp.stages.map((x, i) => {
    const earlier = bp.stages.slice(0, i + 1).map((o) => o.name).filter(Boolean);
    const f = [field("Name", text(x, "name", "review")), field("Kind", select(x, "kind", st.kinds, null, KIND_NAME))];
    const panel = (x.panel || []).length > 0;
    if ((x.kind === "agent" && !panel) || x.kind === "relay") {
      f.push(field(x.kind === "relay" ? "Worker" : "Agent", select(x, "agent", agents, x.kind === "relay" ? "roles.worker" : "choose…")));
      f.push(field("Cascade on rework", h("input", { value: (x.cascade || []).join(", "), placeholder: "local-big, claude",
        onchange: (e) => { const v = e.target.value.split(",").map((y) => y.trim()).filter(Boolean); x.cascade = v.length ? v : undefined; rerender(); } }), "each later visit uses the next agent"));
    }
    if (x.kind === "agent") {
      f.push(field("Playbook", text(x, "playbook", "zstack:" + (x.name || "review")), st.playbooks[x.name] ? "now: " + st.playbooks[x.name] : null));
      if (!panel) f.push(field("Passes when", select(x, "pass", ["output", "verdict"])));
      f.push(field("Review panel", h("input", { value: (x.panel || []).join(", "), placeholder: "local-big, claude",
        onchange: (e) => { const v = e.target.value.split(",").map((y) => y.trim()).filter(Boolean); x.panel = v.length ? v : undefined; if (v.length) { x.agent = undefined; x.cascade = undefined; x.pass = "verdict"; } else x.quorum = undefined; rerender(); } }), "several agents vote; replaces agent"));
      if (panel) f.push(field("Quorum", select(x, "quorum", ["all", "majority", "any"]), "how many must pass"));
    }
    if (x.kind === "agent" || x.kind === "relay") f.push(field("Skills", h("input", { value: (x.skills || []).join(", "), placeholder: "pstack:tdd, pstack:unslop",
      onchange: (e) => { const v = e.target.value.split(",").map((y) => y.trim()).filter(Boolean); x.skills = v.length ? v : undefined; rerender(); } }), "added to its instructions; browse them on Skills"));
    if (x.kind === "gate") f.push(field("Command", text(x, "run", "go test ./..."), "{branch} {base} {item} are filled in"), field("Minimum coverage %", text(x, "min_coverage", "off", true), "reads the total the command prints"));
    if (x.kind === "publish") f.push(field("Merge", h("label", { class: "check" }, h("input", { type: "checkbox", checked: !!x.merge, onchange: (e) => { x.merge = e.target.checked || undefined; rerender(); } }), "merge when CI passes"), "off: you merge it"));
    f.push(field("On fail, send back to", select(x, "on_fail", earlier, "fail the item")));
    if (x.on_fail) f.push(field("Max reworks", text(x, "max_rework", "2", true)));
    if (x.kind !== "human") f.push(field("Items at once", text(x, "wip", String(bp.wip || 2), true)));
    const move = (dd) => { const j = i + dd; if (j < 0 || j >= bp.stages.length) return; [bp.stages[i], bp.stages[j]] = [bp.stages[j], bp.stages[i]]; rerender(); };
    const tools = h("div", { class: "tools" }, h("button", { class: "small", onclick: () => move(-1), disabled: i === 0, title: "Move up", "aria-label": "Move up" }, "↑"),
      h("button", { class: "small", onclick: () => move(1), disabled: i === bp.stages.length - 1, title: "Move down", "aria-label": "Move down" }, "↓"),
      h("button", { class: "small danger", onclick: () => { bp.stages.splice(i, 1); S.edit = null; rerender(); }, title: "Remove", "aria-label": "Remove" }, "✕"));
    const open = S.edit === i, uses = [x.playbook, ...(x.skills || [])].filter(Boolean);
    return h("div", { class: "stage" + (open ? " open" : "") },
      h("div", { class: "srow" }, h("button", { class: "sthead", "aria-expanded": String(open), onclick: () => { S.edit = open ? null : i; rerender(); } },
        h("span", { class: "chev" }, "›"), h("span", { class: "num" }, String(i + 1).padStart(2, "0")), h("strong", {}, x.name || "(unnamed)"), h("span", { class: "tag k-" + x.kind }, KIND_NAME[x.kind]),
        h("span", { class: "swho" }, who(x)), h("span", { class: "sskills" }, uses.length ? trunc(uses.join(", "), 44) : ""), h("span", { class: "sback" }, x.on_fail ? "↩ " + x.on_fail : "")), tools),
      open ? h("div", { class: "grid" }, f) : null);
  });
  return h("div", {},
    (st.lint || []).length && !dirty ? h("div", { class: "callout c-warning lint" }, h("div", { class: "ctitle" }, h("span", { class: "cicon" }, "⚠"), `Blueprint check: ${st.lint.length} warning${st.lint.length > 1 ? "s" : ""}`),
      h("ul", {}, st.lint.map((w) => h("li", {}, w)))) : null,
    h("div", { class: "panel section" }, errBox, flowDiagram(bp),
      h("div", { class: "chips", style: "margin-top: 8px" }, Object.entries(KIND_COLOR).map(([k]) => h("span", { class: "tag k-" + k }, KIND_NAME[k])), h("span", { class: "hint", style: "margin:0" }, "dashed arcs: where a failure sends the item back"))),
    h("div", { class: "panel section" }, h("h2", { style: "margin-bottom: 12px" }, "Line"),
      h("div", { class: "grid" },
        field("Items at once", text(bp, "wip", "2", true), "per station"),
        field("Stop the line after", text(bp, "stop_after_failures", "3", true), "failed items in a row (−1: never)"),
        field("Playbooks folder", text(bp, "playbooks_dir", "~/zstack/skills"), "your own skills; the bundled packs fill gaps"),
        field("Lessons", h("label", { class: "check" }, h("input", { type: "checkbox", checked: !!bp.lessons, onchange: (e) => { bp.lessons = e.target.checked || undefined; rerender(); } }), "remember why work was sent back"), "stations read recent lessons before they start"))),
    h("div", { class: "panel section" }, h("h2", {}, "Stations"), rows,
      h("div", { class: "chips", style: "margin-top: 12px" },
        h("button", { onclick: () => { bp.stages.push({ name: "review-" + (bp.stages.length + 1), kind: "agent", agent: agents[0], pass: "verdict" }); S.edit = bp.stages.length - 1; rerender(); } }, "+ Agent"),
        agents.length > 1 ? h("button", { onclick: () => { bp.stages.push({ name: "panel-" + (bp.stages.length + 1), kind: "agent", panel: agents.slice(0, 3), quorum: "majority", pass: "verdict" }); S.edit = bp.stages.length - 1; rerender(); } }, "+ Review panel") : null,
        h("button", { onclick: () => { bp.stages.push({ name: "tests", kind: "gate", run: "make test" }); S.edit = bp.stages.length - 1; rerender(); } }, "+ Check"),
        h("button", { onclick: () => { bp.stages.push({ name: "approve", kind: "human" }); S.edit = bp.stages.length - 1; rerender(); } }, "+ Approval"),
        h("button", { onclick: () => { bp.stages.push({ name: "build", kind: "relay" }); S.edit = bp.stages.length - 1; rerender(); } }, "+ Build"),
        h("button", { onclick: () => go("workflows") }, "Ready-made checks and CI"))));
}

// ---------- models ----------
function viewModels() {
  const st = S.state;
  bar("Models", "Agents, harnesses, roles, and open-weight models for this machine.", h("button", { onclick: () => editAgent() }, "+ Add agent"));
  const roleSel = (key) => h("select", { onchange: (e) => { const r = { ...st.roles, [key]: e.target.value || undefined }; act(() => api("PUT", "/api/config/roles", r), "Roles saved"); } },
    key === "escalation" ? h("option", { value: "" }, "none") : null, st.agents.map((a) => h("option", { value: a.name, selected: st.roles[key] === a.name }, a.name)));
  const used = {};
  for (const x of st.factory.stages) for (const a of [x.agent, ...(x.cascade || [])].filter(Boolean)) (used[a] = used[a] || []).push(x.name);
  for (const [k, v] of Object.entries(st.roles)) if (v) (used[v] = used[v] || []).push("role:" + k);
  const left = h("div", {},
    h("div", { class: "panel section" }, h("div", { class: "lead" }, h("h2", {}, "Agents")),
      h("table", { class: "t" }, h("thead", {}, h("tr", {}, h("th", {}, "Agent"), h("th", {}, "Model"), h("th", {}, "Harness"), h("th", {}, "Slots"), h("th", {}))),
        h("tbody", {}, st.agents.map((a) => h("tr", {},
          h("td", {}, h("strong", {}, a.name), h("div", { class: "hint" }, (used[a.name] || ["unused"]).join(", "))),
          h("td", {}, a.type === "cli" ? h("code", {}, trunc((a.command || []).join(" "), 48)) : [h("code", {}, a.model_id), h("div", { class: "hint" }, a.base_url || a.type)]),
          h("td", {}, h("span", { class: "tag k-" + (a.type === "cli" ? "human" : a.harness && a.harness !== "relay" ? "gate" : "relay") }, a.type === "cli" ? "cli" : a.harness || "relay"),
            a.context_tokens ? h("div", { class: "hint" }, (a.context_tokens / 1024).toFixed(0) + "K context") : null),
          h("td", {}, a.max_concurrency || "∞"),
          h("td", {}, h("button", { class: "small", onclick: () => editAgent(a) }, "Edit"))))))),
    h("div", { class: "panel section" }, h("h2", { style: "margin-bottom: 12px" }, "Roles inside a relay build"),
      h("div", { class: "grid" }, ["planner", "worker", "escalation", "verifier"].map((k) => h("div", {}, h("label", {}, k), roleSel(k)))),
      h("p", { class: "hint" }, "A relay station uses these; its own Worker setting overrides the worker role.")));
  const right = h("div", { class: "panel section" }, h("h2", {}, "Run on your own hardware"), h("p", { class: "muted" }, "relay picks open-weight models that fit this machine and writes the serving files. It never starts servers for you."));
  if (!S.hw) add(right, h("button", { class: "primary", onclick: loadHW }, "Check this machine"));
  else {
    const hw = S.hw;
    add(right, h("p", {}, hw.description),
      (hw.hardware.gpus || []).map((g) => h("div", { class: "gpu" }, h("div", {}, g.name, h("div", { class: "bar warm" }, h("i", { style: `width:${Math.min(100, g.mem_gib / 80 * 100)}%` }))), h("code", {}, g.mem_gib + " GiB"))),
      hw.plan_error ? h("p", { class: "err" }, hw.plan_error) : null);
    if (hw.plan) {
      const p = hw.plan;
      add(right, h("h3", {}, p.backend === "vllm" ? "vLLM: batched, prefix-cached" : "Ollama"),
        h("table", { class: "t" }, h("tbody", {}, p.servers.map((x) => h("tr", {}, h("td", {}, h("strong", {}, x.agent)), h("td", {}, x.model.name, h("div", { class: "hint" }, x.model.notes)),
          h("td", {}, h("code", {}, x.base_url), h("div", { class: "hint" }, `${x.slots} slots · ${(x.context / 1024).toFixed(0)}K context`)))))),
        (p.notes || []).map((n) => h("p", { class: "hint" }, n)),
        h("p", {}, h("button", { class: "primary", onclick: () => act(async () => { const r = await api("POST", "/api/setup", {}); S.hw.wrote = r.wrote; }, "Agents added; start the servers with the commands below") }, "Add these agents and write the files")),
        hw.wrote ? h("p", { class: "hint" }, "Wrote " + hw.wrote.join(", ")) : null,
        h("h3", {}, "Then start serving"), p.commands.map((c) => h("pre", { class: "cmd" }, c)));
    }
    add(right, h("details", { class: "fold" }, h("summary", {}, `All ${hw.catalog.length} models in the catalog`), h("table", { class: "t" }, h("thead", {}, h("tr", {}, h("th", {}, "Model"), h("th", {}, "Ollama"), h("th", {}, "vLLM"))),
      h("tbody", {}, hw.catalog.map((m) => h("tr", {}, h("td", {}, m.name, h("div", { class: "hint" }, m.license)),
        h("td", {}, m.ollama_tag ? `${m.ollama_tag} · ${m.ollama_mem_gib} GB` : "–"), h("td", {}, m.vllm_repo ? `${m.vllm_mem_gib} GB VRAM` : "–")))))));
  }
  return h("div", { class: "two" }, left, right);
}
async function loadHW() { try { S.hw = await api("GET", "/api/hardware"); paint(); } catch (e) { toast(e.message, true); } }

function editAgent(a) {
  const isNew = !a;
  a = a ? JSON.parse(JSON.stringify(a)) : { name: "", type: "openai", base_url: "http://localhost:11434/v1", model_id: "", max_concurrency: 4 };
  const f = {};
  const inp = (k, ph, num) => (f[k] = h("input", { value: a[k] ?? "", placeholder: ph, type: num ? "number" : "text" }));
  const type = h("select", {}, ["openai", "cli", "bedrock"].map((t) => h("option", { value: t, selected: a.type === t }, t)));
  f.harness = h("select", {}, ["relay", "claude-code", "codex"].map((x) => h("option", { value: x, selected: (a.harness || "relay") === x }, x)));
  f.command = h("input", { value: (a.command || []).join(" "), placeholder: "claude -p" });
  const body = [
    h("div", { class: "row grid" }, h("div", {}, h("label", {}, "Name"), inp("name", "local-big")), h("div", {}, h("label", {}, "Type"), type)),
    h("div", { class: "row grid" }, h("div", {}, h("label", {}, "Model id"), inp("model_id", "qwen3-coder:30b")), h("div", {}, h("label", {}, "Max concurrent calls"), inp("max_concurrency", "4", true))),
    h("div", { class: "row" }, h("label", {}, "Base URL (openai type)"), inp("base_url", "http://localhost:8000/v1")),
    h("div", { class: "row grid" }, h("div", {}, h("label", {}, "Harness (openai type)"), f.harness), h("div", {}, h("label", {}, "Context window (tokens)"), inp("context_tokens", "32768", true))),
    h("div", { class: "row" }, h("label", {}, "API key environment variable (never the key itself)"), inp("api_key_env", "OPENROUTER_API_KEY")),
    h("div", { class: "row" }, h("label", {}, "Command (cli type, space separated)"), f.command),
  ];
  if (!isNew) f.name.setAttribute("disabled", "");
  const del = isNew ? null : h("button", { class: "danger", onclick: () => { $("#modal").hidden = true; act(() => api("DELETE", "/api/config/agents/" + encodeURIComponent(a.name)), "Agent removed"); } }, "Remove agent");
  modal(isNew ? "Add agent" : "Edit " + a.name, [...body, del], "Save", async () => {
    const spec = { ...a }; delete spec.name;
    spec.type = type.value;
    for (const k of ["model_id", "base_url", "api_key_env"]) { const v = f[k].value.trim(); if (v) spec[k] = v; else delete spec[k]; }
    const mc = Number(f.max_concurrency.value); if (mc > 0) spec.max_concurrency = mc; else delete spec.max_concurrency;
    const ct = Number(f.context_tokens.value); if (ct > 0) spec.context_tokens = ct; else delete spec.context_tokens;
    if (f.harness.value !== "relay") spec.harness = f.harness.value; else delete spec.harness;
    const cmd = f.command.value.trim(); if (spec.type === "cli") spec.command = cmd.split(/\s+/); else delete spec.command;
    if (spec.type !== "openai") { delete spec.base_url; delete spec.api_key_env; delete spec.harness; }
    const name = isNew ? f.name.value.trim() : a.name;
    if (!name) throw new Error("A name is required");
    await api("PUT", "/api/config/agents/" + encodeURIComponent(name), spec); toast("Agent saved"); refresh();
  });
}

// ---------- stats ----------
function barChart(rows, value, label, fmt, color) {
  const max = Math.max(1, ...rows.map(value));
  const W = 460, rowH = 26, H = rows.length * rowH + 6;
  return s("svg", { viewBox: `0 0 ${W} ${H}`, width: "100%", height: H },
    rows.map((r, i) => s("g", {},
      s("text", { x: 0, y: i * rowH + 17, "font-size": "12", fill: "var(--ink2)" }, trunc(label(r), 16)),
      s("rect", { x: 120, y: i * rowH + 6, width: W - 190, height: 14, rx: 4, fill: "var(--bg2)" }),
      s("rect", { x: 120, y: i * rowH + 6, width: Math.max(2, (W - 190) * value(r) / max), height: 14, rx: 4, fill: `var(${color})` }),
      s("text", { x: W, y: i * rowH + 17, "font-size": "11.5", fill: "var(--muted)", "text-anchor": "end" }, fmt(value(r))))));
}
function viewStats() {
  const x = S.state.stats;
  bar("Stats", "What the line produces, and what each station, model and harness costs to get there.");
  const kpi = (v, l, c) => h("div", { class: "panel kpi", style: `--c: var(${c})` }, h("div", { class: "v" }, v), h("div", { class: "l" }, l));
  const passCell = (r) => r.passed + r.failed ? h("div", { class: "barrow" }, h("div", { class: "bar" }, h("i", { style: `width:${Math.round(r.pass_rate * 100)}%` })), pct(r.pass_rate)) : "–";
  const table = (rows, withAgent) => h("table", { class: "t" },
    h("thead", {}, h("tr", {}, h("th", {}, "Station"), withAgent ? [h("th", {}, "Agent"), h("th", {}, "Harness")] : null, h("th", {}, "Visits"), h("th", {}, "Pass rate"),
      h("th", {}, "Fail"), h("th", { title: "passed here, then a later station sent it back" }, "Sent back"), h("th", {}, "Errors"), h("th", {}, "Avg time"), h("th", {}, "Cost"), h("th", {}, "Tokens"))),
    h("tbody", {}, rows.map((r) => h("tr", {}, h("td", {}, r.stage), withAgent ? [h("td", {}, r.agent || "–"), h("td", {}, r.harness ? h("span", { class: "tag k-agent" }, r.harness) : "–")] : null,
      h("td", {}, r.visits), h("td", {}, passCell(r)), h("td", {}, r.failed), h("td", { class: r.sent_back ? "rework" : "" }, r.sent_back || 0), h("td", {}, r.errors),
      h("td", {}, r.visits ? dur(r.avg_ns) : "–"), h("td", {}, money(r.cost_usd)), h("td", {}, (r.tokens || 0).toLocaleString())))));
  const visited = x.stages.filter((r) => r.visits);
  return h("div", {},
    h("div", { class: "kpis" }, kpi(x.done, "items done", "--ok"), kpi(x.failed, "failed", "--bad"), kpi(x.active, "on the line", "--run"),
      kpi(x.done ? pct(x.first_pass_rate) : "–", "done with no rework", "--accent"), kpi(x.done ? dur(x.avg_lead_ns) : "–", "average lead time", "--wait"),
      kpi(x.done ? money(x.cost_per_done_usd) : "–", "cost per item done", "--gate"), kpi(money(x.total_cost_usd), "metered spend", "--muted")),
    visited.length ? h("div", { class: "two" },
      h("div", { class: "panel section" }, h("h2", { style: "margin-bottom: 10px" }, "Time per visit"), barChart(visited, (r) => r.avg_ns / 1e9, (r) => r.stage, (v) => dur(v * 1e9), "--run")),
      h("div", { class: "panel section" }, h("h2", { style: "margin-bottom: 10px" }, "Visits and rework"), barChart(visited, (r) => r.visits, (r) => r.stage, (v) => v + " visits", "--accent"))) : null,
    h("div", { class: "panel section", style: "margin-top: 18px" },
      h("div", { class: "seg", style: "margin-bottom: 10px" }, [["station", "By station"], ["agent", "By model"], ["lessons", "Lessons"]].map(([k, l]) => h("button", { class: (S.statTab || "station") === k ? "on" : "", onclick: () => { S.statTab = k; paint(); } }, l))),
      S.statTab === "agent" ? [h("p", { class: "hint" }, "Same station, different agents. A cheap model that passes often and is rarely sent back earns the first slot of the cascade."), table(x.by_agent, true)]
        : S.statTab === "lessons" ? lessonsPanel() : table(x.stages, false)));
}

function loadLessons() { api("GET", "/api/lessons").then((l) => { S.lessons = l; if (S.view === "stats") paint(); }).catch(() => {}); }
function lessonsPanel() {
  const l = S.lessons || [];
  return h("div", {}, h("div", { class: "lead" }, h("h2", {}, "What sent work back"),
    h("button", { class: "small ghost", onclick: () => openFile("vault", "LESSONS.md") }, "Open LESSONS.md")),
    !S.state.factory.lessons ? h("p", { class: "hint" }, "Off. Turn on Lessons in the blueprint and every rework records why, for the station it went back to to read next time.") : null,
    l.length ? h("ol", { class: "lessons" }, l.slice(0, 12).map((x) => h("li", {}, h("div", { class: "lh" }, h("strong", {}, x.from), " → ", h("strong", {}, x.to), h("span", { class: "muted" }, " · " + since(x.time) + " ago · "), h("a", { href: "#", onclick: (e) => { e.preventDefault(); openItem(x.item); } }, x.item)),
      h("ul", {}, x.points.map((p) => h("li", {}, p)))))) : h("div", { class: "empty" }, "Nothing has been sent back yet."));
}

// ---------- token ----------
function askToken() {
  if (!$("#modal").hidden) return;
  const t = h("input", { type: "password", placeholder: "paste the token relay serve printed" });
  modal("This panel needs a token", [h("div", { class: "row" }, t)], "Use token", async () => { sessionStorage.setItem("relay-token", t.value.trim()); refresh(); });
}

// ---------- boot ----------
(function boot() {
  $("#view").addEventListener("scroll", moreBelow, { passive: true });
  $("#morebtn").addEventListener("click", () => { const v = $("#view"); v.scrollBy({ top: v.clientHeight * 0.8, behavior: calm() ? "auto" : "smooth" }); });
  new ResizeObserver(moreBelow).observe($("#view"));
  new MutationObserver(() => requestAnimationFrame(moreBelow)).observe($("#view"), { childList: true, subtree: true });
  const m = location.hash.match(/token=([^&]+)/);
  if (m) { sessionStorage.setItem("relay-token", decodeURIComponent(m[1])); history.replaceState(null, "", location.pathname); }
  document.addEventListener("keydown", (e) => {
    const mod = e.metaKey || e.ctrlKey;
    if (mod && (e.key === "k" || e.key === "K" || e.key === "p" || e.key === "P")) { e.preventDefault(); palette("commands"); return; }
    if (mod && (e.key === "o" || e.key === "O")) { e.preventDefault(); palette("files"); return; }
    if (mod && e.shiftKey && (e.key === "f" || e.key === "F")) { e.preventDefault(); openSidePane("search"); return; }
    if (!$("#palette").hidden) return;
    if (e.key === "Escape") { if (!$("#modal").hidden) { $("#modal").hidden = true; return; } closeDrawer(); return; }
    const typing = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement.tagName);
    if (typing || e.metaKey || e.ctrlKey || e.altKey || !$("#modal").hidden) return;
    if (e.key === "n" || e.key === "N") { e.preventDefault(); newItem(); }
    if (S.view === "graph" && X.graph.view) {
      if (e.key === "+" || e.key === "=") { X.graph.view.zoomBy(1.6); return; }
      if (e.key === "-") { X.graph.view.zoomBy(1 / 1.6); return; }
      if (e.key === "0") { X.graph.view.goLevel("map"); return; }
    }
    const k = Number(e.key); if (k >= 1 && k <= VIEWS.length) go(VIEWS[k - 1][0]);
  });
  refresh(); loadConsoles(); stream();
  api("GET", "/api/activity").then((rows) => {
    for (const r of rows) S.feed.push({ time: r.time, item: r.item, stage: r.stage, text: r.text, err: !!r.err });
    for (const r of rows.slice().reverse()) S.last[r.item] = { time: r.time, item: r.item, stage: r.stage, text: r.text, err: !!r.err };
    rows.forEach((r) => seen.add("f" + r.time + r.item + r.text));
    if (S.view === "line") paint();
  }).catch(() => {});
  setInterval(() => { if (S.state && S.state.items.some((i) => i.status === "running") && S.view === "line") paint(); }, 1000);
})();
