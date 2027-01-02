// Incremental, bounded SSE decoder for the OpenAI-compatible gateway.
// A clean EOF without the terminal event is an interrupted stream.
export async function readChatStream(body, onText) {
  const reader = body.getReader();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  let line = "", data = [], length = 0, event = "", afterCR = false, done = false, first = true;
  const MAX = 1 << 20;
  let output = 0;
  function finishLine() {
    if (first) { line = line.replace(/^\uFEFF/, ""); first = false; }
    if (line === "") {
      if (data.length) {
        const payload = data.join("\n").trim();
        if (event === "error") throw new Error("Gateway reported a streaming error.");
        if (payload === "[DONE]") {
          if (event && event !== "message") throw new Error("Invalid streaming terminal.");
          done = true;
        } else {
          const obj = JSON.parse(payload);
          if (!obj || typeof obj !== "object" || Array.isArray(obj) || obj.error) throw new Error("Gateway reported a streaming error.");
          const chunk = obj.choices?.[0]?.delta?.content;
          if (typeof chunk === "string") {
            output += chunk.length;
            if (output > MAX) throw new Error("Response exceeded the workspace display limit.");
            onText(chunk);
          }
        }
      }
      data = []; length = 0; event = "";
    } else if (!line.startsWith(":")) {
      const colon = line.indexOf(":");
      const field = colon < 0 ? line : line.slice(0, colon);
      let value = colon < 0 ? "" : line.slice(colon + 1);
      if (value.startsWith(" ")) value = value.slice(1);
      if (field === "data") {
        length += value.length + 1;
        if (length > MAX) throw new Error("Streaming event too large.");
        data.push(value);
      } else if (field === "event") event = value;
    }
    line = "";
  }
  function feed(text) {
    for (const ch of text) {
      if (done) return;
      if (afterCR) { afterCR = false; if (ch === "\n") continue; }
      if (ch === "\r" || ch === "\n") {
        afterCR = ch === "\r"; finishLine();
      } else {
        line += ch;
        if (line.length > MAX) throw new Error("Streaming line too large.");
      }
    }
  }
  try {
    while (!done) {
      const part = await reader.read();
      if (part.done) { feed(decoder.decode()); break; }
      feed(decoder.decode(part.value, { stream: true }));
    }
    if (!done) throw new Error("Stream ended before its completion marker.");
  } finally {
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}
