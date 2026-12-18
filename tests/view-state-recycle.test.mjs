// View-state snapshot & WebView recycle tests for com.xsec.workspace.browser (xSecDesktop#1339).
import { test } from "node:test";
import assert from "node:assert/strict";
import { openBrowserHarness } from "./chrome-harness.mjs";
import {
  parseSettingsViewState,
  parseWorkspaceViewState,
  sanitizeAddressDraft,
} from "../com.xsec.desktop/frontend/index.js";

const WORKSPACE_CONTEXT = {
  kind: "workspace-tool",
  visible: true,
  workspace: { binding: { projectId: "proj-1", runId: "run-1", sessionId: "chat-1" } },
};
const SETTINGS_CONTEXT = { kind: "settings-page" };
const WORKSPACE_KEY = "proj-1:run-1:chat-1";
const WAIT_STEP_MS = 50;
const WAIT_TIMEOUT_MS = 6000;
const OVERSIZE_LENGTH = 5000;
const DRAFT_URL = "https://draft.example/target";
const CREDENTIAL_URL = "https://admin:secret@internal.example/panel";
const INITIAL_CHROME_PATH = "/usr/bin/google-chrome";
const EDITED_CHROME_PATH = "/opt/custom/chrome";

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const mcpPacket = (payload) => ({ content: [{ type: "text", text: JSON.stringify(payload) }] });

async function waitUntil(check, label) {
  const deadline = Date.now() + WAIT_TIMEOUT_MS;
  while (Date.now() <= deadline) {
    const value = await check();
    if (value) return value;
    await sleep(WAIT_STEP_MS);
  }
  throw new Error(`Timed out waiting for: ${label}`);
}

function createRecycleBackend() {
  return {
    sessions: [
      { id: "bs-1", live: true, run_id: "run-1" },
      { id: "bs-2", live: true, run_id: "run-other" },
    ],
    pagesBySession: {
      "bs-1": [{ id: "p-1", title: "Alpha", url: "https://alpha.example/" }],
      "bs-2": [
        { id: "p-2a", title: "Beta A", url: "https://beta-a.example/" },
        { id: "p-2b", title: "Beta B", url: "https://beta-b.example/" },
      ],
    },
    parentPageBySession: { "bs-1": "p-1", "bs-2": "p-2a" },
    chromePath: INITIAL_CHROME_PATH,
    surfaceOpens: [],
    navigations: [],
  };
}

function createRpcHandler(state) {
  return async (method, params) => {
    if (method === "xsec.browser.sessions.list") return state.sessions;
    if (method === "xsec.browser.pages.list") {
      const pages = state.pagesBySession[params.browserSessionId] || [];
      const parent = state.parentPageBySession[params.browserSessionId] || pages[0]?.id || "";
      return { pages, groups: parent ? [{ owner: "parent", current_page_id: parent, updated_at: 1 }] : [] };
    }
    if (method === "xsec.browser.surface.open") {
      state.surfaceOpens.push({ sessionId: params.browserSessionId, pageId: params.pageId });
      return { surfaceId: `surf-${params.browserSessionId}-${params.pageId}`, stream: `s-${params.pageId}` };
    }
    if (method === "xsec.browser.surface.ready" || method === "xsec.browser.surface.close") return { ok: true };
    if (method === "xsec.browser.presentation.set") return { focus: Boolean(params.focus) };
    if (method === "xsec.browser.mcp.tabs") return mcpPacket({ result: { current_page_id: params.page_id } });
    if (method === "xsec.browser.mcp.navigate") {
      state.navigations.push({ sessionId: params.browser_session_id, pageId: params.page_id, url: params.url });
      const target = (state.pagesBySession[params.browser_session_id] || []).find((item) => item.id === params.page_id);
      if (target) target.url = params.url;
      return mcpPacket({ result: { url: params.url } });
    }
    if (method === "xsec.browser.settings.get") return { chromePath: state.chromePath };
    if (method === "xsec.browser.settings.set") { state.chromePath = params.chromePath; return { chromePath: state.chromePath }; }
    throw new Error(`Unexpected RPC method: ${method}`);
  };
}

const selectSessionInDom = (evalPage, id) => evalPage(`(() => {
  const select = document.querySelector(".chip select");
  select.value = ${JSON.stringify(id)};
  select.dispatchEvent(new Event("change", { bubbles: true }));
})()`);

const typeAddressInDom = (evalPage, value, blur = false) => evalPage(`(() => {
  const input = document.querySelector(".nav input");
  input.focus();
  input.value = ${JSON.stringify(value)};
  input.dispatchEvent(new Event("input", { bubbles: true }));
  ${blur ? "input.blur();" : ""}
})()`);

const readWorkspaceDom = (evalPage) => evalPage(`(() => ({
  sessionId: document.querySelector(".chip select")?.value || "",
  activePageId: document.querySelector(".tab.active")?.dataset.pageId || "",
  followPressed: document.querySelector(".follow")?.getAttribute("aria-pressed") || "",
  address: document.querySelector(".nav input")?.value || "",
  noticeHidden: Boolean(document.querySelector(".notice")?.hidden),
}))()`);

test("sanitizeAddressDraft keeps normal URLs and strips embedded credentials or oversize text", () => {
  assert.equal(sanitizeAddressDraft(DRAFT_URL), DRAFT_URL);
  assert.equal(sanitizeAddressDraft(CREDENTIAL_URL), "");
  assert.equal(sanitizeAddressDraft("http://user:pw@127.0.0.1:8080/a"), "");
  assert.equal(sanitizeAddressDraft("https://example.com/" + "a".repeat(OVERSIZE_LENGTH)), "");
  assert.equal(sanitizeAddressDraft(null), "");
});

test("parseWorkspaceViewState enforces schema, workspace isolation, and draft invariants", () => {
  const valid = parseWorkspaceViewState({
    version: 1, kind: "workspace", workspaceKey: WORKSPACE_KEY,
    sessionId: "bs-2", userSelected: true, pageId: "p-2b", follow: false, addressDraft: DRAFT_URL,
  }, WORKSPACE_KEY);
  assert.deepEqual(valid, {
    sessionId: "bs-2", userSelected: true, pageId: "p-2b", follow: false, addressDraft: DRAFT_URL,
  });
  assert.equal(parseWorkspaceViewState({ kind: "workspace", workspaceKey: "other:key" }, WORKSPACE_KEY), null);
  assert.equal(parseWorkspaceViewState({ kind: "settings" }, WORKSPACE_KEY), null);
  assert.deepEqual(
    parseWorkspaceViewState({ kind: "workspace", workspaceKey: WORKSPACE_KEY, sessionId: "", userSelected: true, pageId: null, addressDraft: DRAFT_URL }, WORKSPACE_KEY),
    { sessionId: null, userSelected: false, pageId: null, follow: true, addressDraft: "" },
  );
});

test("parseSettingsViewState validates chromePath drafts and rejects malformed snapshots", () => {
  assert.deepEqual(
    parseSettingsViewState({ version: 1, kind: "settings", draftFields: { chromePath: EDITED_CHROME_PATH } }),
    { chromePath: EDITED_CHROME_PATH },
  );
  assert.equal(parseSettingsViewState({ kind: "workspace", draftFields: { chromePath: EDITED_CHROME_PATH } }), null);
  assert.equal(parseSettingsViewState({ kind: "settings", draftFields: { chromePath: 123 } }), null);
  assert.equal(parseSettingsViewState({ kind: "settings", draftFields: { chromePath: "x".repeat(OVERSIZE_LENGTH) } }), null);
});

test("workspace recycles in headless Chrome and restores session, tab, follow, addressDraft, and live surface", async () => {
  const state = createRecycleBackend();
  const harness = await openBrowserHarness({ context: WORKSPACE_CONTEXT, handleRpc: createRpcHandler(state) });
  try {
    await waitUntil(() => state.surfaceOpens.some((item) => item.sessionId === "bs-1"), "initial bs-1 surface");
    await selectSessionInDom(harness.evalPage, "bs-2");
    await waitUntil(() => state.surfaceOpens.some((item) => item.sessionId === "bs-2" && item.pageId === "p-2a"), "bs-2 loaded");
    await harness.evalPage(`document.querySelector('.tab[data-page-id="p-2b"] .tab-open').click()`);
    await waitUntil(() => state.surfaceOpens.some((item) => item.sessionId === "bs-2" && item.pageId === "p-2b"), "p-2b selected");

    await typeAddressInDom(harness.evalPage, DRAFT_URL, true);
    await harness.evalPage("globalThis.__flushStatePushes()");
    const before = harness.readHostState();
    assert.equal(before.dirty, true);
    assert.deepEqual(
      { s: before.value.sessionId, u: before.value.userSelected, p: before.value.pageId, f: before.value.follow, d: before.value.addressDraft },
      { s: "bs-2", u: true, p: "p-2b", f: false, d: DRAFT_URL },
    );

    const opensBefore = state.surfaceOpens.length;
    await harness.recycle();
    await waitUntil(() => state.surfaceOpens.slice(opensBefore).some((i) => i.sessionId === "bs-2" && i.pageId === "p-2b"), "surface reopened");
    assert.deepEqual(await readWorkspaceDom(harness.evalPage), {
      sessionId: "bs-2", activePageId: "p-2b", followPressed: "false", address: DRAFT_URL, noticeHidden: true,
    });

    await harness.evalPage(`document.querySelector(".nav input").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }))`);
    await waitUntil(() => state.navigations.length === 1, "navigate from restored draft");
    assert.equal(state.navigations[0].url, DRAFT_URL);
    await harness.evalPage("globalThis.__flushStatePushes()");
    assert.equal(harness.readHostState().dirty, false);
    assert.equal(harness.readHostState().value.addressDraft, "");
  } finally {
    await harness.close();
  }
});

test("workspace strips credential URLs from state and falls back when restored page or session is gone", async () => {
  const state = createRecycleBackend();
  const harness = await openBrowserHarness({ context: WORKSPACE_CONTEXT, handleRpc: createRpcHandler(state) });
  try {
    await waitUntil(() => state.surfaceOpens.some((item) => item.sessionId === "bs-1"), "initial surface");
    await typeAddressInDom(harness.evalPage, CREDENTIAL_URL);
    await harness.evalPage("globalThis.__flushStatePushes()");
    assert.equal(harness.readHostState().value.addressDraft, "");
    assert.equal(harness.readHostState().dirty, false);

    await selectSessionInDom(harness.evalPage, "bs-2");
    await waitUntil(() => state.surfaceOpens.some((item) => item.sessionId === "bs-2"), "switched to bs-2");
    await harness.evalPage(`document.querySelector('.tab[data-page-id="p-2b"] .tab-open').click()`);
    await waitUntil(() => state.surfaceOpens.some((item) => item.pageId === "p-2b"), "switched to p-2b");
    await typeAddressInDom(harness.evalPage, DRAFT_URL);

    state.pagesBySession["bs-2"] = [{ id: "p-2a", title: "Beta A", url: "https://beta-a.example/" }];
    const opensBeforePage = state.surfaceOpens.length;
    await harness.recycle();
    await waitUntil(() => state.surfaceOpens.slice(opensBeforePage).some((i) => i.sessionId === "bs-2" && i.pageId === "p-2a"), "p-2a fallback");
    const afterPage = await readWorkspaceDom(harness.evalPage);
    assert.equal(afterPage.activePageId, "p-2a");
    assert.equal(afterPage.address, "https://beta-a.example/");
    assert.equal(afterPage.noticeHidden, true);

    state.sessions = [{ id: "bs-1", live: true, run_id: "run-1" }];
    const opensBeforeSession = state.surfaceOpens.length;
    await harness.recycle();
    await waitUntil(() => state.surfaceOpens.slice(opensBeforeSession).some((i) => i.sessionId === "bs-1" && i.pageId === "p-1"), "bs-1 fallback");
    const afterSession = await readWorkspaceDom(harness.evalPage);
    assert.equal(afterSession.sessionId, "bs-1");
    assert.equal(afterSession.activePageId, "p-1");
    assert.equal(afterSession.noticeHidden, true);
  } finally {
    await harness.close();
  }
});

test("settings page restores unsaved chromePath draft across recycle and clears state after save", async () => {
  const state = createRecycleBackend();
  const harness = await openBrowserHarness({ context: SETTINGS_CONTEXT, handleRpc: createRpcHandler(state) });
  try {
    await waitUntil(async () => (await harness.evalPage(`document.querySelector("#chrome-path")?.value`)) === INITIAL_CHROME_PATH, "settings loaded");
    await harness.evalPage(`(() => {
      const input = document.querySelector("#chrome-path");
      input.value = ${JSON.stringify(EDITED_CHROME_PATH)};
      input.dispatchEvent(new Event("input", { bubbles: true }));
    })()`);
    await harness.evalPage("globalThis.__flushStatePushes()");
    assert.equal(harness.readHostState().dirty, true);
    assert.deepEqual(harness.readHostState().value.draftFields, { chromePath: EDITED_CHROME_PATH });

    await harness.recycle();
    await waitUntil(async () => harness.evalPage(`document.querySelector("#chrome-path")?.disabled === false`), "settings ready after recycle");
    assert.equal(await harness.evalPage(`document.querySelector("#chrome-path").value`), EDITED_CHROME_PATH);
    assert.equal(harness.readHostState().dirty, true);

    await harness.evalPage(`document.querySelector(".settings button.primary").click()`);
    await waitUntil(() => state.chromePath === EDITED_CHROME_PATH, "settings saved");
    await harness.evalPage("globalThis.__flushStatePushes()");
    assert.equal(harness.readHostState().dirty, false);
    assert.equal(harness.readHostState().value, undefined);

    await harness.recycle();
    await waitUntil(async () => harness.evalPage(`document.querySelector("#chrome-path")?.disabled === false`), "settings ready after second recycle");
    assert.equal(await harness.evalPage(`document.querySelector("#chrome-path").value`), EDITED_CHROME_PATH);
    assert.equal(harness.readHostState().value, undefined);
  } finally {
    await harness.close();
  }
});

test("workspace stays functional on older hosts that omit getState and setState", async () => {
  const state = createRecycleBackend();
  const harness = await openBrowserHarness({
    context: WORKSPACE_CONTEXT,
    handleRpc: createRpcHandler(state),
    enableStateApi: false,
  });
  try {
    await waitUntil(() => state.surfaceOpens.some((item) => item.sessionId === "bs-1" && item.pageId === "p-1"), "legacy host surface");
    assert.equal((await readWorkspaceDom(harness.evalPage)).noticeHidden, true);
  } finally {
    await harness.close();
  }
});
