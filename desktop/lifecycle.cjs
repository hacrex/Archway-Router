"use strict";
const {spawn}=require("node:child_process");
const net=require("node:net");
const http=require("node:http");
const fs=require("node:fs");
const path=require("node:path");
const {bridgeURL}=require("./security.cjs");
const sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms));

function portOccupied(endpoint){
  return new Promise(resolve=>{
    const socket=net.createConnection({host:endpoint.host,port:endpoint.port});
    let done=false;
    const finish=v=>{if(done)return;done=true;socket.destroy();resolve(v);};
    socket.setTimeout(750,()=>finish(true));socket.once("connect",()=>finish(true));socket.once("error",e=>finish(e.code!=="ECONNREFUSED"));
  });
}
function health(endpoint){
  return new Promise(resolve=>{
    const req=http.get(endpoint.url+"/healthz",{timeout:500},res=>{res.resume();resolve(res.statusCode===200);});
    req.on("timeout",()=>req.destroy());req.on("error",()=>resolve(false));
  });
}
function launch(binary,args,options={}){
  const child=spawn(binary,args,{windowsHide:true,stdio:["pipe","pipe","pipe"],...options});
  // Drain without logging raw output, provider credentials or URL tokens.
  child.stderr.resume();child.stdin.on("error",()=>{});child.on("error",()=>{});
  return child;
}
function running(child){return !!child&&child.exitCode===null&&child.signalCode===null&&!!child.pid;}
async function stopOwned(child){
  if(!running(child))return;
  child.stdin.end();
  for(let i=0;i<50&&running(child);i++)await sleep(100);
  if(running(child))child.kill();
  for(let i=0;i<20&&running(child);i++)await sleep(100);
  if(running(child))child.kill("SIGKILL");
}
async function startBridge(binary,endpoint,history){
  const args=["-gateway",endpoint.url,"-parent-stdin"];
  if(history)args.push("-history-file",history);
  const child=launch(binary,args);
  try{
    const address=await new Promise((resolve,reject)=>{
      let text="",done=false;
      const timer=setTimeout(()=>finish(Error("Workspace startup timed out.")),10000);
      const finish=(err,value)=>{if(done)return;done=true;clearTimeout(timer);child.stdout.removeListener("data",read);child.stdout.resume();err?reject(err):resolve(value);};
      const read=buf=>{text+=buf.toString("utf8");if(text.length>8192)return finish(Error("Invalid workspace startup output."));const end=text.indexOf("\n");if(end>=0){try{finish(null,bridgeURL(text.slice(0,end).trim()));}catch(e){finish(e);}}};
      child.stdout.on("data",read);
      child.once("error",()=>finish(Error("Could not launch workspace.")));
      child.once("exit",()=>finish(Error("Workspace exited before it was ready.")));
    });
    return {child,...address};
  }catch(e){await stopOwned(child);throw e;}
}
async function startGateway(binary,endpoint,configFile){
  // The selected file is never modified. Go validates its decoded listen
  // address again before it opens state; no shell or arbitrary command.
  const file=path.resolve(configFile);
  if(!fs.statSync(file).isFile())throw Error("Choose an Archway config file.");
  if(await portOccupied(endpoint))throw Error("Gateway port is already occupied. External processes are not managed.");
  const child=launch(binary,["serve","-config",file,"-require-listen",endpoint.listen,"-parent-stdin"],{cwd:path.dirname(file)});
  let ready=false,output="";
  child.stdout.on("data",buf=>{if(ready)return;output+=buf.toString("utf8");if(output.length>8192){output="";return;}if(output.split("\n").some(line=>line.trim()==="Archway gateway ready: "+endpoint.listen))ready=true;});
  try{
    for(let i=0;i<80;i++){
      if(!running(child))throw Error("Gateway exited. Validate the configuration with archway check.");
      if(ready&&await health(endpoint)){
        // Ensure the owned process has not immediately failed its bind.
        await sleep(150);
        if(running(child))return child;
      }
      await sleep(100);
    }
    throw Error("Gateway did not become healthy.");
  }catch(e){await stopOwned(child);throw e;}
}
module.exports={portOccupied,health,launch,running,stopOwned,startBridge,startGateway};
