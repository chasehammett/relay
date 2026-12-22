// relay factory control panel. No framework and no build step: the Go
// binary embeds this file. All item text is inserted with textContent.
"use strict";

const S = { state: null, view: "line", openItem: null, hw: null, draft: null, err: "" };

// ---------- helpers ----------
function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "value") el.value = v;
    else if (k === "style") el.style.cssText = v; // CSSOM, allowed by the CSP; a style attribute is not
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const c of kids.flat()) if (c != null && c !== false) el.append(c.nodeType ? c : document.createTextNode(String(c)));
  return el;
}
const $ = (s) => document.querySelector(s);
// add appends like h does: arrays flattened, null and false skipped.
function add(el, ...kids) { el.append(...kids.flat(2).filter((c) => c != null && c !== false)); return el; }
const token = () => sessionStorage.getItem("relay-token") || "";

async function api(method, path, body) {
  const opt = { method, headers: {} };
  if (token()) opt.headers.Authorization = "Bearer " + token();
  if (body !== undefined) { opt.headers["Content-Type"] = "application/json"; opt.body = JSON.stringify(body); }
  const r = await fetch(path, opt);
  if (r.status === 401) { askToken(); throw new Error("a token is required"); }
  const ct = r.headers.get("Content-Type") || "";
  const data = ct.includes("json") ? await r.json() : await r.text();
  if (!r.ok) throw new Error((data && data.error) || r.statusText);
  return data;
}

function toast(msg, err) {
  const t = $("#toast");
  t.textContent = msg; t.className = "toast" + (err ? " err" : ""); t.hidden = false;
  clearTimeout(toast.t); toast.t = setTimeout(() => (t.hidden = true), err ? 6000 : 2500);
}
async function act(fn, ok) {
  try { const r = await fn(); if (ok) toast(ok); await refresh(); return r; }
  catch (e) { toast(e.message, true); }
}

const money = (v) => (v ? "$" + v.toFixed(v < 1 ? 3 : 2) : "$0");
function dur(ns) {
  const s = Math.round(ns / 1e9);
  if (s < 60) return s + "s";
  if (s < 3600) return Math.floor(s / 60) + "m " + (s % 60) + "s";
  return Math.floor(s / 3600) + "h " + Math.floor((s % 3600) / 60) + "m";
}
function since(t) { return dur((Date.now() - new Date(t).getTime()) * 1e6); }
function stepDur(st) { const e = st.ended && !st.ended.startsWith("0001") ? new Date(st.ended) : new Date(); return dur((e - new Date(st.started)) * 1e6); }
const open = (st) => !st.ended || st.ended.startsWith("0001");
const pct = (x) => Math.round(x * 100) + "%";

// ---------- data ----------
async function refresh() {
  try {
    S.state = await api("GET", "/api/state");
    S.err = "";
  } catch (e) { S.err = e.message; }
  render();
}

let streamOn = false;
async function stream() {
  if (streamOn) return;
  streamOn = true;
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
          if (chunk.startsWith("data:")) schedule();
        }
      }
    } catch (_) { /* reconnect below */ }
    await new Promise((r) => setTimeout(r, 2000));
  }
}
let pending = null;
function schedule() { if (!pending) pending = setTimeout(() => { pending = null; refresh(); if (S.openItem) loadItem(S.openItem, true); }, 150); }

// ---------- chrome ----------
function renderChrome() {
  const st = S.state;
  const pill = $("#linestate"), btn = $("#linebtn"), andon = $("#andon");
  if (!st) { pill.textContent = S.err || "connecting"; pill.className = "pill"; return; }
  const active = st.items.filter((i) => i.status === "running").length;
  pill.textContent = st.stopped ? "line stopped" : active ? `running · ${active} at work` : "running · idle";
  pill.className = "pill " + (st.stopped ? "stopped" : "running");
  btn.textContent = st.stopped ? "Start line" : "Stop line";
  andon.hidden = !st.stopped;
  andon.replaceChildren();
  if (st.stopped) add(andon, h("strong", {}, "Line stopped."), h("span", {}, st.why || ""), h("button", { onclick: () => act(() => api("POST", "/api/line/start"), "Line started") }, "Start the line"));
  for (const b of document.querySelectorAll("#tabs button")) b.classList.toggle("on", b.dataset.view === S.view);
}

function render() {
  renderChrome();
  const v = $("#view");
  if (!S.state) { v.replaceChildren(h("p", { class: "muted" }, S.err ? "Cannot reach relay: " + S.err : "Loading…")); return; }
  const views = { line: viewLine, blueprint: viewBlueprint, models: viewModels, stats: viewStats };
  // Keep the blueprint form as typed while events arrive.
  if (S.view === "blueprint" && v.dataset.view === "blueprint" && S.draft) return;
  if (S.view === "models" && v.dataset.view === "models" && document.activeElement && v.contains(document.activeElement) && document.activeElement.tagName !== "BUTTON") return;
  v.dataset.view = S.view;
  v.replaceChildren(views[S.view]());
}

// ---------- line ----------
function agentLabel(stage) {
  const list = [stage.agent, ...(stage.cascade || [])].filter(Boolean);
  if (stage.kind === "relay" && !list.length) return "roles.worker";
  if (stage.kind === "gate") return stage.run;
  if (stage.kind === "human") return "operator";
  return list.join(" → ");
}

function viewLine() {
  const st = S.state, bp = st.factory;
  const board = h("div", { class: "board" });
  const stats = Object.fromEntries(st.stats.stages.map((s) => [s.stage, s]));
  for (const stage of bp.stages) {
    const items = st.items.filter((i) => i.stage === stage.name && ["queued", "running", "waiting"].includes(i.status));
    const running = items.filter((i) => i.status === "running").length;
    const wip = stage.wip || bp.wip || 2;
    const s = stats[stage.name] || {};
    add(board, h("section", { class: "col" },
      h("div", { class: "colhead" },
        h("div", { class: "name" }, stage.name, h("span", { class: "kind" }, stage.kind)),
        h("div", { class: "meta" },
          h("span", { title: agentLabel(stage) }, trunc(agentLabel(stage), 26)),
          stage.kind === "human" ? null : h("span", { class: "wip" + (running >= wip ? " full" : ""), title: "in progress / WIP limit" }, `${running}/${wip}`)),
        s.visits ? h("div", { class: "meta" }, h("span", {}, `pass ${pct(s.pass_rate)}`), h("span", {}, dur(s.avg_ns) + " avg")) : null),
      h("div", { class: "cards" }, items.length ? items.map(card) : h("div", { class: "empty" }, "empty"))));
  }
  const done = st.items.filter((i) => i.status === "done");
  const failed = st.items.filter((i) => ["failed", "canceled"].includes(i.status));
  add(board, 
    h("section", { class: "col end" }, h("div", { class: "colhead" }, h("div", { class: "name" }, "Done"), h("div", { class: "meta" }, `${done.length} items`)),
      h("div", { class: "cards" }, done.length ? done.slice(0, 30).map(card) : h("div", { class: "empty" }, "nothing shipped yet"))),
    h("section", { class: "col end" }, h("div", { class: "colhead" }, h("div", { class: "name" }, "Stopped"), h("div", { class: "meta" }, `${failed.length} failed or canceled`)),
      h("div", { class: "cards" }, failed.length ? failed.slice(0, 30).map(card) : h("div", { class: "empty" }, "none"))));
  const wrap = h("div", {});
  const waiting = st.items.filter((i) => i.status === "waiting");
  if (waiting.length) add(wrap, h("div", { class: "inbox" }, h("strong", {}, `${waiting.length} ${waiting.length === 1 ? "item needs" : "items need"} your decision`),
    waiting.map((i) => h("span", { class: "chip", onclick: () => loadItem(i.id) }, `${i.title} · ${i.stage}`))));
  if (!st.items.length) add(wrap, h("div", { class: "section" }, h("h2", {}, "The line is ready"),
    h("p", { class: "muted" }, `Add a work item and it walks through ${bp.stages.length} stations: ${bp.stages.map((s) => s.name).join(" → ")}. Change the stations on the Blueprint tab and the models on the Models tab.`),
    h("button", { class: "primary", onclick: newItem }, "New work item")));
  add(wrap, board);
  return wrap;
}

function trunc(s, n) { s = s || ""; return s.length > n ? s.slice(0, n - 1) + "…" : s; }

function card(it) {
  const visits = Object.values(it.visits || {}).reduce((a, b) => a + b, 0);
  const reworks = (it.history || []).filter((x) => ["fail", "rejected"].includes(x.result)).length;
  const last = (it.history || [])[it.history.length - 1];
  const c = h("div", { class: "card " + it.status, onclick: () => loadItem(it.id) },
    h("div", { class: "t" }, it.title),
    h("div", { class: "m" },
      h("span", { class: "status" }, h("span", { class: "dot " + it.status }), it.status === "running" && last ? `${last.agent || "working"} · ${stepDur(last)}` : it.status === "waiting" ? "needs your decision" : it.status),
      reworks ? h("span", { class: "rework", title: "sent back for rework" }, `↩ ${reworks}`) : null,
      it.cost_usd ? h("span", {}, money(it.cost_usd)) : null,
      it.status === "done" || it.status === "failed" ? h("span", {}, since(it.updated) + " ago") : null),
    it.status === "failed" ? h("div", { class: "m err" }, trunc(it.reason, 90)) : null);
  if (it.status === "waiting") {
    c.append(h("div", { class: "acts" },
      h("button", { class: "small primary", onclick: (e) => { e.stopPropagation(); act(() => api("POST", `/api/items/${it.id}/approve`, {}), "Approved"); } }, "Approve"),
      h("button", { class: "small", onclick: (e) => { e.stopPropagation(); reject(it); } }, "Send back")));
  }
  return c;
}

function reject(it) {
  const note = h("textarea", { placeholder: "What has to change? This becomes the rework feedback." });
  modal("Send back " + it.title, [h("div", { class: "row" }, note)], "Send back", async () => {
    await api("POST", `/api/items/${it.id}/reject`, { note: note.value });
    toast("Sent back"); refresh();
  });
}

function newItem() {
  const title = h("input", { placeholder: "Add rate limiting to the public API" });
  const desc = h("textarea", { placeholder: "What and why. Acceptance criteria help every station." });
  modal("New work item", [
    h("div", { class: "row" }, h("label", {}, "Title"), title),
    h("div", { class: "row" }, h("label", {}, "Description"), desc),
    h("p", { class: "hint" }, "It starts at the first station of the blueprint, from the repository's current commit.")],
    "Add to the line", async () => {
      if (!title.value.trim()) throw new Error("A title is required");
      await api("POST", "/api/items", { title: title.value, description: desc.value });
      toast("Queued"); refresh();
    });
  title.focus();
}

function modal(title, body, okText, onOk) {
  const m = $("#modal"), err = h("div", { class: "err" });
  const close = () => { m.hidden = true; m.replaceChildren(); };
  m.replaceChildren(h("div", { class: "box" }, h("h2", {}, title), ...body, err,
    h("div", { class: "btns" }, h("button", { class: "ghost", onclick: close }, "Cancel"),
      h("button", { class: "primary", onclick: async () => { try { await onOk(); close(); } catch (e) { err.textContent = e.message; } } }, okText))));
  m.hidden = false;
  m.onclick = (e) => { if (e.target === m) close(); };
}

// ---------- item drawer ----------
async function loadItem(id, quiet) {
  try {
    const it = await api("GET", "/api/items/" + encodeURIComponent(id));
    S.openItem = id;
    drawItem(it, quiet);
  } catch (e) { if (!quiet) toast(e.message, true); }
}

function closeDrawer() { S.openItem = null; $("#drawer").hidden = true; }

function drawItem(it, quiet) {
  const d = $("#drawer");
  const keepArt = quiet && d.querySelector(".art") ? d.querySelector(".art").dataset.name : null;
  const art = h("pre", { class: "art", hidden: true });
  const showArt = async (name) => {
    try { art.textContent = await api("GET", `/api/items/${encodeURIComponent(it.id)}/artifacts/${encodeURIComponent(name)}`); art.dataset.name = name; art.hidden = false;
      for (const c of d.querySelectorAll(".chip")) c.classList.toggle("on", c.dataset.name === name); }
    catch (e) { toast(e.message, true); }
  };
  const acts = [];
  if (it.status === "waiting") acts.push(h("button", { class: "primary", onclick: () => act(() => api("POST", `/api/items/${it.id}/approve`, {}), "Approved") }, "Approve"), h("button", { onclick: () => reject(it) }, "Send back"));
  if (["failed", "canceled"].includes(it.status)) acts.push(h("button", { class: "primary", onclick: () => act(() => api("POST", `/api/items/${it.id}/retry`), "Back in the queue") }, "Retry"));
  if (["queued", "running", "waiting"].includes(it.status)) acts.push(h("button", { class: "danger", onclick: () => act(() => api("POST", `/api/items/${it.id}/cancel`), "Canceled") }, "Cancel"));
  d.replaceChildren(h("div", {},
    h("div", { class: "head" }, h("div", {}, h("h2", {}, it.title), h("span", { class: "status" }, h("span", { class: "dot " + it.status }), `${it.status} at ${it.stage}`)),
      h("button", { class: "ghost", onclick: closeDrawer, "aria-label": "Close" }, "✕")),
    it.description ? h("div", { class: "desc" }, it.description) : null,
    it.reason ? h("p", { class: "err" }, it.reason) : null,
    h("div", { class: "chips" }, acts),
    h("div", { class: "kv" },
      h("span", {}, "Item"), h("code", {}, it.id),
      h("span", {}, "Cost"), h("span", {}, money(it.cost_usd)),
      h("span", {}, "Started from"), h("code", {}, (it.base || "").slice(0, 12)),
      it.branch ? h("span", {}, "Code on") : null, it.branch ? h("code", {}, it.branch) : null,
      it.run_ids && it.run_ids.length ? h("span", {}, "Relay runs") : null, it.run_ids && it.run_ids.length ? h("code", {}, it.run_ids.join(", ")) : null),
    h("h3", {}, "History"),
    h("ol", { class: "timeline" }, (it.history || []).map((s) => h("li", { class: open(s) ? "open" : (s.result || "").replace("-retried", "") },
      h("div", { class: "s" }, `${s.stage} · visit ${s.visit}`),
      h("div", { class: "d" }, [open(s) ? (it.status === "waiting" ? "waiting for your decision" : "in progress") : s.result, s.agent, stepDur(s), s.cost_usd ? money(s.cost_usd) : null, s.tokens ? s.tokens.toLocaleString() + " tokens" : null].filter(Boolean).join(" · ")),
      s.summary ? h("div", { class: "sum" }, s.summary) : null,
      s.artifact ? h("button", { class: "small", onclick: () => showArt(s.artifact) }, "Open " + s.artifact) : null)).reverse()),
    it.files && it.files.length ? h("h3", {}, "Documents") : null,
    h("div", { class: "chips" }, (it.files || []).map((f) => h("span", { class: "chip", "data-name": f, onclick: () => showArt(f) }, f))),
    h("div", { style: "margin-top:10px" }, art)));
  d.hidden = false;
  if (keepArt) showArt(keepArt);
}

// ---------- blueprint ----------
function viewBlueprint() {
  const st = S.state;
  if (!S.draft) S.draft = JSON.parse(JSON.stringify(st.factory));
  const bp = S.draft;
  const agents = st.agents.map((a) => a.name);
  const errBox = h("div", { class: "err" });
  const dirty = JSON.stringify(bp) !== JSON.stringify(st.factory);
  const rerender = () => { $("#view").replaceChildren(viewBlueprint()); };

  const flow = h("div", { class: "flow" });
  bp.stages.forEach((s, i) => {
    if (i) add(flow, h("span", { class: "arrow" }, "→"));
    add(flow, h("span", { class: "n" }, s.name || "(unnamed)", h("small", {}, s.kind + (s.on_fail ? ` · ↩ ${s.on_fail}` : ""))));
  });

  const field = (label, input, hint) => h("div", {}, h("label", {}, label), input, hint ? h("div", { class: "hint" }, hint) : null);
  const text = (obj, key, ph, num) => h("input", { value: obj[key] ?? "", placeholder: ph || "", type: num ? "number" : "text",
    oninput: (e) => { obj[key] = num ? (e.target.value === "" ? undefined : Number(e.target.value)) : e.target.value || undefined; } , onchange: rerender });
  const select = (obj, key, options, blank) => {
    const sel = h("select", { onchange: (e) => { obj[key] = e.target.value || undefined; rerender(); } },
      blank != null ? h("option", { value: "" }, blank) : null,
      options.map((o) => h("option", { value: o, selected: obj[key] === o }, o)));
    return sel;
  };

  const rows = bp.stages.map((s, i) => {
    const earlier = bp.stages.slice(0, i + 1).map((x) => x.name).filter(Boolean);
    const fields = [field("Name", text(s, "name", "review")), field("Kind", select(s, "kind", st.kinds))];
    if (s.kind === "agent" || s.kind === "relay") {
      fields.push(field(s.kind === "relay" ? "Worker" : "Agent", select(s, "agent", agents, s.kind === "relay" ? "roles.worker" : "choose…")));
      fields.push(field("Cascade on rework", h("input", { value: (s.cascade || []).join(", "), placeholder: "e.g. local-big, claude",
        onchange: (e) => { const v = e.target.value.split(",").map((x) => x.trim()).filter(Boolean); s.cascade = v.length ? v : undefined; rerender(); } }), "Each visit after the first uses the next agent."));
    }
    if (s.kind === "agent") {
      fields.push(field("Playbook", text(s, "playbook", "zstack:" + (s.name || "review")), st.playbooks[s.name] ? "now: " + st.playbooks[s.name] : null));
      fields.push(field("Passes when", select(s, "pass", ["output", "verdict"])));
    }
    if (s.kind === "gate") fields.push(field("Command", text(s, "run", "go test ./..."), "{branch} {base} {item} are filled in"));
    fields.push(field("On fail, send back to", select(s, "on_fail", earlier, "fail the item")));
    if (s.on_fail) fields.push(field("Max reworks", text(s, "max_rework", "2", true)));
    if (s.kind !== "human") fields.push(field("WIP limit", text(s, "wip", String(bp.wip || 2), true)));
    const move = (d) => { const j = i + d; if (j < 0 || j >= bp.stages.length) return; [bp.stages[i], bp.stages[j]] = [bp.stages[j], bp.stages[i]]; rerender(); };
    return h("div", { class: "stage" }, h("div", { class: "num" }, String(i + 1).padStart(2, "0")), h("div", { class: "grid" }, fields),
      h("div", { class: "tools" }, h("button", { class: "small", onclick: () => move(-1), disabled: i === 0, title: "Move up" }, "↑"),
        h("button", { class: "small", onclick: () => move(1), disabled: i === bp.stages.length - 1, title: "Move down" }, "↓"),
        h("button", { class: "small danger", onclick: () => { bp.stages.splice(i, 1); rerender(); }, title: "Remove" }, "✕")));
  });

  const save = async () => {
    try {
      const clean = JSON.parse(JSON.stringify(bp));
      for (const s of clean.stages) for (const k of Object.keys(s)) if (s[k] === undefined || s[k] === "" || s[k] === null) delete s[k];
      await api("PUT", "/api/config/factory", clean);
      S.draft = null; toast("Blueprint saved to " + st.config_path); refresh();
    } catch (e) { errBox.textContent = e.message; }
  };

  return h("div", {},
    h("div", { class: "section" },
      h("div", { class: "lead" }, h("div", {}, h("h2", {}, "Blueprint"), h("div", { class: "muted" }, "The stations every work item walks through, in order.")),
        h("div", { class: "chips" }, dirty ? h("button", { class: "ghost", onclick: () => { S.draft = null; rerender(); } }, "Discard changes") : null,
          h("button", { class: "primary", onclick: save, disabled: !dirty }, dirty ? "Save blueprint" : "Saved"))),
      errBox, flow),
    h("div", { class: "section" },
      h("h3", { style: "margin-top:0" }, "Line"),
      h("div", { class: "grid" },
        field("WIP per station", text(bp, "wip", "2", true), "Items a station works on at once"),
        field("Stop the line after", text(bp, "stop_after_failures", "3", true), "failed items in a row (-1: never)"),
        field("Playbooks folder", text(bp, "playbooks_dir", "~/zstack/skills"), "A zstack checkout; built-ins fill gaps"))),
    h("div", { class: "section" }, h("h3", { style: "margin-top:0" }, "Stations"), rows,
      h("div", { class: "chips", style: "margin-top:10px" },
        h("button", { onclick: () => { bp.stages.push({ name: "review-" + (bp.stages.length + 1), kind: "agent", agent: agents[0], pass: "verdict" }); rerender(); } }, "+ Agent station"),
        h("button", { onclick: () => { bp.stages.push({ name: "tests", kind: "gate", run: "make test" }); rerender(); } }, "+ Gate"),
        h("button", { onclick: () => { bp.stages.push({ name: "approve", kind: "human" }); rerender(); } }, "+ Human check"),
        h("button", { onclick: () => { bp.stages.push({ name: "build", kind: "relay" }); rerender(); } }, "+ Relay build"))));
}

// ---------- models ----------
function viewModels() {
  const st = S.state;
  const wrap = h("div", { class: "two" });
  const roleSel = (key) => h("select", { onchange: (e) => { const r = { ...st.roles, [key]: e.target.value || undefined }; act(() => api("PUT", "/api/config/roles", r), "Roles saved"); } },
    key === "escalation" ? h("option", { value: "" }, "none") : null,
    st.agents.map((a) => h("option", { value: a.name, selected: st.roles[key] === a.name }, a.name)));
  const used = {};
  for (const s of st.factory.stages) for (const a of [s.agent, ...(s.cascade || [])].filter(Boolean)) (used[a] = used[a] || []).push(s.name);
  for (const [k, v] of Object.entries(st.roles)) if (v) (used[v] = used[v] || []).push("role:" + k);

  const left = h("div", {},
    h("div", { class: "section" },
      h("div", { class: "lead" }, h("div", {}, h("h2", {}, "Agents"), h("div", { class: "muted" }, "Every model or coding CLI the line can use.")),
        h("button", { onclick: () => editAgent() }, "+ Add agent")),
      h("table", {}, h("thead", {}, h("tr", {}, h("th", {}, "Name"), h("th", {}, "Model"), h("th", {}, "Where"), h("th", {}, "Slots"), h("th", {}))),
        h("tbody", {}, st.agents.map((a) => h("tr", {},
          h("td", {}, h("strong", {}, a.name), h("div", { class: "hint" }, (used[a.name] || ["unused"]).join(", "))),
          h("td", {}, a.type === "cli" ? h("code", {}, (a.command || []).join(" ")) : h("code", {}, a.model_id)),
          h("td", {}, a.type === "openai" ? h("code", {}, a.base_url || "api.openai.com") : a.type,
            h("div", { class: "hint" }, a.type === "cli" ? "its own harness" : "harness: " + (a.harness || "relay"))),
          h("td", {}, a.max_concurrency || "∞"),
          h("td", {}, h("button", { class: "small", onclick: () => editAgent(a) }, "Edit"))))))),
    h("div", { class: "section" }, h("h3", { style: "margin-top:0" }, "Roles inside a relay build"),
      h("div", { class: "grid" }, ["planner", "worker", "escalation", "verifier"].map((k) => h("div", {}, h("label", {}, k), roleSel(k)))),
      h("p", { class: "hint" }, "A relay station uses these; its own Worker setting overrides the worker role.")));

  const right = h("div", { class: "section" }, h("h2", {}, "Run on your own hardware"), h("div", { class: "muted" }, "relay picks open-weight models that fit this machine and writes the serving files."));
  if (!S.hw) { add(right, h("p", {}, h("button", { class: "primary", onclick: loadHW }, "Check this machine"))); }
  else {
    const hw = S.hw;
    add(right, h("p", {}, hw.description));
    if (hw.plan_error) add(right, h("p", { class: "err" }, hw.plan_error));
    if (hw.plan) {
      const p = hw.plan;
      add(right, 
        h("h3", {}, `Plan: ${p.backend === "vllm" ? "vLLM (batched, prefix-cached)" : "Ollama"}`),
        h("table", {}, h("tbody", {}, p.servers.map((s) => h("tr", {}, h("td", {}, h("strong", {}, s.agent)), h("td", {}, s.model.name, h("div", { class: "hint" }, s.model.notes)), h("td", {}, h("code", {}, s.base_url)), h("td", {}, s.slots + " slots"))))),
        (p.notes || []).map((n) => h("p", { class: "hint" }, n)),
        h("p", {}, h("button", { class: "primary", onclick: () => act(async () => { const r = await api("POST", "/api/setup", {}); S.hw.wrote = r.wrote; }, "Agents added; start the servers with the commands below") }, "Add these agents and write the files")),
        hw.wrote ? h("p", { class: "hint" }, "Wrote " + hw.wrote.join(", ")) : null,
        h("h3", {}, "Then start serving"), p.commands.map((c) => h("pre", { class: "cmd" }, c)));
    }
    add(right, h("h3", {}, "Catalog"), h("table", {}, h("thead", {}, h("tr", {}, h("th", {}, "Model"), h("th", {}, "Ollama"), h("th", {}, "vLLM"))),
      h("tbody", {}, hw.catalog.map((m) => h("tr", {}, h("td", {}, m.name, h("div", { class: "hint" }, m.license)),
        h("td", {}, m.ollama_tag ? `${m.ollama_tag} · ${m.ollama_mem_gib} GB` : "–"), h("td", {}, m.vllm_repo ? `${m.vllm_mem_gib} GB VRAM` : "–"))))));
  }
  add(wrap, left, right);
  return wrap;
}

async function loadHW() { try { S.hw = await api("GET", "/api/hardware"); render(); } catch (e) { toast(e.message, true); } }

function editAgent(a) {
  const isNew = !a;
  a = a ? JSON.parse(JSON.stringify(a)) : { name: "", type: "openai", base_url: "http://localhost:11434/v1", model_id: "", max_concurrency: 4 };
  const f = {};
  const inp = (k, ph, num) => (f[k] = h("input", { value: a[k] ?? "", placeholder: ph, type: num ? "number" : "text" }));
  const type = h("select", {}, ["openai", "cli", "bedrock"].map((t) => h("option", { value: t, selected: a.type === t }, t)));
  const body = [
    h("div", { class: "row grid" }, h("div", {}, h("label", {}, "Name"), inp("name", "local-big")), h("div", {}, h("label", {}, "Type"), type)),
    h("div", { class: "row grid" }, h("div", {}, h("label", {}, "Model id"), inp("model_id", "qwen3-coder:30b")), h("div", {}, h("label", {}, "Max concurrent calls"), inp("max_concurrency", "4", true))),
    h("div", { class: "row" }, h("label", {}, "Base URL (openai type)"), inp("base_url", "http://localhost:8000/v1")),
    h("div", { class: "row grid" },
      h("div", {}, h("label", {}, "Harness (openai type)"), (f.harness = h("select", {}, ["relay", "claude-code", "codex"].map((x) => h("option", { value: x, selected: (a.harness || "relay") === x }, x))))),
      h("div", {}, h("label", {}, "Context window (tokens)"), inp("context_tokens", "32768", true))),
    h("div", { class: "row" }, h("label", {}, "API key environment variable (never the key itself)"), inp("api_key_env", "OPENROUTER_API_KEY")),
    h("div", { class: "row" }, h("label", {}, "Command (cli type, space separated)"), (f.command = h("input", { value: (a.command || []).join(" "), placeholder: "claude -p" }))),
  ];
  if (isNew) f.name.removeAttribute("disabled"); else f.name.setAttribute("disabled", "");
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
    await api("PUT", "/api/config/agents/" + encodeURIComponent(name), spec);
    toast("Agent saved"); refresh();
  });
}

// ---------- stats ----------
function viewStats() {
  const s = S.state.stats;
  const tile = (v, l) => h("div", { class: "tile" }, h("div", { class: "v" }, v), h("div", { class: "l" }, l));
  const bar = (r) => h("div", { class: "bar", title: pct(r) }, h("i", { style: `width:${Math.round(r * 100)}%` }));
  const table = (rows, withAgent) => h("table", {},
    h("thead", {}, h("tr", {}, h("th", {}, "Station"), withAgent ? h("th", {}, "Agent") : null, withAgent ? h("th", {}, "Harness") : null, h("th", {}, "Visits"), h("th", {}, "Pass rate"), h("th", {}, "Fail"), h("th", { title: "passed here, then a later station sent the item back" }, "Sent back"), h("th", {}, "Errors"), h("th", {}, "Avg time"), h("th", {}, "Cost"), h("th", {}, "Tokens"))),
    h("tbody", {}, rows.map((r) => h("tr", {}, h("td", {}, r.stage), withAgent ? h("td", {}, r.agent || "–") : null, withAgent ? h("td", {}, r.harness || "–") : null, h("td", {}, r.visits),
      h("td", {}, r.passed + r.failed ? h("div", { style: "display:flex;gap:8px;align-items:center" }, bar(r.pass_rate), pct(r.pass_rate)) : "–"),
      h("td", {}, r.failed), h("td", { class: r.sent_back ? "rework" : "" }, r.sent_back || 0), h("td", {}, r.errors), h("td", {}, r.visits ? dur(r.avg_ns) : "–"), h("td", {}, money(r.cost_usd)), h("td", {}, (r.tokens || 0).toLocaleString())))));
  return h("div", {},
    h("div", { class: "tiles" }, tile(s.done, "items done"), tile(s.failed, "failed"), tile(s.active, "on the line"),
      tile(s.done ? pct(s.first_pass_rate) : "–", "done with no rework"), tile(s.done ? dur(s.avg_lead_ns) : "–", "average lead time"),
      tile(s.done ? money(s.cost_per_done_usd) : "–", "cost per item done"), tile(money(s.total_cost_usd), "metered spend")),
    h("div", { class: "section" }, h("h3", { style: "margin-top:0" }, "By station"), table(s.stages, false)),
    h("div", { class: "section" }, h("h3", { style: "margin-top:0" }, "By station and agent"),
      h("p", { class: "hint" }, "Compare models and harnesses at the same station. A cheap model that passes often and is rarely sent back earns the first slot of the cascade."), table(s.by_agent, true)));
}

// ---------- token ----------
function askToken() {
  if ($("#modal").hidden === false) return;
  const t = h("input", { type: "password", placeholder: "paste the token relay serve printed" });
  modal("This panel needs a token", [h("div", { class: "row" }, t)], "Use token", async () => {
    sessionStorage.setItem("relay-token", t.value.trim()); refresh();
  });
}

// ---------- boot ----------
(function boot() {
  const m = location.hash.match(/token=([^&]+)/);
  if (m) { sessionStorage.setItem("relay-token", decodeURIComponent(m[1])); history.replaceState(null, "", location.pathname); }
  for (const b of document.querySelectorAll("#tabs button")) b.addEventListener("click", () => { S.view = b.dataset.view; if (S.view !== "blueprint") S.draft = null; $("#view").dataset.view = ""; render(); });
  $("#linebtn").addEventListener("click", () => act(() => api("POST", S.state && S.state.stopped ? "/api/line/start" : "/api/line/stop"), null));
  $("#newbtn").addEventListener("click", newItem);
  document.addEventListener("keydown", (e) => { if (e.key === "Escape") { $("#modal").hidden = true; closeDrawer(); } });
  refresh(); stream();
  setInterval(() => { if (S.state && S.state.items.some((i) => i.status === "running")) render(); }, 1000);
})();
