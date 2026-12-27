import { createHash } from 'node:crypto';
import { locator as strictLocator, verifyValue, verifyList } from './browser_actions.mjs';
import { storageV2, importStorageState } from './browser_storage.mjs';
import { encodeCapturedBody } from './browser_network.mjs';
const MAX_PDF_BYTES = 16 * 1024 * 1024;
export async function browser_network_request({ args, env, method }) {
    const { networkCapture } = env;
    const entry = networkCapture.entries.find(item => item.index === args.index);
    if (!entry)
        throw new Error("not_found: network request");
    const timeoutMs = networkCapture.clampTimeout(args.header_timeout_ms);
    const includeBody = args.include_body ?? true;
    const maxBodyBytes = networkCapture.clampMaxBodyBytes(args.max_body_bytes);
    await networkCapture.waitForHeaders([entry], timeoutMs);
    if (includeBody)
        await networkCapture.waitForBodies([entry], timeoutMs);
    const part = args.part ?? "all";
    const result = {
        index: args.index,
        url: entry.url,
        headers_pending: entry.pendingHeaderTasks > 0,
        ...(includeBody ? { body_pending: entry.pendingBodyTasks > 0 } : {}),
    };
    if (part !== "response") {
        result.request = {
            method: entry.method,
            resource_type: entry.resourceType,
            headers: entry.requestHeaders,
            ...(includeBody ? encodeCapturedBody(entry.requestBody, entry.requestBodyUnavailable, entry.requestHeaders, maxBodyBytes) : {}),
        };
    }
    if (part !== "request") {
        result.response = {
            status: entry.status,
            headers: entry.responseHeaders,
            ...(includeBody ? encodeCapturedBody(entry.responseBody, entry.responseBodyUnavailable, entry.responseHeaders, maxBodyBytes) : {}),
        };
    }
    return result;
}
export async function browser_tabs({ args, env, method }) {
    const { context, activeGroupId, groupCurrent, actionTimeout, stablePageId, bypassServiceWorkerForPage, rememberCurrentForActiveGroup, wire, pageByStableId, enableProxyAuthForPage } = env;
    if (args.action === "new") {
        env.current = await context.newPage();
        await bypassServiceWorkerForPage(env.current);
        await enableProxyAuthForPage(env.current);
        wire(env.current);
        rememberCurrentForActiveGroup();
        if (args.url)
            await env.current.goto(args.url, { timeout: actionTimeout(args) });
    }
    else if (args.action === "select") {
        env.current = await pageByStableId(args.page_id);
        if (!env.current)
            throw new Error("browser tab not found");
        rememberCurrentForActiveGroup();
    }
    else if (args.action === "close") {
        const closing = await pageByStableId(args.page_id);
        if (!closing)
            throw new Error("browser tab not found");
        await closing.close();
        for (const [groupId, groupPage] of groupCurrent) {
            if (groupPage === closing)
                groupCurrent.delete(groupId);
        }
    }
    env.pages = context.pages();
    if (!env.pages.includes(env.current)) {
        // 带组时不借用 pages[0]：组自己的页面还在就用它，否则为组新开一个页面。
        const own = activeGroupId ? groupCurrent.get(activeGroupId) : null;
        if (activeGroupId) {
            env.current = own && env.pages.includes(own) ? own : await env.openPageForGroup();
        } else {
            env.current = env.pages[0] ?? null;
        }
        rememberCurrentForActiveGroup();
    }
    const tabs = [];
    for (let index = 0; index < env.pages.length; index += 1) {
        tabs.push({ index, page_id: await stablePageId(env.pages[index]), url: env.pages[index].url() });
    }
    return { tabs, current: env.pages.indexOf(env.current), current_page_id: await stablePageId(env.current) };
}
export async function browser_cookie_set({ args, env, method }) {
    const { context, page } = env;
    return await storageV2(context, page(), {area:"cookie", action:method.replace("browser_cookie_", ""), args});
}
export async function browser_localstorage_list({ args, env, method }) {
    const { context, page } = env;
    return await storageV2(context, page(), {area:"localstorage", action:method.replace("browser_localstorage_", ""), args});
}
export async function browser_sessionstorage_list({ args, env, method }) {
    const { context, page } = env;
    return await storageV2(context, page(), {area:"sessionstorage", action:method.replace("browser_sessionstorage_", ""), args});
}
export async function browser_storage_state({ args, env, method }) {
    const { context } = env;
    return await context.storageState();
}
export async function browser_storage_state_import({ args, env, method }) {
    const { context, page } = env;
    const result = await importStorageState(context, page(), args);
    env.pages = context.pages();
    return result;
}
export async function browser_mouse_click_xy({ args, env, method }) {
    const { page } = env;
    const button = args.button ?? "left";
    await page().mouse.click(args.x, args.y, { button });
    return { clicked: true, x: args.x, y: args.y, button };
}
export async function browser_mouse_move_xy({ args, env, method }) {
    const { page } = env;
    await page().mouse.move(args.x, args.y);
    return { moved: true, x: args.x, y: args.y };
}
export async function browser_mouse_down({ args, env, method }) {
    const { page } = env;
    await page().mouse.down();
    return { pressed: true };
}
export async function browser_mouse_up({ args, env, method }) {
    const { page } = env;
    await page().mouse.up();
    return { released: true };
}
export async function browser_mouse_wheel({ args, env, method }) {
    const { page } = env;
    const hasX = args.x !== undefined;
    const hasY = args.y !== undefined;
    if (hasX !== hasY)
        throw new Error("x and y must be supplied together");
    const position = hasX
        ? { x: args.x, y: args.y }
        : await page().evaluate(() => ({ x: Math.floor(innerWidth / 2), y: Math.floor(innerHeight / 2) }));
    await page().mouse.move(position.x, position.y);
    const deltaX = args.delta_x ?? 0;
    const deltaY = args.delta_y ?? 0;
    await page().mouse.wheel(deltaX, deltaY);
    return { scrolled: true, delta_x: deltaX, delta_y: deltaY, ...position };
}
export async function browser_pdf_save({ args, env, method }) {
    const { page } = env;
    // Never accept a host path from MCP. PDF bytes stay in the bridge response
    // and may be persisted only through xSec's managed evidence store.
    const pdf = await page().pdf({
        format: args.format ?? "A4",
        printBackground: args.print_background ?? true,
        landscape: args.landscape ?? false,
        margin: args.margin,
    });
    if (pdf.length > MAX_PDF_BYTES) {
        throw new Error(`PDF exceeds ${MAX_PDF_BYTES} encoded bytes`);
    }
    const includeData = args.include_data ?? false;
    return {
        size_bytes: pdf.length,
        sha256: createHash("sha256").update(pdf).digest("hex"),
        pdf_b64: includeData ? pdf.toString("base64") : undefined,
    };
}
export async function browser_generate_locator({ args, env, method }) {
    return { locator: args.locator };
}
export async function browser_verify_element_visible({ args, env, method }) {
    const { page } = env;
    return { ok: await strictLocator(page(), args.locator).isVisible() };
}
export async function browser_verify_text_visible({ args, env, method }) {
    const { page } = env;
    return { ok: await page().getByText(args.text, { exact: true }).isVisible() };
}
export async function browser_verify_value({ args, env, method }) {
    const { page } = env;
    return verifyValue(page(), args);
}
export async function browser_verify_list_visible({ args, env, method }) {
    const { page } = env;
    return verifyList(page(), args);
}
