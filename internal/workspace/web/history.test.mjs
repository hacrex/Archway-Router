import test from "node:test";
import assert from "node:assert/strict";
import {historyKey,newSalt,sealHistory,openHistory,snapshot} from "./history.mjs";
import {routeSummary} from "./models.mjs";
const chats=[{id:"12345678-1234-1234-1234-123456789abc",title:"Secret title",model:"route",key:"client-secret",messages:[{role:"user",text:"private message"},{role:"assistant",text:"partial",status:"Generating…"}]}];
test("encrypted roundtrip, random nonce, no app credentials and interrupted stream",async()=>{
 const salt=newSalt(),key=await historyKey("long-test-passphrase",salt),a=await sealHistory(key,salt,chats),b=await sealHistory(key,salt,chats);
 assert.notEqual(a.iv,b.iv);assert.ok(!JSON.stringify(a).includes("private message"));assert.ok(!JSON.stringify(snapshot(chats)).includes("client-secret"));
 const out=await openHistory(key,a);assert.equal(out[0].messages[0].text,"private message");assert.equal(out[0].messages[1].status,"Interrupted");assert.equal(out[0].messages[1].failed,true);
 const wrong=await historyKey("wrong-long-passphrase",salt);await assert.rejects(openHistory(wrong,a),/Incorrect passphrase/);
 const tampered={...a,ciphertext:(a.ciphertext[0]==="A"?"B":"A")+a.ciphertext.slice(1)};await assert.rejects(openHistory(key,tampered),/damaged/);
 await assert.rejects(openHistory(key,{...a,version:2}),/Unsupported/);
});
test("schema rejects duplicates and unsupported roles; empty history is valid",()=>{
 assert.throws(()=>snapshot([chats[0],chats[0]]));assert.throws(()=>snapshot([{...chats[0],messages:[{role:"system",text:"secret"}]}]));assert.deepEqual(snapshot([]),{version:1,conversations:[]});
});
test("capability summary preserves unknown and mixed targets",()=>{
 const p=routeSummary({targets:[{execution:"local",capabilities:{effective:{chat:"supported"},max_output_tokens:4096}},{execution:"cloud",capabilities:{effective:{chat:"unsupported"},max_output_tokens:2048}}]});
 assert.equal(p.execution,"Mixed / uncertain");assert.equal(p.features[0].status,"varies");assert.equal(p.maxOutput,2048);assert.equal(p.features[2].status,"unknown");assert.equal(routeSummary({targets:[]}).execution,"No eligible targets");
});
test("local-only indicator requires explicit protocol support, never model labels",()=>{
 assert.equal(routeSummary({targets:[{execution:"local",loopback_endpoint:true}],network_policy:"local_only"}).localEnforced,false);
 assert.equal(routeSummary({targets:[],network_policy:"legacy",client_network_policy:"local_only",require_local_supported:true}).localEnforced,true);
 assert.equal(routeSummary({targets:[{execution:"local"}],network_policy:"hybrid",require_local_supported:true}).localEnforced,false);
});
