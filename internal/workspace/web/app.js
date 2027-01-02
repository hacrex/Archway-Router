import { readChatStream } from "/stream.mjs";

const $ = id => document.getElementById(id);
const state = { key: "", models: [], conversations: [], current: null, pending: null, connectAttempt: 0 };
let seq = 0;
const current = () => state.conversations.find(c => c.id === state.current);
const text = (node, value) => { node.textContent = value; };
function element(tag, cls, value) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (value !== undefined) text(e, value);
  return e;
}
function notice(message = "", error = false) {
  text($("notice"), message); $("notice").hidden = !message;
  $("notice").classList.toggle("error", error);
}
function updateControls() {
  const busy = !!state.pending;
  $("send").disabled = busy || !state.key || !$("model-picker").value || !$("prompt").value.trim();
  $("stop").hidden = !busy;
  $("new-chat").disabled = busy;
  $("model-picker").disabled = busy || !state.models.length;
  $("clear-prompt").hidden = !$("prompt").value;
  $("history").querySelectorAll("button").forEach(b => b.disabled = busy);
}
function showConnection(connected) {
  $("connection-dot").classList.toggle("online", connected);
  text($("connection-state"), connected ? "Gateway connected" : "Disconnected");
  text($("connection-desc"), connected ? `${state.models.length} available routes` : "Connect your gateway");
}
function renderModels(preferred = "") {
  const modelPicker = $("model-picker"), old = preferred || modelPicker.value;
  modelPicker.replaceChildren();
  if (!state.models.length) {
    const option = element("option", "", state.key ? "No models available" : "Connect to load models");
    option.value = ""; modelPicker.append(option);
  } else {
    for (const name of state.models) {
      const option = element("option", "", name); option.value = name; modelPicker.append(option);
    }
    if (state.models.includes(old)) modelPicker.value = old;
  }
  const list = $("model-list"); list.replaceChildren();
  if (!state.models.length) list.append(element("div", "model-empty", "Connect to your gateway to list available routes."));
  for (const name of state.models) {
    const button = element("button", "", name);
    button.type = "button"; button.disabled = !!state.pending;
    button.addEventListener("click", () => { if (state.pending) return; modelPicker.value = name; $("models").close(); updateControls(); });
    list.append(button);
  }
  updateControls();
}
async function api(path, options = {}, key = state.key) {
  const headers = { "X-Archway-Workspace": "1" };
  if (key) headers.Authorization = "Bearer " + key;
  if (options.body) headers["Content-Type"] = "application/json";
  return fetch(path, { ...options, headers, cache: "no-store", credentials: "omit", redirect: "error" });
}
function messageForStatus(status) {
  if (status === 401) return "Client key rejected. Check the gateway key.";
  if (status === 403) return "Request denied by gateway access or network policy.";
  if (status === 402) return "Gateway budget limit reached.";
  if (status === 429) return "The provider is rate-limited. Try again later.";
  if (status === 502 || status === 503 || status === 504) return "Gateway or provider unavailable. Check your router.";
  return `Request failed (HTTP ${status}).`;
}
async function getModels(key) {
  const res = await api("/api/models", { signal: AbortSignal.timeout(15000) }, key);
  if (!res.ok) throw new Error(messageForStatus(res.status));
  const obj = await res.json();
  if (!Array.isArray(obj.data)) throw new Error("Invalid gateway model list.");
  return [...new Set(obj.data.map(m => m?.id).filter(id => typeof id === "string" && id.length && id.length <= 1024))].sort().slice(0, 5000);
}
async function connect(event) {
  event.preventDefault();
  const key = $("client-key").value.trim();
  if (!key) return;
  const attempt = ++state.connectAttempt;
  $("connect-submit").disabled = true;
  text($("connect-error"), "");
  try {
    const models = await getModels(key);
    if (attempt !== state.connectAttempt) return;
    if (state.pending) state.pending.controller.abort();
    state.key = key; state.models = models;
    $("client-key").value = ""; renderModels(); showConnection(true); notice();
    $("settings").close(); $("prompt").focus();
  } catch (err) {
    if (attempt === state.connectAttempt) text($("connect-error"), err.name === "TimeoutError" ? "Connection timed out." : err.message);
  } finally { if (attempt === state.connectAttempt) $("connect-submit").disabled = false; }
}
function disconnect() {
  state.connectAttempt++;
  if (state.pending) state.pending.controller.abort();
  state.key = ""; state.models = [];
  $("client-key").value = ""; $("connect-submit").disabled = false; renderModels(); showConnection(false);
  text($("connect-error"), ""); $("settings").close();
}
function openSettings() {
  $("client-key").value = ""; text($("connect-error"), "");
  if (!$("settings").open) $("settings").showModal();
}
function closeSidebar() { document.querySelector(".shell").classList.remove("sidebar-open"); $("menu-toggle").setAttribute("aria-expanded", "false"); }
function newConversation() {
  if (state.pending) return;
  let chat = current();
  if (!chat || chat.messages.length) {
    chat = { id: ++seq, title: "New conversation", messages: [] };
    state.conversations.unshift(chat);
    state.current = chat.id;
  }
  $("prompt").value = ""; notice(); render(); closeSidebar(); $("prompt").focus();
}
function renderHistory() {
  const history = $("history"); history.replaceChildren();
  const visible = state.conversations.filter(c => c.messages.length);
  text($("history-count"), visible.length);
  if (!visible.length) history.append(element("div", "history-empty", "Your conversations will appear here during this session."));
  for (const chat of visible) {
    const button = element("button", chat.id === state.current ? "selected" : "", chat.title);
    button.type = "button"; button.title = chat.title; button.disabled = !!state.pending;
    button.addEventListener("click", () => { if (state.pending) return; state.current = chat.id; render(); closeSidebar(); });
    history.append(button);
  }
}
function renderMessage(msg) {
  const row = element("article", `message ${msg.role}`);
  const avatar = element("div", "avatar", msg.role === "user" ? "Y" : "A"); avatar.setAttribute("aria-hidden", "true");
  const content = element("div"), header = element("header");
  header.append(element("strong", "", msg.role === "user" ? "You" : "Archway"));
  if (msg.model) header.append(element("span", "", msg.model));
  const body = element("div", "message-body", msg.text);
  const status = element("div", "message-status", msg.status || "");
  if (msg.failed) status.classList.add("error");
  content.append(header, body, status);
  if (msg.role === "assistant" && msg.text && !state.pending) {
    const copy = element("button", "copy", "Copy response");
    copy.type = "button";
    copy.addEventListener("click", async () => {
      try { await navigator.clipboard.writeText(msg.text); text(copy, "Copied"); }
      catch { text(copy, "Copy unavailable"); }
    });
    content.append(copy);
  }
  row.append(avatar, content);
  return { row, body, status };
}
function scrollBottom() { const el = $("conversation"); el.scrollTop = el.scrollHeight; }
function render() {
  const chat = current(), container = $("messages");
  text($("chat-title"), chat?.title || "New conversation");
  $("welcome").hidden = !!chat?.messages.length;
  container.replaceChildren();
  for (const msg of chat?.messages || []) container.append(renderMessage(msg).row);
  renderHistory(); updateControls(); scrollBottom();
}
async function send(event) {
  event?.preventDefault();
  if (state.pending) return;
  if (!state.key) { openSettings(); return; }
  const prompt = $("prompt").value.trim(), model = $("model-picker").value;
  if (!prompt || !model) return;
  if (!current()) newConversation();
  const chat = current();
  if (chat.messages.length >= 120) { notice("Start a new conversation to keep the context within the workspace limit.", true); return; }
  const user = { role: "user", text: prompt };
  chat.messages.push(user);
  if (chat.messages.length === 1) chat.title = prompt.replace(/\s+/g, " ").slice(0, 72);
  const context = chat.messages.filter(m => !m.failed && m.text).map(m => ({ role: m.role, content: m.text }));
  const payload = JSON.stringify({ model, messages: context, stream: true });
  if (new TextEncoder().encode(payload).length > (2 << 20)) {
    chat.messages.pop(); if (!chat.messages.length) chat.title = "New conversation";
    render(); notice("Conversation is too large. Start a new chat.", true); return;
  }
  const msg = { role: "assistant", model, text: "", status: "Connecting…" };
  chat.messages.push(msg);
  const controller = new AbortController();
  state.pending = { controller, chat: chat.id };
  $("prompt").value = ""; text($("route-label"), "Gateway routing"); notice(); render();
  const row = $("messages").lastElementChild;
  const body = row.querySelector(".message-body"), status = row.querySelector(".message-status");
  try {
    const res = await api("/api/chat", { method: "POST", body: payload, signal: controller.signal });
    if (!res.ok) throw new Error(messageForStatus(res.status));
    const routed = res.headers.get("X-Archway-Target");
    if (routed) text($("route-label"), routed);
    if (res.headers.get("X-Archway-Budget-Warning")) notice("Gateway reports a budget warning.");
    if (!res.body || !res.headers.get("Content-Type")?.startsWith("text/event-stream")) throw new Error("Gateway did not return a valid streaming response.");
    msg.status = "Generating…"; text(status, msg.status);
    await readChatStream(res.body, chunk => { msg.text += chunk; body.append(document.createTextNode(chunk)); scrollBottom(); });
    msg.status = msg.text ? "Complete" : "No text returned";
  } catch (err) {
    msg.failed = true;
    msg.status = controller.signal.aborted ? "Stopped" : (err instanceof SyntaxError ? "Invalid streaming response." : err.message);
    notice(msg.status, !controller.signal.aborted);
  } finally {
    state.pending = null; render(); $("prompt").focus();
  }
}
$("new-chat").addEventListener("click", newConversation);
$("chat-nav").addEventListener("click", closeSidebar);
$("settings-nav").addEventListener("click", openSettings);
$("connect-button").addEventListener("click", openSettings);
$("connect-form").addEventListener("submit", connect);
$("disconnect").addEventListener("click", disconnect);
$("close-settings").addEventListener("click", () => $("settings").close());
$("settings").addEventListener("close", () => { $("client-key").value = ""; state.connectAttempt++; $("connect-submit").disabled = false; });
$("models-nav").addEventListener("click", () => { renderModels(); $("models").showModal(); });
$("close-models").addEventListener("click", () => $("models").close());
$("refresh-models").addEventListener("click", async () => {
  if (!state.key) { $("models").close(); openSettings(); return; }
  const key = state.key;
  $("refresh-models").disabled = true;
  try { const names = await getModels(key); if (state.key === key) { state.models = names; renderModels(); showConnection(true); } }
  catch (err) { notice(err.message, true); $("models").close(); }
  finally { $("refresh-models").disabled = false; }
});
$("theme-toggle").addEventListener("click", () => {
  const dark = document.documentElement.dataset.theme !== "dark";
  document.documentElement.dataset.theme = dark ? "dark" : "light";
  text($("theme-label"), dark ? "Light mode" : "Dark mode");
});
$("close-sidebar").addEventListener("click", closeSidebar);
$("menu-toggle").addEventListener("click", () => {
  const open = document.querySelector(".shell").classList.toggle("sidebar-open");
  $("menu-toggle").setAttribute("aria-expanded", String(open));
});
$("composer").addEventListener("submit", send);
$("prompt").addEventListener("input", updateControls);
$("prompt").addEventListener("keydown", e => { if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (!$("send").disabled) send(); } });
$("model-picker").addEventListener("change", updateControls);
$("stop").addEventListener("click", () => state.pending?.controller.abort());
$("clear-prompt").addEventListener("click", () => { $("prompt").value = ""; updateControls(); $("prompt").focus(); });
document.querySelectorAll("[data-prompt]").forEach(button => button.addEventListener("click", () => { $("prompt").value = button.dataset.prompt; updateControls(); $("prompt").focus(); if (!state.key) openSettings(); }));
document.addEventListener("keydown", e => { if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") { e.preventDefault(); newConversation(); } });
if (matchMedia("(prefers-color-scheme: dark)").matches) $("theme-toggle").click();
newConversation();
