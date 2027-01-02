"use strict";
const net = require("node:net");
const crypto = require("node:crypto");

// Numeric IPv4 loopback only for the native launcher. The browser bridge
// continues to accept numeric IPv6 loopback too.
function gatewayEndpoint(value) {
  if (!/^http:\/\/127\.\d{1,3}\.\d{1,3}\.\d{1,3}:\d{1,5}\/?$/.test(value)) throw Error("Choose a numeric IPv4 loopback HTTP gateway with an explicit port.");
  const u = new URL(value);
  if (net.isIP(u.hostname) !== 4 || !u.hostname.startsWith("127.") || !u.port && !/:80\/?$/.test(value)) throw Error("Invalid loopback gateway.");
  const port=Number(u.port||80);
  if (!Number.isInteger(port)||port<1||port>65535) throw Error("Invalid gateway port.");
  return { url: `http://${u.hostname}:${port}`, host:u.hostname,port,listen:`${u.hostname}:${port}` };
}
function bridgeURL(line) {
  const match=/^Archway AI workspace: (http:\/\/127\.0\.0\.1:\d{1,5})(#history=[a-f0-9]{64})?$/.exec(line);
  if(!match)throw Error("Unexpected workspace address.");
  const endpoint=gatewayEndpoint(match[1]);
  return {url:endpoint.url+(match[2]||""),origin:new URL(endpoint.url).origin};
}
function trustedFrame(frame, origin) {
  try {const u=new URL(frame);return u.origin===origin&&u.pathname==="/"&&!u.search;}
  catch {return false;}
}
const paths = new Set(["/","/app.js","/style.css","/icon.svg","/stream.mjs","/history.mjs","/models.mjs","/api/health","/api/models","/api/capabilities","/api/chat","/api/history","/api/provider-config","/api/provider-save","/api/provider-models","/api/route-save"]);
function allowedRequest(value,origin) {
  try {const u=new URL(value);return (u.protocol==="http:"&&u.origin===origin&&paths.has(u.pathname))||(u.protocol==="blob:"&&u.origin===origin);}
  catch{return false;}
}
function secureStorage(platform, storage) {
  try {
    if (!storage.isEncryptionAvailable()) return false;
    if (platform === "linux") return ["gnome_libsecret","gnome-libsecret","kwallet","kwallet5","kwallet6"].includes(storage.getSelectedStorageBackend());
    return platform === "win32" || platform === "darwin";
  } catch {return false;}
}
function vaultName(endpoint) {return "client-"+crypto.createHash("sha256").update(endpoint).digest("hex")+".enc";}
function validClientKey(k){return typeof k==="string"&&k.length>=8&&k.length<=4096&&!/[\s\u0000-\u001f]/.test(k);}
module.exports={gatewayEndpoint,bridgeURL,trustedFrame,allowedRequest,secureStorage,vaultName,validClientKey};
