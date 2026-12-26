// The Skills and Repo pages. Loaded before app.js; shares its helpers.
"use strict";

Object.assign(X, {
  skills: { list: null, q: "", pack: "", at: null, text: "", error: "" },
  repo: { data: null, pick: new Set(), q: "" },
  flows: { data: null, least: 80, merge: false, own: false },
});

const PACKS = {
  project: ["This repo", "Skills in the repository's .claude/skills or .agents/skills."], playbooks: ["Your folder", "Skills in the playbooks folder set on Blueprint."],
  home: ["Your computer", "Skills in your home folder."], zstack: ["zstack", "Chase Hammett. Sizes a task and picks the skill for each stage."],
  pstack: ["pstack", "Lauren Tan. Engineering principles, TDD, adversarial review, parallel work."], gstack: ["gstack", "Garry Tan. Plan reviews, QA, shipping, design, security."],
  astack: ["astack", "Andy Zhang. Repository docs, lessons and cleanup."], mstack: ["mstack", "Mayank Kumar. Decision cards, flow maps, permissions."],
  icm: ["ICM Architect", "Jake Van Clief. Turns a process or folder into a workspace agents can walk."],
};

async function loadSkills() {
  const K = X.skills;
  try { K.list = await api("GET", "/api/skills"); K.error = ""; } catch (e) { K.error = e.message; }
  if (S.view === "skills") paint();
}
async function readSkill(k) {
  const K = X.skills; K.at = k.path; K.text = "";
  paint();
  try { const r = await api("GET", "/api/skill?path=" + encodeURIComponent(k.path)); if (K.at === k.path) { K.text = r.text; paint(); } } catch (e) { toast(e.message, true); }
}
// giveSkill saves the blueprint with the skill on a station: as its
// playbook, which replaces the station's instructions, or beside it.
function giveSkill(k, stage, how) {
  const bp = JSON.parse(JSON.stringify(S.state.factory)), x = bp.stages.find((s) => s.name === stage);
  if (!x) return;
  if (how === "playbook") x.playbook = k.ref;
  else if (how === "remove") { x.skills = (x.skills || []).filter((r) => r !== k.ref); if (!x.skills.length) delete x.skills; if (x.playbook === k.ref) delete x.playbook; }
  else x.skills = [...new Set([...(x.skills || []), k.ref])];
  act(() => api("PUT", "/api/config/factory", bp), how === "remove" ? `Removed from ${stage}` : `${stage} now uses ${k.name}`).then(loadSkills);
}

function viewSkills() {
  const K = X.skills;
  bar("Skills", K.list ? `${K.list.length} skills any station can use. The packs are built in; your own are picked up from disk.` : "Loading…");
  if (K.error) return h("p", { class: "err" }, K.error);
  if (!K.list) return h("div", { class: "empty" }, "Loading…");
  const count = {}; for (const k of K.list) count[k.pack] = (count[k.pack] || 0) + 1;
  const words = K.q.toLowerCase().split(/\s+/).filter(Boolean);
  const list = K.list.filter((k) => (!K.pack || k.pack === K.pack) && words.every((w) => (k.name + " " + k.description).toLowerCase().includes(w)));
  if (words.length) list.sort((a, b) => b.name.includes(words[0]) - a.name.includes(words[0])); // a name beats a mention
  if (!K.at && K.list.length) { const first = K.list.find((k) => k.name === "tdd") || K.list[0]; setTimeout(() => readSkill(first)); }
  const k = K.list.find((x) => x.path === K.at);
  const search = h("input", { class: "sfind", placeholder: "Find a skill…", value: K.q, "aria-label": "Find a skill", oninput: (e) => { K.q = e.target.value; const at = e.target.selectionStart; paint(); const n = document.querySelector(".sfind"); n.focus(); n.setSelectionRange(at, at); } });
  const stations = S.state.factory.stages.filter((x) => x.kind === "agent" || x.kind === "relay");
  const side = h("section", { class: "panel sklist" },
    h("div", { class: "skfilter" }, search, h("div", { class: "chips" }, h("button", { class: "chip" + (K.pack ? "" : " on"), onclick: () => { K.pack = ""; paint(); } }, "All"),
      Object.keys(PACKS).filter((p) => count[p]).map((p) => h("button", { class: "chip" + (K.pack === p ? " on" : ""), title: PACKS[p][1], onclick: () => { K.pack = K.pack === p ? "" : p; paint(); } }, `${PACKS[p][0]} ${count[p]}`)))),
    h("ul", {}, list.length ? list.map((x) => h("li", {}, h("button", { class: "skitem" + (x.path === K.at ? " on" : ""), onclick: () => readSkill(x) },
      h("span", { class: "skname" }, x.name, x.used_by.length ? h("span", { class: "tag k-relay" }, x.used_by.join(", ")) : null, (x.warnings || []).length ? h("span", { class: "tag warn" }, "look first") : null),
      h("span", { class: "skdesc" }, trunc(x.description, 110))))) : h("li", { class: "empty" }, "No skill matches.")));
  let body = h("div", { class: "empty" }, "Pick a skill to read it.");
  if (k) {
    const pick = h("select", { "aria-label": "Station" }, stations.map((x) => h("option", { value: x.name }, x.name)));
    body = [h("header", { class: "skhead" }, h("div", { class: "lead" }, h("h2", {}, k.name), h("span", { class: "tag k-agent" }, (PACKS[k.pack] || [k.pack])[0])),
      h("p", { class: "muted" }, k.description),
      h("div", { class: "skuse" }, pick, h("button", { class: "primary", onclick: () => giveSkill(k, pick.value, "add") }, "Add to station"),
        h("button", { title: "Replaces the station's instructions with this skill", onclick: () => giveSkill(k, pick.value, "playbook") }, "Use as its playbook"),
        k.used_by.map((x) => h("button", { class: "ghost", onclick: () => giveSkill(k, x, "remove") }, `Remove from ${x}`))),
      k.needs_tools ? h("p", { class: "hint" }, "This skill also calls its pack's own command-line tools. Relay gives stations the method only, so those steps are skipped.") : null,
      (k.warnings || []).length ? h("div", { class: "callout c-warning" }, h("div", { class: "ctitle" }, "Read this one before you use it"), "It " + k.warnings.join(", and it ") + ".") : null),
      h("div", { class: "skbody reading" }, K.text ? markdown(K.text) : h("p", { class: "muted" }, "Loading…"))];
  }
  requestAnimationFrame(() => { const on = document.querySelector(".skitem.on"); if (on) on.scrollIntoView({ block: "nearest" }); });
  return h("div", { class: "skills" }, side, h("section", { class: "panel skview" }, body));
}

// ---------- repo ----------
async function loadRepo() {
  X.repo.data = null;
  if (S.view === "repo") paint();
  try { X.repo.data = await api("GET", "/api/forge"); } catch (e) { X.repo.data = { error: e.message, issues: [], taken: {} }; }
  if (S.view === "repo") paint();
}
async function openChange(it) {
  await act(async () => { const r = await api("POST", `/api/items/${it.id}/change`); await loadItem(it.id); return r; }, "Opened");
}
function viewRepo() {
  const R = X.repo, d = R.data;
  bar("Repo", "Issues come in from GitHub or GitLab, and finished work goes back as a pull or merge request.", h("button", { class: "ghost", onclick: loadRepo }, "↻ Refresh"));
  if (!d) return h("div", { class: "empty" }, "Loading…");
  const name = d.kind === "gitlab" ? "GitLab" : d.kind === "github" ? "GitHub" : "";
  const saveIntake = (label) => { const bp = JSON.parse(JSON.stringify(S.state.factory)); if (label) bp.intake = { label }; else delete bp.intake; act(() => api("PUT", "/api/config/factory", bp), label ? `Watching for issues labelled ${label}` : "Stopped watching issues").then(loadRepo); };
  const label = h("input", { value: (d.intake && d.intake.label) || "", placeholder: "relay", "aria-label": "Label to watch" });
  const left = h("div", { class: "rcol" },
    h("div", { class: "panel section" }, h("div", { class: "lead" }, h("h2", {}, name ? `Connected to ${name}` : "Not connected"), name ? h("span", { class: "status" }, h("span", { class: "dot " + (d.signed_in ? "done" : "waiting") }), d.signed_in ? "signed in" : "read only") : null),
      name ? h("a", { class: "wl rproj", href: `https://${d.host}/${d.project}`, target: "_blank", rel: "noreferrer" }, `${d.host}/${d.project} ↗`) : null,
      d.error ? h("p", { class: name ? "err" : "muted" }, d.error) : null,
      name && !d.signed_in ? h("p", { class: "hint" }, `You can read public issues now. To open ${d.change_name}s: ${d.login}. Then restart relay.`) : null,
      !name ? h("p", { class: "hint" }, "Relay works on a folder on this computer. Give that folder a GitHub or GitLab remote and this page fills in.") : null),
    name ? h("div", { class: "panel section" }, h("h2", { style: "margin-bottom: 8px" }, "Pick up issues by label"),
      h("p", { class: "muted" }, "Add the label to an issue and relay queues it within a couple of minutes."),
      h("div", { class: "skuse" }, label, h("button", { class: "primary", onclick: () => saveIntake(label.value.trim() || "relay") }, d.intake ? "Update" : "Start watching"), d.intake ? h("button", { onclick: () => saveIntake("") }, "Stop") : null),
      h("p", { class: "hint" }, d.intake ? `Watching for the label ${d.intake.label}.` : "Off. Only people your project trusts can add labels.")) : null);
  const words = R.q.toLowerCase(), list = d.issues.filter((i) => (i.title + " #" + i.number + " " + i.labels.join(" ")).toLowerCase().includes(words));
  const open = d.issues.filter((i) => R.pick.has(i.number) && !d.taken[i.url]);
  const add = () => act(() => api("POST", "/api/forge/import", { numbers: open.map((i) => i.number) }), `Queued ${open.length}`).then(() => { R.pick.clear(); loadRepo(); });
  const right = h("section", { class: "panel rissues" }, h("div", { class: "fh" }, h("h2", {}, "Open issues"), h("input", { class: "sfind", placeholder: "Filter issues…", value: R.q, "aria-label": "Filter issues", oninput: (e) => { R.q = e.target.value; const at = e.target.selectionStart; paint(); const n = document.querySelector(".rissues .sfind"); n.focus(); n.setSelectionRange(at, at); } }),
    h("button", { class: "primary", disabled: !open.length, onclick: add }, open.length ? `Queue ${open.length} on the line` : "Queue on the line")),
    h("ul", {}, list.length ? list.map((i) => { const on = d.taken[i.url]; return h("li", {}, h("label", { class: "rissue" + (on ? " taken" : "") },
      h("input", { type: "checkbox", checked: R.pick.has(i.number) || !!on, disabled: !!on, onchange: (e) => { if (e.target.checked) R.pick.add(i.number); else R.pick.delete(i.number); paint(); } }),
      h("span", { class: "muted" }, "#" + i.number), h("span", { class: "rt" }, i.title), i.labels.slice(0, 3).map((l) => h("span", { class: "ptag" }, l)),
      on ? h("button", { class: "small ghost", onclick: (e) => { e.preventDefault(); openItem(on); } }, "On the line") : null)); }) : h("li", { class: "empty" }, name && !d.error ? "No open issues." : "Issues show up here once the repo is connected.")));
  return h("div", { class: "repo" }, left, right);
}

// ---------- workflows ----------
async function loadWorkflows() {
  const W = X.flows;
  try { W.data = await api("GET", "/api/workflows"); W.error = ""; } catch (e) { W.error = e.message; }
  if (S.view === "workflows") paint();
}
function viewWorkflows() {
  const W = X.flows, d = W.data;
  bar("Workflows", "Ready-made checks for this repo, and the last step from finished work to a merged change.");
  if (W.error) return h("p", { class: "err" }, W.error);
  if (!d) return h("div", { class: "empty" }, "Loading…");
  const add = (w) => act(() => api("POST", "/api/workflows", { id: w.id, min_coverage: W.least, merge: W.merge }), `${w.title} is on the line`).then(() => { S.draft = null; loadWorkflows(); });
  const extra = (w) => w.on || w.missing ? null
    : w.id === "coverage" ? h("label", { class: "check" }, "at least", h("input", { type: "number", min: 1, max: 100, value: W.least, "aria-label": "Minimum coverage", onchange: (e) => { W.least = Number(e.target.value) || 80; } }), "%")
    : w.id === "publish" ? h("label", { class: "check" }, h("input", { type: "checkbox", checked: W.merge, onchange: (e) => { W.merge = e.target.checked; } }), "merge when CI passes") : null;
  const list = h("section", { class: "panel wflist" }, h("ul", {}, d.workflows.map((w) => h("li", { class: "wf" },
    h("div", {}, h("h2", {}, w.title), h("p", { class: "muted" }, w.what), w.stage.run ? h("code", {}, "$ " + w.stage.run) : null, w.missing && !w.on ? h("p", { class: "hint" }, w.missing) : null),
    h("div", { class: "wfdo" }, extra(w), w.on ? h("button", { class: "ghost", onclick: () => go("blueprint") }, "On the line ✓") : h("button", { class: "primary", disabled: !!w.missing, onclick: () => add(w) }, "Add"))))));
  const host = d.host === "gitlab" ? "GitLab" : "GitHub";
  const write = () => act(() => api("POST", "/api/workflows/ci", { self_hosted: W.own }), `Wrote ${d.ci_path}. Commit it.`).then(loadWorkflows);
  const ci = h("section", { class: "panel section wfci" }, h("h2", {}, `CI on ${host}`),
    d.has_ci ? h("p", { class: "muted" }, `This repo already has CI in ${d.ci_path}. Relay waits for it and never edits it.`)
      : d.error ? h("p", { class: "muted" }, d.error)
      : [h("p", { class: "muted" }, `No CI yet. Relay can write ${d.ci_path} for ${d.stacks.join(" and ")}.`),
        h("pre", {}, W.own ? d.self_hosted : d.hosted),
        h("div", { class: "skuse" }, h("label", { class: "check" }, h("input", { type: "checkbox", checked: W.own, onchange: (e) => { W.own = e.target.checked; paint(); } }), "run on my own runner"),
          h("button", { class: "primary", onclick: write }, "Write the file")),
        h("p", { class: "hint" }, `Commit the file to your main branch, so new items start with it.` + (W.own ? ` Register a runner in ${host}'s settings with the label self-hosted.` : ""))]);
  return h("div", { class: "flows" }, list, ci);
}
