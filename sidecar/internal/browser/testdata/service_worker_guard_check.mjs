// Runs blockServiceWorkerControl in fresh V8 contexts standing in for pages, and exits non-zero on the first wrong result.
// Started by TestServiceWorkerGuardIsIdempotentAndNeverThrows with the bridge directory as its argument.
import assert from 'node:assert/strict';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import vm from 'node:vm';

const bridgeDir = process.argv[2];
const { blockServiceWorkerControl } = await import(pathToFileURL(path.join(bridgeDir, 'browser_transport.mjs')).href);

// A page with the browser's Service Worker methods, which are configurable until a guard locks them.
function page(setup = '') {
  const context = vm.createContext({ DOMException });
  vm.runInContext(`
    globalThis.ServiceWorkerContainer = class ServiceWorkerContainer { register() { return 'native'; } };
    globalThis.ServiceWorker = class ServiceWorker { postMessage() { return 'native'; } };
    ${setup}
  `, context);
  return context;
}

// The init script runs in the page, so the function is copied into the page's realm.
function run(context) {
  vm.runInContext(`(${blockServiceWorkerControl.toString()})()`, context);
}

async function registerResult(context) {
  return vm.runInContext(`(async () => {
    try { await ServiceWorkerContainer.prototype.register('/sw.js'); return 'resolved'; } catch (error) { return error.name; }
  })()`, context);
}

function postResult(context) {
  return vm.runInContext(`(() => {
    try { ServiceWorker.prototype.postMessage('x'); return 'posted'; } catch (error) { return error.name; }
  })()`, context);
}

// A fresh page: both methods are replaced by blocking versions and locked.
{
  const context = page();
  run(context);
  assert.equal(await registerResult(context), 'SecurityError');
  assert.equal(postResult(context), 'SecurityError');
  for (const [owner, name] of [['ServiceWorkerContainer', 'register'], ['ServiceWorker', 'postMessage']]) {
    const descriptor = vm.runInContext(`Object.getOwnPropertyDescriptor(${owner}.prototype, '${name}')`, context);
    assert.equal(descriptor.configurable, false, name);
    assert.equal(descriptor.writable, false, name);
  }
}

// A second copy in the same page (a second bridge on the same browser context, or a navigation that runs it again) does
// not throw "Cannot redefine property" and keeps the first copy's methods.
{
  const context = page();
  run(context);
  const register = vm.runInContext('ServiceWorkerContainer.prototype.register', context);
  const postMessage = vm.runInContext('ServiceWorker.prototype.postMessage', context);
  assert.doesNotThrow(() => {
    run(context);
    run(context);
  });
  assert.equal(vm.runInContext('ServiceWorkerContainer.prototype.register', context), register);
  assert.equal(vm.runInContext('ServiceWorker.prototype.postMessage', context), postMessage);
  assert.equal(await registerResult(context), 'SecurityError');
  assert.equal(postResult(context), 'SecurityError');
}

// A page whose methods an older copy already locked (the inline init script before this check existed) is left as it
// is: the older lock is non-configurable and still blocks.
{
  const context = page(`
    Object.defineProperty(ServiceWorkerContainer.prototype, 'register', { configurable: false, writable: false,
      value: () => Promise.reject(new DOMException('older lock', 'SecurityError')) });
    Object.defineProperty(ServiceWorker.prototype, 'postMessage', { configurable: false, writable: false,
      value: () => { throw new DOMException('older lock', 'SecurityError'); } });`);
  const register = vm.runInContext('ServiceWorkerContainer.prototype.register', context);
  assert.doesNotThrow(() => run(context));
  assert.equal(vm.runInContext('ServiceWorkerContainer.prototype.register', context), register);
  assert.equal(await registerResult(context), 'SecurityError');
}

// An insecure origin has no Service Worker APIs: the script skips them and does not throw.
{
  const context = page('delete globalThis.ServiceWorkerContainer; delete globalThis.ServiceWorker;');
  assert.doesNotThrow(() => run(context));
  assert.equal(vm.runInContext('typeof ServiceWorkerContainer', context), 'undefined');
}
console.log('ok');
