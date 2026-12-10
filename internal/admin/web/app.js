"use strict";
// All dynamic text goes through textContent (see h()), never innerHTML.

const $ = (id) => document.getElementById(id);
const main = $("main");
let token = "";
try { token = sessionStorage.getItem("archway_token") || ""; } catch (e) { /* storage blocked */ }
let timer = null;

function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === false || v == null) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const kid of kids.flat()) {
    if (kid == null || kid === false) continue;
    el.append(kid.nodeType ? kid : document.createTextNode(String(kid)));
  }
  return el;
}

function toast(msg) {
  const t = $("toast");
  t.textContent = msg;
  t.classList.add("show");
  clearTimeout(toast.t);
  toast.t = setTimeout(() => t.classList.remove("show"), 2200);
}

async function api(path, opts = {}) {
  const res = await fetch("/admin/api/" + path, {
    method: opts.method || "GET",
    headers: Object.assign({ Authorization: "Bearer " + token }, opts.body ? { "Content-Type": "application/json" } : {}),
    body: opts.body ? JSON.stringify(opts.body) : undefined,
  });
  if (res.status === 401) { showLogin("Token rejected. Check ARCHWAY_ADMIN_TOKEN."); throw new Error("unauthorized"); }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

function copy(text) {
  const done = () => toast("Copied");
  if (navigator.clipboard) navigator.clipboard.writeText(text).then(done, () => toast("Copy failed, select the text instead"));
  else toast("Copy not available here, select the text instead");
}

const fmt = (n) => Number(n || 0).toLocaleString();
const money = (n) => "$" + Number(n || 0).toFixed(n >= 1 ? 2 : 4);
const ago = (iso) => {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return Math.floor(s) + "s ago";
  if (s < 3600) return Math.floor(s / 60) + "m ago";
  if (s < 86400) return Math.floor(s / 3600) + "h ago";
  return Math.floor(s / 86400) + "d ago";
};
const pill = (text, kind) => h("span", { class: "pill " + kind }, text);
const breakerPill = (s) => pill(s === "closed" ? "healthy" : s === "open" ? "circuit open" : "probing", s === "closed" ? "ok" : s === "open" ? "bad" : "warn");
const plural = (n, one, many) => fmt(n) + " " + (n === 1 ? one : (many || one + "s"));
const STATES = { untested: ["untested", "off"], healthy: ["healthy", "ok"], degraded: ["degraded", "warn"], limited: ["rate limited", "warn"], open: ["circuit open", "bad"], probing: ["probing", "warn"] };
const statePill = (s) => { const x = STATES[s] || STATES.untested; return pill(x[0], x[1]); };
const svgEl = (tag, attrs, ...kids) => {
  const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [k, v] of Object.entries(attrs || {})) el.setAttribute(k, v);
  kids.forEach((k) => el.append(k));
  return el;
};
// A combo as a path: stops in the order a request would try them.
function track(targets) {
  return h("ol", { class: "track" }, targets.map((t) => {
    const st = t.no_keys ? "nokeys" : t.locked_out ? "locked" : t.quota_exhausted ? "quota" : (t.state || "untested");
    const words = { nokeys: "no keys", locked: "model locked out", quota: "daily quota used" }[st] || (STATES[st] || STATES.untested)[0];
    return h("li", { class: "stop s-" + st }, h("span", { class: "dot", "aria-hidden": "true" }), h("span", { class: "stop-name mono" }, t.target), h("span", { class: "stop-state" }, words));
  }));
}

// What happened to one request, hop by hop.
function timeline(trail) {
  return h("ol", { class: "timeline" }, trail.map((x) => {
    const i = x.indexOf(": ");
    const [target, why] = i < 0 ? [x, ""] : [x.slice(0, i), x.slice(i + 2)];
    const ok = why === "ok";
    return h("li", { class: ok ? "ok" : "fail" }, h("span", { class: "dot", "aria-hidden": "true" }), h("span", { class: "mono" }, target), h("span", { class: ok ? "" : "muted" }, ok ? "served the request" : why));
  }));
}

// What the router actually knows about a provider, with the last evidence.
function statusCell(p) {
  if (p.keys === 0) return pill("no keys", "off");
  const bits = [];
  if (p.last_issue && p.state !== "healthy") bits.push(h("div", { class: "muted sub" }, "last issue: " + p.last_issue + (p.last_issue_at ? " (" + ago(p.last_issue_at) + ")" : "")));
  if (p.last_ok) bits.push(h("div", { class: "muted sub" }, "last OK " + ago(p.last_ok)));
  else if (p.state === "untested") bits.push(h("div", { class: "muted sub" }, "no request yet"));
  return h("div", {}, statePill(p.state), bits);
}

function bar(used, limit) {
  if (!limit) return h("span", { class: "muted" }, "no limit");
  const pct = Math.min(100, (used / limit) * 100);
  const el = h("div", { class: "bar" + (pct >= 100 ? " bad" : pct >= 80 ? " warn" : ""), role: "progressbar", "aria-valuenow": Math.round(pct), "aria-valuemin": 0, "aria-valuemax": 100 }, h("i"));
  el.firstChild.style.width = pct + "%";
  return el;
}

const opened = new Set(); // expanded detail rows survive refreshes

function table(cols, rows, empty, opts = {}) {
  if (!rows.length) return h("div", { class: "empty" }, empty);
  const body = h("tbody");
  rows.forEach((r) => {
    const tr = h("tr", {}, cols.map((c) => h("td", { class: c.num ? "num" : "", "data-label": c.label || false }, c.render(r))));
    body.append(tr);
    if (!opts.detail) return;
    const key = opts.key(r);
    const d = h("tr", { class: "detail" }, h("td", { colspan: cols.length + 1 }, opts.detail(r)));
    const btn = h("button", { class: "btn small", type: "button", "aria-expanded": "false" }, "Details");
    const set = (open) => {
      btn.setAttribute("aria-expanded", open ? "true" : "false");
      btn.textContent = open ? "Hide" : "Details";
      if (open) { tr.after(d); opened.add(key); } else { d.remove(); opened.delete(key); }
    };
    btn.addEventListener("click", () => set(!d.isConnected));
    tr.append(h("td", {}, btn));
    if (opened.has(key)) set(true);
  });
  return h("div", { class: "table-wrap" }, h("table", { "aria-label": opts.label || false },
    h("thead", {}, h("tr", {}, cols.map((c) => h("th", { class: c.num ? "num" : "" }, c.label || h("span", { class: "sr" }, "Actions"))), opts.detail && h("th", {}, h("span", { class: "sr" }, "Details")))),
    body));
}

const head = (title, sub, ...actions) => h("div", { class: "page-head" }, h("div", {}, h("h1", {}, title), sub && h("div", { class: "muted" }, sub)), h("div", { class: "row" }, actions));
const stat = (label, value, sub) => h("div", { class: "card stat" }, h("div", { class: "label" }, label), h("div", { class: "value" }, value), sub && h("div", { class: "sub" }, sub));

// ---------- pages ----------

const pages = {};

function sparkline(series) {
  const n = series.length || 1, W = 240, H = 48, bw = W / n;
  const max = Math.max(1, ...series.map((b) => b.requests));
  const svg = svgEl("svg", { viewBox: "0 0 " + W + " " + H, preserveAspectRatio: "none", role: "img",
    "aria-label": "Requests per hour over the last 24 hours, peak " + max + " per hour" });
  series.forEach((b, i) => {
    const hr = b.requests ? Math.max(2, (b.requests / max) * (H - 2)) : 1;
    const he = b.errors ? Math.max(2, (b.errors / max) * (H - 2)) : 0;
    const when = new Date(b.start).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
    svg.append(svgEl("rect", { x: i * bw + 1, y: H - hr, width: Math.max(1, bw - 2), height: hr, class: b.requests ? "sp-req" : "sp-zero" },
      svgEl("title", {}, when + ": " + plural(b.requests, "request") + (b.errors ? ", " + plural(b.errors, "error") : ""))));
    if (he) svg.append(svgEl("rect", { x: i * bw + 1, y: H - he, width: Math.max(1, bw - 2), height: he, class: "sp-err" }));
  });
  return h("div", { class: "spark" }, svg, h("div", { class: "spark-axis muted sub" }, h("span", {}, "24h ago"), h("span", {}, "peak " + fmt(max) + "/h"), h("span", {}, "now")));
}

function budgetText(b) {
  if (!b) return "";
  const parts = [];
  if (b.daily_usd > 0) parts.push(money(b.spent_day) + " of " + money(b.daily_usd) + " today");
  if (b.monthly_usd > 0) parts.push(money(b.spent_month) + " of " + money(b.monthly_usd) + " this month");
  return parts.join(", ");
}

pages.overview = async () => {
  const [o, combos] = await Promise.all([api("overview"), api("combos")]);
  const t = o.total, s = o.setup;
  // Client errors (bad model name, bad request) are not the router's fault, so they stay out of the success rate.
  const counted = t.Requests - (t.ClientErrors || 0);
  const okRate = counted > 0 ? Math.round(((counted - t.Errors) / counted) * 100) + "%" : "n/a";
  const errSub = plural(t.Errors, "provider error") + (t.ClientErrors ? ", " + plural(t.ClientErrors, "client error") : "");
  const steps = [
    [s.providers_with_keys > 0, "Add a provider key", "Add a provider and key on the Providers page.", "#/providers"],
    [s.client_keys > 0, "Create a client key", "Clients need one to call the router.", "#/keys"],
    [s.requests_seen, "Send a first request", "Try the playground, or point Hermes or Claude Code at the router.", "#/playground"],
  ];
  const allDone = steps.every((x) => x[0]);
  return h("div", { class: "stack" },
    head("Overview", "Last 24 hours"),
    h("div", { class: "grid stats" },
      stat("Requests", fmt(t.Requests), errSub),
      stat("Success rate", okRate, counted > 0 ? "provider failures only" : "no requests yet"),
      stat("Tokens", fmt(t.TokensIn + t.TokensOut), fmt(t.TokensIn) + " in, " + fmt(t.TokensOut) + " out"),
      stat("Cost", money(t.CostUSD), budgetText(o.budget) || "from your pricing table")),
    o.budget && (o.budget.daily_usd > 0 && o.budget.spent_day >= o.budget.daily_usd || o.budget.monthly_usd > 0 && o.budget.spent_month >= o.budget.monthly_usd) &&
      h("p", { class: "notice", role: "alert" }, "Budget limit reached. Archway refuses new requests until it resets (00:00 UTC for the daily cap, the 1st of the month for the monthly cap)."),
    !allDone && h("div", { class: "card" }, h("h2", {}, "Get started"),
      h("ul", { class: "checklist" }, steps.map(([done, title, hint, link]) =>
        h("li", { class: done ? "done" : "" }, h("span", { class: "tick" }, done ? "✓" : ""),
          h("div", {}, h("a", { href: link }, title), h("div", { class: "hint" }, hint)))))),
    combos.length > 0 && h("div", { class: "card" }, h("h2", {}, "Routes"),
      combos.map((c) => h("div", { class: "route" }, h("div", { class: "route-head" }, h("h3", {}, c.name), h("span", { class: "muted sub" }, stratText(c.strategy))), track(c.targets)))),
    h("div", { class: "card" }, h("h2", {}, "Requests per hour"), t.Requests ? sparkline(o.series || []) : h("div", { class: "empty" }, "No requests yet.")),
    h("div", { class: "card" }, h("h2", {}, "Traffic by target"),
      table([
        { label: "Target", render: (r) => h("span", { class: "mono" }, r.Target) },
        { label: "Requests", num: 1, render: (r) => fmt(r.Requests) },
        { label: "Provider errors", num: 1, render: (r) => r.Errors ? pill(r.Errors, "bad") : "0" },
        { label: "Client errors", num: 1, render: (r) => r.ClientErrors ? pill(r.ClientErrors, "warn") : "0" },
        { label: "Tokens", num: 1, render: (r) => fmt(r.TokensIn + r.TokensOut) },
        { label: "Cost", num: 1, render: (r) => money(r.CostUSD) },
        { label: "Avg latency", num: 1, render: (r) => r.AvgLatency + " ms" },
      ], o.targets, "No requests yet.", { label: "Traffic by target" })),
    h("div", { class: "card" }, h("h2", {}, "Traffic by client key"),
      table([
        { label: "Client", render: (c) => c.name || c.key_id || "(admin test)" },
        { label: "Requests", num: 1, render: (c) => fmt(c.requests) },
        { label: "Errors", num: 1, render: (c) => c.errors ? pill(c.errors, "bad") : "0" },
        { label: "Tokens", num: 1, render: (c) => fmt(c.tokens) },
        { label: "Cost", num: 1, render: (c) => money(c.cost_usd) },
        { label: "Last used", render: (c) => c.last_used ? ago(c.last_used) : "never" },
      ], o.clients || [], "No requests yet.", { label: "Traffic by client key" })),
    h("div", { class: "card" }, h("h2", {}, "Provider health"), providerTable(o.providers)));
};

// Headroom comes from the provider's own x-ratelimit-* headers, so it shows
// what the provider says is left, not just what this router has counted.
function headroom(st) {
  if (!st || !st.has_headroom) return h("span", { class: "muted" }, "not reported");
  const parts = [];
  if (st.rem_requests >= 0) parts.push(fmt(st.rem_requests) + " req");
  if (st.rem_tokens >= 0) parts.push(fmt(st.rem_tokens) + " tok");
  const low = (st.rem_requests === 0 || st.rem_tokens === 0);
  return h("div", {}, h("div", {}, pill(parts.join(", ") + " left", low ? "bad" : "ok")),
    st.reset_in_sec > 0 && h("div", { class: "muted sub" }, "resets in " + st.reset_in_sec + "s" + (st.keys > 1 ? " (key " + st.headroom_key + ")" : "")));
}

function providerTable(list) {
  return table([
    { label: "Provider", render: (p) => h("div", {}, h("strong", {}, p.name), h("div", { class: "muted mono" }, p.base_url)) },
    { label: "Status", render: statusCell },
    { label: "Keys", render: (p) => p.keys + (p.keys_cooling ? " (" + p.keys_cooling + " cooling)" : "") },
    { label: "Requests today", render: (p) => h("div", {}, h("div", {}, fmt(p.today_requests) + (p.daily_requests ? " / " + fmt(p.daily_requests) : "")), bar(p.today_requests, p.daily_requests)) },
    { label: "Headroom", render: (p) => headroom(p) },
    { label: "Tokens today", render: (p) => h("div", {}, h("div", {}, fmt(p.today_tokens) + (p.daily_tokens ? " / " + fmt(p.daily_tokens) : "")), bar(p.today_tokens, p.daily_tokens)) },
  ], list, "No providers configured.", { label: "Provider health" });
}

let editingProvider = null;
let providerDraft = null; // duplicate of an existing provider, keys not copied
let comboDraft = null;
let focusAfter = null; // element id to scroll to after the next render

// Model names per provider come from the provider's own /models list.
const modelCache = {};
async function loadModels(provider) {
  if (!provider) return { list: [], err: "" };
  if (!modelCache[provider]) {
    modelCache[provider] = api("models?provider=" + encodeURIComponent(provider))
      .then((r) => ({ list: Array.isArray(r) ? r : (r.models || r.data || []), err: "" }), (e) => { delete modelCache[provider]; return { list: [], err: e.message }; });
  }
  return modelCache[provider];
}

const STRATS = [
  ["priority", "priority: always start at the top", "always starts at the top"],
  ["last-good", "last-good: start with what worked last", "starts with what worked last"],
  ["round-robin", "round-robin: take turns", "takes turns"],
  ["weighted", "weighted: share by weight", "shares traffic by weight"],
  ["cost-optimized", "cost-optimized: cheapest first", "cheapest first (free targets lead)"],
  ["headroom", "headroom: most requests left first", "most requests left first"],
];
const stratText = (name) => (STRATS.find((x) => x[0] === name) || STRATS[0])[2];

const sourcePill = (src) => h("span", { class: "muted sub" }, src === "ui" ? "managed in the UI" : "from config.json");
const num = (el) => Math.max(0, parseInt(el.value, 10) || 0);

pages.providers = async () => {
  const [status, cfg] = await Promise.all([api("providers"), api("config")]);
  const st = Object.fromEntries(status.map((p) => [p.name, p]));
  const cur = editingProvider ? cfg.providers.find((p) => p.name === editingProvider && p.source === "ui") : null;
  if (editingProvider && !cur) editingProvider = null;
  const dup = !cur && providerDraft ? providerDraft : null;

  const f = {
    preset: h("select", { id: "fpreset" }, h("option", { value: "" }, "Choose a preset..."), cfg.presets.map((p) => h("option", { value: p.id }, p.label))),
    name: h("input", { id: "fname", placeholder: "groq", maxlength: "40", autocomplete: "off" }),
    url: h("input", { id: "furl", placeholder: "https://api.example.com/v1", autocomplete: "off" }),
    keys: h("textarea", { id: "fkeys", placeholder: cur && cur.key_hints.length ? "Leave blank to keep " + cur.key_hints.length + " stored key(s). One new key per line replaces them." : "One API key per line. Key 1 is used first, the next one when it is rate limited.", spellcheck: "false", autocomplete: "off" }),
    clear: h("input", { id: "fclear", type: "checkbox" }),
    rpm: h("input", { id: "frpm", type: "number", min: "0", value: "0" }),
    conc: h("input", { id: "fconc", type: "number", min: "0", value: "0" }),
    dreq: h("input", { id: "fdreq", type: "number", min: "0", value: "0" }),
    dtok: h("input", { id: "fdtok", type: "number", min: "0", value: "0" }),
  };
  if (cur) {
    f.name.value = cur.name; f.name.setAttribute("readonly", ""); f.url.value = cur.base_url;
    f.rpm.value = cur.rpm; f.conc.value = cur.max_concurrent; f.dreq.value = cur.daily_requests; f.dtok.value = cur.daily_tokens;
  }
  if (dup) {
    f.name.value = dup.fresh ? dup.name : dup.name + "-copy"; f.url.value = dup.base_url;
    f.rpm.value = dup.rpm; f.conc.value = dup.max_concurrent; f.dreq.value = dup.daily_requests; f.dtok.value = dup.daily_tokens;
  }
  f.preset.addEventListener("change", () => {
    const p = cfg.presets.find((x) => x.id === f.preset.value);
    if (!p) return;
    if (!cur) f.name.value = p.name;
    f.url.value = p.base_url;
  });
  const save = async (e) => {
    e.preventDefault();
    try {
      await api("providers", { method: "POST", body: {
        name: f.name.value.trim(), base_url: f.url.value.trim(), keys: f.keys.value.split("\n").map((x) => x.trim()).filter(Boolean),
        clear_keys: f.clear.checked, rpm: num(f.rpm), max_concurrent: num(f.conc), daily_requests: num(f.dreq), daily_tokens: num(f.dtok) } });
      toast(cur ? "Provider updated" : "Provider added");
      editingProvider = null; providerDraft = null;
      route();
    } catch (err) { formError.textContent = err.message; }
  };
  const formError = h("p", { class: "error", role: "alert" });

  const detectOut = h("div");
  const detectBtn = h("button", { class: "btn", type: "button", onclick: async () => {
    detectBtn.disabled = true; detectBtn.textContent = "Looking...";
    try {
      const found = (await api("discover")).filter((d) => !cfg.providers.some((p) => p.base_url === d.base_url));
      detectOut.replaceChildren(h("div", { class: "card" }, h("h2", {}, "Local servers"),
        found.length ? found.map((d) => h("div", { class: "row" },
          h("strong", {}, d.name), h("span", { class: "muted mono" }, d.base_url), h("span", { class: "muted sub" }, plural(d.models.length, "model")),
          h("button", { class: "btn", type: "button", onclick: () => { editingProvider = null; providerDraft = { name: d.name, base_url: d.base_url, rpm: 0, max_concurrent: 0, daily_requests: 0, daily_tokens: 0, fresh: true }; focusAfter = "pform"; route(); } }, "Add")))
          : h("p", { class: "muted" }, "Nothing new found. Checked Ollama (11434), LM Studio (1234) and llama.cpp (8080) on this computer.")));
    } catch (e) { toast(e.message); }
    detectBtn.disabled = false; detectBtn.textContent = "Detect local servers";
  } }, "Detect local servers");
  const rows = cfg.providers.map((p) => Object.assign({}, p, { st: st[p.name] || {} }));
  const list = table([
    { label: "Provider", render: (p) => h("div", {}, h("strong", {}, p.name), h("div", { class: "muted mono" }, p.base_url)) },
    { label: "Source", render: (p) => sourcePill(p.source) },
    { label: "Status", render: (p) => p.st.name ? statusCell(p.st) : pill("loading", "off") },
    { label: "Keys", render: (p) => p.source === "ui" ? (p.key_hints.length ? p.key_hints.join(", ") : "none") : (p.key_envs.length ? p.key_envs.join(", ") : "none needed") },
    { label: "Headroom", render: (p) => headroom(p.st.name ? p.st : null) },
    { label: "Today", render: (p) => h("div", {}, h("div", {}, fmt(p.st.today_requests) + (p.daily_requests ? " / " + fmt(p.daily_requests) : "") + " req"), bar(p.st.today_requests || 0, p.daily_requests)) },
    { label: "", render: (p) => h("div", { class: "row" },
      p.source === "ui" && h("button", { class: "btn", onclick: () => { editingProvider = p.name; providerDraft = null; focusAfter = "pform"; route(); } }, "Edit"),
      h("button", { class: "btn", title: "Copy these settings into a new UI-managed provider", onclick: () => { editingProvider = null; providerDraft = p; focusAfter = "pform"; route(); } }, "Duplicate"),
      p.source === "ui" && 
      h("button", { class: "btn danger", onclick: async () => {
        if (!confirm("Delete provider " + p.name + "? Its stored keys are erased.")) return;
        try { await api("providers/" + encodeURIComponent(p.name), { method: "DELETE" }); toast("Provider deleted"); route(); } catch (err) { toast(err.message); }
      } }, "Delete")) },
  ], rows, "No providers yet. Add one below.", { label: "Providers" });

  return h("div", { class: "stack" },
    head("Providers", "Quotas reset at 00:00 UTC. Changes apply immediately, no restart.", detectBtn),
    detectOut,
    h("div", { class: "card" }, list),
    h("form", { class: "card", id: "pform", onsubmit: save },
      h("h2", {}, cur ? "Edit " + cur.name : dup ? (dup.fresh ? "Add " + dup.name : "Duplicate " + dup.name) : "Add a provider"),
      dup && !dup.fresh && h("p", { class: "notice" }, "Settings copied from " + dup.name + ". Keys are never copied: paste the keys for the new provider below."),
      dup && dup.fresh && h("p", { class: "muted sub" }, "Found on this computer. Local servers need no key, so leave the keys box empty."),
      !cfg.key_storage && h("p", { class: "notice" }, "Keys cannot be stored from the UI yet. Run ", h("code", {}, "archway keygen"), ", set the result as ARCHWAY_MASTER_KEY and restart. Keyless providers like Ollama work now, and config.json providers can use key_envs."),
      !cur && !dup && [h("label", { for: "fpreset" }, "Preset"), f.preset],
      h("label", { for: "fname" }, "Name"), f.name,
      h("label", { for: "furl" }, "Base URL"), f.url,
      h("label", { for: "fkeys" }, "API keys (stored encrypted)"), f.keys,
      cur && cur.key_hints.length > 0 && h("label", { class: "check" }, f.clear, " Remove all stored keys"),
      h("div", { class: "grid four" },
        h("div", {}, h("label", { for: "frpm" }, "Requests per minute"), f.rpm),
        h("div", {}, h("label", { for: "fconc" }, "Max concurrent"), f.conc),
        h("div", {}, h("label", { for: "fdreq" }, "Daily requests"), f.dreq),
        h("div", {}, h("label", { for: "fdtok" }, "Daily tokens"), f.dtok)),
      h("p", { class: "muted" }, "0 means no limit. Copy limits from the provider's own rate-limit page."),
      formError,
      h("div", { class: "row" },
        h("button", { class: "btn primary", type: "submit" }, cur ? "Save changes" : "Add provider"),
        (cur || dup) && h("button", { class: "btn ghost", type: "button", onclick: () => { editingProvider = null; providerDraft = null; route(); } }, "Cancel"))));
};

pages.combos = async () => {
  const [status, cfg] = await Promise.all([api("combos"), api("config")]);
  const stByName = Object.fromEntries(status.map((c) => [c.name, c]));
  const srcByName = Object.fromEntries(cfg.combos.map((c) => [c.name, c.source]));
  const editor = h("div");

  const draftFrom = (c, copy) => ({ name: c ? (copy ? c.name + "-copy" : c.name) : "", editing: !!c && !copy, strategy: c ? c.strategy : "priority", targets: c ? c.targets.map((t) => ({ provider: t.provider, model: t.model, weight: t.weight || 0 })) : [{ provider: cfg.providers.length ? cfg.providers[0].name : "", model: "" }] });
  if (!comboDraft) comboDraft = draftFrom(null);

  const drawEditor = () => {
    const d = comboDraft;
    const err = h("p", { class: "error", role: "alert" });
    const name = h("input", { id: "cname", value: d.name, placeholder: "hermes", maxlength: "40" });
    if (d.editing) name.setAttribute("readonly", "");
    name.addEventListener("input", () => { d.name = name.value; });
    const strat = h("select", { id: "cstrat" }, STRATS.map(([v, label]) => h("option", { value: v }, label)));
    strat.value = d.strategy;
    strat.addEventListener("change", () => { d.strategy = strat.value; drawEditor(); });
    const move = (i, by) => { const j = i + by; if (j < 0 || j >= d.targets.length) return; [d.targets[i], d.targets[j]] = [d.targets[j], d.targets[i]]; drawEditor(); };
    const rows = d.targets.map((t, i) => {
      const ps = h("select", { "aria-label": "Provider for target " + (i + 1) }, cfg.providers.map((p) => h("option", { value: p.name }, p.name)));
      ps.value = t.provider;
      ps.addEventListener("change", () => { t.provider = ps.value; });
      const listId = "models-" + i;
      const dl = h("datalist", { id: listId });
      const model = h("input", { "aria-label": "Model for target " + (i + 1), placeholder: "pick or type a model name", value: t.model, list: listId, autocomplete: "off" });
      const note = h("div", { class: "tnote muted sub" });
      const result = h("div", { class: "tnote", "aria-live": "polite" });
      let known = null;
      const showResult = () => {
        if (!t.result) { result.replaceChildren(); return; }
        result.replaceChildren(pill(t.result.ok ? "works" : "failed", t.result.ok ? "ok" : "bad"), " ",
          h("span", { class: "muted sub" }, t.result.ms + " ms"), t.result.error && h("span", { class: "error sub" }, " " + t.result.error));
      };
      const showNote = () => {
        if (!known) { note.textContent = "Loading model list..."; return; }
        if (known.err) { note.textContent = "Could not list models (" + known.err + "). Type the name from the provider's docs."; return; }
        const m = model.value.trim();
        if (m && !known.list.includes(m)) note.textContent = "Not in " + t.provider + "'s model list (" + fmt(known.list.length) + " models). Test it before saving.";
        else note.textContent = fmt(known.list.length) + " models available from " + t.provider + ".";
      };
      const learn = () => loadModels(t.provider).then((k) => {
        known = k;
        dl.replaceChildren(...k.list.map((m) => h("option", { value: m })));
        showNote();
      });
      ps.addEventListener("change", () => { t.provider = ps.value; t.result = null; showResult(); known = null; showNote(); learn(); });
      model.addEventListener("input", () => { t.model = model.value; t.result = null; showResult(); showNote(); });
      const testBtn = h("button", { class: "btn", type: "button", onclick: async () => {
        if (!t.provider || !t.model.trim()) { t.result = { ok: false, ms: 0, error: "choose a provider and model first" }; showResult(); return; }
        testBtn.disabled = true; testBtn.textContent = "Testing...";
        try {
          const r = await api("test", { method: "POST", body: { model: t.provider + "/" + t.model.trim(), prompt: "Reply with the single word OK." } });
          t.result = { ok: r.ok, ms: r.latency_ms, error: r.error || "" };
        } catch (ex) { t.result = { ok: false, ms: 0, error: ex.message }; }
        testBtn.disabled = false; testBtn.textContent = "Test";
        showResult();
      } }, "Test");
      showResult(); showNote(); learn();
      const weight = d.strategy === "weighted" ? h("input", { type: "number", min: "1", class: "weight", "aria-label": "Weight for target " + (i + 1), title: "Share of traffic, relative to the other targets", value: t.weight || 1 }) : null;
      if (weight) weight.addEventListener("input", () => { t.weight = Math.max(1, parseInt(weight.value, 10) || 1); });
      return h("div", { class: "target-edit" },
        h("div", { class: "trow" + (weight ? " weighted" : "") }, h("span", { class: "n" }, i + 1), ps, model, weight, testBtn,
          h("button", { class: "btn", type: "button", "aria-label": "Move target " + (i + 1) + " up", onclick: () => move(i, -1) }, "↑"),
          h("button", { class: "btn", type: "button", "aria-label": "Move target " + (i + 1) + " down", onclick: () => move(i, 1) }, "↓"),
          h("button", { class: "btn danger", type: "button", "aria-label": "Remove target " + (i + 1), onclick: () => { d.targets.splice(i, 1); drawEditor(); } }, "×")),
        dl, note, result);
    });
    editor.replaceChildren(h("form", { class: "card", id: "cform", onsubmit: async (e) => {
      e.preventDefault();
      try {
        await api("combos/" + encodeURIComponent(d.name.trim()), { method: "PUT", body: { strategy: d.strategy, targets: d.targets.map((t) => ({ provider: t.provider, model: t.model.trim(), weight: d.strategy === "weighted" ? (t.weight || 1) : 0 })) } });
        toast("Combo saved"); comboDraft = null; route();
      } catch (ex) { err.textContent = ex.message; }
    } },
      h("h2", {}, d.editing ? "Edit " + d.name : d.copyOf ? "Duplicate " + d.copyOf : "New combo"),
      cfg.providers.length === 0 && h("p", { class: "notice" }, "Add a provider first (Providers page)."),
      h("label", { for: "cname" }, "Name (clients use this as the model)"), name,
      h("label", { for: "cstrat" }, "Strategy"), strat,
      h("label", {}, d.strategy === "priority" || d.strategy === "last-good" ? "Targets, tried in this order" : "Targets"),
      d.strategy === "headroom" && h("p", { class: "muted sub" }, "Uses the limits each provider reports in its response headers. Providers that report nothing keep this order."),
      d.strategy === "cost-optimized" && h("p", { class: "muted sub" }, "Uses the pricing table in config.json. A target with no price counts as free."), h("div", { class: "targets" }, rows),
      h("div", { class: "row" }, h("button", { class: "btn", type: "button", onclick: () => { d.targets.push({ provider: cfg.providers.length ? cfg.providers[0].name : "", model: "" }); drawEditor(); } }, "Add target")),
      err,
      h("div", { class: "row" }, h("button", { class: "btn primary", type: "submit" }, "Save combo"),
        (d.editing || d.copyOf) && h("button", { class: "btn ghost", type: "button", onclick: () => { comboDraft = null; route(); } }, "Cancel"))));
  };
  drawEditor();

  const testOut = h("div");
  const cards = cfg.combos.map((c) => {
    const live = stByName[c.name] || { targets: [] };
    const isUI = c.source === "ui";
    return h("div", { class: "card" },
      h("div", { class: "route-head" }, h("h2", {}, c.name), h("span", { class: "muted sub" }, stratText(c.strategy)), sourcePill(c.source)),
      track(live.targets),
      h("div", { class: "row actions" },
        h("button", { class: "btn", onclick: async (ev) => {
          const btn = ev.currentTarget; btn.disabled = true;
          try {
            const r = await api("test", { method: "POST", body: { model: c.name, prompt: "Reply with the single word OK." } });
            testOut.replaceChildren(h("div", { class: "card" }, h("div", { class: "row" }, h("strong", {}, c.name), pill(r.ok ? "works" : "failed", r.ok ? "ok" : "bad"), r.target && h("span", { class: "mono" }, r.target), h("span", { class: "muted" }, r.latency_ms + " ms")), r.error && h("p", { class: "error" }, r.error)));
          } catch (ex) { toast(ex.message); }
          btn.disabled = false;
        } }, "Test"),
        isUI && h("button", { class: "btn", onclick: () => { comboDraft = draftFrom(c); focusAfter = "cform"; route(); } }, "Edit"),
        h("button", { class: "btn", title: "Copy this combo into a new UI-managed combo", onclick: () => { comboDraft = Object.assign(draftFrom(c, true), { copyOf: c.name }); focusAfter = "cform"; route(); } }, "Duplicate"),
        isUI && h("button", { class: "btn danger", onclick: async () => {
          if (!confirm("Delete combo " + c.name + "?")) return;
          try { await api("combos/" + encodeURIComponent(c.name), { method: "DELETE" }); toast("Combo deleted"); route(); } catch (ex) { toast(ex.message); }
        } }, "Delete"),
        !isUI && h("span", { class: "muted sub" }, "defined in config.json, duplicate it to edit in the UI")));
  });
  return h("div", { class: "stack" },
    head("Combos", "Targets are listed in the order they would be tried right now. Changes apply immediately."),
    testOut, cards.length ? cards : h("div", { class: "card empty" }, "No combos yet. Create one below."), editor);
};

pages.keys = async () => {
  const keys = await api("keys");
  const combos = await api("combos");
  const reveal = h("div");
  const name = h("input", { id: "kname", placeholder: "hermes", maxlength: "60" });
  const sel = h("select", { id: "kcombo" }, h("option", { value: "" }, "All combos"), combos.map((c) => h("option", { value: c.name }, c.name)));
  const create = async (e) => {
    e.preventDefault();
    try {
      const r = await api("keys", { method: "POST", body: { name: name.value, allowed_combos: sel.value ? [sel.value] : [] } });
      reveal.replaceChildren(h("div", { class: "card reveal" }, h("strong", {}, "Copy this key now. It is shown only once."),
        h("pre", { class: "snippet" }, r.key),
        h("div", { class: "row" }, h("button", { class: "btn primary", type: "button", onclick: () => copy(r.key) }, "Copy key"))));
      name.value = "";
      toast("Key created");
      renderList();
    } catch (err) { toast(err.message); }
  };
  const listBox = h("div");
  const renderList = async () => {
    const ks = await api("keys");
    listBox.replaceChildren(table([
      { label: "Name", render: (k) => k.name },
      { label: "ID", render: (k) => h("span", { class: "mono" }, k.id) },
      { label: "Access", render: (k) => (k.allowed_combos && k.allowed_combos.length) ? k.allowed_combos.join(", ") : "all combos" },
      { label: "Created", render: (k) => ago(k.created) },
      { label: "Last used", render: (k) => k.last_used ? ago(k.last_used) : "never" },
      { label: "Requests 24h", num: 1, render: (k) => fmt(k.requests_24h) },
      { label: "Status", render: (k) => k.revoked ? pill("revoked", "off") : pill("active", "ok") },
      { label: "", render: (k) => !k.revoked && h("button", { class: "btn danger", onclick: async () => {
        if (!confirm("Revoke key " + k.name + "? Clients using it will stop working.")) return;
        try { await api("keys/" + encodeURIComponent(k.id) + "/revoke", { method: "POST" }); toast("Key revoked"); renderList(); } catch (err) { toast(err.message); }
      } }, "Revoke") },
    ], ks, "No client keys yet. Create one above.", { label: "Client keys" }));
  };
  renderList();
  return h("div", { class: "stack" }, head("Client keys", "Clients such as Hermes or Claude Code use these to call the router. Only hashes are stored."),
    h("form", { class: "card", onsubmit: create }, h("h2", {}, "New key"),
      h("label", { for: "kname" }, "Name"), name, h("label", { for: "kcombo" }, "Allowed combos"), sel,
      h("div", { class: "row" }, h("button", { class: "btn primary", type: "submit" }, "Create key"))),
    reveal, h("div", { class: "card" }, listBox));
};

const rf = { cls: "", model: "", key: "" }; // request filters survive navigation
const classPill = (r) => pill(r.status, r.class === "ok" ? "ok" : r.class === "client" ? "warn" : "bad");

pages.requests = async () => {
  let all = [];
  let keySig = "";
  const cls = h("select", { id: "rf-cls" }, [["", "All results"], ["ok", "Succeeded"], ["provider", "Provider errors"], ["client", "Client errors"]].map(([v, l]) => h("option", { value: v }, l)));
  const model = h("input", { id: "rf-model", type: "search", placeholder: "model or target contains...", autocomplete: "off" });
  const key = h("select", { id: "rf-key" }, h("option", { value: "" }, "All client keys"));
  cls.value = rf.cls; model.value = rf.model;
  const count = h("div", { class: "muted sub", role: "status" });
  const box = h("div");

  const draw = () => {
    const q = rf.model.trim().toLowerCase();
    const rows = all.filter((r) => (!rf.cls || r.class === rf.cls) && (!rf.key || r.client_key_id === rf.key) &&
      (!q || (r.combo || "").toLowerCase().includes(q) || (r.target || "").toLowerCase().includes(q)));
    count.textContent = "Showing " + fmt(rows.length) + " of " + fmt(all.length) + " recent requests";
    const next = table([
      { label: "When", render: (r) => ago(r.ts) },
      { label: "Client", render: (r) => r.client_key_name || h("span", { class: "muted" }, "admin test") },
      { label: "Model", render: (r) => h("span", { class: "mono" }, r.combo) },
      { label: "Served by", render: (r) => r.target ? h("span", { class: "mono" }, r.target) : h("span", { class: "muted" }, "nothing") },
      { label: "Status", render: classPill },
      { label: "Tokens", num: 1, render: (r) => fmt(r.tokens_in + r.tokens_out) },
      { label: "Cost", num: 1, render: (r) => money(r.cost_usd) },
      { label: "Latency", num: 1, render: (r) => r.latency_ms + " ms" },
    ], rows, all.length ? "No requests match these filters." : "No requests yet.", {
      label: "Recent requests", key: (r) => r.ts + "|" + r.combo + "|" + (r.client_key_id || ""),
      detail: (r) => h("div", { class: "trail" },
        h("div", { class: "muted sub" }, (r.stream ? "Streamed. " : "") + "Result: " + (r.class === "ok" ? "success" : r.class === "client" ? "client error (not a provider fault)" : "provider error")),
        r.trail && r.trail.length ? timeline(r.trail)
          : h("div", {}, r.target ? "Served directly by " + r.target + ", no fallbacks needed." : "No target was tried."),
        r.err && h("p", { class: "error" }, r.err)),
    });
    const cur = box.firstElementChild;
    if (cur && cur.outerHTML === next.outerHTML) return;
    box.replaceChildren(next);
  };
  const load = async () => {
    all = await api("requests?limit=500");
    const seen = new Map();
    all.forEach((r) => { if (r.client_key_id && !seen.has(r.client_key_id)) seen.set(r.client_key_id, r.client_key_name || r.client_key_id); });
    const sig = [...seen].join("|");
    if (sig !== keySig) {
      keySig = sig;
      key.replaceChildren(h("option", { value: "" }, "All client keys"), ...[...seen].map(([id, n]) => h("option", { value: id }, n)));
      key.value = seen.has(rf.key) ? rf.key : "";
      rf.key = key.value;
    }
    draw();
  };
  cls.addEventListener("change", () => { rf.cls = cls.value; draw(); });
  key.addEventListener("change", () => { rf.key = key.value; draw(); });
  model.addEventListener("input", () => { rf.model = model.value; draw(); });

  await load();
  const view = h("div", { class: "stack" }, head("Requests", "Newest first. Click Details to see which targets were tried. Only metadata is logged, never prompts or keys."),
    h("div", { class: "card" },
      h("div", { class: "filters" },
        h("div", {}, h("label", { for: "rf-cls" }, "Result"), cls),
        h("div", {}, h("label", { for: "rf-key" }, "Client key"), key),
        h("div", {}, h("label", { for: "rf-model" }, "Model"), model)),
      count, box));
  view.refresh = load; // auto refresh updates only the list, never the filter inputs
  return view;
};

pages.playground = async () => {
  const combos = await api("combos");
  const sel = h("select", { id: "pmodel" }, combos.map((c) => h("option", { value: c.name }, c.name)));
  const prompt = h("textarea", { id: "pprompt" });
  prompt.value = "Reply with one short sentence confirming you can hear me.";
  const out = h("div");
  const btn = h("button", { class: "btn primary", type: "submit" }, "Send");
  const send = async (e) => {
    e.preventDefault();
    btn.disabled = true; btn.textContent = "Sending...";
    out.replaceChildren();
    try {
      const r = await api("test", { method: "POST", body: { model: sel.value, prompt: prompt.value } });
      out.replaceChildren(h("div", { class: "card" },
        h("div", { class: "row" }, pill(r.ok ? "success" : "failed", r.ok ? "ok" : "bad"), r.target && h("span", { class: "mono" }, r.target), h("span", { class: "muted" }, r.latency_ms + " ms")),
        r.text && h("pre", { class: "snippet" }, r.text),
        r.error && h("p", { class: "error" }, r.error)));
    } catch (err) { out.replaceChildren(h("p", { class: "error" }, err.message)); }
    btn.disabled = false; btn.textContent = "Send";
  };
  return h("div", { class: "stack" }, head("Playground", "Sends one prompt through the router. No client key needed."),
    h("form", { class: "card", onsubmit: send }, h("label", { for: "pmodel" }, "Combo"), sel, h("label", { for: "pprompt" }, "Prompt"), prompt,
      h("div", { class: "row" }, btn)), out);
};

pages.connect = async () => {
  const combos = await api("combos");
  const base = location.origin;
  const model = combos.length ? combos[0].name : "hermes";
  const snip = (title, text) => h("div", {}, h("div", { class: "snip-head" }, h("strong", {}, title),
    h("button", { class: "btn", type: "button", onclick: () => copy(text) }, "Copy")), h("pre", { class: "snippet" }, text));
  return h("div", { class: "stack" }, head("Connect a client", "Create a client key first (Client keys page), then use it below."),
    h("div", { class: "card" },
      snip("Hermes and other OpenAI-compatible clients", "base_url = " + base + "/v1\napi_key  = <your client key>\nmodel    = " + model),
      snip("Claude Code (Anthropic API, for example with DeepSeek)", "export ANTHROPIC_BASE_URL=" + base + "\nexport ANTHROPIC_AUTH_TOKEN=<your client key>\nexport ANTHROPIC_MODEL=" + model + "\nexport ANTHROPIC_DEFAULT_OPUS_MODEL=" + model + "\nexport ANTHROPIC_DEFAULT_SONNET_MODEL=" + model + "\nexport ANTHROPIC_DEFAULT_HAIKU_MODEL=" + model + "\nexport ANTHROPIC_SMALL_FAST_MODEL=" + model + "\nclaude"),
      snip("curl", "curl " + base + "/v1/chat/completions \\\n  -H \"Authorization: Bearer <your client key>\" \\\n  -d '{\"model\":\"" + model + "\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}'")),
    h("p", { class: "muted" }, "Model names are combo names. Use provider/model (for example deepseek/deepseek-flash) to target one model directly, or auto and auto/cheap to let Archway choose among every target you have configured. Aliases in config.json (for example \"claude-opus-*\": \"smart\") map names a client insists on to a combo."));
};

// ---------- shell ----------

function showLogin(msg) {
  clearInterval(timer);
  $("app").classList.add("hidden");
  $("login").classList.remove("hidden");
  $("login-error").textContent = msg || "";
  $("token").focus();
}

let routeGen = 0;
const currentPage = () => location.hash.replace(/^#\//, "") || "overview";
const typing = () => { const a = document.activeElement; return !!a && main.contains(a) && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName); };

async function route(auto) {
  const page = pages[currentPage()] ? currentPage() : "overview";
  if (auto && (typing() || document.hidden)) return;
  const gen = auto ? routeGen : ++routeGen;
  document.querySelectorAll("#nav a").forEach((a) => {
    const on = a.dataset.page === page;
    a.classList.toggle("active", on);
    if (on) a.setAttribute("aria-current", "page"); else a.removeAttribute("aria-current");
  });
  document.title = page.charAt(0).toUpperCase() + page.slice(1) + " | Archway";
  const cur = main.firstElementChild;
  const same = cur && cur.dataset.page === page;
  try {
    if (auto && same && cur.refresh) { await cur.refresh(); return; }
    const view = await pages[page]();
    if (gen !== routeGen) return; // user navigated while this was loading
    view.dataset.page = page;
    if (auto && same && cur.outerHTML === view.outerHTML) return; // nothing changed, no flicker
    const y = window.scrollY;
    main.replaceChildren(view);
    if (auto) window.scrollTo(0, y);
    if (focusAfter) {
      const el = $(focusAfter); focusAfter = null;
      if (el) { el.scrollIntoView({ block: "start" }); const f = el.querySelector("input:not([readonly])"); if (f) f.focus({ preventScroll: true }); }
    }
  } catch (err) {
    if (auto || err.message === "unauthorized") return;
    main.replaceChildren(h("div", { class: "card" }, h("p", { class: "error" }, "Could not load: " + err.message)));
  }
}

function start() {
  $("login").classList.add("hidden");
  $("app").classList.remove("hidden");
  route();
  clearInterval(timer);
  timer = setInterval(() => { if (["overview", "requests"].includes(currentPage())) route(true); }, 5000);
}

$("login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  token = $("token").value.trim();
  try {
    await api("providers");
    try { sessionStorage.setItem("archway_token", token); } catch (err) { /* ignore */ }
    $("token").value = "";
    start();
  } catch (err) { if (err.message !== "unauthorized") $("login-error").textContent = err.message; }
});
$("logout").addEventListener("click", () => {
  try { sessionStorage.removeItem("archway_token"); } catch (e) { /* ignore */ }
  token = "";
  showLogin("");
});
window.addEventListener("hashchange", () => { if (!token) return; route().then(() => main.focus({ preventScroll: true })); window.scrollTo(0, 0); });
$("skip").addEventListener("click", (e) => { e.preventDefault(); main.focus(); });

if (token) {
  api("providers").then(start, () => showLogin(""));
} else {
  showLogin("");
}
