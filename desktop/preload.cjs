"use strict";
const {contextBridge,ipcRenderer}=require("electron");
// Narrow capability surface; no generic IPC, shell commands or file paths.
contextBridge.exposeInMainWorld("archwayDesktop",Object.freeze({
  status:()=>ipcRenderer.invoke("archway:status"),
  remember:key=>ipcRenderer.invoke("archway:remember",key),
  savedKey:()=>ipcRenderer.invoke("archway:saved-key"),
  forget:()=>ipcRenderer.invoke("archway:forget"),
  startGateway:()=>ipcRenderer.invoke("archway:start-gateway"),
  stopGateway:()=>ipcRenderer.invoke("archway:stop-gateway")
}));
