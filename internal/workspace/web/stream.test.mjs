import { test } from "node:test";
import assert from "node:assert/strict";
import { readChatStream } from "./stream.mjs";

function chunks(text, n = 1) {
  const bytes = new TextEncoder().encode(text);
  return new ReadableStream({start(controller) { for (let i=0;i<bytes.length;i+=n) controller.enqueue(bytes.slice(i,i+n)); controller.close(); }});
}
test("fragmented UTF-8, CRLF, multiline data and terminal", async () => {
  const raw = ": tick\r\ndata: {\"choices\":[\r\ndata: {\"delta\":{\"content\":\"hello ☀\"}}]}\r\n\r\ndata: [DONE]\r\n\r\n";
  let got = ""; await readChatStream(chunks(raw), t => got += t); assert.equal(got, "hello ☀");
});
test("missing complete terminal fails after partial output", async () => {
  let got = ""; await assert.rejects(readChatStream(chunks('data: {"choices":[{"delta":{"content":"partial"}}]}\n\ndata: [DONE]\n',7), t => got += t), /completion marker/);
  assert.equal(got,"partial");
});
test("provider error fails, even if [DONE] follows", async () => {
  await assert.rejects(readChatStream(chunks('event: error\ndata: {"error":{"message":"internal"}}\n\ndata: [DONE]\n\n',15),()=>{}),/streaming error/);
});
test("event buffer is bounded", async () => {
  await assert.rejects(readChatStream(chunks("data: "+"x".repeat((1<<20)+32)+"\n\n",4096),()=>{}),/too large/);
});
