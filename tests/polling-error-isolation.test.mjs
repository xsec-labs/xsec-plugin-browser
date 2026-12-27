// Regression tests for xsec-plugin-browser#13: polling must not clear action errors.
import { test } from "node:test";
import assert from "node:assert/strict";
import { openBrowserHarness } from "./chrome-harness.mjs";

const WORKSPACE_CONTEXT = {
  kind: "workspace-tool",
  visible: true,
  workspace: { binding: { projectId: "proj-1", runId: "run-1", sessionId: "chat-1" } },
};
const WAIT_STEP_MS = 50;
const WAIT_TIMEOUT_MS = 6000;
const INVALID_URL = "ftp://blocked.example";
const EXPECTED_URL_ERROR = "只允许 HTTP 或 HTTPS 地址";
const RELOAD_ERROR = "页面刷新 RPC 失败";
const POLL_SYNC_ERROR = "后端轮询超时";

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function waitUntil(check, label) {
  const deadline = Date.now() + WAIT_TIMEOUT_MS;
  while (Date.now() <= deadline) {
    const value = await check();
    if (value) return value;
    await sleep(WAIT_STEP_MS);
  }
  throw new Error(`Timed out waiting for: ${label}`);
}

function mcpPacket(payload) {
  return { content: [{ type: "text", text: JSON.stringify(payload) }] };
}

function createBackendState() {
  return {
    sessions: [
      { id: "bs-1", live: true, run_id: "run-1" },
      { id: "bs-2", live: true, run_id: "run-1" },
    ],
    pagesBySession: {
      "bs-1": [
        { id: "p-1", title: "Alpha", url: "https://alpha.example" },
        { id: "p-2", title: "Beta", url: "https://beta.example" },
      ],
      "bs-2": [{ id: "p-3", title: "Gamma", url: "https://gamma.example" }],
    },
    pagesListCalls: 0,
    pagesListError: "",
    pagesListGate: null,
    reloadError: "",
    activePageBySession: { "bs-1": "p-1", "bs-2": "p-3" },
    attachedPageIds: [],
  };
}

function createRpcHandler(state) {
  return async (method, params) => {
    if (method === "host.browser.session.list") return state.sessions;
    if (method === "host.browser.page.list") return handlePagesList(state, params);
    if (method === "host.browser.surface.attach") {
      state.attachedPageIds.push(params.pageId || "");
      return { surfaceId: `surf-${params.pageId || params.browserSessionId}`, stream: `s-${params.pageId || params.browserSessionId}` };
    }
    if (method === "host.browser.surface.input" || method === "host.browser.surface.detach") return { ok: true };
    if (method === "xsec.browser.mcp.navigate") return mcpPacket({ result: { url: params.url } });
    if (method === "xsec.browser.mcp.evaluate") return handleEvaluate(state);
    if (method === "xsec.browser.mcp.tabs") return handleTabs(state, params);
    throw new Error(`Unexpected RPC method: ${method}`);
  };
}

async function handlePagesList(state, params) {
  state.pagesListCalls += 1;
  if (state.pagesListGate) {
    const gate = state.pagesListGate;
    state.pagesListGate = null;
    gate.entered();
    await gate.release;
  }
  if (state.pagesListError) throw new Error(state.pagesListError);
  const pages = state.pagesBySession[params.browserSessionId] || [];
  const current = state.activePageBySession[params.browserSessionId] || pages[0]?.id || "";
  return { pages, groups: [{ owner: "parent", current_page_id: current, updated_at: 1 }] };
}

function handleEvaluate(state) {
  if (state.reloadError) return mcpPacket({ error: { message: state.reloadError } });
  return mcpPacket({ result: true });
}

function handleTabs(state, params) {
  if (params.action === "select") {
    state.activePageBySession[params.browser_session_id] = params.page_id;
  }
  return mcpPacket({ result: { current_page_id: params.page_id } });
}

async function readNotice(evalPage) {
  return evalPage(`(() => {
    const notice = document.querySelector(".notice");
    if (!notice || notice.hidden) return null;
    return {
      title: notice.querySelector(".ntitle")?.textContent || "",
      button: notice.querySelector(".btn.fill")?.textContent || "",
    };
  })()`);
}

async function submitAddress(evalPage, value) {
  await evalPage(`(() => {
    const input = document.querySelector(".nav input");
    input.focus();
    input.value = ${JSON.stringify(value)};
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  })()`);
}

async function waitForInitialRender(harness, state) {
  await waitUntil(() => state.pagesListCalls >= 1, "initial pages.list poll");
  await waitUntil(
    () => harness.evalPage(`Boolean(document.querySelector('.tab[data-page-id="p-1"]')) && !document.querySelector('.nav input')?.disabled`),
    "initial tab and address bar ready",
  );
}

test("subsequent scheduled polls do not clear an action error and polling keeps running", async () => {
  const state = createBackendState();
  const harness = await openBrowserHarness({ context: WORKSPACE_CONTEXT, handleRpc: createRpcHandler(state) });
  try {
    await waitForInitialRender(harness, state);
    await submitAddress(harness.evalPage, INVALID_URL);
    const initial = await waitUntil(() => readNotice(harness.evalPage), "action error notice");
    assert.equal(initial.title, EXPECTED_URL_ERROR);
    assert.equal(initial.button, "关闭");

    const callsAtError = state.pagesListCalls;
    await waitUntil(() => state.pagesListCalls >= callsAtError + 2, "two subsequent periodic polls");

    const afterPoll = await readNotice(harness.evalPage);
    assert.deepEqual(afterPoll, { title: EXPECTED_URL_ERROR, button: "关闭" });
  } finally {
    await harness.close();
  }
});

test("an in-flight poll completing right after an action error does not clear the action error", async () => {
  const state = createBackendState();
  const harness = await openBrowserHarness({ context: WORKSPACE_CONTEXT, handleRpc: createRpcHandler(state) });
  try {
    await waitForInitialRender(harness, state);
    let resolveEntered;
    let resolveRelease;
    const entered = new Promise((resolve) => { resolveEntered = resolve; });
    const release = new Promise((resolve) => { resolveRelease = resolve; });
    state.pagesListGate = { entered: resolveEntered, release };

    await entered;
    await submitAddress(harness.evalPage, INVALID_URL);
    const beforeRelease = await waitUntil(() => readNotice(harness.evalPage), "action error while poll in flight");
    assert.equal(beforeRelease.title, EXPECTED_URL_ERROR);

    const callsBeforeRelease = state.pagesListCalls;
    resolveRelease();
    await waitUntil(() => state.pagesListCalls > callsBeforeRelease, "in-flight poll finished and next scheduled");

    const afterRelease = await readNotice(harness.evalPage);
    assert.equal(afterRelease?.title, EXPECTED_URL_ERROR);
  } finally {
    await harness.close();
  }
});

test("action error clears on input change, next action success, page switch, session switch and dismiss", async () => {
  const state = createBackendState();
  const harness = await openBrowserHarness({ context: WORKSPACE_CONTEXT, handleRpc: createRpcHandler(state) });
  try {
    await waitForInitialRender(harness, state);

    // 1. Input change clears action error.
    await submitAddress(harness.evalPage, INVALID_URL);
    await waitUntil(() => readNotice(harness.evalPage), "error before input change");
    await harness.evalPage(`(() => {
      const input = document.querySelector(".nav input");
      input.value = "https://alpha.example/next";
      input.dispatchEvent(new Event("input", { bubbles: true }));
    })()`);
    assert.equal(await readNotice(harness.evalPage), null);

    // 2. Subsequent successful action clears action error.
    state.reloadError = RELOAD_ERROR;
    await harness.evalPage(`document.querySelector('button[aria-label="浏览器前进"]').click()`);
    const reloadErr = await waitUntil(() => readNotice(harness.evalPage), "forward action error");
    assert.equal(reloadErr.title, RELOAD_ERROR);
    state.reloadError = "";
    await harness.evalPage(`document.querySelector('button[aria-label="浏览器前进"]').click()`);
    await waitUntil(async () => (await readNotice(harness.evalPage)) === null, "cleared by forward success");

    // 3. Switching page clears action error and attaches surface with the selected pageId.
    await submitAddress(harness.evalPage, INVALID_URL);
    await waitUntil(() => readNotice(harness.evalPage), "error before page switch");
    await harness.evalPage(`document.querySelector('.tab[data-page-id="p-2"] .tab-open').click()`);
    await waitUntil(async () => (await readNotice(harness.evalPage)) === null, "cleared by page switch");
    await waitUntil(() => state.attachedPageIds.includes("p-2"), "surface attached with pageId p-2");

    // 4. Switching session clears action error.
    await submitAddress(harness.evalPage, INVALID_URL);
    await waitUntil(() => readNotice(harness.evalPage), "error before session switch");
    await harness.evalPage(`(() => {
      const select = document.querySelector(".chip select");
      select.value = "bs-2";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    })()`);
    await waitUntil(async () => (await readNotice(harness.evalPage)) === null, "cleared by session switch");

    // 5. Explicit dismiss button clears action error.
    await submitAddress(harness.evalPage, INVALID_URL);
    await waitUntil(() => readNotice(harness.evalPage), "error before dismiss");
    await harness.evalPage(`document.querySelector(".notice .btn.fill").click()`);
    assert.equal(await readNotice(harness.evalPage), null);
  } finally {
    await harness.close();
  }
});

test("polling error clears on retry success while preserving an active action error", async () => {
  const state = createBackendState();
  const harness = await openBrowserHarness({ context: WORKSPACE_CONTEXT, handleRpc: createRpcHandler(state) });
  try {
    await waitForInitialRender(harness, state);
    await submitAddress(harness.evalPage, INVALID_URL);
    await waitUntil(async () => (await readNotice(harness.evalPage))?.title === EXPECTED_URL_ERROR, "action error");

    state.pagesListError = POLL_SYNC_ERROR;
    const pollNotice = await waitUntil(async () => {
      const current = await readNotice(harness.evalPage);
      return current?.title === POLL_SYNC_ERROR ? current : null;
    }, "poll error notice");
    assert.equal(pollNotice.button, "重试");

    state.pagesListError = "";
    await harness.evalPage(`document.querySelector(".notice .btn.fill").click()`);
    const restored = await waitUntil(async () => {
      const current = await readNotice(harness.evalPage);
      return current?.title === EXPECTED_URL_ERROR ? current : null;
    }, "action error preserved after poll recovery");
    assert.equal(restored.button, "关闭");
  } finally {
    await harness.close();
  }
});
