import { readChatStream } from "/stream.mjs";
import { historyKey,newSalt,sealHistory,openHistory,snapshot } from "/history.mjs";
import { routeSummary } from "/models.mjs";

const $ = id => document.getElementById(id);
const state = { key: "", models: [], conversations: [], current: null, pending: null, connectAttempt: 0 };
let historyVault=null, historyQueue=Promise.resolve(), historyBusy=false;
const historyToken=new URLSearchParams(location.hash.slice(1)).get("history")||"";
let adminToken="", adminConfig=null, adminEpoch=0, adminBusy=false;
let profileEpoch=0,policyEpoch=0;
const native=window.archwayDesktop;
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
  const busy = !!state.pending || historyBusy;
  $("chat-actions").disabled=busy||!current()?.messages.length;
  $("history-settings").disabled=busy;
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
  const modelPicker = $("model-picker"), old = preferred || modelPicker.value || current()?.model || "";
  modelPicker.replaceChildren();
  if (!state.models.length) {
    const option = element("option", "", state.key ? "No models available" : "Connect to load models");
    option.value = ""; modelPicker.append(option);
  } else {
    for (const name of state.models) {
      const option = element("option", "", name); option.value = name; modelPicker.append(option);
    }
    if (state.models.includes(old)) modelPicker.value = old;
    else if (old) { const removed=element("option","","Route unavailable — choose another");removed.value="";removed.disabled=true;modelPicker.prepend(removed);modelPicker.value=""; }
  }
  const list = $("model-list"); list.replaceChildren();
  if (!state.models.length) list.append(element("div", "model-empty", "Connect to your gateway to list available routes."));
  for (const name of state.models.filter(n=>n.toLowerCase().includes($("model-search").value.toLowerCase()))) {
    const button = element("button", "", name);
    button.type = "button"; button.disabled = !!state.pending;
    button.addEventListener("click", () => { if (state.pending) return; modelPicker.value = name; if(current())current().model=name; saveHistory(); showProfile(name); refreshPolicy(); updateControls(); });
    list.append(button);
  }
  updateControls();
}
async function api(path, options = {}, key = state.key) {
  const headers = { "X-Archway-Workspace": "1" };
  if (key) headers.Authorization = "Bearer " + key;
  if (options.body) headers["Content-Type"] = "application/json";
  if((path==="/api/chat" || path==="/api/productivity") && $("require-local").checked)headers["X-Archway-Require-Local"]="1";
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
    let saveError="";
    if(native&&$("remember-key").checked){try{await desktopCall("remember",key);}catch(err){saveError=err.message;}}
    $("client-key").value = ""; renderModels(current()?.model); showConnection(true); notice();
    $("settings").close(); $("prompt").focus(); refreshPolicy(); if(saveError)notice(saveError,true);
  } catch (err) {
    if (attempt === state.connectAttempt) text($("connect-error"), err.name === "TimeoutError" ? "Connection timed out." : err.message);
  } finally { if (attempt === state.connectAttempt) $("connect-submit").disabled = false; }
}
function disconnect() {
  state.connectAttempt++;
  if (state.pending) state.pending.controller.abort();
  state.key = ""; state.models = [];
  $("client-key").value = ""; $("connect-submit").disabled = false; renderModels(); showConnection(false); refreshPolicy();
  text($("connect-error"), ""); $("settings").close();
}
function openSettings() {
  $("client-key").value = ""; text($("connect-error"), "");
  if (!$("settings").open) $("settings").showModal();
  if(native)refreshDesktop();
}
function closeSidebar() { document.querySelector(".shell").classList.remove("sidebar-open"); $("menu-toggle").setAttribute("aria-expanded", "false"); }
function newConversation() {
  if (state.pending || historyBusy) return;
  let chat = current();
  if (!chat || chat.messages.length) {
    chat = { id: crypto.randomUUID(), title: "New conversation", model:$("model-picker").value, messages: [] };
    state.conversations.unshift(chat);
    state.current = chat.id;
  }
  $("prompt").value = ""; notice(); render(); closeSidebar(); $("prompt").focus();
}
function renderHistory() {
  const history = $("history"); history.replaceChildren();
  const q=$("history-search").value.toLowerCase();
  const visible = state.conversations.filter(c => c.messages.length && (!q||c.title.toLowerCase().includes(q)||c.messages.some(m=>m.text.toLowerCase().includes(q))));
  text($("history-count"), visible.length);
  if (!visible.length) history.append(element("div", "history-empty", "No matching conversations."));
  for (const chat of visible) {
    const button = element("button", chat.id === state.current ? "selected" : "", chat.title);
    button.type = "button"; button.title = chat.title; button.disabled = !!state.pending;
    button.addEventListener("click", () => { if (state.pending || historyBusy) return; state.current = chat.id; if(chat.model)renderModels(chat.model); render(); closeSidebar(); });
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
  renderHistory(); updateControls(); scrollBottom(); refreshPolicy();
}
async function send(event) {
  event?.preventDefault();
  if (state.pending || historyBusy) return;
  if (!state.key) { openSettings(); return; }
  const prompt = $("prompt").value.trim(), model = $("model-picker").value;
  if (!prompt || !model) return;
  if (!current()) newConversation();
  const chat = current();
  if (chat.messages.length > 118) { notice("Start a new conversation to keep the context within the workspace limit.", true); return; }
  const user = { role: "user", text: prompt };
  chat.messages.push(user);
  if (chat.messages.length === 1) chat.title = prompt.replace(/\s+/g, " ").slice(0, 72);
  const context = chat.messages.filter(m => !m.failed && m.text).map(m => ({ role: m.role, content: m.text }));
  const limit=$("max-tokens").valueAsNumber;
  if($("max-tokens").value && (!Number.isInteger(limit)||limit<1||limit>131072)){chat.messages.pop();notice("Maximum response tokens must be 1–131072.",true);return;}
  const payload = JSON.stringify({ model, messages: context, stream: true,...(Number.isInteger(limit)?{max_tokens:limit}:{}) });
  chat.model=model;
  if (new TextEncoder().encode(payload).length > (2 << 20)) {
    chat.messages.pop(); if (!chat.messages.length) chat.title = "New conversation";
    render(); notice("Conversation is too large. Start a new chat.", true); return;
  }
  const msg = { role: "assistant", model, text: "", status: "Connecting…" };
  chat.messages.push(msg);
  const controller = new AbortController();
  state.pending = { controller, chat: chat.id };
  $("prompt").value = ""; text($("route-label"), "Gateway routing"); notice(); render();
  saveHistory();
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
    state.pending = null; saveHistory(); render(); $("prompt").focus();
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
$("models-nav").addEventListener("click", () => { renderModels(); $("models").showModal(); showProfile($("model-picker").value); });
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
$("model-picker").addEventListener("change", () => { text($("route-label"),"Gateway routing"); if(current())current().model=$("model-picker").value; saveHistory(); refreshPolicy(); updateControls(); });
$("stop").addEventListener("click", () => state.pending?.controller.abort());
$("clear-prompt").addEventListener("click", () => { $("prompt").value = ""; updateControls(); $("prompt").focus(); });
document.querySelectorAll("[data-prompt]").forEach(button => button.addEventListener("click", () => { $("prompt").value = button.dataset.prompt; updateControls(); $("prompt").focus(); if (!state.key) openSettings(); }));
document.addEventListener("keydown", e => { if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") { e.preventDefault(); newConversation(); } });
wireHistory(); wireManagement(); wireDesktop();
if (matchMedia("(prefers-color-scheme: dark)").matches) $("theme-toggle").click();
newConversation();

function storageStatus(message,error=false){
  text($("history-status"),message);$("history-status").classList.toggle("error",error);
  text($("privacy-note"),historyVault?"Encrypted history enabled. ":"Session only. ");
}
async function historyRequest(method="GET",body,revision){
  const headers={"X-Archway-Workspace":"1","X-Archway-History":historyToken};
  if(body){headers["Content-Type"]="application/json";headers["If-Match"]=revision;}
  const res=await fetch("/api/history",{method,headers,body:body?JSON.stringify(body):undefined,cache:"no-store",credentials:"omit",signal:AbortSignal.timeout(20000)});
  if(!res.ok)throw new Error(res.status===412?"History changed in another window; export unsaved chats, then lock and reopen.":res.status===404?"Start the workspace with --history-file to enable persistence.":res.status===403?"Open the full workspace URL printed at startup.":"Encrypted history unavailable (HTTP "+res.status+").");
  return {envelope:await res.json(),revision:res.headers.get("ETag")};
}
function saveHistory(){
  const vault=historyVault;if(!vault||vault.conflict)return historyQueue;
  let chats;
  try{chats=snapshot(state.conversations).conversations;}catch(err){storageStatus(err.message,true);return historyQueue;}
  storageStatus("Saving encrypted history…");
  historyQueue=historyQueue.then(async()=>{
    if(historyVault!==vault||vault.conflict)return;
    try{
      const sealed=await sealHistory(vault.key,vault.salt,chats);
      const saved=await historyRequest("PUT",sealed,vault.revision);
      vault.revision=saved.revision;storageStatus("Encrypted history saved");
    }catch(err){vault.conflict=true;storageStatus("Not saved: "+err.message,true);}
  });
  return historyQueue;
}
function exportChats(chats){
  try{
    const blob=new Blob([JSON.stringify(snapshot(chats),null,2)],{type:"application/json"});
    const url=URL.createObjectURL(blob),a=document.createElement("a");
    a.href=url;a.download="archway-conversations.json";a.click();setTimeout(()=>URL.revokeObjectURL(url),1000);
  }catch(err){notice(err.message,true);}
}
function wireHistory(){
  $("history-search").addEventListener("input",renderHistory);
  $("history-settings").addEventListener("click",()=>{$("history-pass").value="";$("history-repeat").value="";text($("history-error"),"");$("history-unlock").disabled=!!historyVault;$("history-lock").disabled=!historyVault;$("history-dialog").showModal();});
  $("history-form").addEventListener("submit",async e=>{
    e.preventDefault();if(historyBusy||historyVault||state.pending)return;
    historyBusy=true;updateControls();$("history-unlock").disabled=true;text($("history-error"),"");
    const pass=$("history-pass").value,repeat=$("history-repeat").value;$("history-pass").value="";$("history-repeat").value="";
    try{
      const data=await historyRequest();if(!data.envelope&&repeat!==pass)throw new Error("Repeat the same passphrase to create history.");
      const salt=data.envelope?.salt||newSalt(),key=await historyKey(pass,salt);
      const chats=data.envelope?await openHistory(key,data.envelope):null;
      if(chats&&state.conversations.some(c=>c.messages.length)&&!confirm("Replace current unsaved session chats with stored history? Export first if needed."))return;
      if(chats){state.conversations=chats;state.current=chats[0]?.id||null;}
      historyVault={key,salt,revision:data.revision,conflict:false};
      if(!current()){state.conversations.unshift({id:crypto.randomUUID(),title:"New conversation",messages:[],model:""});state.current=state.conversations[0].id;}
      if(current()?.model)renderModels(current().model);
      if(!data.envelope)await saveHistory();else storageStatus("Encrypted history unlocked");
      render();$("history-dialog").close();
    }catch(err){text($("history-error"),err.message);}
    finally{historyBusy=false;$("history-unlock").disabled=!!historyVault;updateControls();}
  });
  $("history-lock").addEventListener("click",async()=>{
    if(historyBusy||state.pending||!historyVault)return;
    if(!confirm("Lock history and clear conversations from this tab? Export first if there are unsaved changes."))return;
    historyBusy=true;updateControls();await historyQueue;historyVault=null;state.conversations=[];state.current=null;$("prompt").value="";historyBusy=false;storageStatus("History locked");$("history-dialog").close();newConversation();
  });
  $("export-all").addEventListener("click",()=>{if(confirm("Export plaintext conversations? The downloaded file will not be encrypted."))exportChats(state.conversations);});
  $("chat-actions").addEventListener("click",()=>{if(state.pending||!current())return;$("rename-chat").value=current().title;$("chat-dialog").showModal();});
  $("rename-form").addEventListener("submit",e=>{e.preventDefault();const name=$("rename-chat").value.trim();if(!name||!current()||state.pending)return;current().title=name;render();saveHistory();$("chat-dialog").close();});
  $("delete-chat").addEventListener("click",()=>{if(state.pending||!current()||!confirm("Delete this conversation from the workspace? Previously exported files will remain."))return;state.conversations=state.conversations.filter(c=>c.id!==state.current);state.current=state.conversations[0]?.id||null;$("chat-dialog").close();if(!current())newConversation();else {if(current().model)renderModels(current().model);render();}saveHistory();});
  $("export-chat").addEventListener("click",()=>{if(current()&&confirm("Download this conversation as unencrypted JSON?"))exportChats([current()]);});
  document.querySelectorAll("[data-close]").forEach(b=>b.addEventListener("click",()=>$(b.dataset.close).close()));
  $("history-dialog").addEventListener("close",()=>{$("history-pass").value="";$("history-repeat").value="";});
}
async function showProfile(name){
  const epoch=++profileEpoch,box=$("model-details");box.replaceChildren();
  if(!name||!state.key)return;
  text(box,"Loading route capabilities…");const key=state.key;
  try{
    const r=await api("/api/capabilities?model="+encodeURIComponent(name),{signal:AbortSignal.timeout(15000)},key);
    if(!r.ok)throw new Error(messageForStatus(r.status));
    const p=routeSummary(await r.json());
    if(epoch!==profileEpoch||state.key!==key)return;
    box.replaceChildren(element("strong","",name+" · "+p.execution),element("p","",p.targetCount+" eligible targets; classifications are declared, not proof of offline execution."),element("p","",p.features.map(f=>f.name+": "+f.status).join(" · ")),element("p","",p.maxOutput?"Declared minimum output limit: "+p.maxOutput:"Output limit unknown"),element("p","",p.requireKnown?"Gateway requires known capabilities.":"Unknown capabilities may be permitted by gateway policy."));
  }catch(err){if(epoch===profileEpoch)text(box,"Capabilities unavailable: "+err.message);}
}
async function management(path,method="GET",body,token=adminToken){
  const headers={"X-Archway-Workspace":"1","X-Archway-Admin":"Bearer "+token};
  if(body)headers["Content-Type"]="application/json";
  const res=await fetch(path,{method,headers,body:body?JSON.stringify(body):undefined,cache:"no-store",credentials:"omit",signal:AbortSignal.timeout(25000)});
  if(!res.ok)throw new Error("Management request rejected (HTTP "+res.status+"). Check gateway admin token, configuration, policy and master key.");
  return res.json();
}
function option(value,label=value){const o=element("option","",label);o.value=value;return o;}
function fillProvider(){
  const p=adminConfig?.providers?.find(p=>p.name===$("provider-select").value);
  $("provider-name").value=p?.name||"";$("provider-name").readOnly=!!p;
  $("provider-url").value=p?.base_url||"";$("provider-execution").value=p?.execution||"unknown";
  $("provider-key").value="";$("provider-clear").checked=false;
  const readOnly=p?.source==="file";
  for(const id of ["provider-url","provider-execution","provider-clear","provider-save"])$(id).disabled=readOnly;
  $("provider-key").disabled=readOnly||!adminConfig?.key_storage;
  $("provider-save").textContent=readOnly?"Config-file provider (read only)":"Save provider";
}
function renderAdmin(){
  const providers=Array.isArray(adminConfig?.providers)?adminConfig.providers:[];
  $("provider-select").replaceChildren(option("","Add provider"),...providers.map(p=>option(p.name,p.name+" · "+(p.source||"unknown"))));
  $("route-provider").replaceChildren(...providers.map(p=>option(p.name)));
  $("catalog-options").replaceChildren();$("provider-editor").hidden=false;fillProvider();
}
async function adminAction(action){
  if(adminBusy||!$("providers-dialog").open)return;adminBusy=true;const epoch=adminEpoch;
  const dialog=$("providers-dialog");for(const b of dialog.querySelectorAll("button:not([data-close])"))b.disabled=true;
  try{await action(epoch);}catch(err){if(epoch===adminEpoch)text($("admin-status"),err.message);}
  finally{adminBusy=false;for(const b of dialog.querySelectorAll("button:not([data-close])"))b.disabled=false;if(adminConfig) {const p=adminConfig.providers?.find(p=>p.name===$("provider-select").value);$("provider-save").disabled=p?.source==="file";}}
}
function wireManagement(){
  $("model-search").addEventListener("input",()=>renderModels());
  $("providers-nav").addEventListener("click",()=>{$("models").close();$("providers-dialog").showModal();});
  $("providers-dialog").addEventListener("close",()=>{adminEpoch++;adminToken="";adminConfig=null;$("admin-token").value="";$("provider-key").value="";$("provider-editor").hidden=true;text($("admin-status"),"");});
  $("admin-form").addEventListener("submit",e=>{e.preventDefault();const token=$("admin-token").value.trim();$("admin-token").value="";adminAction(async epoch=>{const config=await management("/api/provider-config","GET",undefined,token);if(epoch!==adminEpoch)return;adminToken=token;adminConfig=config;renderAdmin();text($("admin-status"),config.key_storage?"Management unlocked. Gateway encrypted key storage enabled.":"Management unlocked. Set ARCHWAY_MASTER_KEY to enable BYOK.");});});
  $("provider-select").addEventListener("change",fillProvider);
  $("provider-form").addEventListener("submit",e=>{e.preventDefault();if(!adminConfig||!adminToken||adminBusy)return;
    const p=adminConfig.providers?.find(p=>p.name===$("provider-select").value),name=$("provider-name").value,secret=$("provider-key").value.trim(),clear=$("provider-clear").checked;
    if(p?.source==="file"||(!p&&adminConfig.providers?.some(x=>x.name===name))||(secret&&clear)) {text($("admin-status"),"Choose an editable provider and either replace or clear keys.");return;}
    if(!confirm("Save provider "+name+" to the gateway? This changes shared routing configuration."))return;
    const payload={name,base_url:$("provider-url").value,execution:$("provider-execution").value,keys:secret?[secret]:[],clear_keys:clear,rpm:p?.rpm||0,max_concurrent:p?.max_concurrent||0,daily_requests:p?.daily_requests||0,daily_tokens:p?.daily_tokens||0};
    $("provider-key").value="";
    adminAction(async epoch=>{await management("/api/provider-save","POST",payload);const cfg=await management("/api/provider-config");if(epoch!==adminEpoch)return;adminConfig=cfg;renderAdmin();text($("admin-status"),"Provider saved. Review route access before use.");});
  });
  $("route-provider").addEventListener("change",()=>{$("catalog-options").replaceChildren();$("route-model").value="";});
  $("catalog-load").addEventListener("click",()=>{const name=$("route-provider").value;if(!name||!confirm("Fetch models from "+name+"? This may contact a cloud endpoint."))return;adminAction(async epoch=>{const result=await management("/api/provider-models?provider="+encodeURIComponent(name));if(epoch!==adminEpoch||$("route-provider").value!==name)return;const ids=(Array.isArray(result.models)?result.models:[]).filter(id=>typeof id==="string").slice(0,5000);$("catalog-options").replaceChildren(...ids.map(id=>option(id)));text($("admin-status"),ids.length+" models discovered. Choose or enter a model ID.");});});
  $("route-form").addEventListener("submit",e=>{e.preventDefault();const name=$("route-name").value,provider=$("route-provider").value,model=$("route-model").value;if(!adminConfig||!provider||!model)return;if(!confirm("Create route "+name+" → "+provider+"/"+model+"?"))return;
    adminAction(async epoch=>{const cfg=await management("/api/provider-config");if(epoch!==adminEpoch)return;if(cfg.combos?.some(c=>c.name===name))throw new Error("Route already exists. Use a new name.");await management("/api/route-save?name="+encodeURIComponent(name),"POST",{strategy:"priority",targets:[{provider,model}]});if(epoch!==adminEpoch)return;adminConfig=await management("/api/provider-config");if(epoch!==adminEpoch)return;text($("admin-status"),"Route created. Refresh models using your client key.");$("route-name").value="";});
  });
}

async function refreshPolicy(){
  const epoch=++policyEpoch,model=$("model-picker").value,key=state.key,badge=$("policy-label");
  badge.classList.remove("verified");
  text(badge,$("require-local").checked?"Local-only required":"Policy unverified");
  if(!key||!model)return;
  try{
    const res=await api("/api/capabilities?model="+encodeURIComponent(model),{signal:AbortSignal.timeout(8000)},key);
    if(!res.ok)return;
    const p=routeSummary(await res.json());
    if(epoch!==policyEpoch||state.key!==key||$("model-picker").value!==model)return;
    text(badge,p.localEnforced?"Gateway local-only":$("require-local").checked?"Local-only required · unverified":p.execution);
    badge.classList.toggle("verified",p.localEnforced);
  }catch{}
}
async function desktopCall(name,...args){
  const result=await native[name](...args);
  if(!result?.ok)throw new Error(result?.error||"Desktop action failed.");
  return result.value;
}
async function refreshDesktop(){
  if(!native)return;
  try{
    const s=await desktopCall("status");
    text($("desktop-status"),(s.owned?"App-owned gateway":s.healthy?"External gateway":"Gateway not running")+" · "+s.gateway+" · "+(s.vault.available?"OS credential protection available":"Session credentials only"));
    $("remember-key").disabled=!s.vault.available;
    $("remember-key").checked=false;
    $("use-saved-key").disabled=!s.vault.available||!s.vault.present;
    $("forget-saved-key").disabled=!s.vault.present;
    $("start-gateway").disabled=s.owned||s.healthy;$("stop-gateway").disabled=!s.owned;
  }catch(err){text($("desktop-status"),err.message);}
}
function wireDesktop(){
  $("require-local").addEventListener("change",refreshPolicy);
  if(!native)return;
  $("desktop-controls").hidden=false;text($("workspace-mode"),"ARCHWAY / DESKTOP PREVIEW");
  const action=async(fn)=>{try{await fn();}catch(err){text($("connect-error"),err.message);}finally{await refreshDesktop();}};
  $("use-saved-key").addEventListener("click",()=>action(async()=>{const key=await desktopCall("savedKey");if(key){$("client-key").value=key;await connect({preventDefault(){}});}}));
  $("forget-saved-key").addEventListener("click",()=>action(()=>desktopCall("forget")));
  $("start-gateway").addEventListener("click",()=>action(()=>desktopCall("startGateway")));
  $("stop-gateway").addEventListener("click",()=>action(async()=>{const result=await desktopCall("stopGateway");if(!result.owned)disconnect();}));
  refreshDesktop();
}

function wireProductivity(){
  let templates=[],controller=null,epoch=0,decide=null;
  const dialog=$("productivity-dialog"), form=$("productivity-form"), pick=$("productivity-template");
  const status=$("productivity-status"), result=$("productivity-result"), run=$("productivity-run");
  function selected(){
    const t=templates.find(t=>t.id===pick.value), vision=t?.task==="vision";
    text($("productivity-instruction"),t?.instruction||"");
    $("productivity-image-field").hidden=!vision;
    $("productivity-cloud-image-field").hidden=!vision;
    if(!vision){$("productivity-image").value="";$("productivity-cloud-image").checked=false;}
  }
  function clear(){
    form.reset();for(const n of form.querySelectorAll("input,select,textarea"))n.disabled=false;$("productivity-review").value="";$("productivity-review").hidden=true;$("productivity-review-actions").hidden=true;result.value="";result.hidden=true;text(status,"");run.disabled=false;selected();
  }
  $("productivity-nav").addEventListener("click",async()=>{
    if(!state.key){openSettings();return;}
    const model=$("model-picker").value;if(!model){notice("Select a model route first.",true);return;}
    if(state.pending||historyBusy)return;
    closeSidebar();clear();text($("productivity-route"),"Selected route: "+model);
    $("productivity-cloud").disabled=$("require-local").checked;
    $("productivity-cloud-image").disabled=$("require-local").checked;
    dialog.showModal();const attempt=++epoch;run.disabled=true;
    try{
      const res=await api("/api/productivity/templates",{signal:AbortSignal.timeout(10000)});
      if(!res.ok)throw new Error(messageForStatus(res.status));
      const list=await res.json();
      if(attempt!==epoch)return;
      if(!Array.isArray(list))throw new Error("Invalid template list.");
      templates=list;pick.replaceChildren(...templates.map(t=>option(t.id,t.name)));selected();run.disabled=false;
    }catch(e){if(attempt===epoch)text(status,e.message);}
  });
  pick.addEventListener("change",selected);
  $("productivity-cloud").addEventListener("change",()=>{if(!$("productivity-cloud").checked)$("productivity-cloud-image").checked=false;});
  $("productivity-close").addEventListener("click",()=>dialog.close());
  dialog.addEventListener("close",()=>{epoch++;controller?.abort();controller=null;decide?.(false);decide=null;clear();});
  $("productivity-approve").addEventListener("click",()=>decide?.(true));
  $("productivity-deny").addEventListener("click",()=>decide?.(false));
  form.addEventListener("submit",async e=>{
    e.preventDefault();if(controller||!state.key||!$("model-picker").value)return;
    const template=templates.find(t=>t.id===pick.value);if(!template)return;
    const prompt=$("productivity-prompt").value,model=$("model-picker").value,key=state.key;
    const file=$("productivity-image").files[0], vision=template.task==="vision";
    if(vision&&(!file||file.size>512*1024||file.size===0)){text(status,"Select a PNG/JPEG of 1–512 KiB.");return;}
    if($("productivity-cloud-image").checked&&!$("productivity-cloud").checked){text(status,"Cloud image disclosure also requires cloud generation consent.");return;}
    const payload={model,template:template.id,prompt,allow_cloud_generation:$("productivity-cloud").checked&&!$("require-local").checked,allow_cloud_image:vision&&$("productivity-cloud-image").checked&&!$("require-local").checked};
    const attempt=++epoch;controller=new AbortController();const signal=controller.signal;run.disabled=true;result.hidden=true;result.value="";
    const inputs=[pick,$("productivity-prompt"),$("productivity-image"),$("productivity-cloud"),$("productivity-cloud-image")];
    inputs.forEach(n=>n.disabled=true);
    try{
      if(vision){const bytes=new Uint8Array(await file.arrayBuffer());let binary="";for(let i=0;i<bytes.length;i+=8192)binary+=String.fromCharCode(...bytes.subarray(i,i+8192));payload.image=btoa(binary);}
      async function request(data){
        const res=await api("/api/productivity",{method:"POST",body:JSON.stringify(data),signal},key);
        const obj=await res.json();if(!res.ok)throw new Error(obj.error?.message||messageForStatus(res.status));return obj;
      }
      text(status,"Checking route and preparing review…");
      const preview=await request(payload);if(attempt!==epoch||signal.aborted)return;
      const r=preview.review;if(!r||!preview.review_id)throw new Error("Invalid review.");
      const review="Route: "+r.plan.selected+" ("+r.plan.execution+")\n\n"+r.system+"\n\n"+r.prompt+(r.image?"\n\nImage: "+file.name+" · "+r.image.mime+" · "+r.image.width+" × "+r.image.height+" · "+r.image.bytes+" bytes\nSHA-256: "+r.image.sha256:"");
      $("productivity-review").value=review;$("productivity-review").hidden=false;$("productivity-review-actions").hidden=false;
      text(status,"Review the request before sending.");
      const approved=await new Promise(resolve=>{decide=resolve;});
      if(attempt!==epoch||signal.aborted)return;
      decide=null;$("productivity-review").value="";$("productivity-review").hidden=true;$("productivity-review-actions").hidden=true;
      if(!approved){text(status,"Not sent.");return;}
      if(state.key!==key||$("model-picker").value!==model||signal.aborted)throw new Error("Connection or route changed; review again.");
      text(status,"Generating…");
      const answer=await request({...payload,review_id:preview.review_id});
      if(attempt!==epoch||signal.aborted)return;
      result.value=answer.chat?.answer||"";result.hidden=false;text(status,"Completed through "+answer.plan.selected+" ("+answer.plan.execution+").");
    }catch(err){if(attempt===epoch&&!signal.aborted)text(status,err.message);}
    finally{if(attempt===epoch){controller=null;run.disabled=false;inputs.forEach(n=>n.disabled=false);$("productivity-cloud").disabled=$("require-local").checked;$("productivity-cloud-image").disabled=$("require-local").checked;}}
  });
}
wireProductivity();
