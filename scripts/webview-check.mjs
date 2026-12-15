#!/usr/bin/env node
// Drives the WebView2 inside a running ssh-tunnel.exe through the Chrome
// DevTools Protocol, so the real window can be inspected without a screen.
//
//   WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=9333 bin/ssh-tunnel.exe
//   node scripts/webview-check.mjs --eval "document.title" --screenshot shot.png
//
// --eval <js> may be repeated (awaits promises, prints the value as JSON).

import { writeFileSync } from "node:fs";

const args = process.argv.slice(2);
const port = Number(process.env.CDP_PORT || 9333);
const expressions = args.flatMap((a, i) => (a === "--eval" ? [args[i + 1]] : []));
const screenshotAt = args.indexOf("--screenshot");

async function findPage() {
  for (let i = 0; i < 100; i++) {
    try {
      const targets = await (await fetch(`http://127.0.0.1:${port}/json`)).json();
      const page = targets.find((t) => t.type === "page");
      if (page) return page;
    } catch {
      // not up yet
    }
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
  throw new Error(`no debuggable page on port ${port}; start the app with WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--remote-debugging-port=${port}`);
}

const page = await findPage();
const ws = new WebSocket(page.webSocketDebuggerUrl);
await new Promise((resolve, reject) => {
  ws.onopen = resolve;
  ws.onerror = () => reject(new Error("cannot connect to the DevTools endpoint"));
});

let nextID = 0;
const pending = new Map();
ws.onmessage = (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.id && pending.has(msg.id)) {
    pending.get(msg.id)(msg);
    pending.delete(msg.id);
  }
};
const send = (method, params = {}) =>
  new Promise((resolve) => {
    const id = ++nextID;
    pending.set(id, resolve);
    ws.send(JSON.stringify({ id, method, params }));
  });

await send("Runtime.enable");
for (const expression of expressions) {
  const reply = await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true });
  const details = reply.result?.exceptionDetails;
  if (details) {
    console.log(`✗ ${expression}\n  ${details.exception?.description ?? details.text}`);
  } else {
    console.log(JSON.stringify(reply.result?.result?.value, null, 2));
  }
}

if (screenshotAt >= 0) {
  const file = args[screenshotAt + 1];
  const reply = await send("Page.captureScreenshot", { format: "png" });
  if (reply.result?.data) {
    writeFileSync(file, Buffer.from(reply.result.data, "base64"));
    console.log(`screenshot saved to ${file}`);
  } else {
    console.log("screenshot failed:", JSON.stringify(reply.error));
  }
}
ws.close();
