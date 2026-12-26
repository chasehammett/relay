// The Workflows page. Loaded before app.js; shares its helpers.
"use strict";

Object.assign(X, {
  flows: { data: null, least: 80, merge: false, own: false },
});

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
