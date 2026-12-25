const BUFFER = "xsec.browser.console.entries.v2";
const MARKER = "xsec.browser.console.installed.v2";
const MAX_TEXT_LENGTH = 64 * 1024;

function installConsoleHooks(limit) {
    const marker = Symbol.for("xsec.browser.console.installed.v2");
    if (globalThis[marker]) return;
    globalThis[marker] = true;
    const entries = globalThis[Symbol.for("xsec.browser.console.entries.v2")] = [];
    const text = (values) => values.map((value) => {
        if (typeof value === "string") return value;
        try { return JSON.stringify(value) ?? String(value); }
        catch { return String(value); }
    }).join(" ").slice(0, 64 * 1024);
    const emit = (entry) => {
        entries.push(entry);
        if (entries.length > limit) entries.splice(0, entries.length - limit);
    };
    for (const type of ["log", "info", "warn", "error", "debug"]) {
        const original = console[type].bind(console);
        console[type] = (...values) => {
            emit({ type: type === "warn" ? "warning" : type, text: text(values) });
            return original(...values);
        };
    }
    for (const timer of ["setTimeout", "setInterval"]) {
        const original = globalThis[timer].bind(globalThis);
        globalThis[timer] = (callback, ...args) => original(typeof callback !== "function" ? callback : (...values) => {
            try { return callback(...values); }
            catch (error) {
                emit({ type: "error", text: String(error?.stack ?? error).slice(0, 64 * 1024) });
                throw error;
            }
        }, ...args);
    }
    addEventListener("error", (event) => emit({
        type: "error", text: (event.error?.stack ?? event.message).slice(0, 64 * 1024),
        location: { url: event.filename, lineNumber: event.lineno, columnNumber: event.colno },
    }));
    addEventListener("unhandledrejection", (event) => emit({
        type: "error", text: String(event.reason?.stack ?? event.reason).slice(0, 64 * 1024),
    }));
}

export function createConsoleCapture(context, entries, limit) {
    const sessions = new WeakMap();
    const push = (entry, url = "") => {
        const text = String(entry?.text ?? "").slice(0, MAX_TEXT_LENGTH);
        entries.push({ type: String(entry?.type ?? "log"), text, location: entry?.location ?? { url } });
        if (entries.length > limit) entries.splice(0, entries.length - limit);
    };
    const initialization = context.addInitScript(installConsoleHooks, limit);
    const source = `(${installConsoleHooks.toString()})(${limit})`;
    const capture = function capture(page) {
        const existing = sessions.get(page);
        if (existing) return existing;
        const pending = (async () => {
            await initialization;
            const session = await context.newCDPSession(page);
            session.on("Log.entryAdded", ({ entry }) => push({
                type: entry.level, text: entry.text,
                location: { url: entry.url, lineNumber: entry.lineNumber },
            }));
            const installed = await session.send("Runtime.evaluate", { expression: source });
            if (installed.exceptionDetails)
                throw new Error(installed.exceptionDetails.exception?.description ?? installed.exceptionDetails.text);
            await session.send("Log.enable");
            return session;
        })();
        sessions.set(page, pending);
        void pending.catch(() => sessions.delete(page));
        return pending;
    };
    capture.install = async (page) => {
        const session = await capture(page);
        const installed = await session.send("Runtime.evaluate", { expression: source });
        if (installed.exceptionDetails)
            throw new Error(installed.exceptionDetails.exception?.description ?? installed.exceptionDetails.text);
        return session;
    };
    capture.drain = async (page) => {
        const session = await capture.install(page);
        const symbol = JSON.stringify(BUFFER);
        const marker = JSON.stringify(MARKER);
        const expression = `(() => { if (!globalThis[Symbol.for(${marker})]) return []; const value=globalThis[Symbol.for(${symbol})]; return value.splice(0); })()`;
        const response = await session.send("Runtime.evaluate", { expression, returnByValue: true });
        if (response.exceptionDetails)
            throw new Error(response.exceptionDetails.exception?.description ?? response.exceptionDetails.text);
        for (const entry of response.result.value ?? []) push(entry, page.url());
    };
    return capture;
}
