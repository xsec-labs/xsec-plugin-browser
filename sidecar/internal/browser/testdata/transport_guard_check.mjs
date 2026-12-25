// Runs blockUninspectedTransports in fresh V8 contexts standing in for pages, and exits non-zero on the first wrong
// result. Started by TestTransportGuardIsIdempotentAndNeverThrows with the bridge directory as its argument.
import assert from 'node:assert/strict';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { EventEmitter } from 'node:events';
import vm from 'node:vm';

const bridgeDir = process.argv[2];
const { blockUninspectedTransports, BLOCKED_TRANSPORTS, verifyPageTransports, watchPage } = await import(pathToFileURL(path.join(bridgeDir, 'browser_transport.mjs')).href);

function page(setup = '') {
  const context = vm.createContext({ DOMException });
  vm.runInContext(`
    for (const name of ${JSON.stringify(BLOCKED_TRANSPORTS)}) globalThis[name] = class Native {};
    ${setup}
  `, context);
  return context;
}

function guard(context) {
  context.names = BLOCKED_TRANSPORTS;
  // Copied into this realm: deepEqual compares prototypes, and the context's Array is another one.
  return [...vm.runInContext(`(${blockUninspectedTransports.toString()})(names)`, context)];
}

function construct(context, name) {
  return vm.runInContext(`(() => { try { new ${name}(); return 'constructed'; } catch (error) { return error.name; } })()`, context);
}

// A fresh page: every transport is blocked and the constructor refuses with a SecurityError.
{
  const context = page();
  assert.deepEqual(guard(context), []);
  for (const name of BLOCKED_TRANSPORTS) assert.equal(construct(context, name), 'SecurityError', name);
}

// A page that already carries the guard (init script ran, then the bridge evaluates it again; or a second bridge
// reconnects to the same browser) must not throw "Cannot redefine property".
{
  const context = page();
  assert.deepEqual(guard(context), []);
  assert.deepEqual(guard(context), []);
  assert.deepEqual(guard(context), []);
  for (const name of BLOCKED_TRANSPORTS) assert.equal(construct(context, name), 'SecurityError', name);
}

// A browser that ships a non-configurable, non-writable global: nothing throws, and the name is reported so the
// bridge can decide, instead of the whole bridge process exiting.
{
  const context = page(`Object.defineProperty(globalThis, 'Worker', { configurable: false, writable: false, value: class Locked {} });`);
  assert.deepEqual(guard(context), ['Worker']);
  assert.equal(construct(context, 'WebTransport'), 'SecurityError');
  assert.equal(construct(context, 'RTCPeerConnection'), 'SecurityError');
}

// Non-configurable but writable: the guard still replaces it by assignment.
{
  const context = page(`Object.defineProperty(globalThis, 'WebTransport', { configurable: false, writable: true, value: class Writable {} });`);
  assert.deepEqual(guard(context), []);
  assert.equal(construct(context, 'WebTransport'), 'SecurityError');
}

// A global the browser does not have is skipped.
{
  const context = page(`delete globalThis.SharedWorker;`);
  assert.deepEqual(guard(context), []);
  assert.equal(vm.runInContext(`typeof SharedWorker`, context), 'undefined');
}
// A page guarded by an older bridge (the same locked class, no marker) counts as protected: a newer bridge reconnecting to
// it must not report the transports as unblockable and close the page.
{
  const context = page(`
    for (const name of ${JSON.stringify(BLOCKED_TRANSPORTS)}) {
      Object.defineProperty(globalThis, name, { configurable: false, writable: false, value: class {
        constructor() { throw new DOMException(\`xSec does not support \${name} transport inspection\`, 'SecurityError'); }
      } });
    }`);
  assert.deepEqual(guard(context), []);
  for (const name of BLOCKED_TRANSPORTS) assert.equal(construct(context, name), 'SecurityError', name);
}

// A locked page-defined class is not mistaken for ours unless it says so in source and behaviour; a native-looking class
// is never constructed.
{
  const context = page(`
    globalThis.constructed = 0;
    Object.defineProperty(globalThis, 'RTCPeerConnection', { configurable: false, writable: false, value: class Locked { constructor() { globalThis.constructed++; } } });
    Object.defineProperty(globalThis, 'WebTransport', { configurable: false, writable: false, value: class Liar {
      constructor() { throw new Error('xSec does not support WebTransport transport inspection'); } } });`);
  assert.deepEqual(guard(context), ['WebTransport', 'RTCPeerConnection']);
  assert.equal(vm.runInContext('constructed', context), 0);
}

// A page can pre-define a marked, writable fake: it is not ours, so it is replaced.
{
  const context = page(`globalThis.WebTransport = Object.assign(class Fake {}, { __xsecBlockedTransport: 'WebTransport' });`);
  assert.deepEqual(guard(context), []);
  assert.equal(construct(context, 'WebTransport'), 'SecurityError');
}

// A page whose marker is a throwing getter: the guard does not throw and replaces the transport.
{
  // Locked and unreplaceable, so the marker is read; the read throws and must not escape.
  const context = page(`
    const Trap = class {};
    Object.defineProperty(Trap, '__xsecBlockedTransport', { get() { throw new Error('boom'); } });
    Object.defineProperty(globalThis, 'WebTransport', { configurable: false, writable: false, value: Trap });`);
  assert.deepEqual(guard(context), ['WebTransport']);
}

// A fake Playwright page: frames answer with the names the guard could not block.
function fakePage(unprotectedByCall) {
  const emitter = new EventEmitter();
  const calls = { evaluate: 0, closed: false };
  const page = Object.assign(emitter, {
    isClosed: () => calls.closed,
    close: async () => { calls.closed = true; },
    frames: () => [{ evaluate: async () => unprotectedByCall(calls.evaluate++) }],
  });
  return { page, calls };
}

// Transports with a target-level guard (Worker, SharedWorker) do not close the page; the others do.
{
  const { page, calls } = fakePage(() => ['Worker', 'SharedWorker']);
  assert.equal(await verifyPageTransports(page), true);
  assert.equal(calls.closed, false);
}
{
  const { page, calls } = fakePage(() => ['WebTransport']);
  assert.equal(await verifyPageTransports(page), false);
  assert.equal(calls.closed, true);
  assert.equal(await verifyPageTransports(page), false, 'a closed page stays refused');
}
// A frame that cannot be evaluated is skipped, and never throws.
{
  const { page, calls } = fakePage(() => { throw new Error('frame detached'); });
  assert.equal(await verifyPageTransports(page), true);
  assert.equal(calls.closed, false);
}

// A document created after install (a navigation) is checked again: the init script's result is discarded, so the
// navigation check is what closes a page whose new document kept an open transport.
{
  const { page, calls } = fakePage(call => call === 0 ? [] : ['RTCPeerConnection']);
  watchPage(page);
  watchPage(page); // idempotent: one listener
  assert.equal(page.listenerCount('framenavigated'), 1);
  assert.equal(await verifyPageTransports(page), true);
  page.emit('framenavigated');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(calls.closed, true);
}
console.log('ok');
