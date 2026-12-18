const FRAME_HEADER = "XSBF", EVENT_HEADER = "XSBE"; const PAGE_POLL_MS = 1000, LIVE_SESSION_POLL_MS = 2000, CLOSED_SESSION_POLL_MS = 5000;
const NEW_PAGE_GRACE_MS = 5000, POINTER_MOVE_MS = 33, FRAME_ACK_INTERVAL_MS = 40, VIEWPORT_WIDTH = 1280, VIEWPORT_HEIGHT = 800, MAX_FRAME_WIDTH = VIEWPORT_WIDTH * 4, MAX_FRAME_HEIGHT = VIEWPORT_HEIGHT * 4, MAX_FRAME_JPEG_BYTES = 8 * 1024 * 1024, NO_MOUSE_BUTTONS = 0, MOUSE_BUTTON_MASKS = [1, 4, 2, 8, 16], JPEG_SOF_MARKERS = new Set([0xc0, 0xc1, 0xc2, 0xc3, 0xc5, 0xc6, 0xc7, 0xc9, 0xca, 0xcb, 0xcd, 0xce, 0xcf]);
const element = (tag, className, value) => { const node = document.createElement(tag); if (className) node.className = className; if (value !== undefined) node.textContent = value; return node; };
const SVG_NAMESPACE = "http://www.w3.org/2000/svg", ICON_SIZE = "16";
const LUCIDE_ICONS = { globe: [["circle", { cx: "12", cy: "12", r: "10" }], ["path", { d: "M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20" }], ["path", { d: "M2 12h20" }]], x: [["path", { d: "M18 6 6 18" }], ["path", { d: "m6 6 12 12" }]], plus: [["path", { d: "M5 12h14" }], ["path", { d: "M12 5v14" }]], radio: [["path", { d: "M4.9 19.1C1 15.2 1 8.8 4.9 4.9" }], ["path", { d: "M7.8 16.2c-2.3-2.3-2.3-6.1 0-8.5" }], ["circle", { cx: "12", cy: "12", r: "2" }], ["path", { d: "M16.2 7.8c2.3 2.3 2.3 6.1 0 8.5" }], ["path", { d: "M19.1 4.9C23 8.8 23 15.1 19.1 19" }]], maximize2: [["polyline", { points: "15 3 21 3 21 9" }], ["polyline", { points: "9 21 3 21 3 15" }], ["line", { x1: "21", x2: "14", y1: "3", y2: "10" }], ["line", { x1: "3", x2: "10", y1: "21", y2: "14" }]], minimize2: [["polyline", { points: "4 14 10 14 10 20" }], ["polyline", { points: "20 10 14 10 14 4" }], ["line", { x1: "14", x2: "21", y1: "10", y2: "3" }], ["line", { x1: "3", x2: "10", y1: "21", y2: "14" }]], refreshCw: [["path", { d: "M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" }], ["path", { d: "M21 3v5h-5" }], ["path", { d: "M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" }], ["path", { d: "M8 16H3v5" }]], arrowLeft: [["path", { d: "m12 19-7-7 7-7" }], ["path", { d: "M19 12H5" }]], arrowRight: [["path", { d: "M5 12h14" }], ["path", { d: "m12 5 7 7-7 7" }]], square: [["rect", { width: "18", height: "18", x: "3", y: "3", rx: "2" }]], rotateCw: [["path", { d: "M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8" }], ["path", { d: "M21 3v5h-5" }]], info: [["circle", { cx: "12", cy: "12", r: "10" }], ["path", { d: "M12 16v-4" }], ["path", { d: "M12 8h.01" }]], arrowUpCircle: [["circle", { cx: "12", cy: "12", r: "10" }], ["path", { d: "m16 12-4-4-4 4" }], ["path", { d: "M12 16V8" }]] };
Object.assign(LUCIDE_ICONS, { ellipsis: [["circle", { cx: "12", cy: "12", r: "1" }], ["circle", { cx: "19", cy: "12", r: "1" }], ["circle", { cx: "5", cy: "12", r: "1" }]], chevronDown: [["path", { d: "m6 9 6 6 6-6" }]], chevronUp: [["path", { d: "m18 15-6-6-6 6" }]], triangleAlert: [["path", { d: "m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3" }], ["path", { d: "M12 9v4" }], ["path", { d: "M12 17h.01" }]], copy: [["rect", { width: "14", height: "14", x: "8", y: "8", rx: "2", ry: "2" }], ["path", { d: "M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" }]], panelTop: [["rect", { width: "18", height: "18", x: "3", y: "3", rx: "2" }], ["path", { d: "M3 9h18" }]] });
function lucideIcon(name) { const svg = document.createElementNS(SVG_NAMESPACE, "svg"); const attributes = { "aria-hidden": "true", fill: "none", height: ICON_SIZE, stroke: "currentColor", "stroke-linecap": "round", "stroke-linejoin": "round", "stroke-width": "2", viewBox: "0 0 24 24", width: ICON_SIZE }; Object.entries(attributes).forEach(([key, value]) => svg.setAttribute(key, value)); for (const [tag, values] of LUCIDE_ICONS[name]) { const shape = document.createElementNS(SVG_NAMESPACE, tag); Object.entries(values).forEach(([key, value]) => shape.setAttribute(key, value)); svg.append(shape); } return svg; }
function setIcon(button, name) { if (button.dataset.icon === name) return; button.dataset.icon = name; button.replaceChildren(lucideIcon(name)); }
function errorText(value) { return value instanceof Error ? value.message : String(value); }
function items(value, label) { if (Array.isArray(value)) return value; if (Array.isArray(value?.items)) return value.items; throw new Error(`${label}响应格式无效`); }
function displayUrl(url) { if (!url || url === "about:blank") return "新标签页"; try { return new URL(url).hostname || url; } catch { return url; } }
function pageLabel(page) { return page.title?.trim() || displayUrl(page.url); }
function normalizeUrl(value) { const source = value.trim(); if (!source) throw new Error("请输入地址"); const hostPort = /^[^/:?#]+:\d+(?:[/?#]|$)/.test(source); const url = new URL(hostPort || !/^[a-z][a-z\d+.-]*:/i.test(source) ? `https://${source}` : source); if (!/^https?:$/.test(url.protocol)) throw new Error("只允许 HTTP 或 HTTPS 地址"); return url.toString(); }
function validateChromePath(value) { const path = value.trim(); if (!path) return ""; if (/[\0-\x1F\x7F]/.test(path)) throw new Error("浏览器路径包含非法字符"); if (path.startsWith("\\\\?\\")) { const extendedPath = path.slice(4); if (/^UNC\\/i.test(extendedPath) || !/^[A-Za-z]:[\\/]/.test(extendedPath)) throw new Error("请输入浏览器可执行文件的绝对路径"); return path; } if (path.startsWith("\\\\")) throw new Error("不支持网络共享路径"); if (path.startsWith("/") || /^[A-Za-z]:[\\/]/.test(path)) return path; throw new Error("请输入浏览器可执行文件的绝对路径"); }
function packetHeader(raw) { const bytes = new Uint8Array(raw); return String.fromCharCode(...bytes.subarray(0, 4)); }
function parseEvent(raw) { if (packetHeader(raw) !== EVENT_HEADER) return undefined; const bytes = new Uint8Array(raw); if (bytes.byteLength <= 4) throw new Error("浏览器画面事件无效"); const event = JSON.parse(new TextDecoder().decode(bytes.subarray(4))); if (!event || !["started", "closed", "error"].includes(event.kind)) throw new Error("浏览器画面事件无效"); return event; }
function jpegDimensions(jpeg) { if (jpeg.byteLength < 4 || jpeg[0] !== 0xff || jpeg[1] !== 0xd8) throw new Error("浏览器画面 JPEG 无效"); let offset = 2; while (offset < jpeg.byteLength) { if (jpeg[offset] !== 0xff) throw new Error("浏览器画面 JPEG 无效"); while (jpeg[offset] === 0xff) offset += 1; const marker = jpeg[offset++]; if (marker === 0xd9 || marker === 0xda) break; if (marker === 0x01 || marker >= 0xd0 && marker <= 0xd8) continue; if (offset + 2 > jpeg.byteLength) throw new Error("浏览器画面 JPEG 无效"); const length = jpeg[offset] << 8 | jpeg[offset + 1]; if (length < 2 || offset + length > jpeg.byteLength) throw new Error("浏览器画面 JPEG 无效"); if (JPEG_SOF_MARKERS.has(marker)) { if (length < 7) throw new Error("浏览器画面 JPEG 无效"); const height = jpeg[offset + 3] << 8 | jpeg[offset + 4]; const width = jpeg[offset + 5] << 8 | jpeg[offset + 6]; if (!width || !height || width > MAX_FRAME_WIDTH || height > MAX_FRAME_HEIGHT) throw new Error("浏览器画面 JPEG 尺寸超出限制"); return { width, height }; } offset += length; } throw new Error("浏览器画面 JPEG 缺少尺寸"); }
function parseFrame(raw) { if (packetHeader(raw) !== FRAME_HEADER) return undefined; const bytes = new Uint8Array(raw); if (bytes.byteLength <= 16) throw new Error("浏览器画面帧无效"); const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength); const width = view.getUint32(8, true); const height = view.getUint32(12, true); if (!width || !height) throw new Error("浏览器画面尺寸无效"); if (width > MAX_FRAME_WIDTH || height > MAX_FRAME_HEIGHT) throw new Error("浏览器画面尺寸超出限制"); if (bytes.byteLength - 16 > MAX_FRAME_JPEG_BYTES) throw new Error("浏览器画面数据过大"); const jpeg = bytes.slice(16); jpegDimensions(jpeg); return { width, height, jpeg: jpeg.buffer }; }
function eventModifiers(event) { return (event.altKey ? 1 : 0) | (event.ctrlKey ? 2 : 0) | (event.metaKey ? 4 : 0) | (event.shiftKey ? 8 : 0); }
function mouseButton(button) { return ["left", "middle", "right", "back", "forward"][button] || "none"; } function mouseButtonMask(button) { return MOUSE_BUTTON_MASKS[button] || NO_MOUSE_BUTTONS; }
function mouseButtonReleases(buttons, point, modifiers) { let remaining = buttons; return MOUSE_BUTTON_MASKS.flatMap((mask, index) => { if (!(buttons & mask)) return []; remaining &= ~mask; return [{ kind: "mouse", event_type: "up", ...point, button: mouseButton(index), buttons: remaining, modifiers }]; }); }
function pageAfterClose(pages, id) { const index = pages.findIndex((page) => page.id === id); return index < 0 ? null : pages[index + 1]?.id || pages[index - 1]?.id || null; }
function selectSession(sessions, currentId, runId, userSelected) { const current = sessions.find((session) => session.id === currentId); if (current && userSelected) return current.id; const matched = runId ? sessions.find((session) => session.live && session.run_id === runId) : undefined; return matched?.id || current?.id || sessions.find((session) => session.live)?.id || sessions[0]?.id || null; }
function selectPage(pages, groups, activeId, follow, pendingId) { if (pendingId) return pendingId; const ids = new Set(pages.map((page) => page.id)); const parent = groups.filter((group) => group.owner === "parent" && ids.has(group.current_page_id)).sort((left, right) => right.updated_at - left.updated_at)[0]?.current_page_id; if (follow && parent) return parent; return ids.has(activeId) ? activeId : parent || pages[0]?.id || null; }
function firstLine(value) { const line = String(value ?? "").split(/\r?\n/).map((item) => item.trim()).find(Boolean) || "未知错误"; return line.replace(/^[A-Z][A-Z0-9_]{2,}:\s+/, "") || line; }
function sessionLabel(session) { return `${session.live ? "" : "已结束 · "}${session.id.slice(0, 10)}`; }
const EMPTY_STATES = { loading: ["spin", "", "正在读取浏览器会话…"], connecting: ["spin", "", "正在连接浏览器…"], none: ["globe", "还没有浏览器会话", "Agent 打开浏览器后，页面会显示在这里。"], ended: ["panelTop", "浏览器会话已结束", "可以在右上角切换到其他会话。"], nopage: ["panelTop", "", "浏览器中没有页面"], unavailable: ["panelTop", "", "画面暂不可用"] };
function emptyNodes(kind) { const [symbol, title, text] = EMPTY_STATES[kind]; return [symbol === "spin" ? element("div", "spin") : lucideIcon(symbol), ...(title ? [element("strong", "", title)] : []), element("span", "", text)]; }
function workspaceKey(context) { const binding = context?.workspace?.binding || {}; return [binding.projectId, binding.assignmentId || binding.runId, binding.sessionId].map((value) => value || "").join(":"); }
const VIEW_STATE_VERSION = 1, MAX_DRAFT_LENGTH = 4096;
const URL_CREDENTIALS_RE = /^[a-z][a-z\d+.-]*:\/\/[^/?#@]*:[^/?#@]*@/i;
const asRecord = (value) => (value && typeof value === "object" && !Array.isArray(value) ? value : null);
const nonEmptyString = (value) => (typeof value === "string" && value ? value : null);
const pageAddressValue = (page) => (page?.url && page.url !== "about:blank" ? page.url : "");
function readHostState(host) { return typeof host?.getState === "function" ? host.getState() : undefined; }
function writeHostState(host, value, options) { if (typeof host?.setState === "function") host.setState(value, options); }
export function sanitizeAddressDraft(value) {
  if (typeof value !== "string" || !value || value.length > MAX_DRAFT_LENGTH) return "";
  return URL_CREDENTIALS_RE.test(value.trim()) ? "" : value;
}
export function parseWorkspaceViewState(raw, expectedKey = "") {
  const record = asRecord(raw);
  if (!record || record.kind !== "workspace") return null;
  const storedKey = nonEmptyString(record.workspaceKey);
  if (storedKey && expectedKey && storedKey !== expectedKey) return null;
  const sessionId = nonEmptyString(record.sessionId);
  const pageId = nonEmptyString(record.pageId);
  return {
    sessionId,
    userSelected: Boolean(record.userSelected && sessionId),
    pageId,
    follow: typeof record.follow === "boolean" ? record.follow : true,
    addressDraft: pageId ? sanitizeAddressDraft(record.addressDraft) : "",
  };
}
export function parseSettingsViewState(raw) {
  const record = asRecord(raw);
  const fields = record?.kind === "settings" ? asRecord(record.draftFields) : null;
  if (!fields || typeof fields.chromePath !== "string" || fields.chromePath.length > MAX_DRAFT_LENGTH) return null;
  return { chromePath: fields.chromePath };
}
const COMPONENT_POLL_MS = 1000, MIB = 1024 * 1024, COMPONENT_RETRY_HINT = "请在浏览器会话工作区点击「重试」，或让 Agent 重新创建浏览器会话以再次触发下载。";
const COMPONENT_PHASES = { idle: "空闲", checking: "正在检查受管缓存与下载源", downloading: "正在下载", verifying: "正在校验文件完整性", extracting: "正在解压", activating: "正在激活", ready: "已就绪", failed: "准备失败" };
const COMPONENT_SOURCES = { mirror: "镜像", official: "官方", upstream: "上游", cache: "本地缓存" };
const countOr = (value, fallback) => Number.isFinite(value) && value >= 0 ? value : fallback;
// 后端 xsec.browser.settings.get 的可选字段 component；缺失或无法识别时返回 null，界面保持原样。
export function parseComponent(value) {
  if (!value || typeof value !== "object" || Array.isArray(value) || !Object.hasOwn(COMPONENT_PHASES, value.phase)) return null;
  const percent = Number.isFinite(value.percent) && value.percent >= 0 ? Math.min(100, Math.round(value.percent)) : -1;
  return { phase: value.phase, source: typeof value.source === "string" ? value.source : "", downloaded: countOr(value.downloaded, 0), total: countOr(value.total, 0), percent, message: typeof value.message === "string" ? value.message.trim() : "" };
}
export function componentActive(component) { return Boolean(component) && component.phase !== "ready" && component.phase !== "idle"; }
const mib = (bytes) => (bytes / MIB).toFixed(1);
export function describeComponent(component) {
  const failed = component.phase === "failed"; const known = component.percent >= 0;
  const size = component.total > 0 ? `${mib(component.downloaded)} / ${mib(component.total)} MiB` : component.downloaded > 0 ? `${mib(component.downloaded)} MiB` : "";
  const source = component.source ? `来源：${COMPONENT_SOURCES[component.source] || component.source}` : "";
  return { phase: component.phase, failed, title: `浏览器组件（CloakBrowser Chromium）${COMPONENT_PHASES[component.phase]}`, percent: known ? component.percent : null, percentText: failed ? "" : known ? `${component.percent}%` : "进度未知", details: [size, source].filter(Boolean).join(" · "), message: failed ? component.message || "浏览器组件准备失败" : component.message && component.phase !== "downloading" ? component.message : "" };
}
function componentPanel(onRetry) {
  const root = element("section", "component"); root.hidden = true; root.setAttribute("role", "status"); root.setAttribute("aria-live", "polite");
  const title = element("div", "component-title"); const bar = element("div", "component-bar"); const fill = element("i"); bar.append(fill); bar.setAttribute("role", "progressbar"); bar.setAttribute("aria-valuemin", "0"); bar.setAttribute("aria-valuemax", "100");
  const meta = element("div", "component-meta"); const message = element("div", "component-message"); const retry = element("button", "component-retry", "重试"); retry.type = "button"; retry.hidden = true;
  if (onRetry) retry.onclick = () => void onRetry(); root.append(title, bar, meta, message, retry);
  return { node: root, show(component, options = {}) {
    if (!componentActive(component)) { root.hidden = true; return; }
    const view = describeComponent(component); root.hidden = false; root.dataset.phase = view.phase; root.classList.toggle("failed", view.failed);
    title.textContent = view.title; bar.hidden = view.failed; bar.classList.toggle("indeterminate", view.percent === null);
    if (view.percent === null) bar.removeAttribute("aria-valuenow"); else bar.setAttribute("aria-valuenow", String(view.percent)); fill.style.width = view.percent === null ? "" : `${view.percent}%`;
    meta.textContent = [view.percentText, view.details].filter(Boolean).join(" · "); meta.hidden = !meta.textContent;
    const extra = view.failed && options.error && options.error !== view.message ? options.error : ""; message.textContent = [view.message, extra, view.failed && options.hint ? options.hint : ""].filter(Boolean).join("\n"); message.hidden = !message.textContent;
    retry.hidden = !view.failed || !onRetry; retry.disabled = Boolean(options.busy); retry.textContent = options.busy ? "正在重试…" : "重试";
  } };
}
const css = `:root{color-scheme:light dark;--d-canvas:#f7f7f8;--d-surface:#fff;--d-subtle:#f0f0f2;--d-hover:#e6e6ea;--d-text:#18181b;--d-muted:#62626b;--d-accent:#0169cc;--d-primary:#0169cc;--d-on-primary:#fff;--d-border:#c4c4cc;--d-hairline:#e2e2e7;--d-danger:#b42318;--d-success:#187344;--d-warning:#8a5700}@media(prefers-color-scheme:dark){:root{--d-canvas:#111113;--d-surface:#19191c;--d-subtle:#232327;--d-hover:#2c2c31;--d-text:#f4f4f5;--d-muted:#a1a1aa;--d-accent:#67a5e0;--d-primary:#4a90d9;--d-on-primary:#0b0b0e;--d-border:#4a4a52;--d-hairline:#34343a;--d-danger:#ff938a;--d-success:#7ad6a0;--d-warning:#e9bd70}}
:root{--canvas:var(--xsec-window-background,var(--d-canvas));--surface:var(--xsec-content-surface,var(--d-surface));--subtle:var(--xsec-bg-subtle,var(--d-subtle));--hover:var(--xsec-bg-hover,var(--d-hover));--text:var(--xsec-text-primary,var(--d-text));--muted:var(--xsec-text-secondary,var(--d-muted));--accent:var(--xsec-accent,var(--d-accent));--accent-fill:var(--xsec-text-accent,var(--d-primary));--on-primary:var(--xsec-on-primary,var(--d-on-primary));--border:var(--xsec-border-default,var(--d-border));--hairline:var(--xsec-border-subtle,var(--d-hairline));--danger:var(--xsec-status-error,var(--d-danger));--success:var(--xsec-status-success,var(--d-success));--warning:var(--xsec-status-warning,var(--d-warning));--accent-soft:var(--subtle);--accent-soft-hover:var(--hover);--fill:var(--subtle);--fill-hover:var(--hover);--fill-pressed:var(--hover);--focus-ring:var(--accent);--danger-soft:var(--subtle);--danger-line:var(--danger);--danger-surface:var(--surface);--radius:var(--xsec-radius-md,8px);--radius-lg:var(--xsec-radius-lg,12px);--font:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei","Noto Sans CJK SC",system-ui,sans-serif;--mono:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:var(--text);background:var(--surface);font-family:var(--font);font-size:calc(var(--xsec-font-size-base,14px)*var(--xsec-font-scale,1));line-height:1.45;-webkit-font-smoothing:antialiased}
@supports (color:color-mix(in srgb,red 50%,blue)){:root{--accent-soft:color-mix(in srgb,var(--accent) 14%,transparent);--accent-soft-hover:color-mix(in srgb,var(--accent) 22%,transparent);--fill:color-mix(in srgb,var(--text) 6%,transparent);--fill-hover:color-mix(in srgb,var(--text) 9%,transparent);--fill-pressed:color-mix(in srgb,var(--text) 13%,transparent);--focus-ring:color-mix(in srgb,var(--accent) 24%,transparent);--danger-soft:color-mix(in srgb,var(--danger) 9%,transparent);--danger-line:color-mix(in srgb,var(--danger) 32%,transparent);--danger-surface:color-mix(in srgb,var(--danger) 8%,var(--surface))}}
*{box-sizing:border-box}body{margin:0;font-size:.929rem}[hidden]{display:none!important}button,input,select{font:inherit;color:inherit}button{cursor:pointer}button:disabled{cursor:default}:focus-visible{outline:2px solid var(--accent);outline-offset:1px}
.app{position:relative;display:flex;height:100vh;min-height:0;flex-direction:column;background:var(--surface)}
.icon,.new,.close{display:grid;flex:0 0 auto;place-items:center;padding:0;border:0;border-radius:6px;background:transparent;color:var(--muted);transition:background .12s,color .12s}.icon,.new{width:28px;height:28px}.icon:hover:not(:disabled),.new:hover:not(:disabled),.close:hover:not(:disabled){background:var(--fill-hover);color:var(--text)}.icon:active:not(:disabled),.new:active:not(:disabled){background:var(--fill-pressed)}.icon:disabled,.new:disabled,.close:disabled,.tab-open:disabled{opacity:.38}.icon svg,.new svg,.tab-open svg,.close svg{pointer-events:none}
.icon.active{background:var(--accent-soft);color:var(--accent)}.icon.active:hover:not(:disabled){background:var(--accent-soft-hover);color:var(--accent)}
.tabbar{display:flex;height:40px;min-width:0;flex:0 0 40px;align-items:center;gap:2px;padding:0 6px}.tabs{display:flex;height:100%;min-width:72px;flex:0 1 auto;align-items:center;gap:2px;overflow-x:auto;scrollbar-width:none}.tabs::-webkit-scrollbar{display:none}.spacer{min-width:4px;flex:1 1 0}
.tab{display:flex;height:28px;min-width:72px;max-width:170px;flex:0 1 auto;align-items:center;border-radius:var(--radius);color:var(--muted);transition:background .12s}.tab:hover{background:var(--fill-hover)}.tab.active{background:var(--subtle);color:var(--text)}
.tab-open{display:flex;height:100%;min-width:0;flex:1;align-items:center;gap:6px;padding:0 2px 0 8px;border:0;border-radius:var(--radius);background:transparent;color:inherit;font-size:.929rem;font-weight:500}.tab-open svg{flex:0 0 auto;width:14px;height:14px}.label{overflow:hidden;flex:0 1 auto;text-align:left;text-overflow:ellipsis;white-space:nowrap}
.owner{flex:0 0 auto;padding:0 5px;border-radius:5px;background:var(--accent-soft);color:var(--accent);font-size:.786rem;font-style:normal;font-weight:600;line-height:16px}.close{width:20px;height:20px;margin-right:4px;opacity:0}.tab:hover .close,.tab.active .close,.close:focus-visible{opacity:1}.close svg{width:14px;height:14px}
.chip{position:relative;display:flex;height:28px;flex:0 1 auto;min-width:auto;max-width:40%;align-items:center;gap:6px;padding:0 6px 0 8px;border-radius:var(--radius);color:var(--muted);font-size:.857rem;transition:background .12s}.chip:hover{background:var(--fill-hover)}.chip:focus-within{box-shadow:0 0 0 2px var(--focus-ring)}.chip svg{flex:0 0 auto;width:14px;height:14px}.chip select{position:absolute;inset:0;width:100%;height:100%;opacity:0;cursor:pointer;font-size:.857rem}.chip select option{background:var(--surface);color:var(--text)}.chip-text{min-width:64px;max-width:160px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.dot{width:7px;height:7px;flex:0 0 auto;border-radius:50%;background:var(--muted)}.dot.live{background:var(--success)}.dot.err{background:var(--danger)}
.nav{position:relative;display:flex;height:38px;min-width:0;flex:0 0 38px;align-items:center;gap:2px;padding:0 6px 2px;border-bottom:1px solid var(--hairline)}
.nav input{height:28px;min-width:60px;flex:1;margin:0 4px;padding:0 10px;border:1px solid transparent;border-radius:var(--radius);background:var(--subtle);color:var(--text);font-size:.929rem;user-select:text;transition:background .12s,border-color .12s,box-shadow .12s}.nav input:hover:not(:disabled):not(:focus){background:var(--fill-hover)}.nav input:focus{border-color:var(--accent);outline:0;background:var(--surface);box-shadow:0 0 0 3px var(--focus-ring)}.nav input::placeholder{color:var(--muted)}.nav input:disabled{opacity:.6}
.follow{display:flex;height:28px;flex:0 0 auto;align-items:center;gap:5px;padding:0 8px;border:0;border-radius:var(--radius);background:transparent;color:var(--muted);font-size:.857rem;font-weight:500;transition:background .12s,color .12s}.follow:hover:not(:disabled){background:var(--fill-hover);color:var(--text)}.follow.active{background:var(--accent-soft);color:var(--accent)}.follow.active:hover:not(:disabled){background:var(--accent-soft-hover)}.follow svg{width:15px;height:15px}.follow:disabled{opacity:.38}
.progress{position:absolute;right:0;bottom:-1px;left:0;height:2px;overflow:hidden;pointer-events:none}.progress::before{position:absolute;inset:0 auto 0 0;width:40%;background:linear-gradient(90deg,transparent,var(--accent) 45%,var(--accent) 60%,transparent);animation:slide 1.2s ease-in-out infinite;content:""}
.menu{position:absolute;z-index:6;top:38px;right:6px;width:200px;padding:4px;border:1px solid var(--border);border-radius:10px;background:var(--surface);box-shadow:0 8px 24px rgba(0,0,0,.18)}
.mi{display:flex;width:100%;height:30px;align-items:center;gap:8px;padding:0 8px;border:0;border-radius:6px;background:transparent;font-size:.929rem;text-align:left}.mi svg{width:15px;height:15px;color:var(--muted)}.mi:hover:not(:disabled),.mi:focus-visible{background:var(--subtle)}.mi:focus-visible{outline:2px solid var(--accent);outline-offset:-2px}.mi:disabled{opacity:.38}.msep{height:1px;margin:4px 0;background:var(--hairline)}.mrow{display:flex;height:30px;align-items:center;justify-content:space-between;padding:0 8px;color:var(--muted);font-size:.857rem}
.stage{position:relative;display:flex;min-width:0;min-height:0;flex:1;align-items:center;justify-content:center;overflow:hidden;background:var(--canvas)}canvas{display:block;max-width:100%;max-height:100%;background:var(--surface);touch-action:none}.keyboard{position:absolute;width:1px;height:1px;opacity:0;pointer-events:none}
.empty{display:grid;max-width:300px;justify-items:center;gap:4px;padding:24px;color:var(--muted);font-size:.929rem;text-align:center}.empty svg{width:20px;height:20px;margin-bottom:6px}.empty strong{color:var(--text);font-size:1rem;font-weight:600}.spin{width:18px;height:18px;margin-bottom:6px;border:2px solid var(--fill-pressed);border-top-color:var(--muted);border-radius:50%;animation:spin .8s linear infinite}
.notices{position:absolute;z-index:3;inset:0 0 auto 0;display:grid;gap:6px;padding:8px;pointer-events:none}.notice{overflow:hidden;border:1px solid var(--danger-line);border-radius:var(--radius);background:var(--danger-surface);pointer-events:auto}.notice.info{border-color:var(--hairline);background:var(--surface);box-shadow:0 4px 16px -6px rgba(0,0,0,.25)}
.nline{display:flex;min-height:36px;align-items:center;gap:8px;padding:0 4px 0 10px}.nline>svg{flex:0 0 auto;width:15px;height:15px;color:var(--danger)}.notice.info .nline>svg{color:var(--muted)}.ntitle{min-width:0;flex:1;overflow:hidden;font-weight:500;text-overflow:ellipsis;white-space:nowrap;user-select:text}
.btn{display:flex;height:26px;flex:0 0 auto;align-items:center;gap:4px;padding:0 8px;border:0;border-radius:7px;background:transparent;color:var(--muted);font-size:.857rem;font-weight:500;transition:background .12s,color .12s}.btn svg{width:13px;height:13px}.btn:hover:not(:disabled){background:var(--fill-hover);color:var(--text)}.btn.fill{background:var(--fill);color:var(--text)}.btn.fill:hover:not(:disabled){background:var(--fill-hover)}.btn:disabled{opacity:.5}
.detail{max-height:118px;margin:0 8px 6px;padding:8px 10px;overflow:auto;border:1px solid var(--hairline);border-radius:6px;background:var(--surface);color:var(--muted);font:.821rem/1.5 var(--mono);white-space:pre-wrap;word-break:break-all;user-select:text}.nfoot{display:flex;justify-content:flex-end;gap:4px;padding:0 8px 8px}
.settings{display:grid;max-width:720px;gap:8px;padding:24px 32px}.settings h1,.settings p{margin:0}.settings h1{font-size:1.071rem;font-weight:600}.settings p{margin-bottom:8px;color:var(--muted);font-size:.893rem;line-height:1.6}.settings label{font-size:.929rem}.settings-form{display:flex;gap:8px}
.settings input{height:36px;min-width:0;flex:1;padding:0 12px;border:1px solid transparent;border-radius:var(--radius);background:var(--fill);color:var(--text);font:.893rem var(--mono);user-select:text;transition:background .12s,border-color .12s,box-shadow .12s}.settings input:hover:not(:disabled):not(:focus){background:var(--fill-hover)}.settings input:focus{border-color:var(--accent);outline:0;background:var(--surface);box-shadow:0 0 0 3px var(--focus-ring)}.settings input::placeholder{color:var(--muted);opacity:.8}.settings input:disabled{opacity:.6}
.settings button{height:36px;padding:0 16px;border:0;border-radius:var(--radius);background:var(--fill);font-weight:500;transition:background .12s}.settings button:hover:not(:disabled){background:var(--fill-hover)}.settings button.primary{background:var(--accent-fill);color:var(--on-primary)}.settings button.primary:hover:not(:disabled){filter:brightness(.92)}.settings button:disabled{opacity:.5}
.settings-status{min-height:20px;color:var(--muted);font-size:.857rem}.settings-status.error{display:block;padding:0;border:0;background:none;color:var(--danger);font-size:inherit}
.component{display:grid;gap:6px;padding:10px 14px;border-bottom:1px solid var(--hairline);background:var(--subtle);color:var(--muted);font-size:.857rem}.component-title{color:var(--text);font-weight:600}.component-bar{position:relative;height:6px;overflow:hidden;border-radius:3px;background:var(--fill)}.component-bar i{display:block;width:0;height:100%;border-radius:3px;background:var(--accent-fill);transition:width .3s}.component-bar.indeterminate i{width:35%;animation:component-slide 1.2s ease-in-out infinite}@keyframes component-slide{0%{margin-left:-35%}100%{margin-left:100%}}.component-message{white-space:pre-wrap;word-break:break-word}.component.failed{background:var(--danger-soft)}.component.failed .component-title,.component.failed .component-message{color:var(--danger)}.settings .component-retry,.component-retry{justify-self:start;height:28px;padding:0 14px;border:0;border-radius:var(--radius);background:var(--accent-fill);color:var(--on-primary);font-weight:500}.component-retry:disabled{opacity:.6}.settings .component{border:1px solid var(--hairline);border-radius:var(--radius)}
@keyframes spin{to{transform:rotate(360deg)}}@keyframes slide{from{transform:translateX(-100%)}to{transform:translateX(250%)}}@media(prefers-reduced-motion:reduce){.spin,.progress::before,.component-bar.indeterminate i{animation:none}.progress::before{width:100%;opacity:.5}}@media(max-width:480px){.follow span{display:none}}@media(max-width:560px){.tab{min-width:132px}.settings{padding:16px}.settings-form{flex-direction:column}.settings-form input{flex:0 0 auto}}`;
const workspaceCss = `${css}.app{user-select:none}.stage canvas[hidden]{display:none}`;
async function browserMcpResult(response) {
  const text = response?.content?.find((block) => block?.type === "text")?.text;
  if (typeof text !== "string") throw new Error("浏览器 MCP 没有返回文本结果");
  const packet = JSON.parse(text);
  if (packet.error) throw new Error(packet.error.message || packet.error.code || "浏览器 MCP 调用失败");
  if (!Object.hasOwn(packet, "result")) throw new Error("浏览器 MCP 响应缺少 result");
  return packet.result;
}
async function browserTabs(host, params) { return browserMcpResult(await host.request("xsec.browser.mcp.tabs", params)); }
async function browserSessionCreate(host, params) { return browserMcpResult(await host.request("xsec.browser.mcp.session-create", params)); }
async function browserNavigate(host, params) { return browserMcpResult(await host.request("xsec.browser.mcp.navigate", params)); }
async function browserNavigateBack(host, params) { return browserMcpResult(await host.request("xsec.browser.mcp.navigate-back", params)); }
async function browserEvaluate(host, params) { return browserMcpResult(await host.request("xsec.browser.mcp.evaluate", params)); }
function browserRpc(host) { return { sessionsList: () => host.request("xsec.browser.sessions.list", {}), pagesList: (browserSessionId) => host.request("xsec.browser.pages.list", { browserSessionId }), createPage: async (browserSessionId) => { const result = await browserTabs(host, { browser_session_id: browserSessionId, action: "new" }); return { page_id: result.current_page_id }; }, selectPage: (browserSessionId, pageId) => browserTabs(host, { browser_session_id: browserSessionId, action: "select", page_id: pageId }), navigatePage: (browserSessionId, pageId, url) => browserNavigate(host, { browser_session_id: browserSessionId, page_id: pageId, url }), pageAction: (browserSessionId, pageId, action) => action === "back" ? browserNavigateBack(host, { browser_session_id: browserSessionId, page_id: pageId }) : action === "forward" ? browserEvaluate(host, { browser_session_id: browserSessionId, page_id: pageId, function: "() => { history.forward(); return true; }" }) : action === "reload" ? browserEvaluate(host, { browser_session_id: browserSessionId, page_id: pageId, function: "() => { location.reload(); return true; }" }) : browserEvaluate(host, { browser_session_id: browserSessionId, page_id: pageId, function: "() => { window.stop(); return true; }" }), closePage: (browserSessionId, pageId) => browserTabs(host, { browser_session_id: browserSessionId, action: "close", page_id: pageId }), openSurface: (browserSessionId, pageId) => host.request("xsec.browser.surface.open", { browserSessionId, pageId, viewportWidth: VIEWPORT_WIDTH, viewportHeight: VIEWPORT_HEIGHT }), readySurface: (surfaceId) => host.request("xsec.browser.surface.ready", { surfaceId }), sendSurfaceInput: (surfaceId, input) => host.request("xsec.browser.surface.input", { surfaceId, input }), closeSurface: (surfaceId) => host.request("xsec.browser.surface.close", { surfaceId }), acknowledgeSurface: (surfaceId) => host.request("xsec.browser.surface.acknowledge", { surfaceId }), setPresentationFocus: (focus) => host.request("xsec.browser.presentation.set", { focus }), createSession: () => browserSessionCreate(host, { viewport_width: VIEWPORT_WIDTH, viewport_height: VIEWPORT_HEIGHT }), readSettings: () => host.request("xsec.browser.settings.get", {}), writeSettings: (chromePath) => host.request("xsec.browser.settings.set", { chromePath }), readRuntime: (browserSessionId) => host.request("xsec.browser.runtime.get", { browserSessionId }), runtimeDiagnostics: (browserSessionId) => host.request("xsec.browser.runtime.diagnostics", { browserSessionId }), upgradeSession: (browserSessionId) => host.request("xsec.browser.session.upgrade", { browserSessionId }), onData: (stream, callback) => host.onData(stream, callback) }; }
class BrowserController {
  constructor(rpc, context, host) {
    this.rpc = rpc; this.host = host; this.context = context || {}; this.key = workspaceKey(this.context);
    this.state = { sessions: [], sessionId: null, userSelected: false, pages: [], groups: [], pageId: null, pageUrl: null, follow: true, focus: false, address: "", pollError: "", actionError: "", surfaceError: "", busy: "", loading: true, pending: null, observed: null, surfaceState: "", menuOpen: false, detailOpen: false, component: null, componentError: "", componentBusy: false };
    this.timer = 0; this.revision = 0; this.refreshing = false; this.refreshQueued = false; this.refreshChain = Promise.resolve(); this.refreshLoopPromise = Promise.resolve(); this.disposed = false; this.surface = undefined; this.subscription = undefined; this.surfaceGeneration = 0; this.surfaceErrorKey = ""; this.noticeKey = ""; this.noticeDetail = ""; this.emptyKind = ""; this.loading = false; this.stopRequestedAt = 0;
    this.moveTimer = 0; this.pendingMove = undefined; this.inputTail = Promise.resolve(); this.surfaceCloseTail = Promise.resolve(); this.surfaceClosePromises = new Map(); this.orphanedSurfaces = new Map(); this.closingPages = new Set(); this.surfaceTransitionTail = Promise.resolve(); this.surfaceTeardownPromise = undefined; this.closingSurfaceId = ""; this.addressEditPageId = null; this.presentationTails = new Map(); this.sessionControlsKey = ""; this.tabControlsKey = ""; this.canvasContext = undefined; this.composing = false; this.compositionSurfaceId = ""; this.compositionCancelled = false; this.ignoredText = undefined; this.pressedKeys = new Map(); this.mouseButtons = 0; this.mouseSurfaceId = ""; this.lastPoint = { x: 0, y: 0 }; this.frameViewport = undefined; this.frameSurfaceId = ""; this.nextFrameAckAt = 0; this.focusTail = Promise.resolve(); this.focusTarget = false; this.focusRevision = 0; this.visibilityRevision = 0; this.settingsReady = false; this.settingsRevision = 0; this.componentTimer = 0;
    this.addressDraft = ""; this.savedChromePath = ""; this.pendingSettingsDraft = null; this.lastWorkspaceStateKey = ""; this.lastSettingsStateKey = "";
    this.onEscape = (event) => { if (event.key !== "Escape") return; if (this.state.menuOpen) { event.preventDefault(); this.closeMenu(true); return; } if (this.focusTarget) void this.setFocus(false).catch((error) => this.fail(error, "presentation")); };
    this.onPointerDown = (event) => { if (!this.state.menuOpen || !this.controls) return; const path = event.composedPath(); if (!path.includes(this.controls.menu) && !path.includes(this.controls.more)) this.closeMenu(); };
    this.onVisibilityChange = () => void this.handleVisibilityChange(); this.onWindowBlur = () => { this.closeMenu(); const modifiers = this.activeModifierMask(); this.releaseMouseButtons({ modifiers }); this.releasePressedKeys(); };
  }
  mount(root, context) {
    this.root = root; this.context = context || this.context; this.key = workspaceKey(this.context);
    if (this.settingsPage()) { this.restoreSettingsState(); this.buildSettings(); return; }
    this.restoreWorkspaceState(); this.buildWorkspace(); console.debug("browser.workspace.mounted", { workspace: this.key }); void this.refresh();
  }
  async update(context) {
    const visibilityRevision = ++this.visibilityRevision; const next = context || {}; const changed = workspaceKey(next) !== this.key;
    this.context = next; this.key = workspaceKey(next);
    if (this.settingsPage()) {
      if (this.settingsReady && this.controls?.settingsInput && this.controls.settingsInput.value !== this.savedChromePath) this.pendingSettingsDraft = this.controls.settingsInput.value;
      return this.loadSettings();
    }
    if (changed) { this.invalidateRefresh(); this.state.userSelected = false; this.state.sessionId = null; this.state.follow = true; this.state.actionError = ""; await this.resetPages(); this.persistWorkspaceState(); }
    if (this.visible()) await this.manualRefresh();
    else await this.teardownWorkspace(visibilityRevision);
  }
  restoreWorkspaceState() {
    const saved = parseWorkspaceViewState(readHostState(this.host), this.key);
    if (!saved) return;
    Object.assign(this.state, { sessionId: saved.sessionId, userSelected: saved.userSelected, pageId: saved.pageId, follow: saved.follow });
    this.addressDraft = saved.addressDraft;
    if (saved.addressDraft) this.state.address = saved.addressDraft;
    console.debug("browser.view_state.restored", { kind: "workspace", hasSession: Boolean(saved.sessionId), hasPage: Boolean(saved.pageId), follow: saved.follow, hasAddressDraft: Boolean(saved.addressDraft) });
    if (saved.addressDraft) this.persistWorkspaceState();
    else this.lastWorkspaceStateKey = JSON.stringify({ snapshot: this.serializeWorkspaceState(), dirty: false });
  }
  serializeWorkspaceState() {
    const addressDraft = this.state.pageId ? sanitizeAddressDraft(this.addressDraft) : "";
    return {
      version: VIEW_STATE_VERSION,
      kind: "workspace",
      workspaceKey: this.key,
      sessionId: this.state.sessionId,
      userSelected: Boolean(this.state.userSelected && this.state.sessionId),
      pageId: this.state.pageId,
      follow: Boolean(this.state.follow),
      addressDraft,
    };
  }
  persistWorkspaceState() {
    if (this.disposed || this.settingsPage()) return;
    const snapshot = this.serializeWorkspaceState();
    const dirty = Boolean(snapshot.addressDraft);
    const key = JSON.stringify({ snapshot, dirty });
    if (key === this.lastWorkspaceStateKey) return;
    this.lastWorkspaceStateKey = key;
    writeHostState(this.host, snapshot, { dirty });
  }
  restoreSettingsState() {
    const saved = parseSettingsViewState(readHostState(this.host));
    if (!saved) return;
    this.pendingSettingsDraft = saved.chromePath;
    console.debug("browser.view_state.restored", { kind: "settings", hasDraft: true });
  }
  serializeSettingsState() {
    if (!this.settingsReady) {
      if (this.pendingSettingsDraft === null) return undefined;
      return { version: VIEW_STATE_VERSION, kind: "settings", draftFields: { chromePath: this.pendingSettingsDraft } };
    }
    const value = this.controls?.settingsInput?.value ?? "";
    if (value === this.savedChromePath) return undefined;
    return { version: VIEW_STATE_VERSION, kind: "settings", draftFields: { chromePath: value } };
  }
  persistSettingsState() {
    if (this.disposed || !this.settingsPage()) return;
    const snapshot = this.serializeSettingsState();
    const dirty = Boolean(snapshot);
    const key = JSON.stringify({ snapshot: snapshot ?? null, dirty });
    if (key === this.lastSettingsStateKey) return;
    this.lastSettingsStateKey = key;
    writeHostState(this.host, snapshot, { dirty });
  }
  serializeState() {
    if (this.disposed) return undefined;
    return this.settingsPage() ? this.serializeSettingsState() : this.serializeWorkspaceState();
  }
  updateAddressDraft(value) {
    this.addressDraft = value !== pageAddressValue(this.page()) ? value : "";
    this.persistWorkspaceState();
  }
  clearAddressDraft(syncInput = false) {
    this.addressDraft = "";
    if (syncInput) {
      this.updateAddress(true);
      if (this.controls?.address) this.controls.address.value = this.state.address;
    }
    this.persistWorkspaceState();
  }
  async dispose() {
    this.disposed = true; this.invalidateRefresh(); this.clearTimer(); this.clearComponentTimer(); this.releaseMouseButtons(); this.clearPendingMove(); window.removeEventListener("keydown", this.onEscape); window.removeEventListener("pointerdown", this.onPointerDown, true); window.removeEventListener("blur", this.onWindowBlur); document.removeEventListener("visibilitychange", this.onVisibilityChange); try { if (!this.settingsPage()) await this.teardownWorkspace(); } finally { this.root?.replaceChildren(); } console.debug("browser.frontend.disposed");
  }
  settingsPage() { return this.context.kind === "settings-page"; }
  async showRuntimeDiagnostics() {
    const session = this.session(); if (!session) return;
    const { diag, runtimeStatus: output, runtimeUpgrade } = this.controls; diag.hidden = false; runtimeUpgrade.hidden = true; output.textContent = "正在读取运行时诊断…"; this.render();
    try {
      const [runtime, diagnostics] = await Promise.all([this.rpc.readRuntime(session.id), this.rpc.runtimeDiagnostics(session.id)]);
      const current = runtime.session || {}; const chrome = diagnostics.chrome?.path || "未发现";
      output.textContent = [`契约：v${current.contractVersion ?? "未知"}`, `状态：${current.status || "未知"} · ${current.runtimeMode || "未知模式"}`, `Node：${diagnostics.node || "未就绪"}`, `Chrome：${chrome}`, `代理：${diagnostics.proxy || "未知"}`, `Bridge：${diagnostics.bridge || "未知"}`].join("\n");
      runtimeUpgrade.hidden = current.engineOwner === "plugin" && current.contractVersion >= 3;
    } catch (error) { output.textContent = `运行时诊断失败：${errorText(error)}`; runtimeUpgrade.hidden = true; }
  }
  async upgradeRuntimeSession() {
    const session = this.session(); if (!session) return;
    const button = this.controls.runtimeUpgrade; button.disabled = true;
    try { const result = await this.rpc.upgradeSession(session.id); this.controls.diag.hidden = false; this.controls.runtimeStatus.textContent = result.message || "旧会话已关闭；请创建新的 v3 浏览器会话。"; this.render(); await this.manualRefresh(); }
    catch (error) { this.controls.diag.hidden = false; this.controls.runtimeStatus.textContent = `升级会话失败：${errorText(error)}`; this.render(); }
    finally { button.disabled = false; }
  }
  async stopLoading() {
    const session = this.session(); const page = this.page(); if (!session?.live || !page) return;
    this.stopRequestedAt = Date.now(); try { await this.rpc.pageAction(session.id, page.id, "stop"); if (this.state.actionError) { this.state.actionError = ""; this.render(); } } catch (error) { this.fail(error, "action"); }
  }
  toggleMenu() { this.state.menuOpen = !this.state.menuOpen; this.render(); if (this.state.menuOpen) this.controls.menu.querySelector(".mi:not(:disabled)")?.focus({ preventScroll: true }); }
  closeMenu(refocus = false) { if (!this.state.menuOpen) return; this.state.menuOpen = false; this.render(); if (refocus) this.controls?.more.focus({ preventScroll: true }); }
  async copyText(text, button) {
    let copied = false; try { await navigator.clipboard.writeText(text); copied = true; } catch { const area = element("textarea"); area.value = text; area.style.cssText = "position:fixed;opacity:0"; document.body.append(area); area.select(); try { copied = document.execCommand("copy"); } catch { copied = false; } finally { area.remove(); button.focus({ preventScroll: true }); } }
    const label = button.querySelector("span"); if (label) { label.textContent = copied ? "已复制" : "复制失败"; window.setTimeout(() => { label.textContent = "复制"; }, 1500); }
  }
  binding() { return this.context.workspace?.binding || {}; }
  visible() { return !this.disposed && this.context.visible !== false && document.visibilityState !== "hidden"; }
  session() { return this.state.sessions.find((item) => item.id === this.state.sessionId) || null; }
  page() { return this.state.pages.find((item) => item.id === this.state.pageId) || null; }
  inputBusy() { return document.activeElement === this.controls?.keyboard || this.pressedKeys.size > 0 || this.mouseButtons !== NO_MOUSE_BUTTONS; }
  surfaceKey(sessionId, pageId) { return `${sessionId}:${pageId}`; }
  clearComponentTimer() { if (this.componentTimer) window.clearTimeout(this.componentTimer); this.componentTimer = 0; }
  clearTimer() { if (this.timer) window.clearTimeout(this.timer); this.timer = 0; }
  clearPendingMove() { if (this.moveTimer) window.clearTimeout(this.moveTimer); this.moveTimer = 0; this.pendingMove = undefined; this.mouseButtons = 0; }
  clearSurfaceInput() { this.clearPendingMove(); this.mouseSurfaceId = ""; this.closingSurfaceId = ""; this.compositionCancelled ||= this.composing; this.composing = false; this.compositionSurfaceId = ""; if (this.controls?.keyboard) this.controls.keyboard.value = ""; this.pressedKeys.clear(); this.inputTail = Promise.resolve(); } activeModifierMask() { return [...this.pressedKeys.values()].reduce((mask, input) => mask | (input.modifiers || 0), 0); } releasePressedKeys() { const held = [...this.pressedKeys.values()]; this.pressedKeys.clear(); held.forEach((input) => void this.sendInput({ ...input, event_type: "up", auto_repeat: false })); }
  invalidateRefresh() { this.revision += 1; if (this.refreshing) this.refreshQueued = true; }
  schedule(delay) { this.clearTimer(); if (this.visible() && !this.state.pollError) this.timer = window.setTimeout(() => void this.refresh(), delay); }
  clearSurfaceError() { this.surfaceErrorKey = ""; this.state.surfaceError = ""; if (["error", "closed"].includes(this.state.surfaceState)) this.state.surfaceState = ""; }
  async teardownWorkspace(visibilityRevision) { try { await this.setFocus(false); } finally { if (visibilityRevision === undefined || visibilityRevision === this.visibilityRevision && !this.visible()) await this.closeSurface(); } }
  async resetPages() {
    this.clearSurfaceError(); this.closingPages.clear(); this.addressDraft = ""; Object.assign(this.state, { pages: [], groups: [], pageId: null, pageUrl: null, pending: null, observed: null, address: "" }); await this.closeSurface();
  }
  async handleVisibilityChange() {
    const visibilityRevision = ++this.visibilityRevision;
    if (!this.visible()) { this.clearTimer(); this.releaseMouseButtons(); this.clearPendingMove(); await this.teardownWorkspace(visibilityRevision); if (visibilityRevision === this.visibilityRevision && !this.visible()) { this.render(); console.debug("browser.workspace.hidden"); } return; }
    console.debug("browser.workspace.visible"); await this.manualRefresh();
  }
  async refresh() {
    if (this.refreshing) { this.refreshQueued = true; return this.refreshLoopPromise; }
    if (!this.visible() || this.state.pollError) return;
    this.refreshing = true; this.refreshQueued = false; this.refreshLoopPromise = this.runRefreshLoop(); await this.refreshLoopPromise;
  }
  async runRefreshLoop() {
    try { do { this.refreshChain = this.refreshOnce(); await this.refreshChain; if (this.refreshQueued && this.visible()) this.refreshQueued = false; else break; } while (true); } finally { this.refreshing = false; }
  }
  async refreshOnce() {
    const id = ++this.revision;
    try {
      const sessions = items(await this.rpc.sessionsList(), "浏览器会话"); if (id !== this.revision) return;
      this.state.sessions = sessions; this.state.loading = false;
      const next = selectSession(sessions, this.state.sessionId, this.binding().assignmentId || this.binding().runId, this.state.userSelected);
      if (next !== this.state.sessionId) {
        if (!sessions.some((item) => item.id === this.state.sessionId)) this.state.userSelected = false;
        this.state.sessionId = next; this.state.actionError = ""; await this.resetPages(); this.persistWorkspaceState();
      }
      const session = this.session(); await this.refreshComponent(id, !session?.live); if (id !== this.revision) return;
      if (!session?.live) { this.state.pollError = ""; await this.resetPages(); this.persistWorkspaceState(); this.render(); this.schedule(componentActive(this.state.component) ? COMPONENT_POLL_MS : sessions.some((item) => item.live) ? LIVE_SESSION_POLL_MS : CLOSED_SESSION_POLL_MS); return; }
      await this.refreshPages(session, id); if (id !== this.revision) return; this.state.pollError = ""; this.render(); this.schedule(PAGE_POLL_MS);
    } catch (error) { if (id === this.revision) { this.state.loading = false; this.fail(error, "sync"); } }
  }
  async refreshPages(session, revision) {
    const snapshot = await this.rpc.pagesList(session.id); if (revision !== this.revision) return;
    if (!Array.isArray(snapshot?.pages) || !Array.isArray(snapshot.groups)) throw new Error("浏览器页面响应格式无效");
    const opened = this.state.observed && this.state.pageId ? snapshot.pages.find((page) => !this.state.observed.has(page.id) && page.opener_id === this.state.pageId)?.id : null;
    this.state.observed = new Set(snapshot.pages.map((page) => page.id)); this.state.pages = snapshot.pages; this.state.groups = snapshot.groups;
    const pending = this.state.pending?.expiresAt > Date.now() ? this.state.pending.pageId : null; if (!pending || snapshot.pages.some((page) => page.id === pending)) this.state.pending = null;
    const busy = this.inputBusy(); const adoptPopup = opened && !busy;
    if (adoptPopup) this.state.follow = false; const next = selectPage(snapshot.pages, snapshot.groups, this.state.pageId, busy ? false : this.state.follow, adoptPopup ? opened : pending);
    if (next !== this.state.pageId) { this.state.pageId = next; this.addressDraft = ""; this.state.actionError = ""; this.clearSurfaceError(); }
    this.updateAddress(); this.persistWorkspaceState(); await this.ensureSurface();
  }
  updateAddress(force = false) {
    const page = this.page(); const url = page?.url || null;
    if (url === this.state.pageUrl && !force && this.addressEditPageId === this.state.pageId) return;
    const previousUrl = this.state.pageUrl; this.state.pageUrl = url;
    const editing = document.activeElement === this.controls?.address;
    if (editing && this.addressEditPageId === this.state.pageId) return;
    const pageUrl = pageAddressValue(page);
    if (this.addressDraft && !force) {
      const urlNavigated = previousUrl !== null && url !== previousUrl;
      if (!urlNavigated && this.addressDraft !== pageUrl) { this.state.address = this.addressDraft; return; }
      this.addressDraft = ""; this.persistWorkspaceState();
    }
    this.state.address = pageUrl;
    if (editing) { this.controls.address.value = this.state.address; this.addressEditPageId = this.state.pageId; }
  }
  async refreshComponent(revision, force) {
    if (!force && !componentActive(this.state.component)) return;
    try { const result = await this.rpc.readSettings(); if (revision !== this.revision) return; this.state.component = parseComponent(result?.component); if (!componentActive(this.state.component) || this.state.component.phase !== "failed") this.state.componentError = ""; }
    catch (error) { console.warn("browser.component.read.failed", { message: errorText(error) }); }
  }
  async retryComponent() {
    if (this.state.componentBusy || this.disposed) return; const key = this.key; this.state.componentBusy = true; this.state.componentError = ""; this.render(); console.info("browser.component.retry.started");
    try { await this.rpc.createSession(); console.info("browser.component.retry.completed"); }
    catch (error) { if (this.key === key) this.state.componentError = errorText(error); console.warn("browser.component.retry.failed", { message: errorText(error) }); }
    finally { this.state.componentBusy = false; if (!this.disposed) { this.render(); await this.manualRefresh(); } }
  }
  async manualRefresh() {
    this.state.pollError = ""; this.clearTimer(); if (this.refreshing) { this.invalidateRefresh(); await this.refreshLoopPromise; return; } await this.refresh();
  }
  fail(error, stage) { console.error(`browser.${stage}.failed`, { message: errorText(error) }); if (stage === "sync") this.state.pollError = errorText(error); else this.state.actionError = errorText(error); this.render(); }
  async action(name, operation) {
    const startedAt = performance.now(); const scope = { key: this.key, sessionId: this.state.sessionId, pageId: this.state.pageId }; const current = () => this.key === scope.key && this.state.sessionId === scope.sessionId && this.state.pageId === scope.pageId; this.state.busy = name; this.render(); console.info("browser.action.started", { action: name });
    try { await operation(scope); if (current()) { this.state.actionError = ""; await this.manualRefresh(); console.info("browser.action.completed", { action: name, elapsedMs: Math.round(performance.now() - startedAt) }); } }
    catch (error) { if (current() && Date.now() - this.stopRequestedAt < 5000 && /ERR_ABORTED|aborted|interrupted/i.test(errorText(error))) console.info("browser.action.stopped", { action: name }); else if (current()) this.fail(error, "action"); else console.error("browser.action.stale_failed", { action: name, message: errorText(error) }); } finally { this.state.busy = ""; if (!this.disposed) this.render(); }
  }
  async chooseSession(id) {
    this.invalidateRefresh(); this.state.userSelected = true; this.state.sessionId = id; this.state.follow = true; this.state.actionError = ""; await this.resetPages(); this.persistWorkspaceState(); console.info("browser.session.selected", { source: "user" }); await this.manualRefresh();
  }
  async choosePage(id) {
    if (this.closingPages.has(id)) return;
    const session = this.session(); if (!session?.live) return;
    await this.rpc.selectPage(session.id, id);
    this.state.pending = null; this.state.follow = false; this.state.pageId = id; this.addressDraft = ""; this.state.actionError = ""; this.clearSurfaceError(); this.updateAddress(); this.persistWorkspaceState(); console.info("browser.page.selected", { source: "user" }); await this.ensureSurface(); this.render();
  }
  async createPage() {
    const session = this.session(); const key = this.key; if (!session?.live) return;
    await this.action("new", async (scope) => { const result = await this.rpc.createPage(session.id); if (this.key !== key || this.session()?.id !== session.id || this.state.pageId !== scope.pageId) return; this.state.pending = { pageId: result.page_id, expiresAt: Date.now() + NEW_PAGE_GRACE_MS }; this.state.follow = false; this.state.pageId = result.page_id; this.addressDraft = ""; scope.pageId = result.page_id; this.clearSurfaceError(); this.persistWorkspaceState(); });
  }
  async navigate() {
    const session = this.session(); const page = this.page(); if (!session?.live || !page) return;
    if (this.addressEditPageId && this.addressEditPageId !== page.id) { this.addressEditPageId = null; this.clearAddressDraft(true); return; }
    const address = this.state.address;
    await this.action("navigate", async () => {
      await this.rpc.navigatePage(session.id, page.id, normalizeUrl(address));
      if (this.state.pageId === page.id && this.state.address === address) { this.addressDraft = ""; this.persistWorkspaceState(); }
    });
  }
  async pageAction(action) {
    const session = this.session(); const page = this.page(); if (!session?.live || !page) return;
    await this.action(action, () => this.rpc.pageAction(session.id, page.id, action));
  }
  async closePage(id) {
    const session = this.session(); const key = this.key; if (!session?.live || this.closingPages.has(id)) return; const next = this.state.pageId === id ? pageAfterClose(this.state.pages, id) : null;
    this.closingPages.add(id); this.render();
    try {
      await this.action("close", async (scope) => {
        await this.rpc.closePage(session.id, id);
        if (this.key !== key || this.session()?.id !== session.id) return;
        if (next && this.state.pageId === id) { this.state.follow = false; this.state.pageId = next; this.addressDraft = ""; this.clearSurfaceError(); this.updateAddress(); this.persistWorkspaceState(); }
        scope.key = this.key; scope.sessionId = this.state.sessionId; scope.pageId = this.state.pageId;
      });
    } finally { this.closingPages.delete(id); if (!this.disposed) this.render(); }
  }
  async closeSurface(clearState = true, invalidate = true) { if (this.surfaceTeardownPromise) return this.surfaceTeardownPromise; this.surfaceTeardownPromise = this.closeSurfaceNow(clearState, invalidate).finally(() => { this.surfaceTeardownPromise = undefined; }); return this.surfaceTeardownPromise;
  } async closeSurfaceNow(clearState = true, invalidate = true) {
    const surface = this.surface; const subscription = this.subscription; const heldKeys = [...this.pressedKeys.values()]; const heldModifiers = this.activeModifierMask(); this.pressedKeys.clear(); this.closingSurfaceId = this.mouseSurfaceId || surface?.id || ""; const release = this.releaseMouseButtons({ modifiers: heldModifiers, propagate: true }); this.surface = undefined; this.subscription = undefined; if (invalidate) this.surfaceGeneration += 1; this.frameViewport = undefined; this.frameSurfaceId = ""; this.controls?.canvas && (this.controls.canvas.hidden = true); const releaseKeys = async () => { for (const input of heldKeys) await this.rpc.sendSurfaceInput(surface.id, { ...input, event_type: "up", auto_repeat: false }); }; const keyRelease = surface ? this.inputTail.then(releaseKeys, releaseKeys) : Promise.resolve(); const results = await Promise.allSettled([keyRelease, release]); this.clearSurfaceInput(); subscription?.dispose?.(); if (clearState) this.state.surfaceState = ""; await this.closeNativeSurface(surface); const failure = results.find((result) => result.status === "rejected"); if (failure) throw failure.reason;
  } closeNativeSurface(surface) { if (!surface) return this.surfaceCloseTail; const existing = this.surfaceClosePromises.get(surface.id); if (existing) return existing; const close = async () => { console.debug("browser.surface.close.started", { pageId: surface.pageId }); await this.rpc.closeSurface(surface.id); }; const operation = this.surfaceCloseTail.then(close, close); const presentation = this.presentationTails.get(surface.id); this.surfaceClosePromises.set(surface.id, operation); void operation.then(() => { this.orphanedSurfaces.delete(surface.id); this.clearSurfaceTails(surface.id, operation, presentation); }, () => { this.orphanedSurfaces.set(surface.id, { id: surface.id, pageId: surface.pageId }); this.clearSurfaceTails(surface.id, operation, presentation); }); this.surfaceCloseTail = operation.catch((error) => console.error("browser.surface.close.failed", { message: errorText(error) })); return operation; }
  clearSurfaceTails(surfaceId, operation, presentation) { if (this.surfaceClosePromises.get(surfaceId) === operation) this.surfaceClosePromises.delete(surfaceId); if (this.presentationTails.get(surfaceId) === presentation) this.presentationTails.delete(surfaceId); }
  async closeOrphanedSurfaces() { const results = await Promise.allSettled([...this.orphanedSurfaces.values()].map((surface) => this.closeNativeSurface(surface))); const failure = results.find((result) => result.status === "rejected"); if (failure) throw failure.reason; }
  surfaceRequestCurrent(generation, sessionId, pageId) { return generation === this.surfaceGeneration && this.visible() && this.session()?.id === sessionId && this.page()?.id === pageId; }
  async ensureSurface() { const run = () => this.ensureSurfaceNow(); this.surfaceTransitionTail = this.surfaceTransitionTail.then(run, run); return this.surfaceTransitionTail; } async ensureSurfaceNow() {
    const session = this.session(); const page = this.page(); if (!this.visible() || !session?.live || !page) { await this.closeSurface(); return; }
    const key = this.surfaceKey(session.id, page.id); if (this.surface?.pageId === page.id && this.surface.sessionId === session.id) return; if (this.surfaceErrorKey === key) return;
    const generation = ++this.surfaceGeneration; await this.closeSurface(true, false); if (generation !== this.surfaceGeneration) return; this.state.surfaceState = "connecting"; this.state.surfaceError = ""; this.render(); console.info("browser.surface.open.started", { pageId: page.id });
    try {
      const result = await this.rpc.openSurface(session.id, page.id);
      if (!this.surfaceRequestCurrent(generation, session.id, page.id)) { await this.closeNativeSurface({ id: result.surfaceId, pageId: page.id }); return; }
      this.surface = { id: result.surfaceId, stream: result.stream, pageId: page.id, sessionId: session.id }; this.nextFrameAckAt = 0;
      this.subscription = this.rpc.onData(result.stream, (raw) => { const tail = this.presentationTails.get(result.surfaceId) || Promise.resolve(); const next = tail.then(() => this.present(raw, result.surfaceId), () => this.present(raw, result.surfaceId)).catch((error) => this.failSurface(error, result.surfaceId)); this.presentationTails.set(result.surfaceId, next); void next.then(() => this.clearPresentationTail(result.surfaceId, next), () => this.clearPresentationTail(result.surfaceId, next)); });
      await this.rpc.readySurface(result.surfaceId);
      if (!this.surfaceRequestCurrent(generation, session.id, page.id) || this.surface?.id !== result.surfaceId) {
        const stale = this.surface?.id === result.surfaceId ? this.surface : undefined;
        if (stale) { this.surface = undefined; this.subscription?.dispose?.(); this.subscription = undefined; this.frameViewport = undefined; this.frameSurfaceId = ""; this.clearSurfaceInput(); }
        const teardown = this.surfaceTeardownPromise;
        if (teardown) await teardown;
        else await this.closeNativeSurface(stale || { id: result.surfaceId, pageId: page.id });
        return;
      }
      console.info("browser.surface.open.completed", { pageId: page.id });
    } catch (error) { if (generation !== this.surfaceGeneration || this.session()?.id !== session.id || this.page()?.id !== page.id) return; await this.failSurface(error, undefined, generation); }
  }
  async retrySurface() { await this.closeOrphanedSurfaces(); this.clearSurfaceError(); await this.ensureSurface(); }
  async acknowledgeFrame(surfaceId) {
    const delay = Math.max(0, this.nextFrameAckAt - performance.now()); if (delay) await new Promise((resolve) => window.setTimeout(resolve, delay));
    if (this.surface?.id !== surfaceId) return; this.nextFrameAckAt = performance.now() + FRAME_ACK_INTERVAL_MS; await this.rpc.acknowledgeSurface(surfaceId);
  }
  async present(raw, surfaceId) {
    if (!this.controls || this.surface?.id !== surfaceId) return; const event = parseEvent(raw);
    if (event) { await this.presentEvent(event, surfaceId); return; }
    const frame = parseFrame(raw); if (!frame) throw new Error("未知的浏览器画面数据"); await this.presentFrame(frame, surfaceId);
  }
  clearPresentationTail(surfaceId, tail) { if (this.presentationTails.get(surfaceId) === tail) this.presentationTails.delete(surfaceId); }
  async presentEvent(event, surfaceId) {
    if (event.kind === "error") throw new Error(event.message || "真实浏览器画面不可用");
    if (event.kind === "closed") { const surface = this.surface; if (!surface || surface.id !== surfaceId) return; this.subscription?.dispose?.(); this.subscription = undefined; this.surface = undefined; this.frameViewport = undefined; this.frameSurfaceId = ""; this.clearSurfaceInput(); this.surfaceErrorKey = this.surfaceKey(surface.sessionId, surface.pageId); this.state.surfaceState = "closed"; this.render(); return; }
    if (this.state.surfaceState !== "live") { this.state.surfaceState = "live"; this.render(); }
  }
  async presentFrame(frame, surfaceId) {
    try {
      const image = await createImageBitmap(new Blob([frame.jpeg], { type: "image/jpeg" })); if (this.surface?.id !== surfaceId) { image.close(); return; }
      if (image.width > MAX_FRAME_WIDTH || image.height > MAX_FRAME_HEIGHT) { image.close(); throw new Error("浏览器画面 JPEG 尺寸超出限制"); }
      const firstFrame = this.frameSurfaceId !== surfaceId; const canvas = this.controls.canvas; if (canvas.width !== image.width) canvas.width = image.width; if (canvas.height !== image.height) canvas.height = image.height; this.canvasContext ||= canvas.getContext("2d", { alpha: false }); this.canvasContext?.drawImage(image, 0, 0); image.close(); this.frameViewport = { width: frame.width, height: frame.height }; this.frameSurfaceId = surfaceId;
      if (firstFrame || this.state.surfaceState !== "live") { this.state.surfaceState = "live"; this.render(); }
    } finally { await this.acknowledgeFrame(surfaceId); }
  }
  async failSurface(error, surfaceId, generation) {
    if (generation !== undefined && generation !== this.surfaceGeneration) return; const surface = this.surface; if (surfaceId && surface?.id !== surfaceId) return;
    const key = surface ? this.surfaceKey(surface.sessionId, surface.pageId) : this.surfaceKey(this.state.sessionId, this.state.pageId); const current = !surface || surface.sessionId === this.state.sessionId && surface.pageId === this.state.pageId; this.surfaceErrorKey = key; console.error("browser.surface.failed", { message: errorText(error) });
    if (current) { this.state.surfaceState = "error"; this.state.surfaceError = errorText(error); this.frameViewport = undefined; this.frameSurfaceId = ""; this.render(); } if (surface) await this.closeSurface(false);
  }
  async setFocus(focus) {
    this.focusTarget = focus; const revision = ++this.focusRevision;
    const apply = async () => { try { await this.rpc.setPresentationFocus(focus); this.state.focus = focus; if (revision === this.focusRevision) this.render(); } catch (error) { if (revision !== this.focusRevision) return; this.focusTarget = this.state.focus; throw error; } };
    this.focusTail = this.focusTail.then(apply, apply); return this.focusTail;
  }
  releaseMouseButtons(options = {}) { const buttons = this.mouseButtons; const surfaceId = this.mouseSurfaceId || this.surface?.id; const move = this.takePendingMove(); const modifiers = options.modifiers ?? this.activeModifierMask(); this.mouseButtons = 0; this.mouseSurfaceId = ""; if (!buttons || !surfaceId) return Promise.resolve(); return this.queuePointer(surfaceId, [...(move ? [move] : []), ...mouseButtonReleases(buttons, this.lastPoint, modifiers)], options); }
  sendInput(input, surfaceId = this.surface?.id, options = {}) {
    if (!surfaceId || this.surface?.id !== surfaceId && this.closingSurfaceId !== surfaceId) return Promise.resolve(); const send = async () => { if (this.surface?.id !== surfaceId && this.closingSurfaceId !== surfaceId) return; try { await this.rpc.sendSurfaceInput(surfaceId, input); } catch (error) { if (options.propagate) throw error; void this.failSurface(error, surfaceId); } };
    this.inputTail = this.inputTail.then(send, send); return this.inputTail;
  }
  point(event) {
    const rect = this.controls.canvas.getBoundingClientRect(); const width = this.frameViewport?.width || VIEWPORT_WIDTH; const height = this.frameViewport?.height || VIEWPORT_HEIGHT;
    const point = { x: Math.max(0, Math.min(width, ((event.clientX - rect.left) / rect.width) * width)), y: Math.max(0, Math.min(height, ((event.clientY - rect.top) / rect.height) * height)) }; this.lastPoint = point; return point;
  }
  takePendingMove() { if (this.moveTimer) window.clearTimeout(this.moveTimer); this.moveTimer = 0; const input = this.pendingMove; this.pendingMove = undefined; return input; }
  queuePointer(surfaceId, inputs, options = {}) { let tail = Promise.resolve(); inputs.forEach((input) => { tail = this.sendInput(input, surfaceId, options); }); return tail; }
  queueMove(input) { this.pendingMove = input; if (this.moveTimer) return; this.moveTimer = window.setTimeout(() => void this.flushPendingMove(), POINTER_MOVE_MS); }
  async flushPendingMove() { const input = this.takePendingMove(); if (input) await this.queuePointer(this.surface?.id, [input]); }
  render() {
    if (!this.controls) return; const c = this.controls; const state = this.state; const session = this.session(); const page = this.page(); const live = Boolean(session?.live); const hasSessions = state.sessions.length > 0;
    const sessionKey = JSON.stringify([this.state.sessionId, this.state.sessions.map((item) => [item.id, item.live])]); if (sessionKey !== this.sessionControlsKey) { const focused = document.activeElement === this.controls.select; const options = this.state.sessionId ? this.state.sessions.map((item) => sessionOption(item, item.id === this.state.sessionId)) : [sessionOption(null, true), ...this.state.sessions.map((item) => sessionOption(item, false))]; this.controls.select.replaceChildren(...options); if (focused) this.controls.select.focus({ preventScroll: true }); this.sessionControlsKey = sessionKey; }
    c.chipText.textContent = session ? sessionLabel(session) : "未选择会话";
    const tabKey = JSON.stringify([this.state.pageId, this.state.busy, this.state.pages.map((item) => [item.id, item.title, item.url, this.closingPages.has(item.id)]), this.state.groups.map((item) => [item.current_page_id, item.owner])]); if (tabKey !== this.tabControlsKey) { const active = document.activeElement; const pageId = active?.closest?.(".tab")?.dataset.pageId; const className = active?.className; this.controls.tabs.replaceChildren(...this.state.pages.map((item) => pageTab(this, item))); if (pageId && (className === "tab-open" || className === "close")) { const restored = this.controls.tabs.querySelector(`.tab[data-page-id="${CSS.escape(pageId)}"] .${className}`); const tab = restored?.closest(".tab"); const target = restored && !restored.disabled ? restored : tab?.querySelector(".tab-open:not(:disabled)") || tab?.nextElementSibling?.querySelector(".tab-open:not(:disabled)") || tab?.previousElementSibling?.querySelector(".tab-open:not(:disabled)") || this.controls.tabs.querySelector(".tab-open:not(:disabled)") || (live && !this.state.busy ? this.controls.newTab : null); target?.focus({ preventScroll: true }); } this.tabControlsKey = tabKey; }
    const hasError = Boolean(state.pollError || state.actionError || state.surfaceError); c.dot.className = `dot${hasError ? " err" : live ? " live" : ""}`; c.tabbar.hidden = !hasSessions; c.nav.hidden = !live;
    c.more.setAttribute("aria-expanded", String(state.menuOpen)); c.more.classList.toggle("active", state.menuOpen); c.menu.hidden = !state.menuOpen; c.menuReread.disabled = !hasSessions; c.menuDiagnostics.disabled = !session; c.menuSize.textContent = `${this.frameViewport?.width || VIEWPORT_WIDTH} × ${this.frameViewport?.height || VIEWPORT_HEIGHT}`;
    if (document.activeElement !== c.address) c.address.value = state.address;
    c.follow.classList.toggle("active", state.follow); c.follow.setAttribute("aria-pressed", String(state.follow));
    this.loading = live && Boolean(page) && (["navigate", "back", "forward", "reload"].includes(state.busy) || state.surfaceState === "connecting"); setIcon(c.reload, this.loading ? "x" : "rotateCw"); const reloadLabel = this.loading ? "停止加载" : "刷新页面"; c.reload.setAttribute("aria-label", reloadLabel); c.reload.title = reloadLabel; c.progress.hidden = !this.loading;
    c.address.disabled = Boolean(state.busy); c.canvas.hidden = !live || !page || this.frameSurfaceId !== this.surface?.id;
    const kind = state.loading ? "loading" : !hasSessions ? "none" : !live ? "ended" : !page ? "nopage" : state.surfaceError || ["error", "closed"].includes(state.surfaceState) ? "unavailable" : c.canvas.hidden ? "connecting" : ""; if (kind !== this.emptyKind) { this.emptyKind = kind; c.empty.replaceChildren(...(kind ? emptyNodes(kind) : [])); } c.empty.hidden = !kind;
    this.renderNotice(); c.notices.hidden = c.notice.hidden && c.diag.hidden; c.component.show(state.component, { busy: state.componentBusy, error: state.componentError });
    c.newTab.disabled = !live || Boolean(state.busy); const newTabLabel = !live ? "浏览器会话未运行，无法新建标签页" : state.busy ? "浏览器正在处理操作" : "新建浏览器标签页"; c.newTab.setAttribute("aria-label", newTabLabel); c.newTab.title = newTabLabel;
    c.actions.forEach((button) => { button.disabled = !live || !page || Boolean(state.busy); }); c.reload.disabled = !live || !page || (Boolean(state.busy) && !this.loading);
  }
  renderNotice() {
    const c = this.controls; const state = this.state;
    const failure = state.pollError ? { title: firstLine(state.pollError), detail: state.pollError, retry: "重试", retryAction: () => void this.manualRefresh() } : state.actionError ? { title: firstLine(state.actionError), detail: state.actionError, retry: "关闭", retryAction: () => { this.state.actionError = ""; this.render(); } } : state.surfaceError ? { title: `画面连接失败：${firstLine(state.surfaceError)}`, detail: state.surfaceError, retry: "重新连接", retryAction: () => void this.retrySurface().catch((error) => void this.failSurface(error)) } : state.surfaceState === "closed" ? { title: "页面连接已关闭", detail: "", retry: "重新连接", retryAction: () => void this.retrySurface().catch((error) => void this.failSurface(error)) } : null;
    const detail = failure?.detail || ""; if (detail !== this.noticeDetail) { this.noticeDetail = detail; state.detailOpen = false; }
    const expandable = Boolean(failure) && (detail.trim().includes("\n") || detail.length > 60); const open = expandable && state.detailOpen;
    const key = JSON.stringify([failure?.title, detail, failure?.retry, open]); c.notice.hidden = !failure; if (key === this.noticeKey) return; this.noticeKey = key; if (!failure) { c.notice.replaceChildren(); return; }
    const line = element("div", "nline"); line.append(lucideIcon("triangleAlert"), Object.assign(element("b", "ntitle", failure.title), { title: failure.title }));
    if (expandable) { const toggle = element("button", "btn"); toggle.type = "button"; toggle.setAttribute("aria-expanded", String(open)); toggle.append(element("span", "", "详情"), lucideIcon(open ? "chevronUp" : "chevronDown")); toggle.onclick = () => { state.detailOpen = !state.detailOpen; this.render(); }; line.append(toggle); }
    const retry = element("button", "btn fill", failure.retry); retry.type = "button"; retry.onclick = failure.retryAction; line.append(retry); c.notice.replaceChildren(line);
    if (open) { const pre = element("pre", "detail", detail.trim()); pre.tabIndex = 0; const foot = element("div", "nfoot"); const copy = element("button", "btn"); copy.type = "button"; copy.append(lucideIcon("copy"), element("span", "", "复制")); copy.onclick = () => void this.copyText(detail, copy); foot.append(copy); c.notice.append(pre, foot); }
  }
  buildWorkspace() {
    this.root.replaceChildren(element("style", "", workspaceCss)); this.controls = workspaceControls(this); this.root.append(this.controls.app); window.addEventListener("keydown", this.onEscape); window.addEventListener("pointerdown", this.onPointerDown, true); window.addEventListener("blur", this.onWindowBlur); document.addEventListener("visibilitychange", this.onVisibilityChange); this.render();
  }
  buildSettings() {
    this.root.replaceChildren(element("style", "", css)); this.controls = settingsControls(this); this.root.append(this.controls.app); void this.loadSettings();
  }
  async loadSettings() {
    const revision = ++this.settingsRevision; this.clearComponentTimer(); this.state.component = null; this.controls.component.show(null); this.settingsReady = false; this.controls.settingsInput.disabled = true; this.controls.settingsSave.disabled = true; this.controls.settingsRetry.hidden = true; this.settingsMessage("正在读取浏览器路径…", false);
    try {
      const result = await this.rpc.readSettings(); if (revision !== this.settingsRevision) return;
      this.savedChromePath = result.chromePath || "";
      const draft = this.pendingSettingsDraft; this.pendingSettingsDraft = null;
      this.controls.settingsInput.value = draft !== null ? draft : this.savedChromePath;
      this.settingsReady = true; this.controls.settingsInput.disabled = false; this.controls.settingsSave.disabled = false; this.settingsMessage("", false);
      this.persistSettingsState(); this.showSettingsComponent(result?.component, revision); console.info("browser.settings.read.completed");
    }
    catch (error) { if (revision !== this.settingsRevision) return; this.settingsMessage(`读取浏览器路径失败：${errorText(error)}`, true); this.controls.settingsRetry.hidden = false; console.error("browser.settings.read.failed", { message: errorText(error) }); }
  }
  showSettingsComponent(raw, revision) {
    if (revision !== this.settingsRevision || this.disposed) return; this.state.component = parseComponent(raw); this.controls.component.show(this.state.component, { hint: COMPONENT_RETRY_HINT });
    if (componentActive(this.state.component) && this.state.component.phase !== "failed") this.componentTimer = window.setTimeout(() => void this.pollSettingsComponent(revision), COMPONENT_POLL_MS);
  }
  async pollSettingsComponent(revision) {
    this.componentTimer = 0; if (revision !== this.settingsRevision || this.disposed) return;
    try { const result = await this.rpc.readSettings(); this.showSettingsComponent(result?.component, revision); }
    catch (error) { console.warn("browser.component.read.failed", { message: errorText(error) }); if (revision === this.settingsRevision && !this.disposed) this.componentTimer = window.setTimeout(() => void this.pollSettingsComponent(revision), COMPONENT_POLL_MS); }
  }
  settingsMessage(message, failed) { this.controls.settingsStatus.textContent = message; this.controls.settingsStatus.classList.toggle("error", failed); }
  async saveSettings() {
    if (!this.settingsReady) return;
    let chromePath;
    try { chromePath = validateChromePath(this.controls.settingsInput.value); }
    catch (error) { this.settingsMessage(errorText(error), true); return; }
    const revision = this.settingsRevision; const button = this.controls.settingsSave; button.disabled = true; this.controls.settingsInput.disabled = true; this.settingsMessage("正在保存…", false); console.info("browser.settings.save.started");
    try {
      const result = await this.rpc.writeSettings(chromePath); if (revision !== this.settingsRevision) return;
      this.savedChromePath = result.chromePath || ""; this.pendingSettingsDraft = null;
      this.controls.settingsInput.value = this.savedChromePath; this.persistSettingsState();
      this.settingsMessage("浏览器路径已保存；新建浏览器会话时生效", false); console.info("browser.settings.save.completed");
    }
    catch (error) { if (revision !== this.settingsRevision) return; this.settingsMessage(`保存浏览器路径失败：${errorText(error)}`, true); console.error("browser.settings.save.failed", { message: errorText(error) }); } finally { if (revision === this.settingsRevision) { this.controls.settingsInput.disabled = false; button.disabled = false; } }
  }
}
function sessionOption(session, selected) { if (!session) { const option = element("option", "", "未匹配当前浏览器会话"); option.value = ""; option.disabled = true; option.selected = true; return option; } const option = element("option", "", sessionLabel(session)); option.value = session.id; option.selected = selected; return option; }
function pageTab(controller, page) {
  const tab = element("div", `tab${page.id === controller.state.pageId ? " active" : ""}`); const open = element("button", "tab-open"); const close = element("button", "close");
  const closing = controller.closingPages.has(page.id); tab.dataset.pageId = page.id; open.type = "button"; open.disabled = closing; if (page.id === controller.state.pageId) open.setAttribute("aria-current", "page"); open.append(lucideIcon("globe"), element("span", "label", pageLabel(page)));
  const groups = controller.state.groups.filter((group) => group.current_page_id === page.id); if (groups.length) open.append(element("em", "owner", groups.some((group) => group.owner === "parent") ? "主" : "子"));
  open.onclick = () => void controller.choosePage(page.id).catch((error) => controller.fail(error, "page-select")); close.type = "button"; close.setAttribute("aria-label", `关闭 ${pageLabel(page)}`); close.title = close.getAttribute("aria-label"); close.append(lucideIcon("x")); close.disabled = !controller.session()?.live || Boolean(controller.state.busy) || closing; close.onclick = () => void controller.closePage(page.id); tab.append(open, close); return tab;
}
function icon(name, label, handler) {
  const button = element("button", "icon"); button.type = "button"; button.setAttribute("aria-label", label); button.title = label; button.append(lucideIcon(name)); button.dataset.icon = name; button.onclick = handler; return button;
}
function menuItem(symbol, label, handler) { const item = element("button", "mi"); item.type = "button"; item.setAttribute("role", "menuitem"); item.append(lucideIcon(symbol), element("span", "", label)); item.onclick = handler; return item; }
function workspaceControls(controller) {
  const app = element("main", "app"); const tabbar = element("div", "tabbar"); const tabs = element("div", "tabs"); tabs.setAttribute("role", "group"); tabs.setAttribute("aria-label", "浏览器标签页");
  const newTab = element("button", "new"); newTab.type = "button"; newTab.setAttribute("aria-label", "新建浏览器标签页"); newTab.title = newTab.getAttribute("aria-label"); newTab.append(lucideIcon("plus")); newTab.onclick = () => void controller.createPage();
  const chip = element("div", "chip"); const dot = element("i", "dot"); const chipText = element("span", "chip-text"); const select = element("select"); select.setAttribute("aria-label", "浏览器会话"); select.onchange = () => void controller.chooseSession(select.value).catch((error) => controller.fail(error, "session-select")); chip.append(dot, chipText, lucideIcon("chevronDown"), select);
  const more = icon("ellipsis", "更多", () => controller.toggleMenu()); more.setAttribute("aria-haspopup", "menu"); more.setAttribute("aria-expanded", "false"); tabbar.append(tabs, newTab, element("span", "spacer"), chip, more);
  const nav = element("div", "nav"); const back = icon("arrowLeft", "浏览器后退", () => void controller.pageAction("back")); const forward = icon("arrowRight", "浏览器前进", () => void controller.pageAction("forward")); const reload = icon("rotateCw", "刷新页面", () => void (controller.loading ? controller.stopLoading() : controller.pageAction("reload")));
  const address = element("input"); address.placeholder = "输入授权范围内的 HTTP/HTTPS 地址"; address.setAttribute("aria-label", "浏览器地址"); address.onfocus = () => { controller.addressEditPageId = controller.state.pageId; }; address.oninput = () => { controller.state.address = address.value; controller.updateAddressDraft(address.value); if (controller.state.actionError) { controller.state.actionError = ""; controller.render(); } }; address.onblur = () => { controller.addressEditPageId = null; if (!controller.addressDraft) { controller.updateAddress(true); address.value = controller.state.address; } }; address.onkeydown = (event) => { if (event.key === "Escape" && controller.addressDraft) { event.preventDefault(); controller.clearAddressDraft(true); return; } if (event.key === "Enter" && !controller.state.busy) void controller.navigate(); };
  const follow = element("button", "follow"); follow.type = "button"; follow.setAttribute("aria-label", "跟随 Agent"); follow.title = "跟随 Agent 当前操作的页面"; follow.append(lucideIcon("radio"), element("span", "", "跟随 Agent")); follow.onclick = () => { controller.state.follow = !controller.state.follow; if (controller.state.follow) controller.state.pending = null; controller.persistWorkspaceState(); controller.render(); void controller.manualRefresh(); };
  const progress = element("div", "progress"); progress.hidden = true; nav.append(back, forward, reload, address, follow, progress);
  const component = componentPanel(() => controller.retryComponent()); const stage = element("div", "stage"); const canvas = element("canvas"); const keyboard = element("textarea", "keyboard"); const empty = element("div", "empty"); canvas.setAttribute("aria-label", "真实浏览器页面"); keyboard.setAttribute("aria-label", "浏览器键盘输入");
  const notices = element("div", "notices"); notices.hidden = true; const notice = element("div", "notice"); notice.setAttribute("role", "alert"); notice.hidden = true;
  const diag = element("div", "notice info"); diag.hidden = true; const diagLine = element("div", "nline"); const diagCopy = element("button", "btn"); diagCopy.type = "button"; diagCopy.append(lucideIcon("copy"), element("span", "", "复制")); const diagClose = icon("x", "关闭运行时诊断", () => { diag.hidden = true; controller.render(); }); diagLine.append(lucideIcon("info"), element("b", "ntitle", "运行时诊断"), diagCopy, diagClose);
  const runtimeStatus = element("pre", "detail"); runtimeStatus.tabIndex = 0; const runtimeUpgrade = element("button", "btn fill", "升级旧浏览器会话"); runtimeUpgrade.type = "button"; runtimeUpgrade.hidden = true; runtimeUpgrade.onclick = () => void controller.upgradeRuntimeSession(); diagCopy.onclick = () => void controller.copyText(runtimeStatus.textContent, diagCopy); const diagFoot = element("div", "nfoot"); diagFoot.append(runtimeUpgrade); diag.append(diagLine, runtimeStatus, diagFoot); notices.append(notice, diag);
  bindSurfaceInput(controller, canvas, keyboard); stage.append(canvas, keyboard, empty, notices);
  const menu = element("div", "menu"); menu.setAttribute("role", "menu"); menu.setAttribute("aria-label", "更多"); menu.hidden = true; const menuReread = menuItem("refreshCw", "重新读取会话", () => { controller.closeMenu(true); void controller.manualRefresh(); }); const menuDiagnostics = menuItem("info", "运行时诊断", () => { controller.closeMenu(true); void controller.showRuntimeDiagnostics(); }); const menuSize = element("span", "", `${VIEWPORT_WIDTH} × ${VIEWPORT_HEIGHT}`); const sizeRow = element("div", "mrow"); sizeRow.append(element("span", "", "页面尺寸"), menuSize); menu.append(menuReread, menuDiagnostics, element("div", "msep"), sizeRow);
  menu.onkeydown = (event) => { if (event.key === "Tab") { event.preventDefault(); controller.closeMenu(true); return; } if (!["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return; event.preventDefault(); const items = [...menu.querySelectorAll(".mi:not(:disabled)")]; if (!items.length) return; const at = items.indexOf(document.activeElement); const next = event.key === "Home" ? 0 : event.key === "End" ? items.length - 1 : (at + (event.key === "ArrowDown" ? 1 : items.length - 1)) % items.length; items[next].focus({ preventScroll: true }); };
  more.onkeydown = (event) => { if (event.key === "ArrowDown" && !controller.state.menuOpen) { event.preventDefault(); controller.toggleMenu(); } };
  app.append(tabbar, nav, component.node, stage, menu);
  return { app, tabbar, nav, select, chipText, dot, more, menu, menuReread, menuDiagnostics, menuSize, tabs, newTab, address, follow, reload, progress, canvas, keyboard, empty, component, notices, notice, diag, runtimeStatus, runtimeUpgrade, actions: [back, forward] };
}
function bindSurfaceInput(controller, canvas, keyboard) {
  canvas.oncontextmenu = (event) => event.preventDefault();
  const pressMouse = (event, capture, clickCount) => { const mask = mouseButtonMask(event.button); const surfaceId = controller.surface?.id; if (!mask || !surfaceId || controller.mouseButtons & mask) return; const move = controller.takePendingMove(); controller.mouseButtons = event.buttons; controller.mouseSurfaceId = surfaceId; if (capture) canvas.setPointerCapture(event.pointerId); keyboard.focus({ preventScroll: true }); const point = controller.point(event); void controller.queuePointer(surfaceId, [...(move ? [move] : []), { kind: "mouse", event_type: "down", ...point, button: mouseButton(event.button), buttons: event.buttons, click_count: clickCount, modifiers: eventModifiers(event) }]); };
  canvas.onpointerdown = (event) => { if (event.pointerType === "mouse") { canvas.setPointerCapture(event.pointerId); keyboard.focus({ preventScroll: true }); return; } pressMouse(event, true, event.detail || 1); }; canvas.onmousedown = (event) => pressMouse(event, false, event.detail || 1);
  const releaseMouse = async (event) => { const mask = mouseButtonMask(event.button); if (!mask || !(controller.mouseButtons & mask)) return; const move = controller.takePendingMove(); const surfaceId = controller.mouseSurfaceId; controller.mouseButtons = event.buttons; if (!event.buttons) controller.mouseSurfaceId = ""; const point = controller.point(event); await controller.queuePointer(surfaceId, [...(move ? [move] : []), { kind: "mouse", event_type: "up", ...point, button: mouseButton(event.button), buttons: event.buttons, click_count: event.detail || 1, modifiers: eventModifiers(event) }]); };
  canvas.onmouseup = (event) => void releaseMouse(event); canvas.onpointercancel = (event) => { const buttons = controller.mouseButtons; const move = controller.takePendingMove(); const surfaceId = controller.mouseSurfaceId; controller.mouseButtons = NO_MOUSE_BUTTONS; controller.mouseSurfaceId = ""; if (!buttons) return; const point = controller.point(event); void controller.queuePointer(surfaceId, [...(move ? [move] : []), ...mouseButtonReleases(buttons, point, eventModifiers(event))]); };
  canvas.onpointermove = (event) => { if (event.buttons && event.buttons !== controller.mouseButtons) return; const point = controller.point(event); controller.queueMove({ kind: "mouse", event_type: "move", ...point, button: "none", buttons: event.buttons, modifiers: eventModifiers(event) }); }; canvas.onlostpointercapture = () => controller.releaseMouseButtons();
  canvas.onwheel = (event) => { event.preventDefault(); const move = controller.takePendingMove(); const point = controller.point(event); void controller.queuePointer(controller.surface?.id, [...(move ? [move] : []), { kind: "mouse", event_type: "wheel", ...point, button: "none", buttons: event.buttons || controller.mouseButtons, modifiers: eventModifiers(event), delta_x: event.deltaX, delta_y: event.deltaY }]); };
  keyboard.onkeydown = (event) => { if (event.isComposing || controller.composing || event.key === "Process") return; if (!controller.surface) return; if (controller.focusTarget && event.key === "Escape") { event.preventDefault(); event.stopPropagation(); void controller.setFocus(false).catch((error) => controller.fail(error, "presentation")); return; } const paste = (event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "v" || event.shiftKey && event.key === "Insert"; if (paste) return; const altGraph = event.getModifierState?.("AltGraph"); const printable = event.key.length === 1 && !event.metaKey && (!event.ctrlKey && !event.altKey || altGraph || event.altKey && !event.ctrlKey); if (!printable) event.preventDefault(); const key = event.code || event.key; const input = { kind: "key", event_type: "down", key: event.key, code: event.code, modifiers: eventModifiers(event), windows_virtual_key_code: event.keyCode, auto_repeat: event.repeat }; controller.pressedKeys.set(key, input); void controller.sendInput(input); };
  keyboard.onkeyup = (event) => { const key = event.code || event.key; if (!controller.pressedKeys.delete(key)) return; void controller.sendInput({ kind: "key", event_type: "up", key: event.key, code: event.code, modifiers: eventModifiers(event), windows_virtual_key_code: event.keyCode, auto_repeat: event.repeat }); };
  keyboard.onblur = () => controller.releasePressedKeys();
  keyboard.oncompositionstart = () => { controller.composing = true; controller.compositionCancelled = false; controller.compositionSurfaceId = controller.surface?.id || ""; }; keyboard.oncompositionend = (event) => { const accepted = !controller.compositionCancelled && controller.surface?.id === controller.compositionSurfaceId; controller.composing = false; controller.compositionCancelled = false; controller.compositionSurfaceId = ""; controller.ignoredText = event.data; if (accepted && event.data) controller.sendInput({ kind: "insert_text", text: event.data }); event.target.value = ""; };
  keyboard.onpaste = (event) => { event.preventDefault(); const text = event.clipboardData.getData("text/plain"); if (text) controller.sendInput({ kind: "insert_text", text }); event.target.value = ""; };
  keyboard.oninput = (event) => { if (controller.composing) return; const text = event.target.value; event.target.value = ""; if (controller.ignoredText === text) { controller.ignoredText = undefined; return; } controller.ignoredText = undefined; if (text) controller.sendInput({ kind: "insert_text", text }); };
}
function settingsControls(controller) { const app = element("main", "settings"); const title = element("h1", "", "自定义浏览器路径"); const description = element("p", "", "仅在自动发现的浏览器不适用时填写可执行文件路径；留空会使用系统默认发现结果。"); const form = element("div", "settings-form"); const settingsInput = element("input"); const settingsSave = element("button", "", "保存"); const retryButton = element("button", "", "重新读取"); const settingsStatus = element("div", "settings-status");
  const agent = navigator.userAgent; settingsInput.setAttribute("aria-label", "自定义 Chrome 路径"); settingsInput.placeholder = agent.includes("Windows") ? "C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe" : agent.includes("Mac") ? "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" : "/usr/bin/google-chrome"; settingsInput.oninput = () => { controller.persistSettingsState(); }; settingsSave.type = "button"; settingsSave.onclick = () => void controller.saveSettings(); retryButton.type = "button"; retryButton.hidden = true; retryButton.onclick = () => void controller.loadSettings(); const label = element("label", "", "自定义 Chrome 路径"); settingsInput.id = "chrome-path"; label.htmlFor = settingsInput.id; settingsInput.spellcheck = false; settingsSave.className = "primary"; form.append(settingsInput, settingsSave, retryButton); const component = componentPanel(); app.append(title, description, label, form, settingsStatus, component.node); return { app, settingsInput, settingsSave, settingsRetry: retryButton, settingsStatus, component };
} export function activate(host) { console.debug("browser.frontend.activated", { apiVersion: host.apiVersion }); const initialContext = host.context?.kind === "settings-page" ? host.context : host.context || {}; const controller = new BrowserController(browserRpc(host), initialContext, host); return { mount(root, context) { return controller.mount(root, context); }, update(context) { return controller.update(context); }, serializeState() { return controller.serializeState(); }, dispose() { return controller.dispose(); } }; }
