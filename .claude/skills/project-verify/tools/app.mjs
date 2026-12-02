// Drives the harness app headless: a real `kennel mcp` answers the app's
// tools/call requests through a host page that frames the app, and headless
// Chrome loads that page over the DevTools protocol. Nothing opens on screen.
//
//   node app.mjs <kennel binary> <scenario.mjs> <out dir>
//
// The kennel process inherits this process's environment, so run it with a
// throwaway HOME and KENNEL_CONFIG_DIR. The scenario's default export gets
// {app, call, shot, log} and throws to fail.
import { spawn } from "node:child_process";
import { createServer } from "node:http";
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [kennelBin, scenarioPath, outDir] = process.argv.slice(2);
const CHROME = process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const sleep = ms => new Promise(r => setTimeout(r, ms));

// Every process and folder this driver starts is stopped on any exit, a
// failed setup step or an unhandled rejection included.
const started = { procs: [], dirs: [] };
process.on("exit", () => {
  for (const p of started.procs) p.kill();
  for (const d of started.dirs) rmSync(d, { recursive: true, force: true });
});
process.on("unhandledRejection", e => { console.log("FAIL " + (e && e.message || e)); process.exit(1); });

// ---- kennel mcp over stdio ----
const mcp = spawn(kennelBin, ["mcp"], { stdio: ["pipe", "pipe", "inherit"] });
started.procs.push(mcp);
let buf = "", nextId = 1;
const waiting = new Map();
mcp.stdout.on("data", d => {
  buf += d;
  for (let i; (i = buf.indexOf("\n")) >= 0; ) {
    const line = buf.slice(0, i); buf = buf.slice(i + 1);
    if (!line.trim()) continue;
    const m = JSON.parse(line);
    if (m.id !== undefined && waiting.has(m.id)) { waiting.get(m.id)(m); waiting.delete(m.id); }
  }
});
const rpc = (method, params) => new Promise(res => {
  const id = nextId++;
  waiting.set(id, res);
  mcp.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n");
});
await rpc("initialize", { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "app-driver", version: "1" } });
mcp.stdin.write(JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized" }) + "\n");
const res = await rpc("resources/read", { uri: "ui://kennel/harness" });
const appHTML = res.result.contents[0].text;
const call = async (name, args) => (await rpc("tools/call", { name, arguments: args })).result;

// ---- host page ----
const HOST = `<!doctype html><meta charset="utf-8"><style>body{margin:0}iframe{border:0;width:100vw;height:100vh}</style>
<iframe id="f" src="/app"></iframe><script>
const f = document.getElementById("f");
addEventListener("message", async e => {
  if (e.source !== f.contentWindow) return;
  const m = e.data; if (!m || m.id === undefined || !m.method) return;
  const reply = r => f.contentWindow.postMessage({jsonrpc: "2.0", id: m.id, ...r}, "*");
  if (m.method === "ui/initialize") return reply({result: {hostContext: {theme: "light", containerDimensions: {height: 760}}}});
  if (m.method === "tools/call") {
    const r = await fetch("/call", {method: "POST", body: JSON.stringify(m.params)}).then(r => r.json());
    return reply({result: r});
  }
  reply({error: {code: -32601, message: "Method not found"}});
});
</script>`;
const server = createServer(async (req, res) => {
  if (req.url === "/") return res.end(HOST);
  if (req.url === "/app") return res.end(appHTML);
  if (req.url === "/call") {
    let body = ""; for await (const c of req) body += c;
    const p = JSON.parse(body);
    return res.end(JSON.stringify(await call(p.name, p.arguments)));
  }
  res.statusCode = 404; res.end();
});
await new Promise(r => server.listen(0, "127.0.0.1", r));
const url = `http://127.0.0.1:${server.address().port}/`;

// ---- headless Chrome over CDP ----
const profile = mkdtempSync(join(tmpdir(), "kennel-app-"));
started.dirs.push(profile);
const chrome = spawn(CHROME, ["--headless=new", "--remote-debugging-port=0", `--user-data-dir=${profile}`, "--window-size=1280,800",
  "--no-first-run", "--no-default-browser-check", "--use-mock-keychain", "--password-store=basic", "about:blank"], { stdio: "ignore" });
started.procs.push(chrome);
let port;
for (let i = 0; i < 100 && !port; i++) {
  try { port = readFileSync(join(profile, "DevToolsActivePort"), "utf8").split("\n")[0]; } catch { await sleep(100); }
}
if (!port) throw new Error("Chrome wrote no DevToolsActivePort in 10s");
const target = await (await fetch(`http://127.0.0.1:${port}/json/new?${encodeURIComponent(url)}`, { method: "PUT" })).json();
const ws = new WebSocket(target.webSocketDebuggerUrl);
await new Promise(r => ws.addEventListener("open", r, { once: true }));
let cdpId = 1;
const cdpWait = new Map();
ws.addEventListener("message", e => { const m = JSON.parse(e.data); if (cdpWait.has(m.id)) { cdpWait.get(m.id)(m); cdpWait.delete(m.id); } });
const cdp = (method, params = {}) => new Promise(r => { const id = cdpId++; cdpWait.set(id, r); ws.send(JSON.stringify({ id, method, params })); });

// app(fn, ...args) runs fn(doc, ...args) inside the app frame and returns its value.
const app = async (fn, ...args) => {
  const expr = `(async () => { const doc = document.getElementById("f").contentDocument; return await (${fn})(doc, ...${JSON.stringify(args)}); })()`;
  const r = await cdp("Runtime.evaluate", { expression: expr, awaitPromise: true, returnByValue: true });
  if (r.result.exceptionDetails) throw new Error(r.result.exceptionDetails.exception?.description || "evaluate failed");
  return r.result.result.value;
};
const shot = async name => {
  const r = await cdp("Page.captureScreenshot", { format: "png" });
  const p = join(outDir, name + ".png");
  writeFileSync(p, Buffer.from(r.result.data, "base64"));
  return p;
};
const log = (...a) => console.log(...a);

let code = 0;
try {
  for (let i = 0; i < 100; i++) {
    if (await app(doc => !!doc && !!doc.getElementById("n-skills") && doc.getElementById("n-skills").textContent !== "").catch(() => false)) break;
    await sleep(100);
  }
  const scenario = (await import(scenarioPath)).default;
  await scenario({ app, call, shot, log, sleep });
} catch (e) {
  console.log("FAIL " + e.message);
  code = 1;
}
// Chrome gets a moment to exit before the exit handler removes its profile.
ws.close(); chrome.kill();
await sleep(200);
process.exit(code);
