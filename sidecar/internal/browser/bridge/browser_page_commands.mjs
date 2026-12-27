import { readFile } from 'node:fs/promises';
import { createHash } from 'node:crypto';
import { locator as strictLocator, fillForm, drag, verifyValue, verifyList, armDialog, dialogStatus } from './browser_actions.mjs';
import { evaluatePage } from './browser_evaluate.mjs';
const MAX_SCREENSHOT_PIXELS = 40000000;
const MAX_SCREENSHOT_BYTES = 16 * 1024 * 1024;
const POPUP_DISCOVERY_TIMEOUT_MS = 250;
const DEFAULT_WAIT_TIMEOUT_MS = 10000;
export async function browser_get_config({ args, env, method }) {
    const { endpoint } = env;
    return { browser_contract_version: 3, endpoint, pages: env.pages.length };
}
export async function browser_close({ args, env, method }) {
    const { context, activeGroupId, groupCurrent, page } = env;
    await page().close();
    env.pages = context.pages();
    if (activeGroupId)
        groupCurrent.delete(activeGroupId);
    // 带组时为组新开一个页面，不借用 pages[0]（可能属于别的组）。
    env.current = activeGroupId ? await env.openPageForGroup() : (env.pages[0] ?? null);
    return { closed: true };
}
export async function browser_navigate({ args, env, method }) {
    const { actionTimeout, captureConsoleForPage, page } = env;
    const waitUntil = args.wait_until ?? "domcontentloaded";
    const allowedWaitUntil = new Set(["commit", "domcontentloaded", "load", "networkidle"]);
    if (!allowedWaitUntil.has(waitUntil))
        throw new Error("wait_until must be commit, domcontentloaded, load, or networkidle");
    const response = await page().goto(args.url, { waitUntil, timeout: actionTimeout(args, 15000) });
    await captureConsoleForPage.install(page());
    return {
        url: page().url(),
        status: response?.status() ?? null,
        navigation_completed: true,
        wait_until: waitUntil,
    };
}
export async function browser_navigate_back({ args, env, method }) {
    const { actionTimeout, captureConsoleForPage, page } = env;
    const response = await page().goBack({ waitUntil: "commit", timeout: actionTimeout(args) });
    await captureConsoleForPage.install(page());
    return { url: page().url(), status: response?.status() ?? null };
}
export async function browser_snapshot({ args, env, method }) {
    const { page, snapshot } = env;
    return { url: page().url(), title: await page().title(), snapshot: await snapshot(args) };
}
export async function browser_take_screenshot({ args, env, method }) {
    const { page, actionTimeout } = env;
    const screenshotScale = args.scale ?? "css";
    const dimensions = await page().evaluate(({ fullPage, screenshotScale }) => {
        const root = document.documentElement;
        const body = document.body;
        const width = fullPage
            ? Math.max(root?.scrollWidth ?? 0, body?.scrollWidth ?? 0, innerWidth)
            : innerWidth;
        const height = fullPage
            ? Math.max(root?.scrollHeight ?? 0, body?.scrollHeight ?? 0, innerHeight)
            : innerHeight;
        const scaleFactor = screenshotScale === "device" ? Math.max(1, devicePixelRatio || 1) : 1;
        return { width, height, scaleFactor };
    }, { fullPage: !!args.full_page, screenshotScale });
    const pixels = Math.ceil(Math.max(0, dimensions.width)
        * Math.max(0, dimensions.height)
        * dimensions.scaleFactor
        * dimensions.scaleFactor);
    if (!Number.isSafeInteger(pixels) || pixels > MAX_SCREENSHOT_PIXELS) {
        throw new Error(`screenshot exceeds ${MAX_SCREENSHOT_PIXELS} rendered pixels`);
    }
    const image = await page().screenshot({ fullPage: !!args.full_page, type: "png", scale: screenshotScale, timeout: actionTimeout(args) });
    if (image.length > MAX_SCREENSHOT_BYTES) {
        throw new Error(`screenshot exceeds ${MAX_SCREENSHOT_BYTES} encoded bytes`);
    }
    const includeData = args.include_data ?? false;
    return {
        size_bytes: image.length,
        sha256: createHash("sha256").update(image).digest("hex"),
        screenshot_b64: includeData ? image.toString("base64") : undefined,
    };
}
export async function browser_click({ args, env, method }) {
    const { context, actionTimeout, locatorArg, waitForOptionalPopup, bypassServiceWorkerForPage, captureConsoleForPage, stablePageId, rememberCurrentForActiveGroup, wire } = env;
    const loc = await locatorArg(args);
    const before = new Set(context.pages());
    const popup = args.follow_new_tab
        ? waitForOptionalPopup(Math.min(actionTimeout(args), POPUP_DISCOVERY_TIMEOUT_MS))
        : null;
    await loc.click({ button: args.button ?? "left", clickCount: args.double_click ? 2 : 1, modifiers: args.modifiers, timeout: actionTimeout(args) });
    if (popup)
        await popup;
    env.pages = context.pages();
    const newTabs = env.pages.filter((tab) => !before.has(tab));
    await Promise.all(newTabs.flatMap((tab) => [bypassServiceWorkerForPage(tab), captureConsoleForPage(tab)]));
    const newTabIndexes = env.pages.flatMap((tab, index) => before.has(tab) ? [] : [index]);
    if (args.follow_new_tab && newTabIndexes.length > 0) {
        env.current = env.pages[newTabIndexes.at(-1)];
        rememberCurrentForActiveGroup();
    }
    wire(env.current);
    const tabs = await Promise.all(env.pages.map(async (tab, index) => ({
        index,
        page_id: await stablePageId(tab),
        url: tab.url(),
    })));
    return {
        clicked: true,
        current: env.pages.indexOf(env.current),
        tabs,
        new_tab_indexes: newTabIndexes,
    };
}
export async function browser_hover({ args, env, method }) {
    const { actionTimeout, locatorArg } = env;
    await (await locatorArg(args)).hover({ timeout: actionTimeout(args) });
    return { hovered: true };
}
export async function browser_drag({ args, env, method }) {
    const { actionTimeout, page } = env;
    return drag(page(), args, actionTimeout(args));
}
export async function browser_type({ args, env, method }) {
    const { actionTimeout, locatorArg } = env;
    const loc = await locatorArg(args);
    const timeout = actionTimeout(args);
    if (args.slowly)
        await loc.pressSequentially(args.text ?? "", { timeout });
    else
        await loc.fill(args.text ?? "", { timeout });
    if (args.submit)
        await loc.press("Enter", { timeout });
    return { typed: true };
}
export async function browser_fill_form({ args, env, method }) {
    const { actionTimeout, page } = env;
    return fillForm(page(), args, actionTimeout(args));
}
export async function browser_select_option({ args, env, method }) {
    const { actionTimeout, locatorArg } = env;
    return await (await locatorArg(args)).selectOption(args.values, { timeout: actionTimeout(args) });
}
export async function browser_press_key({ args, env, method }) {
    const { page } = env;
    await page().keyboard.press(args.key);
    return { pressed: true, key: args.key };
}
export async function browser_handle_dialog({ args, env, method }) {
    const { actionTimeout, page, stablePageId } = env;
    return armDialog(page(), args, {pageId:await stablePageId(page()), timeout:actionTimeout(args)});
}
export async function browser_dialog_status({ args, env, method }) {
    return dialogStatus(args.dialog_action_id);
}
export async function browser_resize({ args, env, method }) {
    const { page } = env;
    await page().setViewportSize({ width: args.width, height: args.height });
    return { resized: true, width: args.width, height: args.height };
}
export async function browser_wait_for({ args, env, method }) {
    const { actionTimeout, page } = env;
    const duration = args.time === undefined ? 0 : Math.ceil(args.time * 1000);
    const timeout = actionTimeout(args, Math.max(DEFAULT_WAIT_TIMEOUT_MS, duration));
    const deadline = Date.now() + timeout;
    const remaining = () => {
        const remaining = deadline - Date.now();
        if (remaining <= 0)
            throw new Error(`${method} action timed out after ${timeout} ms`);
        return remaining;
    };
    if (args.time !== undefined) {
        if (duration > timeout)
            throw new Error(`${method} time exceeds timeout`);
        await page().waitForTimeout(duration);
    }
    if (args.locator)
        await strictLocator(page(), args.locator).waitFor({ state: args.state ?? "visible", timeout: remaining() });
    if (args.text)
        await page().getByText(args.text).waitFor({ state: "visible", timeout: remaining() });
    if (args.text_gone)
        await page().getByText(args.text_gone).waitFor({ state: "hidden", timeout: remaining() });
    return { waited: true };
}
export async function browser_evaluate({ args, env, method }) {
    const { context, actionTimeout, page, captureConsoleForPage } = env;
    const target = page();
    const execution = await captureConsoleForPage.install(target);
    return evaluatePage(context, target, {args, timeout:actionTimeout(args), execution});
}
export async function browser_file_upload({ args, env, method }) {
    const { actionTimeout, page } = env;
    if (!Array.isArray(args._xsec_upload_files))
        throw new Error("host-managed upload references required");
    if (args.files !== undefined)
        throw new Error("raw upload payload crossed the Host boundary");
    const input = strictLocator(page(), args.locator);
    const capacity = await input.evaluate(element => {
        if (!(element instanceof HTMLInputElement) || element.type !== "file")
            throw new Error("upload locator must select a file input");
        return element.multiple;
    }, undefined, { timeout: actionTimeout(args) });
    if (!capacity && args._xsec_upload_files.length > 1)
        throw new Error("file input does not accept multiple files");
    const files = [];
    for (const file of args._xsec_upload_files)
        files.push({ name: file.name, mimeType: file.mime_type ?? "application/octet-stream", buffer: await readFile(file.path) });
    await input.setInputFiles(files, { timeout: actionTimeout(args) });
    return { selected: true, files: args._xsec_upload_files.map(({ name, size_bytes, sha256 }) => ({ name, size_bytes, sha256 })) };
}
export async function browser_console_messages({ args, env, method }) {
    const { consoleMessages, captureConsoleForPage, context } = env;
    await Promise.all(context.pages().map(target => captureConsoleForPage.drain(target)));
    return consoleMessages.filter(entry => !args.level || args.level === "all" || entry.type === args.level);
}
export async function browser_network_requests({ args, env, method }) {
    const { networkCapture } = env;
    const limit = Math.min(500, Math.max(1, Number(args.limit ?? 100)));
    const includeHeaders = args.include_headers ?? true;
    const headerTimeoutMs = networkCapture.clampTimeout(args.header_timeout_ms);
    const filtered = networkCapture.entries
        .map(entry => ({ entry, index: entry.index }))
        .filter(({ entry }) => !args.filter || new RegExp(args.filter).test(entry.url))
        .slice(-limit);
    await networkCapture.waitForHeaders(filtered.map(({ entry }) => entry), headerTimeoutMs);
    return filtered.map(({ entry, index }) => ({
        index,
        url: entry.url,
        method: entry.method,
        resourceType: entry.resourceType,
        status: entry.status,
        headers_pending: entry.pendingHeaderTasks > 0,
        ...(includeHeaders ? {
            requestHeaders: entry.requestHeaders,
            responseHeaders: entry.responseHeaders,
        } : {}),
    }));
}
