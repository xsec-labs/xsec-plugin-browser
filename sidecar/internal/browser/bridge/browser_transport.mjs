import path from 'node:path';
import { pathToFileURL } from 'node:url';
//! Install before executing agent page code. HTTP(S) stays on context routing;
//! transports without request-level ownership checks are unavailable.
// Transports the page cannot use. Worker and SharedWorker are also stopped at the target level by guardTargets, so a
// page where their globals cannot be replaced is still covered; the others have no second line of defense.
export const BLOCKED_TRANSPORTS = ['Worker', 'SharedWorker', 'WebTransport', 'RTCPeerConnection', 'webkitRTCPeerConnection'];
const TARGET_GUARDED = new Set(['Worker', 'SharedWorker']);

// Runs in the page (as an init script, and evaluated in pages already open), so it must be self-contained. It is
// idempotent and never throws: a page can carry the guard already (a second bridge reconnecting to the same browser, even
// one of an older plugin version, an init script that ran before this evaluate) or a browser can ship a non-configurable global (a stealth Chromium), and
// both used to throw "Cannot redefine property" and take the bridge process down. It returns the names it could not
// block.
export function blockUninspectedTransports(names) {
  const unprotected = [];
  for (const name of names) {
    if (!(name in globalThis)) continue;
    let current = Object.getOwnPropertyDescriptor(globalThis, name);
    // Ours only if it also cannot be replaced: a page could otherwise pre-define a marked fake that stays writable. The
    // marker is page-controlled, so reading it may throw (a getter): that counts as not ours.
    // An earlier xSec bridge (a plugin version from before the marker existed) left the same locked class without it:
    // it is recognised by its source and by refusing to construct with our own SecurityError. A browser's native
    // constructor never matches the source check, so it is never constructed here.
    let ours = false;
    try {
      ours = !!current && !current.configurable && !current.writable && typeof current.value === 'function' &&
        (current.value.__xsecBlockedTransport === name || (() => {
          if (!Function.prototype.toString.call(current.value).includes('xSec does not support')) return false;
          try { new current.value(); } catch (error) {
            return error instanceof DOMException && error.name === 'SecurityError' &&
              error.message === `xSec does not support ${name} transport inspection`;
          }
          return false;
        })());
    } catch {}
    if (ours) continue;
    const blocked = class {
      constructor() { throw new DOMException(`xSec does not support ${name} transport inspection`, 'SecurityError'); }
    };
    Object.defineProperty(blocked, '__xsecBlockedTransport', { value: name });
    try {
      if (current && !current.configurable) {
        // Not redefinable. A writable data property can still be assigned; anything else stays as the browser made it.
        if (!current.writable) throw new TypeError(`${name} is not configurable`);
        globalThis[name] = blocked;
      } else {
        Object.defineProperty(globalThis, name, { configurable: false, writable: false, value: blocked });
      }
    } catch {}
    current = Object.getOwnPropertyDescriptor(globalThis, name);
    if (!current || current.value !== blocked) unprotected.push(name);
  }
  return unprotected;
}

// Runs in the page as an init script of each new document, so it must be self-contained. It removes the ambient Service
// Worker registration and messaging APIs as defense in depth; the CDP bypass stays the enforcement boundary. Idempotent and
// never throws: each bridge adds its own copy of this script to a browser context that other bridges share, so one document
// can run it twice. A method an earlier copy already locked cannot be redefined, so it is kept as it is.
export function blockServiceWorkerControl() {
  const replacements = [
    [globalThis.ServiceWorkerContainer?.prototype, 'register', () => Promise.reject(new DOMException(
      'xSec 受管浏览器不允许 Service Worker 注册', 'SecurityError'))],
    [globalThis.ServiceWorker?.prototype, 'postMessage', () => {
      throw new DOMException('xSec 受管浏览器不允许向 Service Worker 发送消息', 'SecurityError');
    }],
  ];
  for (const [prototype, name, value] of replacements) {
    if (!prototype || Object.getOwnPropertyDescriptor(prototype, name)?.configurable === false) continue;
    try {
      Object.defineProperty(prototype, name, { configurable: false, writable: false, value });
    } catch {}
  }
}

const WORKER_TARGETS = ['worker', 'shared_worker', 'service_worker'];
const protectedPages = new WeakMap();
let browserControl;

async function stopWorker(session, attached) {
  const { targetInfo, sessionId } = attached;
  if (targetInfo.type !== 'worker') {
    const result = await browserControl.send('Target.closeTarget', { targetId: targetInfo.targetId });
    if (!result.success) throw new Error('cannot close unsupported Service Worker');
    return;
  }
  await session.send('Target.sendMessageToTarget', {
    sessionId, message: JSON.stringify({id: 1, method: 'Runtime.evaluate', params: {expression: 'self.close()'}}),
  });

}

async function guardTargets(session, browserLevel = false) {
  session.on('Target.attachedToTarget', attached => {
    void stopWorker(session, attached).catch(async error => {
      await browserControl.send('Browser.close');
      throw new Error(`unsupported transport protection failed; browser closed: ${error.message}`);
    });
  });
  await session.send('Target.setAutoAttach', {
    autoAttach: true, waitForDebuggerOnStart: true, flatten: browserLevel,
    filter: [...(browserLevel ? ['shared_worker', 'service_worker'] : WORKER_TARGETS).map(type => ({ type })), { exclude: true }],
  });
}

export function protectPage(context, page) {
  if (!protectedPages.has(page)) {
    watchPage(page);
    const protection = (async () => {
      const session = await context.newCDPSession(page);
      await guardTargets(session);
    })();
    protectedPages.set(page, protection);
    // A failed protection is forgotten, so the next call tries the page again.
    protection.catch(() => protectedPages.delete(page));
  }
  return protectedPages.get(page);
}

// Evaluates the guard in every frame of a page and closes the page when a transport without a target-level guard could
// not be blocked: it must not keep running agent code with an open transport. Idempotent, never throws. The init script
// covers each new document, but its result is discarded, so this check is what makes failure close the page: it runs for
// pages open at install time, on every navigation of a page (watchPage) and before every bridge command (run).
export async function verifyPageTransports(page) {
  if (page.isClosed()) return false;
  const unprotected = [];
  for (const frame of page.frames()) {
    try {
      unprotected.push(...await frame.evaluate(blockUninspectedTransports, BLOCKED_TRANSPORTS));
    } catch (error) {
      // A frame that went away or navigated meanwhile: its next document runs the init script and is checked again.
      console.error(`xSec transport guard skipped a frame: ${error.message}`);
    }
  }
  const open = unprotected.filter(name => !TARGET_GUARDED.has(name));
  if (open.length === 0) return true;
  console.error(`xSec transport guard cannot block ${open.join(', ')} in a page; closing the page`);
  await page.close().catch(() => {});
  return false;
}

const watchedPages = new WeakSet();

// Re-checks a page whenever one of its frames navigates (new documents, iframes), so a transport the init script could
// not block cannot stay open in a document created after install.
export function watchPage(page) {
  if (watchedPages.has(page)) return;
  watchedPages.add(page);
  page.on('framenavigated', () => { void verifyPageTransports(page); });
}

const installedPolicies = new WeakMap();
const browserControls = new WeakMap();

// Installs the policy once per context. A repeated call, or one that overlaps a running install, gets the same promise,
// so it cannot stack a second init script, CDP session or WebSocket route on the first. A failed install is forgotten,
// so the next call runs it again.
export function installTransportPolicy(context) {
  if (!installedPolicies.has(context)) {
    const installation = installTransportPolicyOnce(context);
    installedPolicies.set(context, installation);
    installation.catch(() => installedPolicies.delete(context));
  }
  return installedPolicies.get(context);
}

// The browser-level guard is attached once per context and kept across retries. Two live copies would each try to close
// the same new service worker, and the second close fails and closes the browser.
async function browserControlFor(context) {
  if (!browserControls.has(context)) {
    const control = await context.browser().newBrowserCDPSession();
    // Set before guardTargets: auto-attach can report a service worker while it is being enabled,
    // and stopWorker closes that worker through browserControl.
    browserControl = control;
    await guardTargets(control, true);
    browserControls.set(context, control);
  }
  return browserControls.get(context);
}

async function installTransportPolicyOnce(context) {
  browserControl = await browserControlFor(context);
  for (const page of context.pages()) await protectPage(context, page);
  await context.addInitScript(blockUninspectedTransports, BLOCKED_TRANSPORTS);
  for (const page of context.pages()) {
    watchPage(page);
    await verifyPageTransports(page);
  }
  if (typeof context.routeWebSocket !== 'function') throw new Error('Playwright WebSocket routing is required');
  await context.routeWebSocket('**/*', socket => socket.close({ code: 1008, reason: 'xSec cannot inspect WebSocket mutation ownership' }));
}

// connectOverCDP waits for every page that is already open to finish its first navigation, so a page that never finishes
// loading, a page that runs a busy script, or a page whose first document never commits keeps the connect waiting until
// the host gives up. Before connecting, each page is asked to stop loading, must then answer a trivial evaluate, and must
// have a committed main-frame document. A page that fails any of these is named in the error and the connect is not
// tried. A dialog a page opens is dismissed, as Playwright does for a page nobody listens to.
const PAGE_ANSWER_LIMIT_MS = 5000;

// The WebSocket class playwright-core ships for CDP; the probe opens its own sessions with it. The module is CommonJS,
// so the class is read from the default export when the named export is not visible.
export async function loadPlaywrightWebSocket() {
  let mod;
  try {
    mod = await import('playwright-core/lib/utilsBundle');
  } catch {
    const root = process.env.XSEC_NODE_MODULE_ROOT || process.cwd();
    mod = await import(pathToFileURL(path.join(root, 'node_modules', 'playwright-core', 'lib', 'utilsBundle.js')).href);
  }
  const WebSocket = (mod.default ?? mod).ws;
  if (typeof WebSocket !== 'function') throw new Error('playwright-core has no WebSocket class');
  return WebSocket;
}

export async function connectOverCDPSafely({ endpoint, connect, loadWebSocket = loadPlaywrightWebSocket, limitMs = PAGE_ANSWER_LIMIT_MS }) {
  // Without the page list or the WebSocket class there is nothing to probe: connecting reports the browser's own error.
  const pages = await listPageTargets(endpoint).catch(() => null);
  const WebSocket = pages && await loadWebSocket().catch(() => null);
  if (!pages || !WebSocket) return connect();
  const answers = await Promise.all(pages.map(page => answersPromptly(WebSocket, page.webSocketDebuggerUrl, limitMs)));
  const stuck = pages.filter((_, index) => !answers[index]).map(page => withoutQuery(page.url));
  if (stuck.length > 0) {
    throw new Error(`browser page(s) would block connecting, because they did not answer within ${limitMs} ms or have no loaded document: ${stuck.join(', ')}. Close those tabs and recreate the browser session.`);
  }
  return connect();
}

async function listPageTargets(endpoint) {
  const response = await fetch(new URL('/json/list', endpoint));
  if (!response.ok) throw new Error(`browser page list returned HTTP ${response.status}`);
  return (await response.json()).filter(target => target.type === 'page' && target.webSocketDebuggerUrl);
}

// answersPromptly opens its own CDP session on one page. It resolves true once stop-loading, enable, an evaluate and the
// frame tree all reply and the main frame has a committed document. Stop-loading must come first: a page that is still
// loading does not answer Page.enable.
function answersPromptly(WebSocket, url, limitMs) {
  return new Promise(resolve => {
    const socket = new WebSocket(url);
    let timer;
    let settled = false;
    const finish = answered => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      socket.terminate();
      resolve(answered);
    };
    const send = (id, method, params = {}) => socket.send(JSON.stringify({ id, method, params }));
    timer = setTimeout(() => finish(false), limitMs);
    socket.on('open', () => send(1, 'Page.stopLoading'));
    socket.on('message', data => {
      let message;
      try {
        message = JSON.parse(String(data));
      } catch {
        return finish(false);
      }
      if (message.method === 'Page.javascriptDialogOpening') return send(0, 'Page.handleJavaScriptDialog', { accept: false });
      if (message.id >= 1 && message.error) return finish(false);
      if (message.id === 1) return send(2, 'Page.enable');
      if (message.id === 2) return send(3, 'Runtime.evaluate', { expression: '0' });
      if (message.id === 3) return send(4, 'Page.getFrameTree');
      if (message.id === 4) finish(hasCommittedDocument(message.result?.frameTree?.frame?.url));
    });
    socket.on('error', () => finish(false));
    socket.on('close', () => finish(false));
  });
}

// The page list is reported to the host, so a URL leaves its query and fragment out.
function withoutQuery(url) {
  return url.split(/[?#]/)[0];
}

// Playwright waits for the first navigation of a main frame with no document yet (url "" or ":"), so such a page blocks
// connectOverCDP until something commits. about:blank and every committed document pass.
function hasCommittedDocument(frameUrl) {
  return typeof frameUrl === 'string' && frameUrl !== '' && frameUrl !== ':';
}
