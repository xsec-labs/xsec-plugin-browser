// Checks the transport policy install: a service worker reported while the browser-level auto-attach is enabled is closed
// through the browser control; installing twice on one context is idempotent; an install that failed part way is completed
// by the next call instead of staying cached as a failure.
// Run by transport_guard_test.go with: node transport_install_check.mjs <bridgeDir>
import assert from 'node:assert/strict';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { EventEmitter } from 'node:events';

const bridgeDir = process.argv[2];
const { installTransportPolicy } = await import(pathToFileURL(path.join(bridgeDir, 'browser_transport.mjs')).href);

// failFirst names one step ('browserSession' or 'pageSession') that rejects once, before it is counted.
// workerOnAutoAttach makes the browser-level session report a running service worker while auto-attach is enabled, as Chrome does.
function fakeContext({ failFirst = null, pages = [], workerOnAutoAttach = false } = {}) {
  const counts = { cdpSessions: 0, pageSessions: 0, initScripts: 0, routes: 0 };
  const closed = [];
  let failure = failFirst;
  const attempt = step => {
    if (failure !== step) return;
    failure = null;
    throw new Error(`${step} refused`);
  };
  const newSession = () => {
    const session = new EventEmitter();
    session.send = async () => ({});
    return session;
  };
  const newBrowserSession = () => {
    const session = new EventEmitter();
    session.send = async (method, params = {}) => {
      if (method === 'Target.setAutoAttach' && workerOnAutoAttach) {
        session.emit('Target.attachedToTarget', {
          sessionId: 'sw-session', targetInfo: { type: 'service_worker', targetId: 'sw-1' }, waitingForDebugger: true,
        });
      }
      if (method === 'Target.closeTarget') {
        closed.push(params.targetId);
        return { success: true };
      }
      return {};
    };
    return session;
  };
  const context = {
    browser: () => ({
      newBrowserCDPSession: async () => {
        attempt('browserSession');
        counts.cdpSessions += 1;
        return newBrowserSession();
      },
    }),
    pages: () => pages,
    newCDPSession: async () => {
      attempt('pageSession');
      counts.pageSessions += 1;
      return newSession();
    },
    addInitScript: async () => {
      counts.initScripts += 1;
    },
    routeWebSocket: async () => {
      counts.routes += 1;
    },
  };
  return { context, counts, closed };
}

function fakePage() {
  const page = new EventEmitter();
  page.isClosed = () => false;
  page.frames = () => [{ evaluate: async () => [] }];
  page.close = async () => {};
  return page;
}

const once = { cdpSessions: 1, pageSessions: 0, initScripts: 1, routes: 1 };

// This block runs first on purpose: the first install in a process starts with no browser control set, and a service worker
// reported during auto-attach must still be closed through it. The close happens inside an event handler, so a missing
// control shows up as an uncaught rejection that exits the process.
{
  const { context, closed } = fakeContext({ workerOnAutoAttach: true });
  await installTransportPolicy(context);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(closed, ['sw-1'], 'a service worker reported during auto-attach must be closed through the browser control');
}

{
  const { context, counts } = fakeContext();
  await installTransportPolicy(context);
  await installTransportPolicy(context);
  assert.deepEqual(counts, once, 'a second install must not repeat any step');
}

{
  const { context, counts } = fakeContext();
  await Promise.all([installTransportPolicy(context), installTransportPolicy(context)]);
  assert.deepEqual(counts, once, 'concurrent installs must share one install');
}

{
  const first = fakeContext();
  const second = fakeContext();
  await installTransportPolicy(first.context);
  await installTransportPolicy(second.context);
  assert.deepEqual(first.counts, once);
  assert.deepEqual(second.counts, once, 'each context gets its own install');
}

{
  const { context, counts } = fakeContext({ failFirst: 'browserSession' });
  await assert.rejects(installTransportPolicy(context), /browserSession refused/);
  await installTransportPolicy(context);
  assert.deepEqual(counts, once, 'a retry after a failed browser-level step must complete the install once');
}

{
  const page = fakePage();
  const { context, counts } = fakeContext({ failFirst: 'pageSession', pages: [page] });
  await assert.rejects(installTransportPolicy(context), /pageSession refused/);
  await installTransportPolicy(context);
  assert.deepEqual(
    counts,
    { cdpSessions: 1, pageSessions: 1, initScripts: 1, routes: 1 },
    'a retry must protect the page again without attaching a second browser-level guard',
  );
}
