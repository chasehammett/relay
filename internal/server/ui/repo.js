// The Repo page. Loaded before app.js; shares its helpers.
"use strict";

Object.assign(X, {
  repo: { data: null, pick: new Set(), q: "" },
});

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
