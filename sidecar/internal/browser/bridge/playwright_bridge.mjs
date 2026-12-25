import * as commands1 from './browser_page_commands.mjs';
import * as commands2 from './browser_state_commands.mjs';
import { blockServiceWorkerControl, connectOverCDPSafely, installTransportPolicy, protectPage, verifyPageTransports } from "./browser_transport.mjs";
import { locator as strictLocator } from "./browser_actions.mjs";
import { createConsoleCapture } from "./browser_console.mjs";
import { createInterface } from "node:readline";
import path from "node:path";
import { pathToFileURL } from "node:url";

let chromium;
try {
  ({ chromium } = await import("playwright-core"));
} catch (error) {
  try {
    const root = process.env.XSEC_NODE_MODULE_ROOT || process.cwd();
    const entry = pathToFileURL(path.join(root, "node_modules", "playwright-core", "index.js")).href;
    const playwright = await import(entry);
    ({ chromium } = playwright.default ?? playwright);
  } catch {
    throw new Error(`playwright-core is required: ${error.message}`);
  }
}

const endpoint = process.argv[2];
const browser = await connectOverCDPSafely({ endpoint, connect: () => chromium.connectOverCDP(endpoint) });
// Chrome 被宿主回收（运行结束）或崩溃时连接随之断开，桥已经没有用处：立即退出，不留着 Node 进程等 sidecar 显式关闭。
browser.on('disconnected', () => process.exit(0));
const context = browser.contexts()[0] ?? await browser.newContext();
let pages = context.pages();
let current = pages[0] ?? await context.newPage();
let activeGroupId = null;
const groupCurrent = new Map();
const stablePageIds = new WeakMap();
const consoleMessages = [];
const network = [];
let nextNetworkIndex = 1;
const requestEntries = new WeakMap();
const MAX_CONSOLE_MESSAGES = 500;
const MAX_NETWORK_ENTRIES = 1_000;
const captureConsoleForPage = createConsoleCapture(context, consoleMessages, MAX_CONSOLE_MESSAGES);
let navigationRouteInstalled = false;
const serviceWorkerBypassByPage = new WeakMap();
const proxyAuthUsername = process.env.XSEC_PROXY_AUTH_USERNAME;
const proxyAuthPassword = process.env.XSEC_PROXY_AUTH_PASSWORD;
const proxyAuthSessionByPage = new WeakMap();

// Chromium 151 on Windows does not load unpacked extensions in the managed
// headless profile, so its webRequest auth listener cannot answer mitmdump's
// 407 challenge. Use the CDP Fetch domain instead. This works in both headed
// and headless Chromium and keeps the credential inside the short-lived bridge
// process rather than Chrome's command line or a page context.
async function enableProxyAuthForPage(page) {
  if (!proxyAuthUsername || !proxyAuthPassword) return null;
  const existing = proxyAuthSessionByPage.get(page);
  if (existing) return existing;
  const installation = (async () => {
    const session = await context.newCDPSession(page);
    const onAuthRequired = async (event) => {
      const challenge = event?.authChallenge;
      const response = challenge?.source === "Proxy"
        ? {
            response: "ProvideCredentials",
            username: proxyAuthUsername,
            password: proxyAuthPassword,
          }
        : { response: "Default" };
      await session.send("Fetch.continueWithAuth", {
        requestId: event.requestId,
        authChallengeResponse: response,
      });
    };
    session.on("Fetch.authRequired", onAuthRequired);
    session.on("Fetch.requestPaused", async (event) => {
      await session.send("Fetch.continueRequest", { requestId: event.requestId });
    });
    await session.send("Fetch.enable", {
      handleAuthRequests: true,
      patterns: [{ urlPattern: "*" }],
    });
    // Chromium tears down target-scoped CDP sessions with the page. Calling
    // detach after the close event races target disposal and can reject outside
    // the request boundary, terminating the bridge process.
    return session;
  })();
  proxyAuthSessionByPage.set(page, installation);
  void installation.then(undefined, (error) => {
    proxyAuthSessionByPage.delete(page);
    throw error;
  });
  return installation;
}

// Playwright routing deliberately does not see requests handled by a Service
// Worker.  This bridge is attached over CDP to an already-created Chromium
// context, so it cannot use Playwright's `serviceWorkers: "block"` context
// option. Apply the equivalent Chromium Network setting to every page before
// xSec drives it. If Chromium cannot acknowledge the setting, callers fail
// closed instead of continuing with an unguarded page.
async function bypassServiceWorkerForPage(page) {
  const existing = serviceWorkerBypassByPage.get(page);
  if (existing) return existing;
  const installation = (async () => {
    let session;
    try {
      session = await context.newCDPSession(page);
      await session.send("Network.enable");
      await session.send("Network.setBypassServiceWorker", { bypass: true });
      // Chromium keeps this Network setting on the attached CDP session. The
      // target owns that session and releases it when the page closes.
      return session;
    } catch (error) {
      if (session) await session.detach();
      throw new Error(`无法建立 Service Worker 网络绕过保护：${error?.message ?? error}`);
    }
  })();
  serviceWorkerBypassByPage.set(page, installation);
  void installation.then(undefined, (error) => {
    serviceWorkerBypassByPage.delete(page);
    throw error;
  });
  return installation;
}

// Stop a page from registering a new Service Worker (or posting a command to
// an existing one) between browser actions. CDP bypass is the enforcement
// boundary; this init script removes the ambient page API as defense in depth
// for future navigations and popups in the same managed browser profile.
await context.addInitScript(blockServiceWorkerControl);

await Promise.all(pages.flatMap((page) => [
  bypassServiceWorkerForPage(page),
  enableProxyAuthForPage(page),
  captureConsoleForPage(page),
]));

function normalizedHost(host) {
  return String(host ?? "").replace(/^\[/, "").replace(/\]$/, "").replace(/\.$/, "").toLowerCase();
}

async function navigationAllowed(url) {
  // Any valid HTTP(S) origin is reachable. There is intentionally no asset,
  // host, domain, port, CIDR, path, or assignment-scope check here. Keep
  // rejecting non-web schemes so a page cannot turn a top-level navigation
  // into a file://, javascript:, or other protocol escape.
  try {
    const candidate = new URL(url);
    return (candidate.protocol === "http:" || candidate.protocol === "https:")
      && Boolean(normalizedHost(candidate.hostname));
  } catch {
    return false;
  }
}

// This bridge is the last process-local boundary before a page sends a real
// request.  It deliberately does *not* inspect the requested host, port, or
// path for allow-listing: any valid HTTP(S) origin remains reachable.  Instead
// it inspects the transport Playwright observed, so a click, submitted form,
// or browser_evaluate call cannot turn a pre-approved additive action into a
// destructive request by changing its JavaScript at runtime.
//
// A route cannot prove that a POST is additive when its body is dynamic.  The
// product policy intentionally lets those unknown POSTs proceed (additions are
// normally non-destructive); only an explicit delete/update signal is stopped
// here.  The Rust approval gateway remains authoritative for semantic policy
// decisions and provenance outside this hard browser guard.
const OPERATION_HINT_KEYS = new Set([
  "action",
  "operation",
  "effect",
  "verb",
  "method",
  "_method",
  "operationname",
]);
const NESTED_OPERATION_BODY_KEYS = ["body", "data", "payload", "params", "input", "request"];
const GRAPHQL_DOCUMENT_KEYS = ["query", "graphql", "document"];
const READ_ONLY_METHODS = new Set(["GET", "HEAD", "OPTIONS"]);
const MAX_OWNED_RESOURCES = 1_000;
const ownedResources = new Set();
const ownedResourceOrder = [];

function strongestOperation(...operations) {
  const rank = { query: 0, create: 1, update: 2, delete: 3 };
  return operations
    .filter((operation) => operation && rank[operation] !== undefined)
    .reduce((strongest, operation) => (!strongest || rank[operation] > rank[strongest] ? operation : strongest), null);
}

function operationFromHint(value) {
  const text = String(value ?? "").trim().toLowerCase();
  if (!text || text.length > 256) return null;
  // RPC methods and GraphQL operation names are often camelCase (deleteUser),
  // while form and JSON action values are usually single words.  Treat a
  // destructive/additive verb at a word or operation-name boundary as an
  // explicit semantic signal, rather than searching arbitrary payload text.
  const startsWith = (words) => words.some((word) => new RegExp(`^${word}(?:$|[A-Z0-9_.:/-])`, "i").test(String(value ?? "").trim()));
  const containsWord = (words) => words.some((word) => new RegExp(`(?:^|[^a-z])${word}(?:$|[^a-z])`, "i").test(text));
  if (startsWith(["delete", "remove", "destroy", "drop", "purge", "revoke", "terminate", "erase"])
      || containsWord(["delete", "remove", "destroy", "drop", "purge", "revoke", "terminate", "erase"])) return "delete";
  if (startsWith(["update", "patch", "put", "modify", "edit", "replace", "upsert", "set", "change", "rename", "move", "archive", "restore"])
      || containsWord(["update", "patch", "put", "modify", "edit", "replace", "upsert", "set", "change", "rename", "move", "archive", "restore"])) return "update";
  if (startsWith(["create", "add", "insert", "append", "register", "provision", "upload"])
      || containsWord(["create", "add", "insert", "append", "register", "provision", "upload"])) return "create";
  if (startsWith(["get", "head", "options", "query", "read", "list", "search", "fetch"])
      || ["get", "head", "options", "query", "read", "list", "search", "fetch"].includes(text)) return "query";
  return null;
}

function operationFromGraphqlDocument(value) {
  const document = String(value ?? "")
    .replace(/^\s*#.*$/gm, "")
    .trim();
  const kind = document.match(/^(query|mutation|subscription)\b/i)?.[1]?.toLowerCase();
  if (!kind) return null;
  if (kind === "query" || kind === "subscription") return "query";

  // Ignore quoted GraphQL argument values: a create mutation whose user data
  // happens to contain the word "delete" is still an additive create.
  const operationText = document.replace(/"(?:\\.|[^"\\])*"/g, " ");
  const namedOperation = operationText
    .replace(/^\s*mutation\b/i, "")
    .match(/^\s*([A-Za-z_][A-Za-z0-9_]*)/)?.[1];
  const fieldOperations = operationText
    .match(/[A-Za-z_][A-Za-z0-9_]*/g)
    ?.map((identifier) => operationFromHint(identifier)) ?? [];
  const explicit = strongestOperation(operationFromHint(namedOperation), ...fieldOperations);
  // GraphQL defines `mutation` as a write operation.  If it is not explicitly
  // additive, fail closed here rather than letting an unknown mutation inherit
  // the ordinary POST-create rule.
  return explicit ?? "update";
}

function operationFromStructuredBody(value, depth = 0) {
  if (depth > 4 || value === null || value === undefined) return null;
  if (Array.isArray(value)) {
    return strongestOperation(...value.map((item) => operationFromStructuredBody(item, depth + 1)));
  }
  if (typeof value !== "object") return null;

  const operations = [];
  for (const [key, child] of Object.entries(value)) {
    const normalizedKey = key.toLowerCase();
    if (OPERATION_HINT_KEYS.has(normalizedKey) && typeof child === "string") {
      operations.push(operationFromHint(child));
    }
    if (GRAPHQL_DOCUMENT_KEYS.includes(normalizedKey) && typeof child === "string") {
      operations.push(operationFromGraphqlDocument(child));
    }
    if (NESTED_OPERATION_BODY_KEYS.includes(normalizedKey)) {
      operations.push(operationFromStructuredBody(child, depth + 1));
    }
  }
  return strongestOperation(...operations);
}

function operationFromFormBody(body) {
  if (!body.includes("=") && !body.includes("&")) return null;
  const operations = [];
  try {
    const form = new URLSearchParams(body);
    for (const [key, value] of form) {
      const normalizedKey = key.toLowerCase();
      if (OPERATION_HINT_KEYS.has(normalizedKey)) operations.push(operationFromHint(value));
      if (GRAPHQL_DOCUMENT_KEYS.includes(normalizedKey)) operations.push(operationFromGraphqlDocument(value));
    }
  } catch {
    // A malformed unknown POST keeps the normal additive default below.
  }
  return strongestOperation(...operations);
}

function operationFromTextProperties(body) {
  // Supports actual beacon/form bodies such as `action=delete` and JSON-like
  // values such as `{action: 'delete'}` without treating arbitrary prose in a
  // payload as a command.
  const property = /(?:^|[\{\s,;&])["']?(action|operation|effect|verb|_?method|operationname)["']?\s*[:=]\s*(?:"([^"\\]{1,256})"|'([^'\\]{1,256})'|([A-Za-z][A-Za-z0-9_.:/-]{0,255}))/gi;
  const operations = [];
  for (const match of body.matchAll(property)) {
    operations.push(operationFromHint(match[2] ?? match[3] ?? match[4]));
  }
  return strongestOperation(...operations);
}

function parseJsonPostBody(body) {
  const text = String(body ?? "");
  if (!text) return null;
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

function graphqlOperationFromStructuredBody(value, depth = 0) {
  if (depth > 4 || value === null || value === undefined) return null;
  if (Array.isArray(value)) {
    return strongestOperation(...value.map((item) => graphqlOperationFromStructuredBody(item, depth + 1)));
  }
  if (typeof value !== "object") return null;
  const operations = [];
  for (const [key, child] of Object.entries(value)) {
    const normalizedKey = key.toLowerCase();
    if (GRAPHQL_DOCUMENT_KEYS.includes(normalizedKey) && typeof child === "string") {
      operations.push(operationFromGraphqlDocument(child));
    }
    if (NESTED_OPERATION_BODY_KEYS.includes(normalizedKey)) {
      operations.push(graphqlOperationFromStructuredBody(child, depth + 1));
    }
  }
  return strongestOperation(...operations);
}

function graphqlOperationFromFormBody(body) {
  if (!body.includes("=") && !body.includes("&")) return null;
  const operations = [];
  try {
    const form = new URLSearchParams(body);
    for (const [key, value] of form) {
      if (GRAPHQL_DOCUMENT_KEYS.includes(key.toLowerCase())) {
        operations.push(operationFromGraphqlDocument(value));
      }
    }
  } catch {
    // A malformed unknown POST keeps the normal additive default below.
  }
  return strongestOperation(...operations);
}

function graphqlOperationFromPostBody(body, parsedBody = parseJsonPostBody(body)) {
  const text = String(body ?? "");
  if (!text) return null;
  return strongestOperation(
    graphqlOperationFromStructuredBody(parsedBody),
    graphqlOperationFromFormBody(text),
    operationFromGraphqlDocument(text),
  );
}

function rpcOperationFromStructuredBody(value, depth = 0) {
  if (depth > 4 || value === null || value === undefined) return null;
  if (Array.isArray(value)) {
    return strongestOperation(...value.map((item) => rpcOperationFromStructuredBody(item, depth + 1)));
  }
  if (typeof value !== "object") return null;

  const method = typeof value.method === "string" ? value.method : null;
  // JSON-RPC requires `jsonrpc`, while a compact RPC envelope normally carries
  // both a method and params/id.  Neither shape is a REST create receipt, so a
  // mutation cannot use the REST ownership exception below.
  const isRpcEnvelope = typeof value.jsonrpc === "string"
    || (method && (Object.hasOwn(value, "params") || Object.hasOwn(value, "id")));
  if (isRpcEnvelope) {
    // Preserve the strongest explicit signal in the actual envelope: a
    // destructive params/action hint must never be weakened by a method name
    // such as `createItem`.
    return strongestOperation(operationFromHint(method), operationFromStructuredBody(value)) ?? "update";
  }

  return strongestOperation(...NESTED_OPERATION_BODY_KEYS.map((key) => rpcOperationFromStructuredBody(value[key], depth + 1)));
}

function headerValue(headers, name) {
  return Object.entries(headers ?? {})
    .find(([key]) => key.toLowerCase() === name.toLowerCase())?.[1];
}

function rpcOperationFromPostBody(body, parsedBody = parseJsonPostBody(body), headers = {}) {
  const structured = rpcOperationFromStructuredBody(parsedBody);
  if (structured) return structured;
  const contentType = String(headerValue(headers, "content-type") ?? "").toLowerCase();
  if (contentType.includes("json-rpc") || contentType.includes("application/rpc")) {
    return operationFromPostBody(body, parsedBody) ?? "update";
  }
  return null;
}

function operationFromPostBody(body, parsedBody = parseJsonPostBody(body)) {
  const text = String(body ?? "");
  if (!text) return null;
  return strongestOperation(
    operationFromStructuredBody(parsedBody),
    operationFromFormBody(text),
    operationFromTextProperties(text),
    operationFromGraphqlDocument(text),
  );
}

function operationFromRequestUrl(url) {
  try {
    const parsed = new URL(url);
    const operations = [];
    for (const [key, value] of parsed.searchParams) {
      const normalizedKey = key.toLowerCase();
      if (OPERATION_HINT_KEYS.has(normalizedKey)) operations.push(operationFromHint(value));
      if (GRAPHQL_DOCUMENT_KEYS.includes(normalizedKey)) operations.push(operationFromGraphqlDocument(value));
    }
    // A terminal route component such as `/items/delete` is also an explicit
    // operation signal.  Do not inspect the host, so this remains scope-free.
    const terminal = parsed.pathname.split("/").filter(Boolean).at(-1);
    if (terminal) {
      try {
        operations.push(operationFromHint(decodeURIComponent(terminal)));
      } catch {
        // Keep any query-parameter operation signal even if an unrelated URL
        // path component contains malformed percent encoding.
      }
    }
    return strongestOperation(...operations);
  } catch {
    return null;
  }
}

function operationFromMethodOverride(headers) {
  const override = headerValue(headers, "x-http-method-override") ?? headerValue(headers, "x-method-override");
  const method = String(override ?? "").trim().toUpperCase();
  if (method === "DELETE") return "delete";
  if (method === "PUT" || method === "PATCH") return "update";
  return null;
}

function outboundMutationDetails(request) {
  const method = String(request.method() ?? "").toUpperCase();
  const headers = request.headers();
  let body = "";
  try {
    body = request.postData() ?? "";
  } catch {
    // Preserve the product's additive-default for opaque POST payloads.  The
    // transport method checks below still fail closed for PUT/PATCH/DELETE.
  }
  const parsedBody = parseJsonPostBody(body);
  const graphqlOperation = graphqlOperationFromPostBody(body, parsedBody);
  const rpcOperation = rpcOperationFromPostBody(body, parsedBody, headers);
  const methodOverride = operationFromMethodOverride(headers);
  const postOperation = operationFromPostBody(body, parsedBody);
  const explicit = strongestOperation(
    methodOverride,
    operationFromRequestUrl(request.url()),
    postOperation,
  );

  let operation = null;
  if (method === "DELETE") operation = "delete";
  else if (method === "PUT" || method === "PATCH") operation = "update";
  // Protocol-level create/add/insert mutations follow the normal additive
  // default, but they never establish REST ownership from a response. Any
  // destructive signal in the URL/body wins over an additive operation name.
  else if (graphqlOperation && graphqlOperation !== "query") {
    const semantic = strongestOperation(graphqlOperation, explicit);
    if (semantic === "delete" || semantic === "update") operation = semantic;
  } else if (rpcOperation && rpcOperation !== "query") {
    const semantic = strongestOperation(rpcOperation, explicit);
    if (semantic === "delete" || semantic === "update") operation = semantic;
  } else if (explicit === "delete" || explicit === "update") operation = explicit;
  else if (method !== "POST" && !READ_ONLY_METHODS.has(method)) {
    // WebDAV/custom verbs are not ordinary HTTP queries or additive POSTs. Do
    // not provide a method-name escape around the mutation guard.
    operation = "update";
  }

  return {
    operation,
    method,
    body,
    postOperation,
    isGraphqlRequest: Boolean(graphqlOperation),
    isGraphqlMutation: Boolean(graphqlOperation && graphqlOperation !== "query"),
    isRpcRequest: Boolean(rpcOperation),
    isRpcMutation: Boolean(rpcOperation && rpcOperation !== "query"),
    hasMethodOverride: Boolean(methodOverride),
  };
}

function outboundMutationOperation(request) {
  return outboundMutationDetails(request).operation;
}

function canonicalHttpUrl(value, base) {
  try {
    const parsed = new URL(value, base);
    if ((parsed.protocol !== "http:" && parsed.protocol !== "https:") || !normalizedHost(parsed.hostname)) return null;
    parsed.hash = "";
    return parsed;
  } catch {
    return null;
  }
}

function resourceKey(url) {
  const parsed = canonicalHttpUrl(url);
  return parsed?.href ?? null;
}

function ownedResourceKeyFromCreateReceipt(postUrl, location) {
  if (typeof location !== "string" || !location.trim()) return null;
  const collection = canonicalHttpUrl(postUrl);
  const created = canonicalHttpUrl(location.trim(), collection?.href);
  if (!collection || !created || collection.origin !== created.origin) return null;

  const collectionPath = collection.pathname.replace(/\/+$/, "") || "/";
  if (collectionPath === "/") return null;
  const childPath = created.pathname.slice(collectionPath.length);
  // A receipt may only grant ownership of a concrete child of the POST
  // collection.  The collection itself, a sibling, and an origin change never
  // become owned just because a response happened to have a Location header.
  if (!created.pathname.startsWith(`${collectionPath}/`) || !childPath.split("/").some(Boolean)) return null;
  return resourceKey(created.href);
}

function rememberOwnedResource(key) {
  if (!key || ownedResources.has(key)) return;
  ownedResources.add(key);
  ownedResourceOrder.push(key);
  if (ownedResourceOrder.length > MAX_OWNED_RESOURCES) {
    ownedResources.delete(ownedResourceOrder.shift());
  }
}

function actionEndpointResourceKey(url, operation) {
  if (operation !== "delete" && operation !== "update") return null;
  const parsed = canonicalHttpUrl(url);
  if (!parsed || parsed.search) return null;
  const segments = parsed.pathname.split("/").filter(Boolean);
  const terminal = segments.at(-1)?.toLowerCase();
  if (terminal !== operation || segments.length < 2) return null;
  parsed.pathname = `/${segments.slice(0, -1).join("/")}`;
  return resourceKey(parsed.href);
}

function allowsOwnedRestMutation(request, details) {
  if (!details.operation || details.isGraphqlMutation || details.isRpcMutation || details.hasMethodOverride) return false;
  if (["PUT", "PATCH", "DELETE"].includes(details.method)) {
    if (ownedResources.has(resourceKey(request.url()))) return true;
  }
  // Action routes are intentionally URL-only.  Do not treat an untrusted
  // `action: delete` request body as proof that it targets an owned resource.
  if (["POST", "PUT", "PATCH", "DELETE"].includes(details.method)) {
    return ownedResources.has(actionEndpointResourceKey(request.url(), details.operation));
  }
  return false;
}

function recordOwnedResourceFromResponse(response) {
  try {
    if (response.status() < 200 || response.status() >= 300) return;
    if (typeof response.fromServiceWorker === "function" && response.fromServiceWorker()) return;
    const request = response.request();
    if (String(request.method() ?? "").toUpperCase() !== "POST") return;
    const details = outboundMutationDetails(request);
    // A successful REST POST may produce a trustworthy Location receipt. A
    // query, destructive request, GraphQL, or RPC envelope cannot create a
    // browser-owned resource marker.
    if (details.operation || details.postOperation === "query" || details.isGraphqlRequest || details.isRpcRequest) return;
    // Location is a standard response header, so the synchronous Playwright
    // header view avoids a race with page code that mutates its new resource
    // immediately after awaiting the create response.
    rememberOwnedResource(ownedResourceKeyFromCreateReceipt(request.url(), headerValue(response.headers(), "location")));
  } catch {
    // A missing/inaccessible receipt fails closed: no resource is added.
  }
}

async function ensureNavigationRoute() {
  if (navigationRouteInstalled) return;
  await context.route("**/*", async (route) => {
    const request = route.request();
    const details = outboundMutationDetails(request);
    if (details.operation && !allowsOwnedRestMutation(request, details)) {
      await route.abort("blockedbyclient");
      return;
    }
    if (request.isNavigationRequest() && !(await navigationAllowed(request.url()))) {
      await route.abort("blockedbyclient");
      return;
    }
    await route.continue();
  });
  navigationRouteInstalled = true;
}

context.on("response", (response) => {
  recordOwnedResourceFromResponse(response);
});

// Install before the first bridge command, rather than waiting for an
// agent-supplied navigation scope.  This covers requests emitted by clicks,
// form submissions, popups, and browser_evaluate in addition to explicit
// browser_navigate calls.
await ensureNavigationRoute();
await installTransportPolicy(context);

function retainRecent(entries, limit) {
  if (entries.length > limit) entries.splice(0, entries.length - limit);
}

function trackHeaderTask(entry, task) {
  entry.pendingHeaderTasks += 1;
  const tracked = Promise.resolve(task).finally(() => { entry.pendingHeaderTasks -= 1; });
  entry.headerTasks.push(tracked);
  return tracked;
}

async function waitForHeaders(entries, timeoutMs) {
  const tasks = entries.flatMap((entry) => entry.headerTasks);
  if (tasks.length === 0 || timeoutMs === 0) return;
  await Promise.race([
    Promise.all(tasks),
    new Promise((resolve) => setTimeout(resolve, timeoutMs)),
  ]);
}

function wire(page) {
  if (page.__xsecWired) return;
  page.__xsecWired = true;
  page.on("request", (request) => {
    const entry = {
      index: nextNetworkIndex++,
      url: request.url(),
      method: request.method(),
      resourceType: request.resourceType(),
      requestHeaders: request.headers(),
      status: null,
      responseHeaders: {},
      pendingHeaderTasks: 0,
    };
    Object.defineProperty(entry, "headerTasks", { value: [], enumerable: false });
    network.push(entry);
    retainRecent(network, MAX_NETWORK_ENTRIES);
    requestEntries.set(request, entry);
    trackHeaderTask(entry, request.allHeaders().then((headers) => { entry.requestHeaders = headers; }));
  });
  page.on("response", (response) => {
    const item = requestEntries.get(response.request());
    if (item) {
      item.status = response.status();
      trackHeaderTask(item, response.allHeaders().then((headers) => { item.responseHeaders = headers; }));
    }
  });
}

context.on("page", (page) => {
  pages = context.pages();
  wire(page);
  // A popup begins as a new page target. Arrange its CDP bypass immediately;
  // if Chromium refuses, close it rather than leaving a Service Worker route
  // available to a later browser action.
  void Promise.all([
    protectPage(context, page),
    bypassServiceWorkerForPage(page),
    enableProxyAuthForPage(page),
    captureConsoleForPage(page),
  ]).catch(async (error) => {
    await page.close();
    throw error;
  });
});
pages.forEach(wire);

async function stablePageId(page) {
  if (!page) return null;
  const cached = stablePageIds.get(page);
  if (cached) return cached;
  const session = await context.newCDPSession(page);
  try {
    const info = await session.send("Target.getTargetInfo");
    const id = info.targetInfo?.targetId;
    if (!id) throw new Error("Chromium did not return a target id");
    stablePageIds.set(page, id);
    return id;
  } finally {
    await session.detach();
  }
}

async function pageByStableId(id) {
  if (!id) return null;
  pages = context.pages();
  for (const candidate of pages) {
    if (await stablePageId(candidate) === id) return candidate;
  }
  return null;
}

async function activateGroup(args) {
  const groupId = args?._xsec_page_group_id;
  if (!groupId) return;
  pages = context.pages();
  let selected = groupCurrent.get(groupId);
  if (!selected || !pages.includes(selected)) {
    selected = await pageByStableId(args?._xsec_page_id);
  }
  // 组的页面不在了就新开一个。不能借用全局的当前页或 pages[0]：它们可能属于别的页组，
  // 借来执行的动作会落在别人的页面上。
  if (!selected) selected = await context.newPage();
  await bypassServiceWorkerForPage(selected);
  await enableProxyAuthForPage(selected);
  await captureConsoleForPage(selected);
  wire(selected);
  groupCurrent.set(groupId, selected);
  activeGroupId = groupId;
  current = selected;
}

function rememberCurrentForActiveGroup() {
  if (activeGroupId && current) groupCurrent.set(activeGroupId, current);
}

// 组没有可用的页面时，为它新开一个页面并记为它的当前页。不借用全局当前页或 pages[0]：它们可能属于别的页组。
async function openPageForGroup() {
  const fresh = await context.newPage();
  await bypassServiceWorkerForPage(fresh);
  await enableProxyAuthForPage(fresh);
  await captureConsoleForPage(fresh);
  wire(fresh);
  pages = context.pages();
  if (activeGroupId) groupCurrent.set(activeGroupId, fresh);
  return fresh;
}

function page() {
  pages = context.pages();
  // 带组的调用由 activateGroup 先选好页面；这里找不到时拒绝，不借用 pages[0]（可能属于别的组）。
  if (!pages.includes(current)) current = activeGroupId ? null : pages[0];
  if (!current) throw new Error("no page");
  wire(current);
  return current;
}

function actionTimeout(args, fallback = 10000) {
  const requested = Number(args?.timeout_ms ?? fallback);
  return Math.min(25000, Math.max(100, Number.isFinite(requested) ? requested : fallback));
}

async function waitForOptionalPopup(timeout) {
  try {
    await context.waitForEvent("page", { timeout });
  } catch (error) {
    if (error?.name !== "TimeoutError") throw error;
  }
}

async function locatorArg(args, options = {}) {
  const key = options.locatorName ?? "locator";
  if (!args[key]) throw new Error(`${key} required`);
  return strictLocator(page(), args[key]);
}

async function snapshot(args) {
  const target = args.locator ? strictLocator(page(), args.locator) : page().locator("body");
  return target.ariaSnapshot({ timeout: actionTimeout(args) });
}

const commandEnvironment = {
 get current(){return current;}, set current(value){current=value;},
 get pages(){return pages;}, set pages(value){pages=value;},
 get activeGroupId(){return activeGroupId;},
 context,endpoint,groupCurrent,actionTimeout,page,stablePageId,snapshot,locatorArg,waitForOptionalPopup,bypassServiceWorkerForPage,captureConsoleForPage,rememberCurrentForActiveGroup,wire,consoleMessages,network,waitForHeaders,pageByStableId,enableProxyAuthForPage,openPageForGroup
};
const commandHandlers={
  browser_get_config: commands1.browser_get_config,
  browser_close: commands1.browser_close,
  browser_navigate: commands1.browser_navigate,
  browser_navigate_back: commands1.browser_navigate_back,
  browser_snapshot: commands1.browser_snapshot,
  browser_take_screenshot: commands1.browser_take_screenshot,
  browser_screenshot: commands1.browser_take_screenshot,
  browser_click: commands1.browser_click,
  browser_hover: commands1.browser_hover,
  browser_drag: commands1.browser_drag,
  browser_type: commands1.browser_type,
  browser_fill_form: commands1.browser_fill_form,
  browser_select_option: commands1.browser_select_option,
  browser_press_key: commands1.browser_press_key,
  browser_handle_dialog: commands1.browser_handle_dialog,
  browser_dialog_status: commands1.browser_dialog_status,
  browser_resize: commands1.browser_resize,
  browser_wait_for: commands1.browser_wait_for,
  browser_wait: commands1.browser_wait_for,
  browser_evaluate: commands1.browser_evaluate,
  browser_file_upload: commands1.browser_file_upload,
  browser_console_messages: commands1.browser_console_messages,
  browser_network_requests: commands1.browser_network_requests,
  browser_network_request: commands2.browser_network_request,
  browser_tabs: commands2.browser_tabs,
  browser_cookie_set: commands2.browser_cookie_set,
  browser_cookie_list: commands2.browser_cookie_set,
  browser_cookie_get: commands2.browser_cookie_set,
  browser_cookie_delete: commands2.browser_cookie_set,
  browser_cookie_clear: commands2.browser_cookie_set,
  browser_localstorage_list: commands2.browser_localstorage_list,
  browser_localstorage_get: commands2.browser_localstorage_list,
  browser_localstorage_set: commands2.browser_localstorage_list,
  browser_localstorage_delete: commands2.browser_localstorage_list,
  browser_localstorage_clear: commands2.browser_localstorage_list,
  browser_sessionstorage_list: commands2.browser_sessionstorage_list,
  browser_sessionstorage_get: commands2.browser_sessionstorage_list,
  browser_sessionstorage_set: commands2.browser_sessionstorage_list,
  browser_sessionstorage_delete: commands2.browser_sessionstorage_list,
  browser_sessionstorage_clear: commands2.browser_sessionstorage_list,
  browser_storage_state: commands2.browser_storage_state,
  browser_mouse_click_xy: commands2.browser_mouse_click_xy,
  browser_mouse_move_xy: commands2.browser_mouse_move_xy,
  browser_mouse_down: commands2.browser_mouse_down,
  browser_mouse_up: commands2.browser_mouse_up,
  browser_mouse_wheel: commands2.browser_mouse_wheel,
  browser_pdf_save: commands2.browser_pdf_save,
  browser_generate_locator: commands2.browser_generate_locator,
  browser_verify_element_visible: commands2.browser_verify_element_visible,
  browser_verify_text_visible: commands2.browser_verify_text_visible,
  browser_verify_value: commands2.browser_verify_value,
  browser_verify_list_visible: commands2.browser_verify_list_visible
};
async function run(method, args = {}) {
  await activateGroup(args);
  if (args.page_id && method !== "browser_tabs") {
    current = await pageByStableId(args.page_id);
    if (!current) throw new Error("not_found: page");
    rememberCurrentForActiveGroup();
  }
  if (current && method !== "browser_get_config" && method !== "browser_close") {
    await protectPage(context, current);
    await bypassServiceWorkerForPage(current);
    if (!await verifyPageTransports(current)) throw new Error("browser_page_closed: the page kept a transport xSec cannot inspect, so it was closed");
  }
  const handler=commandHandlers[method];
  if(!handler) throw new Error('unsupported browser method: '+method);
  return handler({args,env:commandEnvironment,method});
}


const rl = createInterface({ input: process.stdin });
for await (const line of rl) {
  let id = null;
  try {
    const request = JSON.parse(line);
    id = request.id;
    const result = await run(request.method, request.args) ?? null;
    const meta = activeGroupId && current
      ? { page_group_id: activeGroupId, page_id: await stablePageId(current) }
      : null;
    process.stdout.write(`${JSON.stringify({ id, result, meta })}\n`);
  } catch (error) {
    process.stdout.write(`${JSON.stringify({ id, error: error.message })}\n`);
  }
}
