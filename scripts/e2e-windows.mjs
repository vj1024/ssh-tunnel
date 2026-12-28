#!/usr/bin/env node
// End-to-end check of the Windows app. Starts the test SSH server and the real
// tray app with an empty configuration, then drives the window through the
// Chrome DevTools Protocol: add a server, confirm the host key, send traffic
// through the tunnel, toggle it, break and fix the password, import a private
// key through the native file dialog and connect with it, survive a server
// restart with a changed host key, restart the program itself, delete the
// server and quit from the settings.
//
//   node scripts/e2e-windows.mjs [--autostart]       after scripts/build-windows.sh
//
// Needs a desktop session (WebView2), Go and ssh-keygen. The app runs with a
// single-instance lock of its own, so a copy the user has open is left alone.
// --autostart also toggles the app's own HKCU Run entry on and off.
// The tray menu itself is not driven here: its popup cannot be closed from
// another process.

import { execFileSync, spawn, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { homedir, tmpdir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const appExe = join(root, "bin", "ssh-tunnel.exe");
const sshdExe = join(root, "bin", "testsshd.exe");
if (!existsSync(appExe)) {
  console.error("bin/ssh-tunnel.exe is missing: run scripts/build-windows.sh first");
  process.exit(1);
}
// Built every time: Go caches it, and an older binary would not know -keys.
execFileSync("go", ["build", "-o", sshdExe, "./cmd/testsshd"], { cwd: root, stdio: "inherit" });

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const freePort = () =>
  new Promise((res, rej) => {
    const srv = createServer();
    srv.once("error", rej);
    srv.listen(0, "127.0.0.1", () => {
      const { port } = srv.address();
      srv.close(() => res(port));
    });
  });

const dataDir = mkdtempSync(join(tmpdir(), "ssh-tunnel-e2e-"));
const instanceID = basename(dataDir);
const children = new Set();

// A key pair for the import step, inside the throw-away data directory.
const keyFile = join(dataDir, "id_e2e");
const pubFile = `${keyFile}.pub`;
try {
  execFileSync("ssh-keygen", ["-q", "-t", "ed25519", "-N", "", "-C", "e2e", "-f", keyFile], { stdio: "ignore" });
} catch (e) {
  rmSync(dataDir, { recursive: true, force: true });
  console.error(`cannot generate a test key with ssh-keygen: ${String(e.message).split("\n")[0]}`);
  process.exit(1);
}

function start(exe, args, env = {}) {
  const child = spawn(exe, args, { cwd: root, env: { ...process.env, ...env }, stdio: ["ignore", "pipe", "pipe"] });
  child.output = "";
  child.stdout.on("data", (d) => (child.output += d));
  child.stderr.on("data", (d) => (child.output += d));
  child.on("exit", () => children.delete(child));
  children.add(child);
  return child;
}

async function startSshd(sshPort, httpPort) {
  const child = start(sshdExe, [
    "-ssh", `127.0.0.1:${sshPort}`,
    "-http", `127.0.0.1:${httpPort}`,
    "-keys", pubFile,
  ]);
  const deadline = Date.now() + 15000;
  while (Date.now() < deadline) {
    const m = /主机指纹 (SHA256:\S+)/.exec(child.output);
    if (m) return m[1];
    if (child.exitCode !== null) throw new Error(`test SSH server exited:\n${child.output}`);
    await sleep(100);
  }
  throw new Error(`test SSH server did not start:\n${child.output}`);
}

// Helpers available to every evaluation; installed on demand because the page
// may still be navigating when the DevTools endpoint appears.
const HELPERS = `
  window.__t ??= {
    text: () => document.body.innerText,
    button(text, scope = 'body') {
      return [...document.querySelector(scope).querySelectorAll('button')].find((b) => b.textContent.trim() === text);
    },
    field(label) {
      return [...document.querySelectorAll('label')].find((l) => l.querySelector('.label')?.textContent === label)?.querySelector('input');
    },
    // React only sees a change through the native setter plus an input event.
    async setVal(el, v) {
      const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
      Object.getOwnPropertyDescriptor(proto, 'value').set.call(el, v);
      el.dispatchEvent(new Event('input', { bubbles: true }));
      await new Promise((r) => setTimeout(r, 60));
    },
  };`;
// An engine API call made through the app's own Wails binding; evaluates to
// the parsed result.
const engineCall = (method, params = {}) => `(async () => {
  const chunk = performance.getEntriesByType("resource").map((e) => e.name).find((n) => /\\/dist-[^/]+\\.js$/.test(n));
  if (!chunk) throw new Error("runtime chunk not found");
  const { Call } = await import(chunk);
  return JSON.parse(await Call.ByName("github.com/vj1024/ssh-tunnel/internal/winshell.Shell.Call", ${JSON.stringify(method)}, ${JSON.stringify(JSON.stringify(params))}));
})()`;
// Engine state and log for the failure report.
const engineDump = `(async () => {
  const st = await ${engineCall("state.get")};
  const logs = await ${engineCall("logs.get", { limit: 30 })};
  return JSON.stringify(st) + "\\n" + logs.entries.map((e) => e.level + " " + e.message).join("\\n");
})()`;
// The autostart entry the app writes (HKCU Run), or "" when there is none.
const AUTOSTART_ID = "com.vj1024.sshtunnel";
const runEntry = () => {
  const r = spawnSync("reg", ["query", "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run", "/v", AUTOSTART_ID], { encoding: "utf8" });
  return r.status === 0 ? r.stdout : "";
};
// Drives the app's native "open file" dialog (scripts/e2e-dialog.ps1) and
// returns what the driver reports, e.g. CHOSEN or CANCELLED.
function dialog(...args) {
  const r = spawnSync(
    "powershell.exe",
    ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", join(root, "scripts", "e2e-dialog.ps1"), "-Match", dataDir, ...args],
    { encoding: "utf8" },
  );
  return r.stdout?.trim() || r.stderr?.trim() || "(the dialog driver printed nothing)";
}
const samePath = (a, b) => a.replace(/\//g, "\\").toLowerCase() === b.replace(/\//g, "\\").toLowerCase();
// The instances of this run, by process id. After a restart the program is
// no longer a child of this script, so its own command line has to find it.
const instances = () =>
  spawnSync("powershell.exe", ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", join(root, "scripts", "e2e-pids.ps1"), "-Match", dataDir], { encoding: "utf8" })
    .stdout.split(/\r?\n/)
    .map((s) => s.trim())
    .filter((s) => /^\d+$/.test(s))
    .map(Number);

const [sshPort, httpPort, tunnelPort, cdpPort] = await Promise.all([freePort(), freePort(), freePort(), freePort()]);
const tunnelURL = `http://127.0.0.1:${tunnelPort}/`;
let ws = null;
let app = null;
let fingerprint = "";
// Replaced once the DevTools endpoint is attached.
let evaluate = async () => {
  throw new Error("the window is not attached");
};
let shot = async () => null;

function check(name, ok) {
  if (!ok) throw new Error(`check failed: ${name}`);
  console.log(`  ok  ${name}`);
}

async function eventually(probe, what, timeout = 8000) {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    if (await probe()) return;
    await sleep(150);
  }
  throw new Error(`timed out waiting for ${what}`);
}

try {
  app = start(appExe, ["-data", dataDir], { SSH_TUNNEL_DEBUG_PORT: String(cdpPort), SSH_TUNNEL_INSTANCE_ID: instanceID });

  // Waits for the window's DevTools endpoint and connects to it. Called again
  // after a restart: that is a new process on the same endpoint.
  let send;
  const attach = async () => {
    let page = null;
    for (let i = 0; i < 200 && !page; i++) {
      if (app.exitCode !== null) throw new Error(`the app exited at once (code ${app.exitCode})\n${app.output}`);
      try {
        const targets = await (await fetch(`http://127.0.0.1:${cdpPort}/json`)).json();
        page = targets.find((t) => t.type === "page");
      } catch {
        // DevTools endpoint not up yet
      }
      if (!page) await sleep(150);
    }
    if (!page) throw new Error("the window did not expose a DevTools page");
    ws?.close();
    ws = new WebSocket(page.webSocketDebuggerUrl);
    await new Promise((res, rej) => {
      ws.onopen = res;
      ws.onerror = () => rej(new Error("cannot connect to the DevTools endpoint"));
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
    // One request in flight per id; a lost reply fails the call instead of
    // hanging the whole run.
    send = (method, params = {}, timeoutMs = 20000) =>
      new Promise((res, rej) => {
        const id = ++nextID;
        const timer = setTimeout(() => {
          pending.delete(id);
          rej(new Error(`the window did not answer ${method} within ${timeoutMs / 1000}s`));
        }, timeoutMs);
        pending.set(id, (msg) => {
          clearTimeout(timer);
          res(msg);
        });
        ws.send(JSON.stringify({ id, method, params }));
      });
    evaluate = async (expression) => {
      const reply = await send("Runtime.evaluate", {
        expression: `(() => {${HELPERS}\nreturn (${expression});\n})()`,
        awaitPromise: true,
        returnByValue: true,
      });
      const details = reply.result?.exceptionDetails;
      if (details) throw new Error(details.exception?.description ?? details.text);
      return reply.result?.result?.value;
    };
    shot = async (file) => {
      const reply = await send("Page.captureScreenshot", { format: "png" });
      if (!reply.result?.data) return null;
      writeFileSync(file, Buffer.from(reply.result.data, "base64"));
      return file;
    };
  };
  await attach();
  const waitFor = (expression, what, timeout = 10000) =>
    eventually(async () => {
      if (app.exitCode !== null) throw new Error(`the app exited with code ${app.exitCode}\n${app.output}`);
      return evaluate(expression);
    }, what, timeout);
  const throughTunnel = async () => {
    try {
      return (await (await fetch(tunnelURL, { signal: AbortSignal.timeout(4000) })).text()).includes("隧道已打通");
    } catch {
      return false;
    }
  };
  const closed = async () => {
    try {
      await fetch(tunnelURL, { signal: AbortSignal.timeout(4000) });
      return false;
    } catch {
      return true;
    }
  };
  // Classes of the first card's two status dots: the server's and its first tunnel's.
  const dotClasses = () =>
    evaluate(`(() => {
      const card = document.querySelector('main section');
      return [card.querySelector('span[aria-hidden]'), card.querySelector('ul li span[aria-hidden]')].map((d) => d.className);
    })()`);

  console.log("1. first run");
  await waitFor("document.body.innerText.includes('添加服务器')", "the empty state");
  check("the window shows the empty state", await evaluate("__t.text().includes('0/0 在线')"));
  const version = readFileSync(join(root, "VERSION"), "utf8").trim();
  check(`the window names its version (v${version})`, await evaluate(`document.querySelector('header').innerText.includes('v${version}')`));
  await evaluate("__t.button('设置').click(), true");
  await waitFor("__t.text().includes('通用')", "the settings tab");
  check(
    "the settings offer the Windows options and nothing of Android's",
    await evaluate(`
      __t.text().includes('开机自启') && __t.text().includes('关闭窗口时最小化到托盘') &&
      __t.text().includes('重启程序') && __t.text().includes('退出程序') &&
      __t.text().split('开机自启').length === 2 && !__t.text().includes('Android') && !__t.text().includes('稳定模式')`),
  );
  await evaluate("__t.button('隧道').click(), true");
  await waitFor("__t.text().includes('添加服务器')", "the tunnels tab");

  console.log("2. add a server");
  fingerprint = await startSshd(sshPort, httpPort);
  await evaluate("__t.button('添加服务器').click(), true");
  await waitFor("!!document.querySelector('[role=\"dialog\"]')", "the server editor");
  check("the tunnel row explains what the listen address does", await evaluate("__t.text().includes('监听地址决定谁能连这个端口')"));
  await evaluate(`(async () => {
    await __t.setVal(__t.field('名称'), '测试机');
    await __t.setVal(__t.field('主机'), '127.0.0.1');
    await __t.setVal(__t.field('端口'), '${sshPort}');
    await __t.setVal(__t.field('用户名'), 'test');
    await __t.setVal(__t.field('密码'), 'test');
    const row = document.querySelector('select[aria-label="类型"]').closest('div.rounded-lg');
    await __t.setVal(row.querySelector('input[aria-label="名称"]'), '演示页');
    await __t.setVal(row.querySelector('input[aria-label="监听端口"]'), '${tunnelPort}');
    await __t.setVal(row.querySelector('input[aria-label="目标端口"]'), '${httpPort}');
    __t.button('保存').click();
  })()`);
  await waitFor(
    `!document.querySelector('[role="dialog"]') && document.body.innerText.includes('${fingerprint}')`,
    "the server card with the host key prompt",
  );
  check("the list refreshed after saving and asks to confirm the host key", await evaluate("__t.text().includes('首次连接，请确认主机指纹')"));
  check("nothing was sent to the server before the key is confirmed", !(await throughTunnel()));

  console.log("3. trust the host key");
  await evaluate("__t.button('信任并连接').click(), true");
  await waitFor("__t.text().includes('已连接') && __t.text().includes('1/1 在线')", "the connected state");
  check("the server connects", true);
  check("the server and its tunnel are green while connected", (await dotClasses()).every((c) => c.includes("bg-emerald-500")));
  await eventually(throughTunnel, "traffic through the tunnel");
  check("an HTTP request reaches the remote-only port through the tunnel", true);
  await waitFor("/\\d+ ms/.test(__t.text())", "the latency reading");
  check("the latency is shown without waiting for a keepalive interval", true);
  await waitFor("/\\d+ (B|KB)/.test(__t.text())", "the traffic counters");
  check("traffic counters update without a connection change", true);
  console.log(`      screenshot: ${await shot(join(root, "bin", "e2e-windows.png"))}`);

  console.log("4. typing keeps focus while the engine reports changes");
  await evaluate("__t.button('添加隧道').click(), true");
  await waitFor("!!document.querySelector('[role=\"dialog\"]')", "the server editor");
  const lastRow = "(() => { const rows = document.querySelectorAll('[role=\"dialog\"] .rounded-lg.border.p-3'); return rows[rows.length - 1]; })()";
  const portField = `${lastRow}.querySelector('input[aria-label="监听端口"]')`;
  const nameField = `${lastRow}.querySelector('input[aria-label="名称"]')`;
  check("添加隧道 puts the cursor in the new row's port field", await evaluate(`document.activeElement === ${portField}`));

  // Typed as real key strokes, while traffic keeps the engine reporting a new
  // state about once a second. (Input.insertText would not do: it refocuses
  // the field by itself and so hides a lost focus.)
  const type = async (text) => {
    for (const key of text) {
      await send("Input.dispatchKeyEvent", { type: "keyDown", key, text: key, unmodifiedText: key });
      await send("Input.dispatchKeyEvent", { type: "keyUp", key });
    }
  };
  let typing = true;
  const traffic = (async () => {
    while (typing) await throughTunnel();
  })();
  try {
    await type("8088");
    await sleep(2500);
    check("the cursor is still in the port field after engine updates", await evaluate(`document.activeElement === ${portField}`));
    check("the typed port is in the field", (await evaluate(`${portField}.value`)) === "8088");
    await type("9");
    check("typing goes on where it stopped", (await evaluate(`${portField}.value`)) === "80889");

    await evaluate(`${nameField}.focus(), true`);
    await type("web");
    await sleep(2500);
    check("the cursor is still in the name field after engine updates", await evaluate(`document.activeElement === ${nameField}`));
    await type("-ui");
    check("the typed name is in the field", (await evaluate(`${nameField}.value`)) === "web-ui");
  } finally {
    typing = false;
    await traffic;
  }
  await evaluate("__t.button('取消').click(), true");
  await waitFor("!document.querySelector('[role=\"dialog\"]')", "the editor to close");

  console.log("5. toggle the tunnel");
  await evaluate("document.querySelector('button[role=\"switch\"]').click(), true");
  await eventually(closed, "the local port to close");
  check("disabling the tunnel closes the local port", true);
  await evaluate("document.querySelector('button[role=\"switch\"]').click(), true");
  await eventually(throughTunnel, "the local port to reopen");
  check("enabling it again reopens the port", true);

  console.log("6. retry now on a live session");
  await evaluate("document.querySelector('button[aria-label=\"更多操作\"]').click(), true");
  await waitFor("!!document.querySelector('[role=\"menu\"]')", "the server menu");
  await evaluate("__t.button('立即重试', '[role=\"menu\"]').click(), true");
  await eventually(async () => !(await evaluate("__t.text().includes('正在检查')")), "the probe to finish");
  check(
    "the live session is kept and still shows its latency",
    await evaluate("__t.text().includes('已连接') && /\\d+ ms/.test(__t.text())"),
  );

  console.log("7. wrong password");
  await evaluate("document.querySelector('button[aria-label=\"更多操作\"]').click(), true");
  await waitFor("!!document.querySelector('[role=\"menu\"]')", "the server menu");
  await evaluate("__t.button('编辑', '[role=\"menu\"]').click(), true");
  await waitFor("!!document.querySelector('[role=\"dialog\"]')", "the server editor");
  await evaluate(`(async () => {
    await __t.setVal(__t.field('密码'), 'wrong-password');
    __t.button('保存').click();
  })()`);
  await waitFor("!document.querySelector('[role=\"dialog\"]') && !!__t.button('重试')", "the error banner");
  check(
    "an authentication failure is shown and stops the retries",
    await evaluate("__t.text().includes('认证失败：用户名或密码错误')"),
  );
  check("the server and its tunnel turn red", (await dotClasses()).every((c) => c.includes("bg-red-500")));
  check("the confirmed host key is kept when the endpoint is unchanged", !(await evaluate("__t.text().includes('首次连接')")));
  await evaluate("__t.button('编辑').click(), true");
  await waitFor("!!document.querySelector('[role=\"dialog\"]')", "the server editor");
  await evaluate(`(async () => {
    await __t.setVal(__t.field('密码'), 'test');
    __t.button('保存').click();
  })()`);
  await waitFor("!document.querySelector('[role=\"dialog\"]') && __t.text().includes('已连接')", "the reconnect");
  check("fixing the password reconnects without a new host key prompt", !(await evaluate("__t.text().includes('首次连接')")));

  console.log("8. import a private key");
  await evaluate("document.querySelector('button[aria-label=\"更多操作\"]').click(), true");
  await waitFor("!!document.querySelector('[role=\"menu\"]')", "the server menu");
  await evaluate("__t.button('编辑', '[role=\"menu\"]').click(), true");
  await waitFor("!!document.querySelector('[role=\"dialog\"]')", "the server editor");
  await evaluate("document.querySelectorAll('input[name=\"authType\"]')[1].click(), true"); // 私钥
  await waitFor("__t.button('从文件导入') !== undefined", "the key fields");
  await evaluate("__t.button('从文件导入').click(), true");

  // The dialog starts in ~/.ssh, or in the home directory when there is none.
  const home = homedir();
  const sshDir = join(home, ".ssh");
  const startDir = statSync(sshDir, { throwIfNoEntry: false })?.isDirectory() ? sshDir : home;
  check(`the file dialog starts in ${startDir}`, samePath(dialog("-List"), startDir));

  check("choosing the .pub file", dialog("-Choose", "-Path", pubFile) === "CHOSEN");
  await waitFor("__t.text().includes('这是公钥，不是私钥')", "the verdict on a public key");
  await evaluate("__t.button('保存').click(), true");
  await sleep(600);
  check("a public key is refused and the editor stays open", await evaluate("!!document.querySelector('[role=\"dialog\"]')"));

  const keyOnScreen = "document.querySelector('textarea[aria-label=\"私钥内容\"]').value";
  const before = await evaluate(keyOnScreen);
  await evaluate("__t.button('从文件导入').click(), true");
  check("cancelling the file dialog", dialog("-Cancel") === "CANCELLED");
  await waitFor("__t.button('从文件导入') !== undefined", "the import button after cancelling");
  check("cancelling leaves the key on screen unchanged", (await evaluate(keyOnScreen)) === before);

  await evaluate("__t.button('从文件导入').click(), true");
  check("choosing the private key", dialog("-Choose", "-Path", keyFile) === "CHOSEN");
  await waitFor("__t.text().includes('私钥有效（ssh-ed25519）')", "the verdict on the private key");
  check("the file the key came from is named", await evaluate(`__t.text().includes(${JSON.stringify(`已从 ${keyFile} 导入`)})`));
  await evaluate("__t.button('保存').click(), true");
  await waitFor("!document.querySelector('[role=\"dialog\"]') && __t.text().includes('已连接')", "the connection made with the key");
  const saved = (await evaluate(engineCall("config.get"))).servers[0];
  check(
    "the saved server authenticates with the imported key",
    saved.authType === "key" && saved.privateKey.startsWith("-----BEGIN OPENSSH PRIVATE KEY-----"),
  );
  await eventually(throughTunnel, "traffic through the tunnel");
  check("the tunnel works over the key-authenticated connection", true);

  console.log("9. the server comes back with another host key");
  for (const child of children) if (child !== app) child.kill();
  await waitFor("__t.text().includes('重连中')", "the reconnecting state", 20000);
  check("losing the server leads to automatic retries", true);
  check(
    "the server and its tunnel turn yellow while reconnecting",
    (await dotClasses()).every((c) => c.includes("bg-amber-500") && c.includes("animate-pulse")),
  );
  const secondKey = await startSshd(sshPort, httpPort);
  if (secondKey === fingerprint) throw new Error("the test server reused its host key");
  await waitFor("__t.text().includes('主机指纹已变化')", "the mismatch warning");
  await sleep(1500);
  check("a changed host key is refused until the user updates it", !(await throughTunnel()) && (await evaluate("!__t.text().includes('已连接')")));
  await evaluate("__t.button('更新指纹并连接').click(), true");
  await waitFor("__t.text().includes('已连接')", "the reconnect after updating the key");
  await eventually(throughTunnel, "traffic through the tunnel");
  check("updating the key reconnects", true);
  check("both are green again", (await dotClasses()).every((c) => c.includes("bg-emerald-500")));

  console.log("10. restart the program");
  const oldPid = app.pid;
  await evaluate("__t.button('设置').click(), true");
  await waitFor("__t.button('重启程序') !== undefined", "the restart button");
  // The window goes away before it can answer the click.
  await evaluate("__t.button('重启程序').click(), true").catch(() => {});
  await eventually(() => app.exitCode !== null, "the old process to exit", 20000);
  check("重启 ends the old process", true);
  await eventually(async () => instances().some((pid) => pid !== oldPid), "the restarted program", 30000);
  // The new process was started by the old one, not by this script.
  app = { pid: instances().find((pid) => pid !== oldPid), exitCode: null, output: "(the restarted instance)" };
  await attach();
  await waitFor("__t.text().includes('已连接')", "the server after the restart", 20000);
  check(
    "it comes back by itself with the configuration it had",
    await evaluate(`__t.text().includes('测试机') && document.querySelector('header').innerText.includes('v${version}')`),
  );
  await eventually(throughTunnel, "traffic through the tunnel after the restart");
  check("the tunnel works again without touching anything", true);

  console.log("11. delete the server");
  await evaluate("document.querySelector('button[aria-label=\"更多操作\"]').click(), true");
  await waitFor("!!document.querySelector('[role=\"menu\"]')", "the server menu");
  await evaluate("__t.button('删除', '[role=\"menu\"]').click(), true");
  await waitFor("!!document.querySelector('[role=\"dialog\"]')", "the delete confirmation");
  await evaluate("__t.button('删除', '[role=\"dialog\"]').click(), true");
  await waitFor("!document.querySelector('[role=\"dialog\"]') && __t.text().includes('添加服务器')", "the empty state");
  await eventually(closed, "the local port to close");
  check("the list refreshes and the tunnel stops", true);

  if (process.argv.includes("--autostart")) {
    console.log("12. start with Windows (toggles the HKCU Run entry)");
    if (runEntry() !== "") throw new Error("an autostart entry already exists; turn the setting off in the real app first");
    const settings = (await evaluate(engineCall("config.get"))).settings;
    const save = (autostart) =>
      evaluate(engineCall("settings.save", { settings: { ...settings, platform: { ...settings.platform, autostart } } }));
    await save(true);
    await eventually(() => runEntry().toLowerCase().includes(appExe.toLowerCase()), "the Run entry", 5000);
    check("enabling it writes the Run entry with the --hidden argument", runEntry().includes("--hidden"));
    await save(false);
    await eventually(() => runEntry() === "", "the Run entry to be removed", 5000);
    check("disabling it removes the entry", true);
    const logs = await evaluate(engineCall("logs.get", { limit: 500 }));
    check("no autostart error was logged", !logs.entries.some((e) => e.message.includes("开机自启失败")));
  }

  console.log("13. quit from the settings");
  await evaluate("__t.button('设置').click(), true");
  await waitFor("__t.button('退出程序') !== undefined", "the quit button");
  await evaluate("__t.button('退出程序').click(), true").catch(() => {});
  await eventually(async () => instances().length === 0, "the program to quit", 20000);
  check("退出程序 ends the program", true);

  console.log("all checks passed");
} catch (e) {
  process.exitCode = 1;
  console.error(String(e?.message ?? e));
  if (ws && app?.exitCode === null) {
    const failed = (await shot(join(root, "bin", "e2e-failed.png"))) ?? "(unavailable)";
    const text = await evaluate("window.__t ? __t.text().slice(0, 800) : document.body.innerText.slice(0, 800)").catch(() => "(page not reachable)");
    const dump = await evaluate(engineDump).catch(() => "(engine not reachable)");
    console.error(`screenshot: ${failed}`);
    console.error(`--- window text ---\n${text}`);
    console.error(`--- engine ---\n${dump}`);
  }
} finally {
  ws?.close();
  for (const child of children) child.kill();
  // A restarted instance is nobody's child.
  for (const pid of instances()) {
    try {
      process.kill(pid);
    } catch {
      // already gone
    }
  }
  await sleep(500);
  rmSync(dataDir, { recursive: true, force: true, maxRetries: 10, retryDelay: 300 });
  // The WebView2 profile that the instance ID gave this run (see winshell).
  rmSync(join(tmpdir(), `ssh-tunnel-webview-${instanceID}`), { recursive: true, force: true, maxRetries: 10, retryDelay: 300 });
}
