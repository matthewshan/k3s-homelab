"use strict";

// ---------- helpers ----------
const $ = (id) => document.getElementById(id);
const el = (tag, cls, text) => {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
};

async function api(path, opts = {}) {
  const headers = { "X-Requested-With": "minecraft-console" };
  if (opts.body) headers["Content-Type"] = "application/json";
  const res = await fetch(path, { ...opts, headers, credentials: "same-origin" });
  if (res.status === 401 && path !== "/api/login") {
    showLogin();
    throw new Error("login required");
  }
  let data = null;
  try { data = await res.json(); } catch { /* empty */ }
  if (!res.ok) throw new Error((data && data.error) || res.statusText);
  return data;
}

// ---------- state ----------
const state = {
  servers: [],
  server: null, // id
  catalog: null,
  cmdIndex: new Map(), // name or alias -> command
  enumSets: new Map(),
  players: [],
  playersAt: 0,
  playersLoading: false,
  history: [], // commands typed, for arrow-up
  historyPos: -1,
  suggestions: [],
  active: -1,
  logSource: null,
};

// ---------- login ----------
function showLogin() {
  $("app").hidden = true;
  $("login").hidden = false;
  closeLog();
  setTimeout(() => $("password").focus(), 0);
}

$("login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  $("login-error").textContent = "";
  try {
    await api("/api/login", { method: "POST", body: JSON.stringify({ password: $("password").value }) });
    $("password").value = "";
    start();
  } catch (err) {
    $("login-error").textContent = err.message;
  }
});

$("logout").addEventListener("click", async () => {
  await api("/api/logout", { method: "POST" }).catch(() => {});
  showLogin();
});

// ---------- servers ----------
async function loadServers() {
  state.servers = await api("/api/servers");
  const sel = $("server");
  const current = state.server || localStorage.getItem("server");
  sel.replaceChildren(...state.servers.map((s) => {
    const o = el("option", null, s.name);
    o.value = s.id;
    return o;
  }));
  const pick = state.servers.find((s) => s.id === current) || state.servers[0];
  if (pick) sel.value = pick.id;
  updateStatus();
  return pick && pick.id;
}

function updateStatus() {
  const s = state.servers.find((x) => x.id === state.server);
  const dot = $("status");
  dot.className = "status " + (s && s.status.connected ? "ok" : "bad");
  dot.title = s ? (s.status.connected ? "Console connected" : "Console offline: " + (s.status.error || "connecting")) : "";
}

async function selectServer(id) {
  state.server = id;
  localStorage.setItem("server", id);
  state.catalog = null;
  state.cmdIndex.clear();
  state.enumSets.clear();
  state.players = [];
  state.playersAt = 0;
  $("players").textContent = "";
  updateStatus();
  loadHistory();
  loadCatalog();
  refreshPlayers();
  if (!$("log").hidden) openLog();
}

$("server").addEventListener("change", (e) => selectServer(e.target.value));

setInterval(async () => {
  if ($("app").hidden) return;
  try {
    state.servers = await api("/api/servers");
    updateStatus();
  } catch { /* ignore */ }
}, 15000);

// ---------- catalog ----------
let catalogRetry = null;
async function loadCatalog() {
  clearTimeout(catalogRetry);
  const id = state.server;
  $("catalog-status").textContent = "Loading autocomplete…";
  try {
    const cat = await api(`/api/servers/${encodeURIComponent(id)}/catalog`);
    if (id !== state.server) return;
    state.catalog = cat;
    state.cmdIndex.clear();
    for (const c of cat.commands) {
      state.cmdIndex.set(c.n, c);
      for (const a of c.a || []) state.cmdIndex.set(a, c);
    }
    $("catalog-status").textContent = `Autocomplete: Bedrock ${cat.version}`;
    updateSuggestions();
  } catch (err) {
    $("catalog-status").textContent = `Autocomplete unavailable (${err.message}); commands still run. Retrying…`;
    catalogRetry = setTimeout(loadCatalog, 30000);
  }
}

function enumValues(type) {
  return (state.catalog && state.catalog.enums[type]) || null;
}

function enumSet(type) {
  let s = state.enumSets.get(type);
  if (!s) {
    s = new Set((enumValues(type) || []).map((v) => v.toLowerCase()));
    state.enumSets.set(type, s);
  }
  return s;
}

// ---------- players ----------
async function refreshPlayers(force) {
  if (state.playersLoading) return;
  if (!force && Date.now() - state.playersAt < 20000) return;
  state.playersLoading = true;
  const id = state.server;
  try {
    const p = await api(`/api/servers/${encodeURIComponent(id)}/players`);
    if (id !== state.server) return;
    state.players = p.players || [];
    state.playersAt = Date.now();
    $("players").textContent = `${p.online}/${p.max} online`;
    updateSuggestions();
  } catch {
    $("players").textContent = "";
    state.playersAt = Date.now();
  } finally {
    state.playersLoading = false;
  }
}

// ---------- tokenizer ----------
// Splits on spaces, keeping "quoted strings" and [..] / {..} groups (target
// selector arguments, block states, JSON) inside one token.
function tokenize(text) {
  const tokens = [];
  let i = 0;
  while (i < text.length) {
    while (i < text.length && text[i] === " ") i++;
    if (i >= text.length) break;
    const start = i;
    let depth = 0, inStr = false;
    while (i < text.length) {
      const c = text[i];
      if (inStr) {
        if (c === "\\") i++;
        else if (c === '"') inStr = false;
      } else if (c === '"') inStr = true;
      else if (c === "[" || c === "{") depth++;
      else if ((c === "]" || c === "}") && depth > 0) depth--;
      else if (c === " " && depth === 0) break;
      i++;
    }
    tokens.push({ text: text.slice(start, i), start, end: i });
  }
  return tokens;
}

// ---------- matcher ----------
const COORD = /^(?:[~^](?:-?\d*\.?\d*)|-?\d+\.?\d*|-?\.\d+)/;

// Number of coordinates in a token like "~", "10", "~~~" or "^1^^-2", or -1.
function coordCount(tok) {
  let n = 0, s = tok;
  while (s.length) {
    const m = s.match(COORD);
    if (!m || !m[0].length) return -1;
    n++;
    s = s.slice(m[0].length);
  }
  return n;
}

const NUM = /^-?\d*\.?\d+$|^-?\d+\.?$/;

function accepts(type, tok) {
  const vals = enumValues(type);
  if (vals && vals.length) {
    const t = tok.toLowerCase().replace(/^"|"$/g, "");
    const set = enumSet(type);
    if (set.has(t) || set.has("minecraft:" + t) || (t.startsWith("minecraft:") && set.has(t.slice(10)))) return true;
    // Big ID lists (items, blocks, entities) may lag behind add-ons: accept
    // anything that looks like an identifier.
    return vals.length > 50 && /^[\w.:-]+$/.test(t);
  }
  switch (type) {
    case "INT": return /^-?\d+$/.test(tok);
    case "WILDCARDINT": return tok === "*" || /^-?\d+$/.test(tok);
    case "VAL": return NUM.test(tok);
    case "RVAL": return /^[~^]?(-?\d*\.?\d*)$/.test(tok);
    case "FULLINTEGERRANGE": return /^!?(-?\d+)?(\.\.)?(-?\d+)?$/.test(tok) && tok !== "!";
    default: return true;
  }
}

const POSITIONS = new Set(["POSITION", "POSITION_FLOAT"]);
const MAX_DEPTH = 40;

// Returns the parse states reachable after all complete tokens:
//   {kind:"command"}                      a command name is expected
//   {kind:"param", cmd, ov, pi, coords}   parameter ov[pi] is expected
//   {kind:"end", cmd, ov}                 the overload is complete
function matchCommand(tokens, ti, out, depth) {
  if (depth > MAX_DEPTH) return;
  if (ti === tokens.length) { out.push({ kind: "command" }); return; }
  const cmd = state.cmdIndex.get(tokens[ti].toLowerCase().replace(/^\//, ""));
  if (!cmd) return;
  for (const ov of cmd.o) matchParams(cmd, ov, 0, tokens, ti + 1, out, depth + 1, 0);
}

function matchParams(cmd, ov, pi, tokens, ti, out, depth, coords) {
  if (depth > MAX_DEPTH || out.length > 400) return;
  if (ti === tokens.length) {
    out.push(pi < ov.length ? { kind: "param", cmd, ov, pi, coords } : { kind: "end", cmd, ov });
    return;
  }
  if (pi >= ov.length) return;
  const p = ov[pi];
  if (p.t === "EXECUTECHAINEDOPTION_0") {
    const ex = state.cmdIndex.get("execute");
    if (ex) for (const ov2 of ex.o) matchParams(ex, ov2, 0, tokens, ti, out, depth + 1, 0);
    return;
  }
  if (p.t === "CODEBUILDERARGS") { matchCommand(tokens, ti, out, depth + 1); return; }
  if (p.t === "MESSAGE_ROOT" || p.t === "RAWTEXT") {
    out.push({ kind: "param", cmd, ov, pi, coords: 0, rest: true });
    return;
  }
  if (POSITIONS.has(p.t)) {
    const n = coordCount(tokens[ti]);
    if (n < 0 || coords + n > 3) return;
    if (coords + n === 3) matchParams(cmd, ov, pi + 1, tokens, ti + 1, out, depth, 0);
    else matchParams(cmd, ov, pi, tokens, ti + 1, out, depth, coords + n);
    return;
  }
  if (accepts(p.t, tokens[ti])) matchParams(cmd, ov, pi + 1, tokens, ti + 1, out, depth, 0);
}

// ---------- suggestions ----------
const SELECTORS = [
  ["@a", "all players"], ["@p", "nearest player"], ["@r", "random player"],
  ["@e", "all entities"], ["@s", "yourself (not useful from the console)"], ["@initiator", "NPC initiator"],
];

const TYPE_LABEL = {
  SELECTION: "target", WILDCARDSELECTION: "target|*", POSITION: "x y z", POSITION_FLOAT: "x y z",
  INT: "int", WILDCARDINT: "int|*", VAL: "number", RVAL: "angle", MESSAGE_ROOT: "message", JSON_OBJECT: "json",
  BLOCK_STATE_ARRAY: "[states]", ID: "name", CODEBUILDERARGS: "command", EXECUTECHAINEDOPTION_0: "subcommand",
  FULLINTEGERRANGE: "range", BOOLEAN: "true|false",
};

function typeLabel(t) {
  if (TYPE_LABEL[t]) return TYPE_LABEL[t];
  const vals = enumValues(t);
  if (vals && vals.length > 0 && vals.length <= 4) return vals.join("|");
  return t.toLowerCase().replace(/_/g, " ");
}

function rank(values, partial, describe) {
  const q = partial.toLowerCase().replace(/^"/, "");
  const prefix = [], contains = [];
  for (const v of values) {
    const val = typeof v === "string" ? v : v[0];
    const lv = val.toLowerCase();
    const bare = lv.includes(":") ? lv.slice(lv.indexOf(":") + 1) : lv;
    if (!q || lv.startsWith(q) || bare.startsWith(q)) prefix.push(v);
    else if (q.length >= 2 && lv.includes(q)) contains.push(v);
  }
  // Shortest first, so "dia" offers "diamond" before "diamond_block".
  const bareLen = (v) => { const s = typeof v === "string" ? v : v[0]; return s.length - (s.indexOf(":") + 1); };
  if (q) prefix.sort((x, y) => bareLen(x) - bareLen(y));
  // "minecraft:" is optional in commands; leave it out unless it was typed.
  const strip = (v) => (q.startsWith("minecraft:") ? v : v.replace(/^minecraft:/, ""));
  return prefix.concat(contains).slice(0, 80).map((v) => (typeof v === "string" ? { value: strip(v), desc: describe || "" } : { value: v[0], desc: v[1] }));
}

function quoteIfNeeded(name) {
  return /[\s"]/.test(name) ? '"' + name.replace(/"/g, '\\"') + '"' : name;
}

function suggestionsFor(st, partial) {
  if (st.kind === "command") {
    const seen = new Set(), list = [];
    for (const c of state.catalog.commands) {
      list.push([c.n, c.d || ""]);
      for (const a of c.a || []) list.push([a, `alias of ${c.n}`]);
    }
    return rank(list.filter(([n]) => !seen.has(n) && seen.add(n)), partial);
  }
  if (st.kind !== "param") return [];
  const p = st.ov[st.pi];
  if (p.t === "EXECUTECHAINEDOPTION_0") {
    const ex = state.cmdIndex.get("execute");
    const vals = new Set();
    for (const ov of ex.o) for (const v of enumValues(ov[0].t) || []) vals.add(v);
    return rank([...vals], partial, "execute subcommand");
  }
  if (p.t === "CODEBUILDERARGS") return suggestionsFor({ kind: "command" }, partial);
  if (p.t === "SELECTION" || p.t === "WILDCARDSELECTION") {
    refreshPlayers();
    const list = state.players.map((n) => [quoteIfNeeded(n), "online player"]).concat(SELECTORS);
    if (p.t === "WILDCARDSELECTION") list.push(["*", "everyone tracked"]);
    return rank(list, partial);
  }
  if (POSITIONS.has(p.t)) {
    if (partial) return [];
    if (st.coords === 0) return [{ value: "~ ~ ~", desc: "the target's position" }, { value: "^ ^ ^", desc: "relative to facing" }];
    return [{ value: "~", desc: "relative coordinate" }];
  }
  const vals = enumValues(p.t);
  if (vals && vals.length) return rank(vals, partial, p.n);
  return [];
}

function signature(cmd, ov, pi) {
  const parts = [cmd.n];
  ov.forEach((p, i) => {
    const s = (p.o ? "[" : "<") + p.n + ": " + typeLabel(p.t) + (p.o ? "]" : ">");
    parts.push(i === pi ? { bold: s } : s);
  });
  return parts;
}

function renderHint(states) {
  const hint = $("hint");
  hint.replaceChildren();
  const seen = new Set();
  let n = 0;
  for (const st of states) {
    if (st.kind === "command" || n >= 3) continue;
    const key = st.cmd.n + JSON.stringify(st.ov) + (st.kind === "end" ? "e" : st.pi);
    if (seen.has(key)) continue;
    seen.add(key);
    n++;
    const line = el("div");
    for (const part of signature(st.cmd, st.ov, st.kind === "param" ? st.pi : -1)) {
      line.append(" ");
      if (typeof part === "string") line.append(part);
      else line.append(el("b", null, part.bold));
    }
    if (st.kind === "end") line.append("  ✓");
    hint.append(line);
  }
  if (!n && states.length && states[0].kind === "command" && $("command").value.trim()) {
    const first = state.cmdIndex.get($("command").value.trim().split(" ")[0]);
    if (first) hint.append(el("div", null, first.d || ""));
  }
}

// computeCompletion works on the text before the cursor (without a leading
// slash) and returns the parse states, the suggestions, and where in the
// text the token being completed starts.
function computeCompletion(text) {
  const tokens = tokenize(text);
  const last = tokens[tokens.length - 1];
  const trailing = !last || last.end < text.length;
  const partialTok = trailing ? null : last;
  const complete = trailing ? tokens : tokens.slice(0, -1);
  const partial = partialTok ? partialTok.text : "";
  const states = [];
  matchCommand(complete.map((t) => t.text), 0, states, 0);
  const seen = new Set();
  let sugg = [];
  for (const st of states) {
    if (st.rest) continue;
    for (const s of suggestionsFor(st, partial)) {
      if (seen.has(s.value)) continue;
      seen.add(s.value);
      sugg.push(s);
    }
  }
  if (sugg.length === 1 && sugg[0].value.toLowerCase() === partial.toLowerCase()) sugg = [];
  return { states, sugg: sugg.slice(0, 80), from: partialTok ? partialTok.start : text.length };
}

function updateSuggestions() {
  const input = $("command");
  const list = $("suggestions");
  if (!state.catalog || document.activeElement !== input) { hideSuggestions(); $("hint").replaceChildren(); return; }
  const before = input.value.slice(0, input.selectionStart ?? input.value.length);
  const text = before.replace(/^\s*\//, "");
  const offset = before.length - text.length;
  const { states, sugg, from } = computeCompletion(text);
  renderHint(states);
  state.suggestions = sugg;
  state.replaceFrom = offset + from;
  state.active = -1;
  if (!state.suggestions.length) { hideSuggestions(); return; }
  list.replaceChildren(...state.suggestions.map((s, i) => {
    const li = el("li");
    li.setAttribute("role", "option");
    li.append(el("span", "v", s.value), el("span", "d", s.desc));
    li.addEventListener("pointerdown", (e) => { e.preventDefault(); accept(i); });
    return li;
  }));
  list.hidden = false;
  list.scrollTop = 0;
}

function hideSuggestions() {
  $("suggestions").hidden = true;
  state.suggestions = [];
  state.active = -1;
}

function setActive(i) {
  const items = $("suggestions").children;
  if (!items.length) return;
  state.active = (i + items.length) % items.length;
  [...items].forEach((li, j) => li.classList.toggle("active", j === state.active));
  items[state.active].scrollIntoView({ block: "nearest" });
}

function accept(i) {
  const s = state.suggestions[i];
  if (!s) return;
  const input = $("command");
  const cursor = input.selectionStart ?? input.value.length;
  const rest = input.value.slice(cursor).replace(/^\S*/, "");
  const head = input.value.slice(0, state.replaceFrom) + s.value + " ";
  input.value = head + rest.replace(/^\s+/, "");
  input.setSelectionRange(head.length, head.length);
  input.focus();
  updateSuggestions();
}

const input = $("command");
input.addEventListener("input", () => { state.historyPos = -1; updateSuggestions(); });
input.addEventListener("focus", updateSuggestions);
input.addEventListener("click", updateSuggestions);
input.addEventListener("blur", () => setTimeout(() => { if (document.activeElement !== input) hideSuggestions(); }, 150));
input.addEventListener("keydown", (e) => {
  const open = !$("suggestions").hidden;
  if (e.key === "Tab" && open) { e.preventDefault(); accept(state.active >= 0 ? state.active : 0); }
  else if (e.key === "ArrowDown" && open) { e.preventDefault(); setActive(state.active + 1); }
  else if (e.key === "ArrowUp" && open && state.active >= 0) { e.preventDefault(); setActive(state.active - 1); }
  else if (e.key === "ArrowUp" && state.history.length) {
    e.preventDefault();
    state.historyPos = Math.min(state.historyPos + 1, state.history.length - 1);
    input.value = state.history[state.history.length - 1 - state.historyPos];
    hideSuggestions();
  } else if (e.key === "ArrowDown" && state.historyPos >= 0) {
    e.preventDefault();
    state.historyPos--;
    input.value = state.historyPos >= 0 ? state.history[state.history.length - 1 - state.historyPos] : "";
  } else if (e.key === "Enter" && open && state.active >= 0) { e.preventDefault(); accept(state.active); }
  else if (e.key === "Escape") hideSuggestions();
});

// ---------- running commands ----------
function fmtTime(t) {
  const d = new Date(t);
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function renderEntry(e) {
  const box = el("div", "entry " + e.status);
  const cmd = el("div", "cmd");
  cmd.append(el("span", null, "/" + e.command));
  const again = el("button", null, "edit");
  again.type = "button";
  again.addEventListener("click", () => { input.value = e.command; input.focus(); updateSuggestions(); });
  cmd.append(again);
  box.append(cmd, el("div", "time", fmtTime(e.time)));
  if (e.output && e.output.length) box.append(el("pre", null, e.output.join("\n")));
  if (e.note) box.append(el("div", "note", e.note));
  return box;
}

function appendEntry(e) {
  const results = $("results");
  results.append(renderEntry(e));
  results.parentElement.scrollTop = results.parentElement.scrollHeight;
}

async function loadHistory() {
  const id = state.server;
  try {
    const h = await api(`/api/servers/${encodeURIComponent(id)}/history`);
    if (id !== state.server) return;
    $("results").replaceChildren(...h.map(renderEntry));
    state.history = h.map((e) => e.command);
    const main = $("results").parentElement;
    main.scrollTop = main.scrollHeight;
  } catch { /* ignore */ }
}

$("command-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const cmd = input.value.trim();
  if (!cmd) return;
  hideSuggestions();
  $("run").disabled = true;
  try {
    const entry = await api(`/api/servers/${encodeURIComponent(state.server)}/command`, {
      method: "POST", body: JSON.stringify({ command: cmd }),
    });
    appendEntry(entry);
    state.history.push(entry.command);
    state.historyPos = -1;
    input.value = "";
    if (/^\/?list\s*$/i.test(cmd)) state.playersAt = 0, refreshPlayers(true);
  } catch (err) {
    appendEntry({ time: new Date().toISOString(), command: cmd.replace(/^\//, ""), status: "error", note: err.message });
  } finally {
    $("run").disabled = false;
    $("hint").replaceChildren();
  }
});

// ---------- tabs and live log ----------
function showTab(name) {
  $("tab-commands").classList.toggle("active", name === "commands");
  $("tab-log").classList.toggle("active", name === "log");
  $("results").hidden = name !== "commands";
  $("log").hidden = name !== "log";
  if (name === "log") openLog(); else closeLog();
}
$("tab-commands").addEventListener("click", () => showTab("commands"));
$("tab-log").addEventListener("click", () => showTab("log"));

function closeLog() {
  if (state.logSource) { state.logSource.close(); state.logSource = null; }
}

function openLog() {
  closeLog();
  const pre = $("log-lines");
  pre.textContent = "";
  const lines = [];
  const src = new EventSource(`/api/servers/${encodeURIComponent(state.server)}/log`);
  state.logSource = src;
  let pending = false;
  src.onmessage = (ev) => {
    lines.push(JSON.parse(ev.data));
    if (lines.length > 500) lines.splice(0, lines.length - 500);
    if (pending) return;
    pending = true;
    requestAnimationFrame(() => {
      pending = false;
      const main = pre.closest("main");
      const atBottom = main.scrollHeight - main.scrollTop - main.clientHeight < 40;
      pre.textContent = lines.join("\n");
      if (atBottom) main.scrollTop = main.scrollHeight;
    });
  };
}

document.addEventListener("visibilitychange", () => {
  if (document.hidden) closeLog();
  else if (!$("app").hidden && !$("log").hidden) openLog();
});

// ---------- start ----------
async function start() {
  const s = await api("/api/session").catch(() => ({ authenticated: false }));
  if (!s.authenticated) { showLogin(); return; }
  $("login").hidden = true;
  $("app").hidden = false;
  const id = await loadServers();
  if (id) selectServer(id);
}

start();
