// The desktop app's start page. Its Go side is bound as window.go.main.App
// (desktop/app.go); opening a folder replaces this page with the panel.
"use strict";
const app = () => window.go.main.App;
const $ = (q) => document.querySelector(q);

async function run(open) {
  const buttons = document.querySelectorAll("button");
  buttons.forEach((b) => { b.disabled = true; });
  $("#error").hidden = true;
  let msg;
  try { msg = await open(); } catch (e) { msg = String(e); }
  buttons.forEach((b) => { b.disabled = false; });
  if (msg) { $("#error").textContent = msg; $("#error").hidden = false; }
}

async function start() {
  $("#open").addEventListener("click", () => run(() => app().ChooseFolder()));
  $("#clone").addEventListener("submit", (e) => { e.preventDefault(); if ($("#link").value.trim()) run(() => app().Clone($("#link").value)); });
  $("#version").textContent = "Version " + (await app().Version());
  const recent = (await app().Recent()) || [];
  $("#recent").hidden = !recent.length;
  for (const dir of recent) {
    const li = document.createElement("li"), b = document.createElement("button"), name = document.createElement("b"), path = document.createElement("span");
    name.textContent = dir.split(/[\\/]/).filter(Boolean).pop() || dir; path.textContent = dir; path.title = dir;
    b.type = "button"; b.append(name, path); b.addEventListener("click", () => run(() => app().OpenFolder(dir)));
    li.append(b); $("#recent ul").append(li);
  }
}
start().catch((e) => { $("#error").textContent = String(e); $("#error").hidden = false; });
