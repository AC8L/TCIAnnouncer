"use strict";

const $ = (id) => document.getElementById(id);
const form = $("add-form");
const fields = { name: $("f-name"), host: $("f-host"), port: $("f-port") };
const list = $("announcements");
const rows = new Map(); // id -> the row of an announcement
const typed = new Set(); // fields of the add form the user has typed in

let editing = null; // id of the entry in the form, or null when adding
let draft = null; // the add form, kept while an entry is edited
let busy = false; // a save is on its way
let saved = false; // something has been saved since the page was loaded
let detectedPort = null; // port of the local server the note is about
const addedHere = new Set(); // ports of this computer added from this page

// call sends one request. It throws when the program does not answer.
async function call(method, path, body) {
  const options = { method };
  // Safari before 16 does not have it: there a request has no time limit.
  if (AbortSignal.timeout) options.signal = AbortSignal.timeout(10000);
  if (body) {
    options.headers = { "Content-Type": "application/json" };
    options.body = JSON.stringify(body);
  }
  let status, text;
  try {
    const response = await fetch(path, options);
    status = response.status;
    text = await response.text();
  } catch (error) {
    $("offline").hidden = false;
    $("state-error").hidden = true;
    throw error;
  }
  let data = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    data = { error: "the program gave an answer this page does not understand: reload the page" };
  }
  return { ok: status < 300, status, data };
}

function setText(element, text) {
  // Only on change, so that a screen reader is not told the same thing again.
  if (element.textContent !== text) element.textContent = text;
}

/* The list */

let asked = 0; // number of the latest state request
let shown = 0; // answers to requests up to this number are too old to show

async function refresh() {
  const number = ++asked;
  let answer;
  try {
    answer = await call("GET", "/api/state");
  } catch {
    return; // the offline line is up; the next round tries again
  }
  if (number <= shown) return;
  shown = number;
  $("offline").hidden = true;
  const good = answer.ok && Array.isArray(answer.data.announcements);
  $("state-error").hidden = good;
  if (good) show(answer.data);
}

// changed is for after a change: what was asked before it is out of date.
function changed() {
  shown = asked;
  // An announcement takes a moment to start: look once more without waiting
  // for the next round.
  setTimeout(refresh, 500);
  return refresh();
}

function show(state) {
  const backend = { builtin: "built-in mDNS", avahi: "Avahi" }[state.backend] || state.backend;
  setText($("about"), `Announcing from ${state.hostname} · ${backend}`);

  const present = new Set(state.announcements.map((entry) => entry.id));
  for (const [id, row] of rows) {
    if (!present.has(id)) {
      row.element.remove();
      rows.delete(id);
    }
  }
  // Rows are updated where they are, never rebuilt: focus stays put. New
  // entries are always last.
  for (const entry of state.announcements) {
    const row = rows.get(entry.id) || addRow(entry.id);
    updateRow(row, entry);
  }
  $("empty").hidden = state.announcements.length > 0;
}

function addRow(id) {
  const element = $("row").content.firstElementChild.cloneNode(true);
  const part = (selector) => element.querySelector(selector);
  const row = {
    element,
    entry: null,
    busy: false,
    name: part(".name"),
    address: part(".address"),
    status: part(".status .text"),
    toggle: part("input"),
    label: part(".hidden-label"),
    edit: part(".edit"),
    remove: part(".delete"),
  };
  row.toggle.addEventListener("change", () => toggle(row));
  row.edit.addEventListener("click", () => startEdit(row.entry));
  row.remove.addEventListener("click", () => remove(row));
  rows.set(id, row);
  list.append(element);
  return row;
}

// An IPv6 address needs brackets to stand apart from the port.
function bracketed(host) {
  return /^[0-9a-f]*:[0-9a-f]*:[0-9a-f:.]*(%.+)?$/i.test(host) ? `[${host}]` : host;
}

// rowError puts a refusal in the row it is about. The next state replaces it.
function rowError(row, data) {
  shown = asked; // an answer already on its way would wipe it at once
  row.element.dataset.state = "error";
  setText(row.status, sentence(data.error || "That did not work. Try again."));
}

function updateRow(row, entry) {
  row.entry = entry;
  setText(row.name, entry.name);
  setText(row.address, `${bracketed(entry.host || "localhost")}:${entry.port}`);
  setText(row.label, `Announce ${entry.name}`);
  row.edit.setAttribute("aria-label", `Edit ${entry.name}`);
  row.remove.setAttribute("aria-label", `Delete ${entry.name}`);
  if (!row.busy) row.toggle.checked = entry.enabled;

  const status = entry.status;
  const state = entry.enabled ? status.state : "disabled";
  row.element.dataset.state = state;
  let text = "Off";
  if (state === "starting") {
    text = "Starting…";
  } else if (state === "error") {
    text = sentence(status.error || "Could not announce this server.");
  } else if (state === "announcing") {
    const other = status.announcedName && status.announcedName !== entry.name;
    text = "Announcing" + (other ? ` as "${status.announcedName}"` : "") +
      (status.target ? ` → ${status.target}` : "");
  }
  setText(row.status, text);
}

async function toggle(row) {
  const { id, name, host, port } = row.entry;
  row.busy = true;
  let refusal = null;
  try {
    const answer = await call("PUT", `/api/announcements/${encodeURIComponent(id)}`,
      { name, host, port, enabled: row.toggle.checked });
    // Take the answer now: the next state is a moment away, and the switch
    // must not jump back meanwhile.
    if (answer.ok) row.entry = { ...row.entry, enabled: answer.data.enabled };
    else refusal = answer.data;
  } catch {
    // The offline line says why; the switch goes back below.
  }
  row.busy = false;
  row.toggle.checked = row.entry.enabled;
  if (refusal) rowError(row, refusal);
  else await changed();
}

async function remove(row) {
  const { id, name } = row.entry;
  if (!confirm(`Stop announcing "${name}" and remove it?`)) return;
  // Where focus goes when this row is gone.
  const neighbour = row.element.nextElementSibling || row.element.previousElementSibling;
  try {
    const answer = await call("DELETE", `/api/announcements/${encodeURIComponent(id)}`);
    if (!answer.ok && answer.status !== 404) {
      rowError(row, answer.data);
      return;
    }
  } catch {
    return;
  }
  if (editing === id) endEdit();
  await changed();
  if (!row.element.isConnected) {
    (neighbour ? neighbour.querySelector(".edit") : $("list-title")).focus();
  }
}

/* The form */

function values() {
  return { name: fields.name.value, host: fields.host.value, port: fields.port.value };
}

function fill(v) {
  for (const key in fields) fields[key].value = v[key];
}

// portNumber gives 0, which the program refuses with a message, for anything
// that is not a port number.
function portNumber() {
  const text = fields.port.value.trim();
  return /^\d{1,5}$/.test(text) && Number(text) <= 65535 ? Number(text) : 0;
}

function clearMessages() {
  $("form-error").hidden = true;
  for (const key in fields) fields[key].removeAttribute("aria-invalid");
  clearTest();
}

function clearTest() {
  setText($("test-result"), "");
  delete $("test-result").dataset.ok;
}

// The program's messages start in lower case.
function sentence(message) {
  return message.charAt(0).toUpperCase() + message.slice(1);
}

function showError(data) {
  const line = $("form-error");
  line.textContent = sentence(data.error || "That did not work. Try again.");
  line.hidden = false;
  const field = fields[data.field];
  if (field) {
    field.setAttribute("aria-invalid", "true");
    field.focus();
  } else {
    line.scrollIntoView({ block: "nearest" });
  }
}

function setMode(id) {
  editing = id;
  setText($("form-title"), id ? "Edit a TCI server" : "Add a TCI server");
  setText($("f-save"), id ? "Save" : "Announce");
  $("f-cancel").hidden = !id;
  showNote();
}

// The note offers a server: not while editing, and not once it has been added.
function showNote() {
  $("detected-note").hidden =
    Boolean(editing) || detectedPort === null || addedHere.has(detectedPort);
}

function emptyForm() {
  return { name: "", host: "", port: "40001" };
}

// holds reports whether form values are still the ones that were sent.
function holds(v, sent) {
  return Object.keys(fields).every((key) => v[key] === sent[key]);
}

function isThisComputer(host) {
  return ["", "localhost", "127.0.0.1", "::1", "[::1]"].includes(host.trim().toLowerCase());
}

function startEdit(entry) {
  if (!editing) draft = values();
  clearMessages();
  setMode(entry.id);
  fill({ name: entry.name, host: entry.host, port: String(entry.port) });
  fields.name.focus();
}

function endEdit() {
  clearMessages();
  setMode(null);
  fill(draft);
}

async function save(event) {
  event.preventDefault();
  if (busy) return;
  clearMessages();
  const id = editing;
  const sent = values();
  const body = {
    name: fields.name.value,
    host: fields.host.value,
    port: portNumber(),
    enabled: id && rows.has(id) ? rows.get(id).entry.enabled : true,
  };
  busy = true;
  $("f-save").setAttribute("aria-disabled", "true");
  try {
    const answer = id
      ? await call("PUT", `/api/announcements/${encodeURIComponent(id)}`, body)
      : await call("POST", "/api/announcements", body);
    if (!answer.ok) {
      showError(answer.data);
      return;
    }
    saved = true;
    // The user may have typed on, or turned to another entry, while the
    // request was on its way: only what was sent is cleared.
    if (!id) {
      if (isThisComputer(body.host)) addedHere.add(body.port);
      showNote();
      if (editing) {
        typed.clear();
        if (holds(draft, sent)) draft = emptyForm();
      } else if (holds(values(), sent)) {
        typed.clear();
        fill(emptyForm());
      }
    } else if (editing === id && holds(values(), sent)) {
      endEdit();
      if (rows.has(id)) rows.get(id).edit.focus();
    }
    await changed();
  } catch {
    // The offline line says why; what was typed is still in the form.
  } finally {
    busy = false;
    $("f-save").removeAttribute("aria-disabled");
  }
}

async function test() {
  clearMessages();
  const asked = { host: fields.host.value, port: portNumber() };
  const result = $("test-result");
  setText(result, "Testing…");
  let answer;
  try {
    answer = await call("POST", "/api/probe", asked);
  } catch {
    clearTest();
    return;
  }
  // An answer about an address that is no longer in the form says nothing.
  if (fields.host.value !== asked.host || portNumber() !== asked.port) return;
  if (!answer.ok) {
    clearTest();
    showError(answer.data);
    return;
  }
  const found = answer.data;
  result.dataset.ok = found.ok;
  if (!found.ok) {
    setText(result, sentence(found.error));
    return;
  }
  const what = `(${found.protocol} ${found.version})`;
  setText(result, found.device ? `TCI server found: ${found.device} ${what}` : `Found a TCI server ${what}`);
  if (!fields.name.value) {
    fields.name.value = found.suggestedName;
    if (!editing) typed.add("name"); // a late detection must leave it
  }
}

async function detect() {
  let answer;
  try {
    answer = await call("GET", "/api/detect");
  } catch {
    return;
  }
  const server = answer.ok && answer.data.found.find((s) => !s.alreadyAnnounced);
  if (!server) return;

  // Detection takes a while. A user who has typed a host, or saved something,
  // has moved on: offering is then left to the note.
  if (!saved && !typed.has("host")) {
    // The add form may be waiting behind an edit.
    const target = editing ? draft : values();
    const prefill = { name: server.suggestedName, host: "localhost", port: String(server.port) };
    for (const key in prefill) {
      if (!typed.has(key)) target[key] = prefill[key];
    }
    if (!editing) fill(target);
  }

  setText($("detected-found"),
    `Found ${server.device || "a TCI server"} on this computer (TCI on port ${server.port}).`);
  if (server.loopbackOnly) {
    setText($("detected-warning"),
      "It only listens on this computer's loopback address, so other programs cannot reach it " +
      "through the announcement. Allow network connections in the TCI program.");
    $("detected-warning").hidden = false;
  }
  detectedPort = server.port;
  showNote();
}

for (const key in fields) {
  fields[key].addEventListener("input", () => {
    if (!editing) typed.add(key);
    fields[key].removeAttribute("aria-invalid");
    if (key !== "name") clearTest();
  });
}
form.addEventListener("submit", save);
$("f-test").addEventListener("click", test);
$("f-cancel").addEventListener("click", () => {
  const row = rows.get(editing);
  endEdit();
  if (row) row.edit.focus();
});

async function poll() {
  await refresh();
  setTimeout(poll, 3000);
}

poll();
detect();
