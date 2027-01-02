"use strict";
const fs=require("node:fs");
const path=require("node:path");
const crypto=require("node:crypto");
const {secureStorage,vaultName,validClientKey}=require("./security.cjs");
function createVault(directory,endpoint,storage,platform=process.platform){
  const file=path.join(directory,vaultName(endpoint));
  const available=()=>secureStorage(platform,storage);
  function status(){return {available:available(),present:fs.existsSync(file)};}
  function requireSecure(){if(!available())throw Error("OS-backed credential encryption is unavailable. Use a session key.");}
  function save(key){
    requireSecure();if(!validClientKey(key))throw Error("Invalid client key.");
    fs.mkdirSync(directory,{recursive:true,mode:0o700});
    // Encrypt endpoint binding with key; never create a plaintext file.
    const ciphertext=storage.encryptString(JSON.stringify({endpoint,key}));
    const tmp=file+"."+crypto.randomBytes(8).toString("hex")+".tmp";
    try{fs.writeFileSync(tmp,ciphertext,{mode:0o600,flag:"wx"});fs.renameSync(tmp,file);}
    finally{try{fs.unlinkSync(tmp);}catch{}}
    return status();
  }
  function load(){
    requireSecure();const st=fs.lstatSync(file);if(!st.isFile()||st.size>32768)throw Error("Invalid saved key.");
    const raw=JSON.parse(storage.decryptString(fs.readFileSync(file)));
    if(raw.endpoint!==endpoint||!validClientKey(raw.key))throw Error("Saved key belongs to another gateway.");
    return raw.key;
  }
  function clear(){try{fs.unlinkSync(file);}catch(e){if(e.code!=="ENOENT")throw e;}return status();}
  return {status,save,load,clear};
}
module.exports={createVault};
