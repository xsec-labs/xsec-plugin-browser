// 宿主回收空闲 WebView 后，页面按 host.getState() 恢复（xSecDesktop#1339）。
import { test } from "node:test";
import assert from "node:assert/strict";
import { openBrowserHarness } from "./chrome-harness.mjs";

const WORKSPACE_CONTEXT = {
  kind: "workspace-tool",
  visible: true,
  workspace: { binding: { projectId: "proj-1", runId: "run-1", sessionId: "chat-1" } },
};
const SETTINGS_CONTEXT = { kind: "settings-page" };
const WAIT_STEP_MS = 50;
const WAIT_TIMEOUT_MS = 10000;
const DRAFT = "draft.example/target";
const SAVED_PATH = "/usr/bin/google-chrome";
const EDITED_PATH = "/opt/custom/chrome";

async function waitUntil(check, label) {
  const deadline = Date.now() + WAIT_TIMEOUT_MS;
  while (Date.now() <= deadline) {
    if (await check()) return;
    await new Promise((resolve) => setTimeout(resolve, WAIT_STEP_MS));
  }
  throw new Error(`Timed out waiting for: ${label}`);
}

function createBackend() {
  return {
    sessions: [{ id: "bs-1", live: true, run_id: "run-1" }, { id: "bs-2", live: true, run_id: "run-other" }],
    pages: {
      "bs-1": [{ id: "p-1", title: "Alpha", url: "https://alpha.example/" }],
      "bs-2": [{ id: "p-2", title: "Beta", url: "https://beta.example/" }, { id: "p-3", title: "Gamma", url: "https://gamma.example/" }],
    },
    attached: [],
    chromePath: SAVED_PATH,
  };
}

function createRpcHandler(state) {
  return async (method, params) => {
    if (method === "host.browser.session.list") return state.sessions;
    if (method === "host.browser.page.list") return { pages: state.pages[params.browserSessionId], groups: [] };
    if (method === "host.browser.surface.attach") {
      state.attached.push(params.pageId);
      return { surfaceId: `surf-${params.pageId}`, stream: `s-${params.pageId}` };
    }
    if (method === "host.browser.surface.input" || method === "host.browser.surface.detach") return { ok: true };
    if (method === "xsec.browser.mcp.tabs") return { content: [{ type: "text", text: JSON.stringify({ result: {} }) }] };
    if (method === "host.browser.runtime.status") return { chromePath: state.chromePath };
    if (method === "host.config.set" && params.key === "browser.chromePath") { state.chromePath = params.value; return { ok: true }; }
    throw new Error(`Unexpected RPC method: ${method}`);
  };
}

const read = (evalPage) => evalPage(`(() => ({
  session: document.querySelector(".chip select")?.value,
  page: document.querySelector(".tab.active")?.dataset.pageId,
  follow: document.querySelector(".follow")?.getAttribute("aria-pressed"),
  address: document.querySelector(".nav input")?.value,
  editing: document.activeElement === document.querySelector(".nav input"),
}))()`);

const type = (evalPage, selector, value) => evalPage(`(() => {
  const input = document.querySelector(${JSON.stringify(selector)});
  input.focus();
  input.value = ${JSON.stringify(value)};
  input.dispatchEvent(new Event("input", { bubbles: true }));
})()`);

async function openOnSecondTab(state) {
  const harness = await openBrowserHarness({ context: WORKSPACE_CONTEXT, handleRpc: createRpcHandler(state) });
  await waitUntil(() => state.attached.includes("p-1"), "initial surface");
  await harness.evalPage(`(() => {
    const select = document.querySelector(".chip select");
    select.value = "bs-2";
    select.dispatchEvent(new Event("change", { bubbles: true }));
  })()`);
  await waitUntil(() => state.attached.includes("p-2"), "second session");
  await harness.evalPage(`document.querySelector('.tab[data-page-id="p-3"] .tab-open').click()`);
  await waitUntil(() => state.attached.includes("p-3"), "second tab");
  return harness;
}

async function recycle(harness, state) {
  state.attached = [];
  await harness.recycle();
  await waitUntil(() => state.attached.length > 0, "surface after recycle");
}

test("a recycled workspace keeps the chosen session, tab, follow switch and the address being edited", async () => {
  const state = createBackend();
  const harness = await openOnSecondTab(state);
  try {
    await type(harness.evalPage, ".nav input", DRAFT);
    await recycle(harness, state);
    assert.deepEqual(await read(harness.evalPage), { session: "bs-2", page: "p-3", follow: "false", address: DRAFT, editing: true });
    // 失焦后和没回收时一样：地址栏还原成页面地址，下一次回收不再带草稿。
    await harness.evalPage(`document.querySelector(".nav input").blur()`);
    await recycle(harness, state);
    assert.deepEqual(await read(harness.evalPage), { session: "bs-2", page: "p-3", follow: "false", address: "https://gamma.example/", editing: false });
  } finally {
    await harness.close();
  }
});

test("an address that may carry credentials is never handed to the host", async () => {
  const state = createBackend();
  const harness = await openOnSecondTab(state);
  try {
    await type(harness.evalPage, ".nav input", "https:admin:secret@internal.example/panel");
    const snapshot = await harness.evalPage("JSON.stringify([globalThis.__viewState, globalThis.__browserFrontend.serializeState()])");
    assert.doesNotMatch(snapshot, /secret/);
    await recycle(harness, state);
    assert.equal((await read(harness.evalPage)).address, "https://gamma.example/");
  } finally {
    await harness.close();
  }
});

test("the settings page shows the saved path, keeps an unsaved edit across recycle and saves it", async () => {
  const state = createBackend();
  const harness = await openBrowserHarness({ context: SETTINGS_CONTEXT, handleRpc: createRpcHandler(state) });
  const ready = () => harness.evalPage(`document.querySelector("#chrome-path")?.disabled === false`);
  const value = () => harness.evalPage(`document.querySelector("#chrome-path").value`);
  try {
    await waitUntil(ready, "settings loaded");
    assert.equal(await value(), SAVED_PATH);
    await type(harness.evalPage, "#chrome-path", EDITED_PATH);
    await harness.recycle();
    await waitUntil(ready, "settings after recycle");
    assert.equal(await value(), EDITED_PATH);
    assert.equal(state.chromePath, SAVED_PATH);
    await harness.evalPage(`document.querySelector(".settings button.primary").click()`);
    await waitUntil(() => harness.evalPage("globalThis.__viewState === undefined"), "draft cleared after save");
    assert.equal(state.chromePath, EDITED_PATH);
    assert.equal(await value(), EDITED_PATH);
    await type(harness.evalPage, "#chrome-path", "//server/share/chrome");
    await harness.evalPage(`document.querySelector(".settings button.primary").click()`);
    await waitUntil(() => harness.evalPage(`document.body.textContent.includes("不支持网络共享路径")`), "network share refused");
    assert.equal(state.chromePath, EDITED_PATH);
  } finally {
    await harness.close();
  }
});
