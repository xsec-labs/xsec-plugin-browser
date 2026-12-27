// CloakBrowser Chromium 首次下载进度：解析 host.browser.runtime.status 的可选 component 字段并在界面显示（xsec-plugin-browser#14）。
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");

// ---- 最小 DOM 替身：只实现前端用到的部分 ----
class FakeNode {
  constructor(tag) { this.tag = tag; this.children = []; this.attributes = {}; this.dataset = {}; this.style = {}; this.classes = new Set(); this.hidden = false; this.disabled = false; this.textContent = ""; this.value = ""; this.className = ""; this.onclick = undefined; this.classList = { toggle: (name, force) => { const on = force ?? !this.classes.has(name); on ? this.classes.add(name) : this.classes.delete(name); return on; }, contains: (name) => this.classes.has(name) || this.className.split(/\s+/).includes(name) }; }
  append(...nodes) { this.children.push(...nodes); }
  replaceChildren(...nodes) { this.children = nodes; }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  getAttribute(name) { return this.attributes[name] ?? null; }
  removeAttribute(name) { delete this.attributes[name]; }
  focus() {}
  querySelector() { return null; }
  getContext() { return { drawImage() {} }; }
  getBoundingClientRect() { return { left: 0, top: 0, width: 1, height: 1 }; }
  closest() { return null; }
}
const walk = (node, visit) => { visit(node); node.children.forEach((child) => walk(child, visit)); };
const find = (node, predicate) => { let found; walk(node, (item) => { if (!found && predicate(item)) found = item; }); return found; };
const byClass = (node, name) => find(node, (item) => item.className.split(/\s+/).includes(name));
const visible = (node) => Boolean(node) && !node.hidden;

const timers = new Map(); let timerId = 0;
globalThis.document = { createElement: (tag) => new FakeNode(tag), createElementNS: (_ns, tag) => new FakeNode(tag), addEventListener() {}, removeEventListener() {}, activeElement: null, visibilityState: "visible" };
globalThis.window = { addEventListener() {}, removeEventListener() {}, setTimeout: (fn) => { timers.set(++timerId, fn); return timerId; }, clearTimeout: (id) => { timers.delete(id); } };
globalThis.CSS = { escape: (value) => value };
const { parseComponent, componentActive, describeComponent, activate } = await import("../com.xsec.desktop/frontend/index.js");

const flush = async () => { for (let i = 0; i < 20; i += 1) await new Promise((resolve) => setImmediate(resolve)); };
const fireTimers = async () => { const pending = [...timers.values()]; timers.clear(); pending.forEach((fn) => fn()); await flush(); };

const MiB = 1024 * 1024;
const downloading = { phase: "downloading", source: "mirror", downloaded: 25 * MiB, total: 100 * MiB, percent: 25 };

test("parseComponent treats a missing or unrecognised component as absent", () => {
  for (const value of [undefined, null, 5, "downloading", [], {}, { phase: "mystery" }]) assert.equal(parseComponent(value), null);
  assert.equal(componentActive(null), false);
});

test("parseComponent normalises numbers and keeps percent -1 as unknown", () => {
  assert.deepEqual(parseComponent({ phase: "checking", percent: -1 }), { phase: "checking", source: "", downloaded: 0, total: 0, percent: -1, message: "" });
  assert.equal(parseComponent({ phase: "downloading", percent: 250 }).percent, 100);
  assert.equal(parseComponent({ phase: "downloading", percent: "12" }).percent, -1);
  assert.equal(parseComponent({ phase: "downloading", downloaded: -4, total: Number.NaN }).downloaded, 0);
});

test("only phases other than ready and idle count as active", () => {
  for (const phase of ["checking", "downloading", "verifying", "extracting", "activating", "failed"]) assert.equal(componentActive(parseComponent({ phase })), true, phase);
  for (const phase of ["ready", "idle"]) assert.equal(componentActive(parseComponent({ phase })), false, phase);
});

test("describeComponent shows stage, percent, MiB sizes and source", () => {
  const view = describeComponent(parseComponent(downloading));
  assert.match(view.title, /正在下载/);
  assert.equal(view.percent, 25);
  assert.equal(view.percentText, "25%");
  assert.equal(view.details, "25.0 / 100.0 MiB · 来源：镜像");
  assert.equal(view.failed, false);
});

test("describeComponent shows an unknown percent as unknown and omits an unknown total", () => {
  const view = describeComponent(parseComponent({ phase: "downloading", source: "official", downloaded: 3 * MiB, total: 0, percent: -1 }));
  assert.equal(view.percent, null);
  assert.equal(view.percentText, "进度未知");
  assert.equal(view.details, "3.0 MiB · 来源：官方");
});

test("describeComponent shows the failure message and falls back when it is empty", () => {
  assert.equal(describeComponent(parseComponent({ phase: "failed", percent: -1, message: " 网络不可达 " })).message, "网络不可达");
  assert.equal(describeComponent(parseComponent({ phase: "failed", percent: -1 })).message, "浏览器组件准备失败");
  assert.equal(describeComponent(parseComponent({ phase: "failed", percent: -1 })).failed, true);
});

function host(context, handlers) {
  const calls = [];
  return { calls, apiVersion: 2, context, request: async (method, params) => { calls.push(method); const handler = handlers[method] ?? (method === "host.browser.surface.input" ? {} : undefined); if (!handler) throw new Error(`unexpected ${method}`); return typeof handler === "function" ? handler(params) : handler; }, onData: () => ({ dispose() {} }) };
}

test("the settings page polls while downloading and stops once ready", async () => {
  timers.clear(); let reads = 0; const sequence = [downloading, { ...downloading, downloaded: 60 * MiB, percent: 60 }, { phase: "ready", percent: 100 }];
  const api = host({ kind: "settings-page" }, { "host.browser.runtime.status": () => ({ chromePath: "", component: sequence[Math.min(reads++, sequence.length - 1)] }) });
  const frontend = activate(api); const mountRoot = new FakeNode("div"); frontend.mount(mountRoot, { kind: "settings-page" }); await flush();
  const panel = byClass(mountRoot, "component"); const meta = byClass(mountRoot, "component-meta");
  assert.ok(visible(panel)); assert.equal(meta.textContent, "25% · 25.0 / 100.0 MiB · 来源：镜像"); assert.equal(timers.size, 1);
  await fireTimers(); assert.equal(meta.textContent, "60% · 60.0 / 100.0 MiB · 来源：镜像"); assert.equal(timers.size, 1);
  await fireTimers(); assert.equal(panel.hidden, true); assert.equal(timers.size, 0, "polling must stop at ready"); assert.equal(reads, 3);
  await frontend.dispose();
});

test("the settings page is unchanged when component is absent", async () => {
  timers.clear();
  const api = host({ kind: "settings-page" }, { "host.browser.runtime.status": { chromePath: "/usr/bin/google-chrome" } });
  const frontend = activate(api); const mountRoot = new FakeNode("div"); frontend.mount(mountRoot, { kind: "settings-page" }); await flush();
  assert.equal(byClass(mountRoot, "component").hidden, true); assert.equal(timers.size, 0); assert.equal(api.calls.length, 1);
  await frontend.dispose();
});

test("the settings page shows a failure without polling or a retry button", async () => {
  timers.clear();
  const api = host({ kind: "settings-page" }, { "host.browser.runtime.status": { component: { phase: "failed", percent: -1, message: "校验失败" } } });
  const frontend = activate(api); const mountRoot = new FakeNode("div"); frontend.mount(mountRoot, { kind: "settings-page" }); await flush();
  assert.ok(visible(byClass(mountRoot, "component"))); assert.match(byClass(mountRoot, "component-message").textContent, /校验失败/);
  assert.equal(byClass(mountRoot, "component-retry").hidden, true); assert.equal(timers.size, 0);
  await frontend.dispose();
});

const workspace = { kind: "workspace-tool", visible: true, workspace: { binding: { projectId: "p", runId: "r", sessionId: "s" } } };

test("the workspace polls component progress while no session is live", async () => {
  timers.clear();
  const api = host(workspace, { "host.browser.session.list": [], "host.browser.runtime.status": { component: downloading } });
  const frontend = activate(api); const mountRoot = new FakeNode("div"); frontend.mount(mountRoot, workspace); await flush();
  assert.ok(visible(byClass(mountRoot, "component"))); assert.equal(byClass(mountRoot, "component-meta").textContent, "25% · 25.0 / 100.0 MiB · 来源：镜像");
  assert.equal(byClass(mountRoot, "component-retry").hidden, true); assert.equal(timers.size, 1);
  await frontend.dispose();
});

test("the workspace does not read settings when component is absent and a session is live", async () => {
  timers.clear();
  const api = host(workspace, { "host.browser.session.list": [{ id: "browser-session-1", live: true }], "host.browser.page.list": { pages: [], groups: [] }, "host.browser.runtime.status": {} });
  const frontend = activate(api); const mountRoot = new FakeNode("div"); frontend.mount(mountRoot, workspace); await flush();
  assert.equal(api.calls.includes("host.browser.runtime.status"), false); assert.equal(byClass(mountRoot, "component").hidden, true);
  await frontend.dispose();
});

test("failed shows the message and retry recreates the session", async () => {
  timers.clear(); let component = { phase: "failed", percent: -1, message: "下载失败：连接被重置" }; let created = 0;
  const api = host(workspace, {
    "host.browser.session.list": [], "host.browser.runtime.status": () => ({ component }),
    "xsec.browser.mcp.session-create": () => { created += 1; component = { ...downloading }; return { content: [{ type: "text", text: JSON.stringify({ error: { message: "浏览器组件（CloakBrowser Chromium）正在后台下载（已完成 25%，25/100 MiB）" } }) }] }; }
  });
  const frontend = activate(api); const mountRoot = new FakeNode("div"); frontend.mount(mountRoot, workspace); await flush();
  const retry = byClass(mountRoot, "component-retry"); assert.ok(visible(retry)); assert.match(byClass(mountRoot, "component-message").textContent, /下载失败：连接被重置/);
  retry.onclick(); await flush();
  assert.equal(created, 1); assert.match(byClass(mountRoot, "component-title").textContent, /正在下载/); assert.equal(retry.hidden, true);
  await frontend.dispose();
});

test("a failed retry keeps the panel and shows the retry error", async () => {
  timers.clear();
  const api = host(workspace, { "host.browser.session.list": [], "host.browser.runtime.status": { component: { phase: "failed", percent: -1, message: "下载失败" } }, "xsec.browser.mcp.session-create": () => { throw new Error("没有可用的 Host 绑定"); } });
  const frontend = activate(api); const mountRoot = new FakeNode("div"); frontend.mount(mountRoot, workspace); await flush();
  byClass(mountRoot, "component-retry").onclick(); await flush();
  assert.match(byClass(mountRoot, "component-message").textContent, /下载失败[\s\S]*没有可用的 Host 绑定/);
  assert.equal(byClass(mountRoot, "component-retry").disabled, false);
  await frontend.dispose();
});

test("the manifest declares the retry method against an existing contract tool", () => {
  const plugin = JSON.parse(readFileSync(join(root, "plugin.json"), "utf8"));
  const contract = JSON.parse(readFileSync(join(root, "contracts/browser-contract-v3.json"), "utf8"));
  const method = plugin.extensions["com.xsec.desktop"].frontendApi.methods["xsec.browser.mcp.session-create"];
  assert.equal(method.mcpServer, "browser"); assert.equal(method.mcpTool, "browser_session_create"); assert.ok(Object.hasOwn(contract.tools, method.mcpTool));
  assert.ok(Object.hasOwn(plugin.extensions["com.xsec.desktop"].permissions, method.capability));
});
