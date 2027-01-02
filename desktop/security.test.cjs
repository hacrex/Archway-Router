"use strict";
const test=require("node:test");
const assert=require("node:assert/strict");
const fs=require("node:fs");
const os=require("node:os");
const path=require("node:path");
const {gatewayEndpoint,bridgeURL,trustedFrame,allowedRequest,secureStorage,vaultName}=require("./security.cjs");
const {createVault}=require("./vault.cjs");
const {launch,stopOwned,running}=require("./lifecycle.cjs");
test("only explicit numeric loopback gateway URLs",()=>{
  assert.equal(gatewayEndpoint("http://127.0.0.1:8787").listen,"127.0.0.1:8787");
  for(const u of ["https://127.0.0.1:8787","http://localhost:8787","http://127.0.0.1","http://127.0.0.1:0","http://127.0.0.1:65536","http://127.0.0.1:8787/admin","http://127.0.0.1:8787?next=x","http://127.0.0.1@evil:8787","http://192.168.0.1:8787"])assert.throws(()=>gatewayEndpoint(u),undefined,u);
  assert.equal(bridgeURL("Archway AI workspace: http://127.0.0.1:1234#history="+"a".repeat(64)).origin,"http://127.0.0.1:1234");
  assert.throws(()=>bridgeURL("Archway AI workspace: http://evil.test:1234"));
});
test("renderer network and IPC origin boundaries",()=>{
  const origin="http://127.0.0.1:1234";
  assert.ok(trustedFrame(origin+"/#history=test",origin));
  assert.ok(!trustedFrame(origin+"/api/chat",origin));
  assert.ok(!trustedFrame("http://127.0.0.1:1235/",origin));
  assert.ok(allowedRequest(origin+"/api/chat",origin));
  assert.ok(allowedRequest("blob:"+origin+"/test",origin));
  for(const u of [origin+"/admin/api/keys","https://example.org/","file:///etc/passwd","http://127.0.0.1:1235/api/chat","data:text/html,x"])assert.ok(!allowedRequest(u,origin));
});
test("credential storage refuses Linux plaintext and unknown backends",()=>{
  const storage={isEncryptionAvailable:()=>true,getSelectedStorageBackend:()=>"basic_text"};
  assert.equal(secureStorage("linux",storage),false);
  assert.equal(secureStorage("linux",{...storage,getSelectedStorageBackend:()=>"unknown"}),false);
  assert.equal(secureStorage("linux",{...storage,getSelectedStorageBackend:()=>"gnome_libsecret"}),true);
  assert.equal(secureStorage("win32",{isEncryptionAvailable:()=>false}),false);
});
test("vault scopes and stores encrypted client key, and refuses fallback",()=>{
  const dir=fs.mkdtempSync(path.join(os.tmpdir(),"archway-vault-"));
  try{
    const disabled=createVault(dir,"http://127.0.0.1:1",{isEncryptionAvailable:()=>false},"linux");
    assert.throws(()=>disabled.save("fixture-client-key"));
    assert.deepEqual(fs.readdirSync(dir),[]);
    // Test double only: production uses Electron safeStorage, not this cipher.
    const crypto=require("node:crypto"),key=crypto.randomBytes(32),storage={isEncryptionAvailable:()=>true,encryptString:text=>{const iv=crypto.randomBytes(12),c=crypto.createCipheriv("aes-256-gcm",key,iv);return Buffer.concat([iv,c.update(text),c.final(),c.getAuthTag()]);},decryptString:raw=>{const c=crypto.createDecipheriv("aes-256-gcm",key,raw.subarray(0,12));c.setAuthTag(raw.subarray(-16));return Buffer.concat([c.update(raw.subarray(12,-16)),c.final()]).toString();}};
    const endpoint="http://127.0.0.1:8787",v=createVault(dir,endpoint,storage,"win32");
    assert.equal(v.save("fixture-client-key").present,true);
    assert.equal(v.load(),"fixture-client-key");
    assert.ok(!fs.readFileSync(path.join(dir,vaultName(endpoint))).includes(Buffer.from("fixture-client-key")));
    const other=createVault(dir,"http://127.0.0.1:9999",storage,"win32");
    assert.equal(other.status().present,false);
    assert.equal(v.clear().present,false);
  }finally{fs.rmSync(dir,{recursive:true,force:true});}
});
test("owned child stops via stdin without touching other processes",async()=>{
  const child=launch(process.execPath,["-e","process.stdin.resume();process.stdin.on('end',()=>process.exit(0));"]);
  assert.ok(running(child));await stopOwned(child);assert.ok(!running(child));
});
