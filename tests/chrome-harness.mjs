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

function stateBindingsSource(enableStateApi) {
  if (!enableStateApi) return "";
  return `getState() { return viewState; },
  setState(value, options) {
    viewState = value;
    viewStateDirty = Boolean(options && options.dirty);
    pendingStatePush = fetch("/state", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ value, dirty: viewStateDirty, clear: value === undefined }),
    }).then((res) => { if (!res.ok) throw new Error("state push failed"); });
  },`;
}

function harnessHtml(context, initialState, enableStateApi) {
  const serialized = JSON.stringify(context);
  const restored = initialState === undefined ? "undefined" : JSON.stringify(initialState);
  return `<!doctype html><html><body><main id="root"></main><script type="module">
import { activate } from "/frontend/index.js";
const context = ${serialized};
let viewState = ${restored};
let viewStateDirty = false;
let pendingStatePush = Promise.resolve();
const host = {
  apiVersion: 2,
  context,
  ${stateBindingsSource(enableStateApi)}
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
const frontend = activate(host);
globalThis.__browserFrontend = frontend;
globalThis.__flushStatePushes = () => pendingStatePush;
globalThis.__prepareEvict = async () => {
  await pendingStatePush;
  const snapshot = typeof frontend.serializeState === "function" ? frontend.serializeState() : undefined;
  if (snapshot !== undefined) viewState = snapshot;
  const res = await fetch("/state", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ value: viewState, dirty: viewStateDirty, clear: viewState === undefined, prepareEvict: true }),
  });
  if (!res.ok) throw new Error("prepare-evict state push failed");
  await frontend.dispose?.();
};
frontend.mount(document.getElementById("root"), context);
globalThis.__browserFrontendReady = true;
</script></body></html>`;
}

function startLoopbackServer({ context, handleRpc, stateStore, enableStateApi }) {
  const frontendSource = readFileSync(FRONTEND_PATH);
  let activeContext = context;
  const server = createServer(async (request, response) => {
    const pathname = new URL(request.url, `http://${LOOPBACK_HOST}`).pathname;
    if (pathname === "/") {
      const pageHtml = harnessHtml(activeContext, stateStore.value, enableStateApi);
      response.writeHead(HTTP_OK, { "content-type": "text/html; charset=utf-8", "cache-control": "no-store" });
      response.end(pageHtml);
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
    if (pathname === "/state" && request.method === "POST") {
      await respondState(request, response, stateStore);
      return;
    }
    response.writeHead(HTTP_NOT_FOUND).end();
  });
  const setContext = (nextContext) => { activeContext = nextContext; };
  return new Promise((resolve) => server.listen(0, LOOPBACK_HOST, () => resolve({ server, setContext })));
}

async function respondState(request, response, stateStore) {
  try {
    const payload = await readJsonBody(request);
    stateStore.value = payload.clear ? undefined : payload.value;
    stateStore.dirty = Boolean(payload.dirty);
    stateStore.updates.push({
      value: stateStore.value,
      dirty: stateStore.dirty,
      clear: Boolean(payload.clear),
      prepareEvict: Boolean(payload.prepareEvict),
    });
    response.writeHead(HTTP_OK, { "content-type": "application/json" });
    response.end(JSON.stringify({ ok: true }));
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    response.writeHead(HTTP_SERVER_ERROR, { "content-type": "application/json" });
    response.end(JSON.stringify({ error: message }));
  }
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

function createPageEvaluator(cdp, sessionId) {
  const evalPage = async (expression) => {
    const outcome = await cdp.send("Runtime.evaluate", {
      expression, awaitPromise: true, returnByValue: true,
    }, sessionId);
    if (outcome.exceptionDetails) {
      throw new Error(outcome.exceptionDetails.exception?.description || outcome.exceptionDetails.text);
    }
    return outcome.result?.value;
  };
  const waitReady = async () => {
    const deadline = Date.now() + DEVTOOLS_TIMEOUT_MS;
    while (Date.now() <= deadline) {
      if (await evalPage("Boolean(globalThis.__browserFrontendReady)")) return;
      await sleep(DEVTOOLS_POLL_MS);
    }
    throw new Error("Timed out waiting for browser frontend mount");
  };
  return { evalPage, waitReady };
}

export async function openBrowserHarness({ context, handleRpc, initialState = undefined, enableStateApi = true }) {
  const profileDir = mkdtempSync(join(tmpdir(), "xsec-browser-test-"));
  const stateStore = { value: initialState, dirty: false, updates: [] };
  const { server, setContext } = await startLoopbackServer({ context, handleRpc, stateStore, enableStateApi });
  const baseUrl = `http://${LOOPBACK_HOST}:${server.address().port}/`;
  const { child, wsUrl } = await launchHeadlessChrome(profileDir);
  const cdp = await connectCdp(wsUrl);
  const { targetId } = await cdp.send("Target.createTarget", { url: baseUrl });
  const { sessionId } = await cdp.send("Target.attachToTarget", { targetId, flatten: true });
  await cdp.send("Page.enable", {}, sessionId);
  await cdp.send("Runtime.enable", {}, sessionId);
  const { evalPage, waitReady } = createPageEvaluator(cdp, sessionId);

  const recycle = async (nextContext) => {
    if (nextContext) setContext(nextContext);
    await evalPage("globalThis.__prepareEvict()");
    await cdp.send("Page.navigate", { url: "about:blank" }, sessionId);
    await cdp.send("Page.navigate", { url: baseUrl }, sessionId);
    await waitReady();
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
  await waitReady();
  return { evalPage, recycle, readHostState: () => stateStore, close };
}
