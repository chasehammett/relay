// The Skills page. Loaded before app.js; shares its helpers.
"use strict";

Object.assign(X, {
  skills: { list: null, q: "", pack: "", at: null, text: "", error: "" },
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
