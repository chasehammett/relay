// relay control panel: the Obsidian-style pages. Files (an explorer, tabs,
// reading view with properties, outline, backlinks and a local graph),
// Graph (a force-directed graph of the line, the vault or the repo's notes,
// or its folders), the command palette, and the theme. Loaded before
// app.js; nothing here runs until app.js calls it.
"use strict";

const X = {
  root: "vault", files: {}, open: {}, // per root: file list; open folders
  tabs: [], tab: -1,                  // open files: {root, path}
  doc: null, source: false,           // the shown file, and reading vs source view
  filter: "", notes: {},              // per root: notes graph (for backlinks)
  graph: { kind: "line", root: "vault", data: null, view: null, q: "", orphans: true, ghosts: true, files: true, folders: false, depth: 0,
    link: 60, repel: 260, center: 0.04, labels: 1.1 },
};

// pref and setPref keep small per-viewer layout choices; storage can be
// missing or throw, and then the default stands.
function pref(k, d) { try { const v = localStorage.getItem("relay-" + k); return v == null ? d : JSON.parse(v); } catch (_) { return d; } }
function setPref(k, v) { try { localStorage.setItem("relay-" + k, JSON.stringify(v)); } catch (_) { /* per-viewer only */ } }
Object.assign(X, {
  pane: pref("pane", "files"),          // left sidebar: files, search, tags, marks
  left: pref("left", true), right: pref("right", true),
  search: { q: "", data: null, root: "" }, tags: {}, marks: pref("marks", []),
  find: null,                           // {line, text}: where to scroll once a file opens
});

// ---------- theme ----------
const THEMES = { void: "Void", eclipse: "Eclipse (true black)", abyss: "Abyss (teal)", daylight: "Daylight", obsidian: "Obsidian (grey)", amber: "Amber" };
function theme() { try { return localStorage.getItem("relay-theme") || "void"; } catch (_) { return "void"; } }
function setTheme(t) {
  try { localStorage.setItem("relay-theme", t); } catch (_) { /* per-viewer convenience only */ }
  document.documentElement.dataset.theme = t;
  if (X.graph.view) X.graph.view.colors();
}
document.documentElement.dataset.theme = theme();

// ---------- files ----------
async function loadTree(root, force) {
  if (X.files[root] && !force) return X.files[root];
  const r = await api("GET", "/api/tree?root=" + root);
  X.files[root] = r;
  return r;
}
async function loadNotes(root, force) {
  if (X.notes[root] && !force) return X.notes[root];
  X.notes[root] = await api("GET", "/api/graph?kind=notes&root=" + root);
  return X.notes[root];
}

// buildTree turns a flat list of paths into nested folders.
function buildTree(files) {
  const root = { name: "", path: "", dirs: new Map(), files: [] };
  for (const p of files) {
    const parts = p.split("/");
    let node = root;
    for (let i = 0; i < parts.length - 1; i++) {
      const path = parts.slice(0, i + 1).join("/");
      if (!node.dirs.has(parts[i])) node.dirs.set(parts[i], { name: parts[i], path, dirs: new Map(), files: [] });
      node = node.dirs.get(parts[i]);
    }
    node.files.push({ name: parts[parts.length - 1], path: p });
  }
  return root;
}

const EXT_ICON = { md: "◆", go: "ɢ", js: "ʝ", ts: "ʇ", json: "{}", sh: "$", yml: "≡", yaml: "≡", css: "#", html: "<>", py: "π", txt: "¶", toml: "≡", mod: "ɢ", sum: "ɢ" };
function extOf(p) { const m = /\.([^./]+)$/.exec(p); return m ? m[1].toLowerCase() : ""; }

function openFile(root, path, opts) {
  opts = opts || {};
  X.find = opts.line || opts.text ? { line: opts.line, text: opts.text } : null;
  const i = X.tabs.findIndex((t) => t.root === root && t.path === path);
  if (i >= 0) X.tab = i;
  else if (opts.newTab || X.tab < 0) { X.tabs.push({ root, path }); X.tab = X.tabs.length - 1; }
  else X.tabs[X.tab] = { root, path };
  X.root = root;
  // Reveal the file in the explorer.
  const parts = path.split("/");
  X.open[root] = X.open[root] || new Set();
  for (let k = 1; k < parts.length; k++) X.open[root].add(parts.slice(0, k).join("/"));
  if (S.view !== "files") go("files"); else paint();
  loadDoc();
}
async function loadDoc() {
  const t = X.tabs[X.tab];
  if (!t) { X.doc = null; return; }
  try {
    const d = await api("GET", `/api/file?root=${t.root}&path=${encodeURIComponent(t.path)}`);
    X.doc = Object.assign(d, { root: t.root });
    if (extOf(t.path) === "md") loadNotes(t.root).then(() => { if (S.view === "files") paint(); }).catch(() => {});
  } catch (e) { X.doc = { root: t.root, path: t.path, error: e.message }; }
  if (S.view === "files") paint();
}
function closeTab(i) {
  X.tabs.splice(i, 1);
  if (X.tab >= X.tabs.length) X.tab = X.tabs.length - 1;
  X.doc = null;
  loadDoc(); paint();
}

// resolveLink maps a [[link]] or relative link to a file, the way the
// server's notes index does: exact path, relative to the note, then the
// shortest path with that file name.
function resolveLink(root, from, target) {
  const list = (X.files[root] || {}).files || [];
  const t = target.replace(/^\//, "").trim();
  const norm = (p) => { const out = []; for (const s of p.split("/")) { if (s === "..") out.pop(); else if (s && s !== ".") out.push(s); } return out.join("/"); };
  const has = (p) => list.includes(p) ? p : list.includes(p + ".md") ? p + ".md" : "";
  let r = has(norm(t));
  if (!r && from.includes("/")) r = has(norm(from.replace(/[^/]*$/, "") + t));
  if (r) return r;
  const name = t.split("/").pop().toLowerCase();
  const hits = list.filter((p) => { const b = p.split("/").pop().toLowerCase(); return b === name || b === name + ".md"; }).sort((a, b) => a.length - b.length || a.localeCompare(b));
  return hits[0] || "";
}

function explorer() {
  const tree = X.files[X.root];
  const q = X.filter.toLowerCase();
  const open = (X.open[X.root] = X.open[X.root] || new Set());
  const cur = X.tabs[X.tab];
  const rows = [];
  const walk = (node, depth) => {
    const dirs = [...node.dirs.values()].sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
    const files = node.files.slice().sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
    for (const d of dirs) {
      const isOpen = q ? true : open.has(d.path);
      if (q && !hasMatch(d, q)) continue;
      rows.push(h("div", { class: "tr dir" + (isOpen ? " open" : ""), style: `padding-left:${8 + depth * 14}px`, onclick: () => { open.has(d.path) ? open.delete(d.path) : open.add(d.path); paint(); } },
        h("span", { class: "chev" }, "›"), d.name));
      if (isOpen) walk(d, depth + 1);
    }
    for (const f of files) {
      if (q && !f.path.toLowerCase().includes(q)) continue;
      const on = cur && cur.root === X.root && cur.path === f.path;
      const ext = extOf(f.name);
      rows.push(h("div", { class: "tr file" + (on ? " on" : ""), style: `padding-left:${22 + depth * 14}px`, title: f.path,
        onclick: (e) => openFile(X.root, f.path, { newTab: e.metaKey || e.ctrlKey }) },
        h("span", { class: "fi e-" + ext }, EXT_ICON[ext] || "·"), ext === "md" ? f.name.slice(0, -3) : f.name));
    }
  };
  const hasMatch = (d, qq) => d.files.some((f) => f.path.toLowerCase().includes(qq)) || [...d.dirs.values()].some((x) => hasMatch(x, qq));
  if (tree) walk(buildTree(tree.files), 0);
  const count = tree ? tree.files.length : 0;
  const search = h("input", { class: "tfilter", placeholder: "Filter files…", value: X.filter,
    oninput: (e) => { X.filter = e.target.value; later(function filt() { paint(); const el = document.querySelector(".tfilter"); if (el) { el.focus(); el.setSelectionRange(el.value.length, el.value.length); } }, 120); } });
  return h("aside", { class: "explorer" }, sideModes(),
    h("div", { class: "seg" }, ["vault", "repo"].map((r) => h("button", { class: X.root === r ? "on" : "", onclick: () => { X.root = r; loadTree(r).then(paint); } }, r === "vault" ? "Vault" : "Repository"))),
    search,
    h("div", { class: "tree" }, tree ? (rows.length ? rows : h("div", { class: "empty" }, X.filter ? "No match." : X.root === "vault" ? "The vault fills in as work moves down the line." : "No files.")) : h("div", { class: "empty" }, "Loading…")),
    h("div", { class: "tfoot" }, `${count.toLocaleString()} files`, tree && tree.truncated ? " (truncated)" : "",
      h("button", { class: "small ghost", title: "Reload", onclick: () => { loadTree(X.root, true).then(paint); delete X.notes[X.root]; } }, "↻")));
}

function viewFiles() {
  if (!X.files[X.root]) { loadTree(X.root).then(paint).catch((e) => toast(e.message, true)); }
  const t = X.tabs[X.tab];
  bar("Files", X.root === "vault" ? "The line as an ICM workspace in .relay/vault. Open the folder in Obsidian for the same notes." : "The repository, as git sees it. Ignored files are never served.",
    h("span", { class: "muted kbdhint" }, h("kbd", {}, "⌘O"), " open ", h("kbd", {}, "⌘⇧F"), " search"),
    t && extOf(t.path) === "md" ? h("button", { class: "ghost", onclick: () => { X.source = !X.source; paint(); } }, X.source ? "Reading view" : "Source") : null);
  const toggle = (side) => h("button", { class: "ptoggle" + (X[side] ? " on" : ""), title: (X[side] ? "Hide " : "Show ") + (side === "left" ? "the left sidebar" : "the right sidebar"),
    onclick: () => { X[side] = !X[side]; setPref(side, X[side]); paint(); } }, icon(side === "left" ? "panel" : "panelr", 16));
  const tabs = h("div", { class: "ftabs" }, toggle("left"), h("div", { class: "ftablist" }, X.tabs.map((x, i) => h("div", { class: "ftab" + (i === X.tab ? " on" : ""), title: x.root + ":" + x.path, onclick: () => { X.tab = i; X.root = x.root; X.find = null; loadDoc(); paint(); } },
    h("span", {}, x.path.split("/").pop().replace(/\.md$/, "")), h("button", { class: "x", onclick: (e) => { e.stopPropagation(); closeTab(i); } }, "×")))), toggle("right"));
  let center;
  const d = X.doc;
  const ready = t && d && !d.error && d.path === t.path;
  if (!t) center = h("div", { class: "fempty" }, h("div", { class: "big" }, "◆"), h("p", {}, "Open a note from the explorer, or press ", h("kbd", {}, "⌘O"), "."),
    X.root === "vault" ? h("button", { onclick: () => openFile("vault", "AGENTS.md") }, "Start at AGENTS.md") : h("button", { onclick: () => openFile("repo", "README.md") }, "Open README.md"));
  else if (!d || d.path !== t.path) center = h("div", { class: "fempty" }, "Loading…");
  else if (d.error) center = h("div", { class: "fempty err" }, d.error);
  else center = docBody(d);
  if (ready && X.find) { const f = X.find; X.find = null; requestAnimationFrame(() => findInDoc(f)); }
  return h("div", { class: "filesview" + (X.left ? "" : " noleft") + (X.right && ready ? "" : " noright") }, X.left ? sidePane() : null,
    h("section", { class: "fpane" }, tabs, t ? crumbs(t) : null, h("div", { class: "fscroll" }, center), ready ? statusBar(d) : null),
    X.right && ready ? rightPane(d) : null);
}

function crumbs(t) {
  const parts = t.path.split("/");
  const on = isMarked(t.root, t.path);
  return h("div", { class: "crumbs" }, h("span", { class: "muted" }, t.root === "vault" ? "vault" : "repo"),
    parts.map((p, i) => [h("span", { class: "sep" }, "/"), h("span", { class: i === parts.length - 1 ? "leaf" : "" }, p)]),
    h("button", { class: "star" + (on ? " on" : ""), title: on ? "Remove bookmark" : "Bookmark this file", onclick: () => toggleMark(t.root, t.path) }, icon("star", 15)));
}

function docBody(d) {
  if (d.binary) return h("div", { class: "fempty" }, `Binary file, ${d.size.toLocaleString()} bytes. Not shown.`);
  const head = d.truncated ? h("p", { class: "hint" }, "Showing the first 512 KB.") : null;
  if (extOf(d.path) === "md" && !X.source) {
    const body = d.text.replace(/^---\n[\s\S]*?\n---\n?/, "");
    return h("article", { class: "reading" }, head, d.note && Object.keys(d.note.properties || {}).length ? properties(d.note) : null,
      markdown(body, { root: d.root, from: d.path }));
  }
  const lines = d.text.split("\n");
  if (lines.length && lines[lines.length - 1] === "") lines.pop();
  return h("div", { class: "code" }, head, h("table", {}, h("tbody", {}, lines.map((l, i) => h("tr", {}, h("td", { class: "ln" }, i + 1), h("td", { class: "lc" }, l || " "))))));
}

function properties(note) {
  return h("div", { class: "props" }, h("div", { class: "ph" }, "Properties"),
    Object.entries(note.properties).map(([k, v]) => h("div", { class: "prop" }, h("span", { class: "pk" }, k),
      h("span", { class: "pv" }, k === "tags" ? (note.tags || []).map((t) => h("span", { class: "ptag" }, "#" + t)) : /^\d{4}-\d\d-\d\dT/.test(v) ? new Date(v).toLocaleString() : v))));
}

function rightPane(d) {
  const sections = [];
  if (extOf(d.path) === "md") {
    const heads = [...d.text.replace(/```[\s\S]*?```/g, "").matchAll(/^(#{1,4})\s+(.+)$/gm)];
    if (heads.length) sections.push(h("div", { class: "rsec" }, h("h4", {}, "Outline"),
      heads.map((m) => h("div", { class: "oline", style: `padding-left:${(m[1].length - 1) * 12}px`, onclick: () => scrollToHeading(m[2]) }, plainHeading(m[2])))));
    const g = X.notes[d.root];
    if (g) {
      const id = "note:" + d.path;
      const byId = new Map(g.nodes.map((n) => [n.id, n]));
      const back = g.edges.filter((e) => e.to === id).map((e) => byId.get(e.from)).filter(Boolean);
      const out = g.edges.filter((e) => e.from === id).map((e) => byId.get(e.to)).filter(Boolean);
      const link = (n) => h("div", { class: "blink" + (n.group === "ghost" ? " ghost" : ""), onclick: () => n.path && openFile(d.root, n.path),
        onmouseenter: (e) => n.path && hoverPreview(e.currentTarget, d.root, n.path), onmouseleave: hoverLeave }, h("span", { class: "gdot g-" + n.group }), n.label);
      sections.push(h("div", { class: "rsec" }, h("h4", {}, "Backlinks ", h("span", { class: "n" }, back.length)), back.length ? back.map(link) : h("div", { class: "hint" }, "No notes link here.")));
      sections.push(h("div", { class: "rsec" }, h("h4", {}, "Outgoing ", h("span", { class: "n" }, out.length)), out.length ? out.map(link) : h("div", { class: "hint" }, "No links.")));
      const local = localGraph(g, id);
      if (local.nodes.length > 1) {
        const c = h("canvas", { class: "localgraph" });
        sections.push(h("div", { class: "rsec" }, h("h4", {}, "Local graph"), c));
        requestAnimationFrame(() => { if (X.local) X.local.stop(); X.local = new GraphView(c, local, { small: true, focus: id, onOpen: (n) => n.path && openFile(d.root, n.path) }); });
      }
    } else sections.push(h("div", { class: "rsec hint" }, "Reading links…"));
    if (d.note && (d.note.tags || []).length) sections.push(h("div", { class: "rsec" }, h("h4", {}, "Tags"), h("div", { class: "chips" }, d.note.tags.map((t) => h("span", { class: "ptag" }, "#" + t)))));
  }
  sections.push(h("div", { class: "rsec hint" }, `${d.size.toLocaleString()} bytes · modified ${new Date(d.modified).toLocaleString()}`));
  return h("aside", { class: "rpane" }, sections);
}
// plainHeading is a heading as the reading view shows it: links by their
// label, no emphasis marks.
function plainHeading(t) {
  return t.replace(/!?\[\[([^\]|]+?)(?:\\?\|([^\]]+))?\]\]/g, (_, target, alias) => (alias || target.split("#")[0].split("/").pop()).trim())
    .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1").replace(/[*`=~]/g, "").trim();
}
function scrollToHeading(text) {
  const el = [...document.querySelectorAll(".reading h1, .reading h2, .reading h3, .reading h4")].find((x) => x.textContent.trim() === plainHeading(text));
  if (el) el.scrollIntoView({ behavior: "smooth", block: "start" });
}

function localGraph(g, id) {
  const keep = new Set([id]);
  for (const e of g.edges) { if (e.from === id) keep.add(e.to); if (e.to === id) keep.add(e.from); }
  return { nodes: g.nodes.filter((n) => keep.has(n.id)), edges: g.edges.filter((e) => keep.has(e.from) && keep.has(e.to)) };
}


// ---------- side panes (Obsidian's left sidebar) ----------
const SIDE = [["files", "Files", "files"], ["search", "Search", "search"], ["tags", "Tags", "tag"], ["marks", "Bookmarks", "star"]];
function sideModes() {
  return h("div", { class: "lmodes" }, SIDE.map(([k, label, ic]) => h("button", { class: X.pane === k ? "on" : "", title: label, "aria-label": label,
    onclick: () => openSidePane(k) }, icon(ic, 16))));
}
function openSidePane(k) {
  X.pane = k; setPref("pane", k); X.left = true; setPref("left", true);
  if (k === "tags") loadTags(X.root);
  if (S.view !== "files") go("files"); else paint();
  if (k === "search") refocus(".sq");
}
function sidePane() {
  if (X.pane === "search") return searchPane();
  if (X.pane === "tags") return tagsPane();
  if (X.pane === "marks") return marksPane();
  return explorer();
}
function rootSeg(after) {
  return h("div", { class: "seg" }, ["vault", "repo"].map((r) => h("button", { class: X.root === r ? "on" : "",
    onclick: () => { X.root = r; loadTree(r).then(() => { if (after) after(); paint(); }); } }, r === "vault" ? "Vault" : "Repository")));
}
// refocus puts the caret back in an input after a repaint replaced it. It
// runs at once (paint is synchronous, so keys typed next land) and again
// after the frame, in case a later paint replaced it once more.
function refocus(sel) {
  const f = () => { const el = document.querySelector(sel); if (el && document.activeElement !== el) { el.focus(); el.setSelectionRange(el.value.length, el.value.length); } };
  f(); requestAnimationFrame(f);
}

// Search: every word must appear; #tag or tag:x for tags, path:x for folders.
async function runSearch() {
  const q = X.search.q.trim(), root = X.root;
  if (!q) { X.search.data = null; paint(); refocus(".sq"); return; }
  try {
    const r = await api("GET", `/api/search?root=${root}&q=${encodeURIComponent(q)}`);
    if (X.search.q.trim() !== q || X.root !== root) return; // a newer query is on its way
    X.search.data = r; X.search.root = root;
  } catch (e) { X.search.data = { error: e.message }; }
  if (S.view === "files") { paint(); refocus(".sq"); }
}
function markTerms(text, q) {
  const terms = q.toLowerCase().split(/\s+/).filter((w) => w && !/^(#|tag:|path:|file:)/.test(w));
  if (!terms.length) return text;
  const re = new RegExp("(" + terms.map((t) => t.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|") + ")", "ig");
  return text.split(re).map((p, i) => (i % 2 ? h("mark", {}, p) : p));
}
function searchPane() {
  const sr = X.search, d = sr.data;
  let body;
  if (!sr.q.trim()) body = h("div", { class: "empty" }, "Every word must appear. ", h("code", {}, "#tag"), " or ", h("code", {}, "tag:x"), " for tags, ", h("code", {}, "path:x"), " for folders.");
  else if (!d) body = h("div", { class: "empty" }, "Searching…");
  else if (d.error) body = h("div", { class: "empty err" }, d.error);
  else if (!d.hits.length) body = h("div", { class: "empty" }, "No match.");
  else body = [h("div", { class: "scount" }, `${d.hits.length}${d.truncated ? "+" : ""} files`),
    d.hits.map((hit) => h("div", { class: "shit" },
      h("div", { class: "shead", title: hit.path, onclick: () => openFile(sr.root, hit.path, { text: sr.q }) },
        h("span", { class: "fi e-" + extOf(hit.path) }, EXT_ICON[extOf(hit.path)] || "·"), h("span", { class: "st" }, hit.title || hit.path.split("/").pop()),
        hit.count ? h("span", { class: "n" }, hit.count) : null),
      hit.title ? h("div", { class: "spath" }, hit.path) : null,
      (hit.lines || []).map((l) => h("div", { class: "sline", onclick: () => openFile(sr.root, hit.path, { line: l.line, text: l.text }) },
        h("span", { class: "lnum" }, l.line), h("span", {}, markTerms(l.text, sr.q))))))];
  return h("aside", { class: "explorer" }, sideModes(), rootSeg(() => { X.search.data = null; runSearch(); }),
    h("input", { class: "tfilter sq", placeholder: "Search notes and files…", value: sr.q, spellcheck: "false",
      oninput: (e) => { sr.q = e.target.value; later(function searchSoon() { runSearch(); }, 220); },
      onkeydown: (e) => { if (e.key === "Enter") runSearch(); } }),
    h("div", { class: "tree spane" }, body));
}

// Tags: nested by "/", like Obsidian's tags pane. A click searches for it.
async function loadTags(root, force) {
  if (X.tags[root] && !force) return;
  try { X.tags[root] = await api("GET", "/api/tags?root=" + root); } catch (e) { X.tags[root] = { error: e.message }; }
  if (S.view === "files" && X.pane === "tags") paint();
}
function tagTree(list) {
  const top = { kids: new Map(), count: 0 };
  for (const t of list) {
    let node = top, path = "";
    for (const part of t.tag.split("/")) {
      path = path ? path + "/" + part : part;
      if (!node.kids.has(part)) node.kids.set(part, { name: part, path, kids: new Map(), count: 0, own: 0 });
      node = node.kids.get(part);
      node.count += t.count;
    }
    node.own = t.count;
  }
  return top;
}
function tagsPane() {
  const data = X.tags[X.root];
  if (!data) loadTags(X.root);
  X.open["#tags"] = X.open["#tags"] || new Set();
  const open = X.open["#tags"];
  const rows = [];
  const walk = (node, depth) => {
    const kids = [...node.kids.values()].sort((a, b) => b.count - a.count || a.name.localeCompare(b.name));
    for (const k of kids) {
      const has = k.kids.size > 0, isOpen = open.has(k.path);
      rows.push(h("div", { class: "tr tagrow" + (isOpen ? " open" : ""), style: `padding-left:${8 + depth * 14}px`, title: "Search #" + k.path,
        onclick: () => { X.search.q = "tag:" + k.path; X.search.data = null; openSidePane("search"); runSearch(); } },
        has ? h("span", { class: "chev", onclick: (e) => { e.stopPropagation(); isOpen ? open.delete(k.path) : open.add(k.path); paint(); } }, "›") : h("span", { class: "chev" }),
        h("span", { class: "tname" }, "#" + k.name), h("span", { class: "n" }, k.count)));
      if (has && isOpen) walk(k, depth + 1);
    }
  };
  let body;
  if (!data) body = h("div", { class: "empty" }, "Reading tags…");
  else if (data.error) body = h("div", { class: "empty err" }, data.error);
  else if (!data.length) body = h("div", { class: "empty" }, "No #tags in these notes.");
  else { walk(tagTree(data), 0); body = rows; }
  return h("aside", { class: "explorer" }, sideModes(), rootSeg(() => loadTags(X.root)), h("div", { class: "tree" }, body),
    h("div", { class: "tfoot" }, data && data.length ? `${data.length} tags` : "", h("button", { class: "small ghost", title: "Reload", onclick: () => loadTags(X.root, true) }, "↻")));
}

// Bookmarks are kept per viewer, in this browser.
function isMarked(root, path) { return X.marks.some((m) => m.root === root && m.path === path); }
function toggleMark(root, path) {
  X.marks = isMarked(root, path) ? X.marks.filter((m) => !(m.root === root && m.path === path)) : X.marks.concat([{ root, path }]);
  setPref("marks", X.marks); paint();
}
function marksPane() {
  const rows = X.marks.map((m) => h("div", { class: "tr file", title: m.root + ":" + m.path, onclick: () => openFile(m.root, m.path) },
    h("span", { class: "fi e-" + extOf(m.path) }, EXT_ICON[extOf(m.path)] || "·"), h("span", { class: "tname" }, m.path.split("/").pop().replace(/\.md$/, "")),
    h("span", { class: "rootchip" }, m.root), h("button", { class: "x", title: "Remove", onclick: (e) => { e.stopPropagation(); toggleMark(m.root, m.path); } }, "×")));
  return h("aside", { class: "explorer" }, sideModes(), h("div", { class: "tree" }, rows.length ? rows : h("div", { class: "empty" }, "No bookmarks yet. Use the star beside a file's path.")));
}

// ---------- reading helpers ----------
// findInDoc scrolls to a search hit once its file is shown and flashes it.
function findInDoc(f) {
  let el = null;
  if (f.line) el = [...document.querySelectorAll(".code td.ln")].find((x) => Number(x.textContent) === f.line);
  if (el) el = el.parentElement;
  if (!el && f.text) {
    const want = f.text.replace(/[*_`#>\[\]=~]/g, "").replace(/^[-+\d.)\s]+/, "").trim().toLowerCase().slice(0, 40);
    const words = want.split(/\s+/).filter(Boolean);
    el = [...document.querySelectorAll(".reading p, .reading li, .reading h1, .reading h2, .reading h3, .reading h4, .reading td, .reading pre, .code tr")]
      .find((x) => { const t = x.textContent.toLowerCase(); return want && (t.includes(want) || words.every((w) => t.includes(w))); });
  }
  if (!el) return;
  el.scrollIntoView({ block: "center" });
  el.classList.add("flash");
  setTimeout(() => el.classList.remove("flash"), 1600);
}

// statusBar is Obsidian's: backlinks, words and characters for a note;
// lines and size for anything else.
function statusBar(d) {
  if (d.binary) return h("div", { class: "fstatus" }, `${d.size.toLocaleString()} bytes`);
  const parts = [];
  if (extOf(d.path) === "md") {
    const g = X.notes[d.root];
    if (g) { const id = "note:" + d.path; parts.push(`${g.edges.filter((e) => e.to === id).length} backlinks`); }
    const body = d.text.replace(/^---\n[\s\S]*?\n---\n?/, "");
    const words = (body.replace(/```[\s\S]*?```/g, " ").match(/[\p{L}\p{N}][\p{L}\p{N}'’-]*/gu) || []).length;
    parts.push(`${words.toLocaleString()} words`, `${body.length.toLocaleString()} characters`);
  } else {
    parts.push(`${(d.text.match(/\n/g) || []).length + (d.text && !d.text.endsWith("\n") ? 1 : 0)} lines`, `${d.size.toLocaleString()} bytes`);
  }
  return h("div", { class: "fstatus" }, parts.map((p) => h("span", {}, p)));
}

// Page preview: hovering a [[link]] shows the note in a card, like
// Obsidian's page preview. The card stays while the pointer is on it.
const PREVIEW = { cache: new Map(), timer: 0, hide: 0, el: null };
async function fetchNote(root, path) {
  const key = root + ":" + path;
  if (!PREVIEW.cache.has(key)) PREVIEW.cache.set(key, api("GET", `/api/file?root=${root}&path=${encodeURIComponent(path)}`).catch((e) => ({ error: e.message })));
  if (PREVIEW.cache.size > 200) PREVIEW.cache.delete(PREVIEW.cache.keys().next().value);
  return PREVIEW.cache.get(key);
}
function section(text, heading) {
  if (!heading) return text;
  const lines = text.split("\n"), want = heading.trim().toLowerCase();
  const at = lines.findIndex((l) => /^#{1,6}\s/.test(l) && l.replace(/^#+\s*/, "").trim().toLowerCase() === want);
  if (at < 0) return text;
  const lvl = lines[at].match(/^#+/)[0].length;
  let end = lines.length;
  for (let i = at + 1; i < lines.length; i++) { const m = lines[i].match(/^(#+)\s/); if (m && m[1].length <= lvl) { end = i; break; } }
  return lines.slice(at, end).join("\n");
}
function hoverPreview(anchor, root, path, heading) {
  clearTimeout(PREVIEW.timer); clearTimeout(PREVIEW.hide);
  PREVIEW.timer = setTimeout(async () => {
    const d = await fetchNote(root, path);
    if (!anchor.isConnected || !anchor.matches(":hover")) return;
    if (!PREVIEW.el) {
      PREVIEW.el = h("div", { class: "hoverpv", onmouseenter: () => clearTimeout(PREVIEW.hide), onmouseleave: hoverLeave });
      document.body.append(PREVIEW.el);
    }
    const pv = PREVIEW.el;
    pv.replaceChildren(h("div", { class: "pvhead" }, h("span", { class: "fi e-" + extOf(path) }, EXT_ICON[extOf(path)] || "·"), path,
      h("button", { class: "small ghost", onclick: () => { pv.hidden = true; openFile(root, path); } }, "Open")));
    let text = d.error ? "" : d.binary ? "" : section(d.text.replace(/^---\n[\s\S]*?\n---\n?/, ""), heading);
    const cut = text.length > 4000;
    if (cut) text = text.slice(0, 4000);
    add(pv, h("div", { class: "pvbody" }, d.error ? h("p", { class: "err" }, d.error) : d.binary ? h("p", { class: "muted" }, "Binary file.") :
      extOf(path) === "md" ? markdown(text, { root, from: path, depth: 2 }) : h("pre", {}, h("code", {}, text)), cut ? h("p", { class: "hint" }, "…") : null));
    const r = anchor.getBoundingClientRect();
    pv.hidden = false;
    const w = Math.min(460, innerWidth - 24);
    pv.style.cssText = `width:${w}px;left:${Math.max(12, Math.min(r.left, innerWidth - w - 12))}px;` +
      (r.bottom + 340 < innerHeight ? `top:${r.bottom + 6}px` : `bottom:${innerHeight - r.top + 6}px`);
  }, 350);
}
function hoverLeave() {
  clearTimeout(PREVIEW.timer);
  PREVIEW.hide = setTimeout(() => { if (PREVIEW.el && !PREVIEW.el.matches(":hover")) PREVIEW.el.hidden = true; }, 250);
}

// embedBlock renders ![[note]] or ![[note#Heading]] inside the note, as
// Obsidian does. Embeds nest two deep; a note can't embed itself.
const IMG_EXT = new Set(["png", "jpg", "jpeg", "gif", "webp", "svg"]);
function embedBlock(raw, ctx) {
  const [target, alias] = raw.split("|");
  const [file, heading] = target.split("#");
  const to = resolveLink(ctx.root, ctx.from, file.trim());
  const depth = (ctx.depth || 0) + 1;
  const name = (alias || file.split("/").pop()).trim();
  if (!to) return h("div", { class: "embed missing" }, `![[${target}]] not found`);
  if (IMG_EXT.has(extOf(to))) return h("div", { class: "embed img" }, h("a", { class: "wl", href: "#", onclick: (e) => { e.preventDefault(); openFile(ctx.root, to); } }, "🖼 " + name));
  if (to === ctx.from || depth > 2) return h("div", { class: "embed missing" }, `![[${target}]] (not embedded again)`);
  const body = h("div", { class: "ebody" }, h("p", { class: "muted" }, "Loading…"));
  fetchNote(ctx.root, to).then((d) => {
    if (d.error || d.binary) { body.replaceChildren(h("p", { class: "muted" }, d.error || "Binary file.")); return; }
    const text = section(d.text.replace(/^---\n[\s\S]*?\n---\n?/, ""), heading);
    body.replaceChildren(extOf(to) === "md" ? markdown(text, { root: ctx.root, from: to, depth }) : h("pre", {}, h("code", {}, text)));
  });
  return h("div", { class: "embed" }, h("div", { class: "ehead" }, h("a", { class: "wl", href: "#", onclick: (e) => { e.preventDefault(); openFile(ctx.root, to); } }, name + (heading ? " › " + heading : ""))), body);
}

// ---------- graph ----------
const GROUPS = {
  stage: ["Station", "--accent"], agent: ["Agent", "--gate"], item: ["Item", "--run"], file: ["File", "--muted"], visit: ["Visit", "--wait"],
  note: ["Note", "--ink2"], catalog: ["Catalog", "--human"], ghost: ["Unresolved", "--line2"], folder: ["Folder", "--accent"],
};

async function loadGraph() {
  const G = X.graph;
  try {
    if (G.kind === "folders") {
      const t = await loadTree(G.root);
      G.data = folderGraph(t.files);
    } else {
      G.data = await api("GET", G.kind === "line" ? "/api/graph?kind=line" : "/api/graph?kind=notes&root=" + G.root);
    }
  } catch (e) { G.data = { nodes: [], edges: [], error: e.message }; }
  if (S.view === "graph") paint();
}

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

function viewGraph() {
  const G = X.graph;
  if (!G.data) loadGraph();
  bar("Graph", { line: "The line: stations, the agents that work them, items, and the files they changed.", notes: "Notes and the links between them, like Obsidian's graph view.", folders: "The folder and file structure." }[G.kind],
    h("button", { class: "ghost", onclick: () => loadGraph() }, "↻ Refresh"));
  const data = graphFiltered();
  const canvas = h("canvas", { class: "graph" });
  const seg = (val, opts, key) => h("div", { class: "seg" }, opts.map(([v, l]) => h("button", { class: G[key] === v ? "on" : "", onclick: () => { G[key] = v; G.data = null; if (G.view) G.view.stop(); G.view = null; paint(); } }, l)));
  const tog = (key, label) => h("label", { class: "check" }, h("input", { type: "checkbox", checked: G[key], onchange: (e) => { G[key] = e.target.checked; repaintGraph(); } }), label);
  const slider = (key, label, min, max, step) => h("div", { class: "sl" }, h("label", {}, label), h("input", { type: "range", min, max, step, value: G[key],
    oninput: (e) => { G[key] = Number(e.target.value); if (G.view) G.view.forces(G); } }));
  const present = new Set(data.nodes.map((n) => n.group));
  const controls = h("div", { class: "gctl panel" },
    seg(G.kind, [["line", "Line"], ["notes", "Notes"], ["folders", "Folders"]], "kind"),
    G.kind !== "line" ? seg(G.root, [["vault", "Vault"], ["repo", "Repository"]], "root") : null,
    h("input", { class: "gsearch", placeholder: "Search nodes…", value: G.q, oninput: (e) => { G.q = e.target.value; later(function gq() { repaintGraph(); const el = document.querySelector(".gsearch"); if (el) { el.focus(); el.setSelectionRange(el.value.length, el.value.length); } }, 200); } }),
    h("details", { open: true }, h("summary", {}, "Filters"), tog("orphans", "Orphans"), G.kind === "notes" ? tog("ghosts", "Unresolved links") : null, G.kind === "line" ? tog("files", "Changed files") : null),
    h("details", { open: true }, h("summary", {}, "Groups"), h("div", { class: "legend" }, Object.entries(GROUPS).filter(([k]) => present.has(k)).map(([k, [label]]) => h("span", {}, h("span", { class: "gdot g-" + k }), label)))),
    h("details", {}, h("summary", {}, "Forces"), slider("repel", "Repel", 40, 800, 10), slider("link", "Link distance", 20, 200, 5), slider("center", "Center", 0, 0.2, 0.005), slider("labels", "Label zoom", 0.3, 3, 0.1)),
    h("div", { class: "hint" }, `${data.nodes.length} nodes · ${data.edges.length} links`, G.data && G.data.truncated ? " · truncated" : "", G.data && G.data.error ? " · " + G.data.error : ""));
  const wrap = h("div", { class: "graphwrap" }, canvas, controls, G.data ? (data.nodes.length ? null : h("div", { class: "gempty" }, G.kind === "notes" ? "No notes here yet." : "Nothing to draw yet.")) : h("div", { class: "gempty" }, "Loading…"));
  requestAnimationFrame(() => {
    if (G.view) G.view.stop();
    G.view = new GraphView(canvas, data, { forces: G, onOpen: openNode, prev: G.positions });
  });
  return wrap;
}
function repaintGraph() { if (X.graph.view) X.graph.positions = X.graph.view.positions(); paint(); }
function openNode(n) {
  if (n.path) return openFile(n.root || "repo", n.path);
  if (n.id.startsWith("item:")) return openItem(n.id.slice(5));
  if (n.id.startsWith("stage:")) return go("blueprint");
  if (n.id.startsWith("agent:")) return go("models");
}

// GraphView is a small force-directed graph on a canvas: Barnes-Hut
// repulsion, spring links, a pull to the center, pan, zoom, drag, and a
// hover that lights a node's neighbors and dims the rest.
class GraphView {
  constructor(canvas, data, opts) {
    this.c = canvas; this.o = opts || {}; this.ctx = canvas.getContext("2d");
    this.f = Object.assign({ link: 60, repel: 260, center: 0.04, labels: 1.1 }, this.o.forces || {});
    if (this.o.small) Object.assign(this.f, { link: 40, repel: 160, center: 0.08, labels: 0.4 });
    const prev = this.o.prev || {};
    const n = data.nodes.length;
    this.nodes = data.nodes.map((d, i) => {
      const p = prev[d.id], a = i * 2.399963, r = 12 * Math.sqrt(i + 1);
      return Object.assign({}, d, { x: p ? p.x : Math.cos(a) * r, y: p ? p.y : Math.sin(a) * r, vx: 0, vy: 0, deg: 0 });
    });
    this.by = new Map(this.nodes.map((x) => [x.id, x]));
    this.edges = data.edges.map((e) => ({ s: this.by.get(e.from), t: this.by.get(e.to), kind: e.kind })).filter((e) => e.s && e.t);
    this.adj = new Map(this.nodes.map((x) => [x.id, new Set()]));
    for (const e of this.edges) { e.s.deg++; e.t.deg++; this.adj.get(e.s.id).add(e.t.id); this.adj.get(e.t.id).add(e.s.id); }
    this.k = 1; this.tx = 0; this.ty = 0; this.alpha = n > 0 ? 1 : 0; this.hover = null; this.drag = null;
    this.colors();
    this.resize(); this.bind();
    this.fitted = false;
    const loop = () => { if (this.dead) return; this.tick(); this.draw(); this.raf = requestAnimationFrame(loop); };
    this.raf = requestAnimationFrame(loop);
  }
  colors() {
    const cs = getComputedStyle(document.documentElement);
    const v = (name) => cs.getPropertyValue(name).trim() || "#888";
    this.col = {}; for (const [g, [, c]] of Object.entries(GROUPS)) this.col[g] = v(c);
    this.ink = v("--ink"); this.muted = v("--muted"); this.line = v("--line2"); this.accent = v("--accent"); this.bad = v("--bad"); this.bg = v("--bg");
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
  stop() { this.dead = true; cancelAnimationFrame(this.raf); if (this.ro) this.ro.disconnect(); }
  resize() {
    const r = this.c.getBoundingClientRect(), dpr = window.devicePixelRatio || 1;
    this.w = Math.max(50, r.width); this.h = Math.max(50, r.height);
    this.c.width = this.w * dpr; this.c.height = this.h * dpr;
    this.ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  }
  bind() {
    this.ro = new ResizeObserver(() => this.resize()); this.ro.observe(this.c);
    const pt = (e) => { const r = this.c.getBoundingClientRect(); return { x: (e.clientX - r.left - this.w / 2 - this.tx) / this.k, y: (e.clientY - r.top - this.h / 2 - this.ty) / this.k, sx: e.clientX, sy: e.clientY }; };
    const hit = (p) => { let best = null, bd = Infinity; for (const n of this.nodes) { const d = (n.x - p.x) ** 2 + (n.y - p.y) ** 2, r = this.radius(n) + 4 / this.k; if (d < r * r && d < bd) { best = n; bd = d; } } return best; };
    this.c.addEventListener("pointerdown", (e) => {
      const p = pt(e), n = hit(p);
      this.c.setPointerCapture(e.pointerId);
      this.drag = n ? { node: n, moved: false } : { pan: true, sx: e.clientX, sy: e.clientY, tx: this.tx, ty: this.ty, moved: false };
    });
    this.c.addEventListener("pointermove", (e) => {
      const p = pt(e);
      if (this.drag) {
        this.drag.moved = true;
        if (this.drag.node) { this.drag.node.x = p.x; this.drag.node.y = p.y; this.drag.node.vx = this.drag.node.vy = 0; this.alpha = Math.max(this.alpha, 0.3); }
        else { this.tx = this.drag.tx + e.clientX - this.drag.sx; this.ty = this.drag.ty + e.clientY - this.drag.sy; }
        return;
      }
      const n = hit(p);
      if (n !== this.hover) { this.hover = n; this.c.style.cursor = n ? "pointer" : "grab"; this.c.title = n ? n.label + (n.meta ? " · " + n.meta : "") + (n.path ? "\n" + n.path : "") : ""; }
    });
    this.c.addEventListener("pointerup", () => {
      const d = this.drag; this.drag = null;
      if (d && d.node && !d.moved && this.o.onOpen) this.o.onOpen(d.node);
    });
    this.c.addEventListener("pointerleave", () => { this.hover = null; });
    this.c.addEventListener("wheel", (e) => {
      e.preventDefault();
      const r = this.c.getBoundingClientRect(), mx = e.clientX - r.left - this.w / 2, my = e.clientY - r.top - this.h / 2;
      const k2 = Math.min(6, Math.max(0.1, this.k * Math.exp(-e.deltaY * 0.0015)));
      this.tx = mx - (mx - this.tx) * k2 / this.k; this.ty = my - (my - this.ty) * k2 / this.k; this.k = k2;
    }, { passive: false });
  }
  radius(n) { return (this.o.small ? 3 : 4) + Math.min(14, Math.sqrt(n.deg) * 2.2) + (n.id === this.o.focus ? 3 : 0); }
  tick() {
    if (this.alpha < 0.002) return;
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
    this.alpha *= 0.985;
    if (!this.fitted && this.alpha < 0.35) this.fit();
  }
  fit() {
    this.fitted = true;
    if (this.o.prev && Object.keys(this.o.prev).length) return;
    let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
    for (const n of this.nodes) { x0 = Math.min(x0, n.x); y0 = Math.min(y0, n.y); x1 = Math.max(x1, n.x); y1 = Math.max(y1, n.y); }
    if (!isFinite(x0)) return;
    const pad = this.o.small ? 0.62 : 0.85;
    const k = Math.min(2, pad * Math.min(this.w / Math.max(1, x1 - x0), this.h / Math.max(1, y1 - y0)));
    this.k = k; this.tx = -(x0 + x1) / 2 * k; this.ty = -(y0 + y1) / 2 * k;
  }
  draw() {
    const ctx = this.ctx, k = this.k;
    ctx.clearRect(0, 0, this.w, this.h);
    ctx.save(); ctx.translate(this.w / 2 + this.tx, this.h / 2 + this.ty); ctx.scale(k, k);
    const hv = this.hover, near = hv ? this.adj.get(hv.id) : null;
    const lit = (n) => !hv || n === hv || near.has(n.id) || n.id === this.o.focus;
    for (const e of this.edges) {
      const on = hv && (e.s === hv || e.t === hv);
      ctx.globalAlpha = hv ? (on ? 0.95 : 0.08) : 0.45;
      ctx.strokeStyle = e.kind === "rework" ? this.bad : on ? this.accent : this.line;
      ctx.lineWidth = (e.kind === "rework" ? 1.6 : on ? 1.4 : 1) / Math.sqrt(k);
      ctx.setLineDash(e.kind === "rework" ? [5 / k, 4 / k] : []);
      ctx.beginPath();
      if (e.s === e.t) { ctx.arc(e.s.x, e.s.y - 14, 10, 0, Math.PI * 2); }
      else { ctx.moveTo(e.s.x, e.s.y); ctx.lineTo(e.t.x, e.t.y); }
      ctx.stroke();
      if (!this.o.small && (e.kind === "pass" || e.kind === "rework") && e.s !== e.t) arrow(ctx, e.s, e.t, this.radius(e.t), k);
    }
    ctx.setLineDash([]);
    for (const n of this.nodes) {
      ctx.fillStyle = this.col[n.group] || this.muted;
      if (n.group !== "ghost") { // a glow, so linked notes read as stars
        const g = this.radius(n) * 3.2;
        ctx.globalAlpha = lit(n) ? (n === hv ? 0.85 : 0.45) : 0.06;
        ctx.drawImage(this.halo(ctx.fillStyle), n.x - g, n.y - g, g * 2, g * 2);
      }
      ctx.globalAlpha = lit(n) ? 1 : 0.18;
      ctx.beginPath(); ctx.arc(n.x, n.y, this.radius(n), 0, Math.PI * 2); ctx.fill();
      if (n.group === "ghost") { ctx.strokeStyle = this.muted; ctx.lineWidth = 1 / k; ctx.stroke(); }
      if (n === hv || n.id === this.o.focus) { ctx.strokeStyle = this.accent; ctx.lineWidth = 2 / k; ctx.stroke(); }
      if (n.meta === "running") { ctx.strokeStyle = this.col.item; ctx.globalAlpha = 0.4 + 0.4 * Math.sin(Date.now() / 250); ctx.lineWidth = 3 / k; ctx.beginPath(); ctx.arc(n.x, n.y, this.radius(n) + 4, 0, Math.PI * 2); ctx.stroke(); }
    }
    const showAll = k >= this.f.labels;
    ctx.font = `${12 / Math.max(k, 0.6)}px "Mona Sans", Inter, system-ui, sans-serif`; ctx.textAlign = "center"; ctx.textBaseline = "top";
    for (const n of this.nodes) {
      const big = n.deg >= 6 || n.group === "stage";
      if (!(n === hv || (hv && near.has(n.id)) || showAll || (big && k > this.f.labels * 0.55) || n.id === this.o.focus)) continue;
      ctx.globalAlpha = lit(n) ? (n === hv ? 1 : 0.85) : 0.15;
      ctx.fillStyle = this.ink;
      ctx.fillText(n.label.length > 32 ? n.label.slice(0, 31) + "…" : n.label, n.x, n.y + this.radius(n) + 3 / k);
    }
    ctx.restore(); ctx.globalAlpha = 1;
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

// ---------- command palette ----------
function commands() {
  const st = S.state;
  const list = VIEWS.map(([id, label], i) => ({ name: "Go to " + label, hint: String(i + 1), run: () => go(id) }));
  list.push({ name: "New work item", hint: "N", run: newItem });
  if (st) list.push({ name: st.stopped ? "Start the line" : "Stop the line", run: () => act(() => api("POST", st.stopped ? "/api/line/start" : "/api/line/stop"), st.stopped ? "Line started" : "Line stopped") });
  list.push({ name: "Open the vault entry (AGENTS.md)", run: () => openFile("vault", "AGENTS.md") });
  list.push({ name: "Open lessons", run: () => openFile("vault", "LESSONS.md") });
  list.push({ name: "Graph: line", run: () => { X.graph.kind = "line"; X.graph.data = null; go("graph"); } });
  list.push({ name: "Graph: vault notes", run: () => { X.graph.kind = "notes"; X.graph.root = "vault"; X.graph.data = null; go("graph"); } });
  list.push({ name: "Graph: repository notes", run: () => { X.graph.kind = "notes"; X.graph.root = "repo"; X.graph.data = null; go("graph"); } });
  list.push({ name: "Graph: folder structure", run: () => { X.graph.kind = "folders"; X.graph.data = null; go("graph"); } });
  list.push({ name: "Copy the blueprint as Mermaid", run: () => navigator.clipboard.writeText(S.state.mermaid).then(() => toast("Mermaid copied")) });
  for (const [t, label] of Object.entries(THEMES)) if (t !== theme()) list.push({ name: "Theme: " + label, run: () => setTheme(t) });
  if (st) for (const it of st.items.slice().sort((a, b) => new Date(b.updated) - new Date(a.updated)).slice(0, 40))
    list.push({ name: "Item: " + it.title, hint: it.status, run: () => openItem(it.id) });
  return list;
}
function fuzzy(q, text) {
  q = q.toLowerCase(); text = text.toLowerCase();
  if (!q) return 1;
  let i = 0, score = 0, run = 0;
  for (let j = 0; j < text.length && i < q.length; j++) {
    if (text[j] === q[i]) { i++; run++; score += run * 2 + (j === 0 || /[\s/:._-]/.test(text[j - 1]) ? 6 : 0); } else run = 0;
  }
  return i === q.length ? score - text.length * 0.02 : 0;
}
// palette opens the command palette, the theme picker, or the quick switcher
// over files.
async function palette(mode) {
  const box = $("#palette");
  let items = [];
  if (mode === "files") {
    try { await Promise.all([loadTree("vault"), loadTree("repo")]); } catch (_) { /* show what loaded */ }
    for (const r of ["vault", "repo"]) for (const p of (X.files[r] || { files: [] }).files) items.push({ name: p, hint: r, run: () => openFile(r, p) });
  } else if (mode === "themes") {
    items = Object.entries(THEMES).map(([t, label]) => ({ name: label, hint: t === theme() ? "current" : "", run: () => setTheme(t) }));
  } else items = commands();
  let sel = 0, shown = [];
  const input = h("input", { placeholder: mode === "files" ? "Find a file…" : mode === "themes" ? "Pick a theme…" : "Type a command…" });
  const list = h("div", { class: "plist" });
  const draw = () => {
    const q = input.value.trim();
    shown = items.map((x) => [fuzzy(q, x.name), x]).filter(([s]) => s > 0).sort((a, b) => b[0] - a[0]).slice(0, 60).map(([, x]) => x);
    sel = Math.min(sel, Math.max(0, shown.length - 1));
    list.replaceChildren(...(shown.length ? shown.map((x, i) => h("div", { class: "pitem" + (i === sel ? " on" : ""), onmousemove: () => { if (sel !== i) { sel = i; draw(); } }, onclick: () => choose(i) },
      h("span", {}, x.name), x.hint ? h("span", { class: "phint" }, x.hint) : null)) : [h("div", { class: "pempty" }, "No match.")]));
    const on = list.querySelector(".on"); if (on) on.scrollIntoView({ block: "nearest" });
  };
  const close = () => { box.hidden = true; box.replaceChildren(); };
  const choose = (i) => { const x = shown[i]; close(); if (x) x.run(); };
  input.addEventListener("input", () => { sel = 0; draw(); });
  input.addEventListener("keydown", (e) => {
    if (e.key === "ArrowDown") { e.preventDefault(); sel = Math.min(sel + 1, shown.length - 1); draw(); }
    else if (e.key === "ArrowUp") { e.preventDefault(); sel = Math.max(sel - 1, 0); draw(); }
    else if (e.key === "Enter") { e.preventDefault(); choose(sel); }
    else if (e.key === "Escape") { e.preventDefault(); close(); }
  });
  box.replaceChildren(h("div", { class: "pbox" }, input, list, h("div", { class: "pfoot" }, "↑↓ to move · ↵ to open · esc to close")));
  box.onclick = (e) => { if (e.target === box) close(); };
  box.hidden = false;
  draw(); input.focus();
}
