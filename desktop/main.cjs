"use strict";
const {app,BrowserWindow,Menu,dialog,ipcMain,safeStorage,session}=require("electron");
const path=require("node:path");
const fs=require("node:fs");
const {gatewayEndpoint,trustedFrame,allowedRequest}=require("./security.cjs");
const {running,health,startBridge,startGateway,stopOwned}=require("./lifecycle.cjs");
const {createVault}=require("./vault.cjs");

app.enableSandbox();
app.setName("Archway AI");
app.commandLine.appendSwitch("disable-features","AutofillServerCommunication");
let window,bridge,gateway,endpoint,vault,closing=false,startingGateway=false;
const cli=(name)=>process.argv.find(arg=>arg.startsWith(name+"="))?.slice(name.length+1);
const binaryDirectory=()=>app.isPackaged?path.join(process.resourcesPath,"bin"):path.resolve(cli("--archway-bin-dir")||path.join(__dirname,"bin"));
const binary=name=>path.join(binaryDirectory(),name+(process.platform==="win32"?".exe":""));
function trusted(event){
  return !!window&&!window.isDestroyed()&&running(bridge?.child)&&event.sender===window.webContents&&event.senderFrame===window.webContents.mainFrame&&trustedFrame(event.senderFrame.url,bridge.origin);
}
function ipc(name,handler){
  ipcMain.handle("archway:"+name,async(event,...args)=>{
    if(!trusted(event))return {ok:false,error:"Untrusted workspace frame."};
    try{return {ok:true,value:await handler(...args)};}catch{return {ok:false,error:"Desktop action failed. Check OS credential storage or gateway configuration."};}
  });
}
async function desktopStatus(){return {gateway:endpoint.url,owned:running(gateway),healthy:await health(endpoint),vault:vault.status()};}
async function chooseGateway(){
  if(startingGateway||running(gateway))return desktopStatus();
  startingGateway=true;
  try{
    const pick=await dialog.showOpenDialog(window,{title:"Choose local Archway gateway configuration",properties:["openFile"],filters:[{name:"Archway JSON",extensions:["json"]}]});
    if(pick.canceled)return desktopStatus();
    const decision=await dialog.showMessageBox(window,{type:"question",buttons:["Cancel","Start gateway"],defaultId:0,cancelId:0,message:"Start an Archway gateway using this configuration?",detail:"The gateway may use configured cloud providers. Existing configuration and data will not be modified by the desktop launcher."});
    if(decision.response!==1)return desktopStatus();
    gateway=await startGateway(binary("archway"),endpoint,pick.filePaths[0]);
    return desktopStatus();
  }finally{startingGateway=false;}
}
async function stopGateway(){
  if(!running(gateway))return desktopStatus();
  const decision=await dialog.showMessageBox(window,{type:"question",buttons:["Cancel","Stop gateway"],defaultId:0,cancelId:0,message:"Stop the gateway started by this desktop app?"});
  if(decision.response===1){await stopOwned(gateway);gateway=null;}
  return desktopStatus();
}
async function open(){
  endpoint=gatewayEndpoint(cli("--archway-gateway-url")||"http://127.0.0.1:8787");
  const profile=app.getPath("userData");
  fs.mkdirSync(profile,{recursive:true,mode:0o700});
  vault=createVault(path.join(profile,"credentials"),endpoint.url,safeStorage);
  if(cli("--archway-gateway-config"))gateway=await startGateway(binary("archway"),endpoint,cli("--archway-gateway-config"));
  bridge=await startBridge(binary("archway-desktop"),endpoint,path.join(profile,"history-v1.json"));
  bridge.child.once("exit",()=>{if(!closing){dialog.showErrorBox("Archway AI","The workspace bridge stopped. Restart the desktop application.");app.quit();}});
  // Non-persistent Chromium session; all persistent history is encrypted
  // through the existing bridge, not browser storage.
  const ses=session.fromPartition("archway-workspace");
  ses.setPermissionRequestHandler((wc,permission,callback)=>callback(wc===window?.webContents&&permission==="clipboard-sanitized-write"));
  ses.setPermissionCheckHandler((wc,permission)=>wc===window?.webContents&&permission==="clipboard-sanitized-write");
  ses.webRequest.onBeforeRequest((details,callback)=>callback({cancel:!running(bridge?.child)||!allowedRequest(details.url,bridge.origin)}));
  window=new BrowserWindow({title:"Archway AI",width:1440,height:950,minWidth:390,minHeight:620,show:false,backgroundColor:"#f8f7f3",autoHideMenuBar:true,webPreferences:{preload:path.join(__dirname,"preload.cjs"),session:ses,contextIsolation:true,sandbox:true,nodeIntegration:false,webSecurity:true,webviewTag:false,devTools:!app.isPackaged}});
  window.webContents.setWindowOpenHandler(()=>({action:"deny"}));
  window.webContents.on("will-navigate",event=>event.preventDefault());
  window.webContents.on("will-redirect",event=>event.preventDefault());
  window.webContents.on("will-attach-webview",event=>event.preventDefault());
  window.webContents.on("render-process-gone",()=>{if(!closing)app.quit();});
  window.on("closed",()=>{window=null;app.quit();});
  ipc("status",desktopStatus);
  ipc("remember",async key=>{
    if(!vault.status().available)throw Error("Secure storage unavailable");
    const result=await dialog.showMessageBox(window,{type:"question",buttons:["Cancel","Remember client key"],defaultId:0,cancelId:0,message:"Remember this gateway client key?",detail:"The OS protects the encrypted key for this endpoint. Only use a trusted local gateway."});
    return result.response===1?vault.save(key):vault.status();
  });
  ipc("saved-key",async()=>{
    const result=await dialog.showMessageBox(window,{type:"question",buttons:["Cancel","Use saved key"],defaultId:0,cancelId:0,message:"Unlock the saved gateway client key?",detail:"Only continue if you trust the local gateway currently listening at "+endpoint.url});
    return result.response===1?vault.load():null;
  });
  ipc("forget",()=>vault.clear());ipc("start-gateway",chooseGateway);ipc("stop-gateway",stopGateway);
  Menu.setApplicationMenu(Menu.buildFromTemplate([{label:"Archway AI",submenu:[{role:"about"},{role:"quit"}]},{label:"Edit",submenu:[{role:"undo"},{role:"redo"},{type:"separator"},{role:"cut"},{role:"copy"},{role:"paste"},{role:"selectAll"}]},{label:"View",submenu:[{role:"resetZoom"},{role:"zoomIn"},{role:"zoomOut"},{role:"togglefullscreen"}]}]));
  await window.loadURL(bridge.url);
  window.show();
}
if(!app.requestSingleInstanceLock()){app.quit();}
else{
  app.on("second-instance",()=>{if(window){if(window.isMinimized())window.restore();window.focus();}});
  app.on("before-quit",event=>{
    if(closing)return;
    event.preventDefault();closing=true;
    Promise.allSettled([stopOwned(bridge?.child),stopOwned(gateway)]).finally(()=>app.quit());
  });
  app.whenReady().then(open).catch(async()=>{dialog.showErrorBox("Archway AI","Could not start the desktop workspace. Check the gateway endpoint and packaged binaries.");app.quit();});
}
