// Real headless Chrome + loopback HTTP harness for browser plugin frontend tests.
import { spawn } from "node:child_process";
import { once } from "node:events";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT_DIR = join(dirname(fileURLToPath(import.meta.url)), "..");
const FRONTEND_PATH = join(ROOT_DIR, "com.xsec.desktop/frontend/index.js");
const DEVTOOLS_TIMEOUT_MS = 20000;
const DEVTOOLS_POLL_MS = 80;
const CDP_CALL_TIMEOUT_MS = 15000;
const HTTP_OK = 200;
const HTTP_NOT_FOUND = 404;
const HTTP_SERVER_ERROR = 500;
const LOOPBACK_HOST = "127.0.0.1";
const STDERR_TAIL_LIMIT = 1000;
const RM_MAX_RETRIES = 10;
const RM_RETRY_DELAY_MS = 100;

const CHROME_CANDIDATES = [
  process.env.CHROME_BIN,
  "/usr/bin/google-chrome",
  "/usr/bin/google-chrome-stable",
  "/usr/bin/chromium",
  "/usr/bin/chromium-browser",
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
];

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function findChromeBinary() {
  const binary = CHROME_CANDIDATES.find((item) => item && existsSync(item));
  if (!binary) throw new Error("Chrome or Chromium binary not found; set CHROME_BIN");
  return binary;
}

function readJsonBody(request) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    request.on("data", (chunk) => chunks.push(chunk));
    request.on("end", () => {
      try { resolve(JSON.parse(Buffer.concat(chunks).toString("utf8"))); }
      catch (error) { reject(error); }
    });
    request.on("error", reject);
  });
}

// 和桌面端一样：状态快照只存在宿主内存里，页面重建时交还。
function harnessHtml(context, viewState) {
  const serialized = JSON.stringify(context);
  return `<!doctype html><html><body><main id="root"></main><script type="module">
import { activate } from "/frontend/index.js";
const context = ${serialized};
const host = {
  apiVersion: 2,
  context,
  getState() { return globalThis.__viewState; },
  setState(value) { globalThis.__viewState = value; },
  async request(method, params) {
    const response = await fetch("/rpc", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ method, params }),
    });
    const payload = await response.json();
    if (!response.ok) throw new Error(payload.error || "RPC failed");
    return payload.result;
  },
  onData() { return { dispose() {} }; },
};
globalThis.__viewState = ${JSON.stringify(viewState) ?? "undefined"};
const frontend = activate(host);
globalThis.__browserFrontend = frontend;
frontend.mount(document.getElementById("root"), context);
</script></body></html>`;
}

function startLoopbackServer(context, handleRpc) {
  const frontendSource = readFileSync(FRONTEND_PATH);
  const host = { viewState: undefined };
  const server = createServer(async (request, response) => {
    const pathname = new URL(request.url, `http://${LOOPBACK_HOST}`).pathname;
    if (pathname === "/") {
      response.writeHead(HTTP_OK, { "content-type": "text/html; charset=utf-8", "cache-control": "no-store" });
      response.end(harnessHtml(context, host.viewState));
      return;
    }
    if (pathname === "/frontend/index.js") {
      response.writeHead(HTTP_OK, { "content-type": "text/javascript; charset=utf-8", "cache-control": "no-store" });
      response.end(frontendSource);
      return;
    }
    if (pathname === "/rpc" && request.method === "POST") {
      await respondRpc(request, response, handleRpc);
      return;
    }
    response.writeHead(HTTP_NOT_FOUND).end();
  });
  return new Promise((resolve) => server.listen(0, LOOPBACK_HOST, () => resolve({ server, host })));
}

async function respondRpc(request, response, handleRpc) {
  try {
    const { method, params } = await readJsonBody(request);
    const result = await handleRpc(method, params);
    response.writeHead(HTTP_OK, { "content-type": "application/json" });
    response.end(JSON.stringify({ result }));
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    response.writeHead(HTTP_SERVER_ERROR, { "content-type": "application/json" });
    response.end(JSON.stringify({ error: message }));
  }
}

async function launchHeadlessChrome(profileDir) {
  const chromePath = findChromeBinary();
  const child = spawn(chromePath, [
    "--headless=new", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage",
    "--no-first-run", "--no-default-browser-check", "--remote-debugging-port=0",
    "--remote-allow-origins=*", `--user-data-dir=${profileDir}`, "about:blank",
  ], { stdio: ["ignore", "ignore", "pipe"] });
  let stderr = "";
  child.stderr.on("data", (chunk) => { stderr = (stderr + chunk).slice(-STDERR_TAIL_LIMIT); });
  const portFile = join(profileDir, "DevToolsActivePort");
  const deadline = Date.now() + DEVTOOLS_TIMEOUT_MS;
  while (Date.now() <= deadline) {
    if (existsSync(portFile)) {
      const [port, path] = readFileSync(portFile, "utf8").split("\n");
      if (port && path?.trim()) return { child, wsUrl: `ws://${LOOPBACK_HOST}:${port}${path.trim()}` };
    }
    if (child.exitCode !== null) break;
    await sleep(DEVTOOLS_POLL_MS);
  }
  child.kill();
  throw new Error(`Chrome DevTools did not start: ${stderr.trim() || chromePath}`);
}

async function connectCdp(wsUrl) {
  const socket = new WebSocket(wsUrl);
  await new Promise((resolve, reject) => {
    socket.addEventListener("open", resolve, { once: true });
    socket.addEventListener("error", () => reject(new Error("CDP WebSocket open failed")), { once: true });
  });
  let nextId = 0;
  const inflight = new Map();
  socket.addEventListener("message", (event) => {
    const packet = JSON.parse(String(event.data));
    if (!packet.id || !inflight.has(packet.id)) return;
    const entry = inflight.get(packet.id);
    inflight.delete(packet.id);
    if (packet.error) entry.reject(new Error(packet.error.message || "CDP error"));
    else entry.resolve(packet.result);
  });
  const send = (method, params = {}, sessionId = undefined) => new Promise((resolve, reject) => {
    const id = ++nextId;
    const timer = setTimeout(() => {
      inflight.delete(id);
      reject(new Error(`CDP timeout: ${method}`));
    }, CDP_CALL_TIMEOUT_MS);
    inflight.set(id, {
      resolve: (value) => { clearTimeout(timer); resolve(value); },
      reject: (error) => { clearTimeout(timer); reject(error); },
    });
    const payload = sessionId ? { id, method, params, sessionId } : { id, method, params };
    socket.send(JSON.stringify(payload));
  });
  return { socket, send };
}

export async function openBrowserHarness({ context, handleRpc }) {
  const profileDir = mkdtempSync(join(tmpdir(), "xsec-browser-test-"));
  const { server, host } = await startLoopbackServer(context, handleRpc);
  const { port } = server.address();
  const { child, wsUrl } = await launchHeadlessChrome(profileDir);
  const cdp = await connectCdp(wsUrl);
  const { targetId } = await cdp.send("Target.createTarget", { url: `http://${LOOPBACK_HOST}:${port}/` });
  const { sessionId } = await cdp.send("Target.attachToTarget", { targetId, flatten: true });
  await cdp.send("Runtime.enable", {}, sessionId);

  const evalPage = async (expression) => {
    const outcome = await cdp.send("Runtime.evaluate", {
      expression, awaitPromise: true, returnByValue: true,
    }, sessionId);
    if (outcome.exceptionDetails) {
      throw new Error(outcome.exceptionDetails.exception?.description || outcome.exceptionDetails.text);
    }
    return outcome.result?.value;
  };

  const close = async () => {
    await evalPage("globalThis.__browserFrontend?.dispose?.()");
    const exited = child.exitCode !== null ? Promise.resolve() : once(child, "exit");
    await cdp.send("Browser.close");
    cdp.socket.close();
    await exited;
    await new Promise((resolve) => server.close(resolve));
    rmSync(profileDir, { recursive: true, force: true, maxRetries: RM_MAX_RETRIES, retryDelay: RM_RETRY_DELAY_MS });
  };

  // 回收：取最后一次快照、销毁页面、重新加载。
  const recycle = async () => {
    host.viewState = await evalPage("globalThis.__browserFrontend.serializeState() ?? globalThis.__viewState");
    await evalPage("globalThis.__browserFrontend.dispose()");
    await cdp.send("Page.navigate", { url: "about:blank" }, sessionId);
    await cdp.send("Page.navigate", { url: `http://${LOOPBACK_HOST}:${port}/` }, sessionId);
  };

  return { evalPage, recycle, close };
}
