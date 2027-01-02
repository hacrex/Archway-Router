// V1 envelope: PBKDF2-SHA256 (600,000 iterations), AES-256-GCM, fresh IV
// per write. The server never receives the passphrase or plaintext.
const encoder = new TextEncoder();
const aad = encoder.encode("Archway workspace history v1");
const encode = bytes => {
  let s = "";
  for (let i=0; i<bytes.length; i+=16384) s += String.fromCharCode(...bytes.subarray(i,i+16384));
  return btoa(s);
};
const decode = value => Uint8Array.from(atob(value), c => c.charCodeAt(0));
export const newSalt = () => encode(crypto.getRandomValues(new Uint8Array(16)));
export async function historyKey(passphrase, salt) {
  if (typeof passphrase !== "string" || passphrase.length < 12 || passphrase.length > 1024) throw new Error("Use a passphrase of 12–1024 characters.");
  const bytes = decode(salt);
  if (bytes.length !== 16) throw new Error("Invalid history salt.");
  const base = await crypto.subtle.importKey("raw",encoder.encode(passphrase),"PBKDF2",false,["deriveKey"]);
  return crypto.subtle.deriveKey({name:"PBKDF2",salt:bytes,iterations:600000,hash:"SHA-256"},base,{name:"AES-GCM",length:256},false,["encrypt","decrypt"]);
}
// A strict schema boundary: never persist app state wholesale or credentials.
export function snapshot(conversations) {
  if (!Array.isArray(conversations) || conversations.length>300) throw new Error("History limit: 300 conversations. Export and delete old chats.");
  const ids = new Set();
  return {version:1,conversations:conversations.filter(c=>c.messages.length).map(c=>{
    if (typeof c.id!=="string" || !/^[a-f0-9-]{36}$/.test(c.id) || ids.has(c.id) || typeof c.title!=="string" || c.title.length>120 || !Array.isArray(c.messages) || c.messages.length>120) throw new Error("Invalid conversation.");
    ids.add(c.id);
    return {id:c.id,title:c.title,model:typeof c.model==="string"?c.model.slice(0,1024):"",messages:c.messages.map(m=>{
      if (!["user","assistant"].includes(m.role) || typeof m.text!=="string" || m.text.length>1048576) throw new Error("Invalid message.");
      const pending=m.status==="Connecting…" || m.status==="Generating…";
      return {role:m.role,text:m.text,model:typeof m.model==="string"?m.model.slice(0,1024):"",status:pending?"Interrupted":typeof m.status==="string"?m.status.slice(0,512):"",failed:!!m.failed||pending};
    })};
  })};
}
export async function sealHistory(key,salt,conversations) {
  const data=encoder.encode(JSON.stringify(snapshot(conversations)));
  if(data.length>(8<<20)-16) throw new Error("History exceeds 8 MiB. Export and delete old chats.");
  const iv=crypto.getRandomValues(new Uint8Array(12));
  const cipher=await crypto.subtle.encrypt({name:"AES-GCM",iv,additionalData:aad},key,data);
  return {version:1,salt,iv:encode(iv),ciphertext:encode(new Uint8Array(cipher))};
}
export async function openHistory(key,envelope) {
  if(envelope?.version!==1) throw new Error("Unsupported encrypted history version.");
  const iv=decode(envelope.iv),ct=decode(envelope.ciphertext);
  if(iv.length!==12||ct.length<16||ct.length>8<<20) throw new Error("Invalid encrypted history.");
  let raw;
  try {raw=await crypto.subtle.decrypt({name:"AES-GCM",iv,additionalData:aad},key,ct);}
  catch {throw new Error("Incorrect passphrase or damaged history.");}
  const data=JSON.parse(new TextDecoder("utf-8",{fatal:true}).decode(raw));
  if(data.version!==1) throw new Error("Unsupported conversation schema.");
  return snapshot(data.conversations).conversations;
}
