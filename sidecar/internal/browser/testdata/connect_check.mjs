// Runs connectOverCDPSafely against fake pages: a local HTTP server stands in for /json/list, and FakeCDPSession stands in
// for each page's CDP session. Exits non-zero when a case fails. Started by TestConnectOverCDPSafelyProbesEveryPage with
// the bridge directory as its argument.
import assert from 'node:assert/strict';
import http from 'node:http';
import path from 'node:path';
import { EventEmitter } from 'node:events';
import { pathToFileURL } from 'node:url';

const bridgeDir = process.argv[2];
const { connectOverCDPSafely } = await import(pathToFileURL(path.join(bridgeDir, 'browser_transport.mjs')).href);

// The session's name is the last part of its WebSocket URL, and it decides how the fake page answers:
//   answers  replies to everything
//   busy     never replies to Runtime.evaluate
//   stalled  replies to Runtime.evaluate only after Page.stopLoading (a navigation that never finishes)
//   dialog   opens a JavaScript dialog, which must be dismissed before Runtime.evaluate replies
//   uncommitted  has no committed main-frame document (its frame url is empty)
//   refuses  answers Page.enable with an error
const log = [];
class FakeCDPSession extends EventEmitter {
  constructor(url) {
    super();
    this.name = url.slice('ws://fake/'.length);
    this.stopped = false;
    this.dismissed = false;
    setImmediate(() => this.emit('open'));
  }
  reply(message) {
    setImmediate(() => this.emit('message', Buffer.from(JSON.stringify(message))));
  }
  send(text) {
    const message = JSON.parse(text);
    log.push(`${this.name}:${message.method}`);
    switch (message.method) {
      case 'Page.enable':
        if (this.name === 'refuses') return this.reply({ id: message.id, error: { code: -32000, message: 'refused' } });
        if (this.name === 'stalled' && !this.stopped) return; // a page still loading does not answer Page.enable
        if (this.name === 'dialog') {
          setImmediate(() => this.emit('message', Buffer.from(JSON.stringify({ method: 'Page.javascriptDialogOpening', params: { type: 'alert', message: 'hi' } }))));
        }
        return this.reply({ id: message.id, result: {} });
      case 'Page.stopLoading':
        this.stopped = true;
        return this.reply({ id: message.id, result: {} });
      case 'Page.handleJavaScriptDialog':
        this.dismissed = message.params?.accept === false;
        return this.reply({ id: message.id, result: {} });
      case 'Page.getFrameTree':
        return this.reply({ id: message.id, result: { frameTree: { frame: { url: this.name === 'uncommitted' ? '' : `http://127.0.0.1:9/${this.name}` } } } });
      case 'Runtime.evaluate':
        if (this.name === 'busy') return;
        if (this.name === 'stalled' && !this.stopped) return;
        if (this.name === 'dialog' && !this.dismissed) return;
        return this.reply({ id: message.id, result: { result: { type: 'number', value: 0 } } });
      default:
        return;
    }
  }
  terminate() {}
}

let serving = [];
const server = http.createServer((request, response) => {
  if (request.url !== '/json/list') {
    response.writeHead(404).end();
    return;
  }
  response.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify(serving));
});
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
const endpoint = `http://127.0.0.1:${server.address().port}`;

const page = name => ({ type: 'page', url: `http://127.0.0.1:9/${name}?token=secret#top`, webSocketDebuggerUrl: `ws://fake/${name}` });
const loadFake = async () => FakeCDPSession;

const cases = [];
const test = (name, fn) => cases.push({ name, fn });

test('connects once every page answers, and asks each page to stop loading before connecting', async () => {
  serving = [page('answers'), page('stalled'), { type: 'service_worker', url: 'http://127.0.0.1:9/sw.js', webSocketDebuggerUrl: 'ws://fake/service_worker' }];
  log.length = 0;
  let connects = 0;
  const browser = await connectOverCDPSafely({
    endpoint,
    loadWebSocket: loadFake,
    limitMs: 500,
    connect: async () => {
      connects += 1;
      log.push('connect');
      return 'browser';
    },
  });
  assert.equal(browser, 'browser');
  assert.equal(connects, 1);
  assert.ok(!log.some(entry => entry.startsWith('service_worker:')), 'only page targets are probed');
  assert.ok(log.indexOf('stalled:Page.stopLoading') < log.indexOf('connect'), 'stop loading happens before connecting');
});

test('a page that does not answer is named without its query, and connect is not tried', async () => {
  serving = [page('answers'), page('busy'), page('stalled')];
  let connected = false;
  await assert.rejects(
    connectOverCDPSafely({
      endpoint,
      loadWebSocket: loadFake,
      limitMs: 100,
      connect: async () => {
        connected = true;
        return 'browser';
      },
    }),
    error => {
      assert.match(error.message, /did not answer within 100 ms/);
      assert.match(error.message, /http:\/\/127\.0\.0\.1:9\/busy(?!\?)/);
      assert.doesNotMatch(error.message, /127\.0\.0\.1:9\/(answers|stalled)/);
      assert.doesNotMatch(error.message, /token=secret/);
      return true;
    },
  );
  assert.equal(connected, false);
});

test('a page whose first document never commits is named, and connect is not tried', async () => {
  serving = [page('answers'), page('uncommitted')];
  let connected = false;
  await assert.rejects(
    connectOverCDPSafely({
      endpoint,
      loadWebSocket: loadFake,
      limitMs: 500,
      connect: async () => {
        connected = true;
        return 'browser';
      },
    }),
    error => {
      assert.match(error.message, /no loaded document/);
      assert.match(error.message, /http:\/\/127\.0\.0\.1:9\/uncommitted(?!\?)/);
      assert.doesNotMatch(error.message, /127\.0\.0\.1:9\/answers/);
      return true;
    },
  );
  assert.equal(connected, false);
});

test('a page that refuses a CDP command is named, without waiting for the limit', async () => {
  serving = [page('refuses')];
  let connected = false;
  await assert.rejects(
    connectOverCDPSafely({
      endpoint,
      loadWebSocket: loadFake,
      limitMs: 30000,
      connect: async () => {
        connected = true;
        return 'browser';
      },
    }),
    error => {
      assert.match(error.message, /http:\/\/127\.0\.0\.1:9\/refuses(?!\?)/);
      return true;
    },
  );
  assert.equal(connected, false);
});

test('a dialog a page opens is dismissed, so the page still counts as answering', async () => {
  serving = [page('dialog')];
  log.length = 0;
  const browser = await connectOverCDPSafely({ endpoint, loadWebSocket: loadFake, limitMs: 500, connect: async () => 'browser' });
  assert.equal(browser, 'browser');
  assert.ok(log.includes('dialog:Page.handleJavaScriptDialog'), 'the dialog is handled');
});

test('without a page list the connect is tried as before', async () => {
  const browser = await connectOverCDPSafely({
    endpoint: 'http://127.0.0.1:1',
    loadWebSocket: async () => {
      throw new Error('the WebSocket class must not be needed without a page list');
    },
    connect: async () => 'browser',
  });
  assert.equal(browser, 'browser');
});

test('without a WebSocket class the probe is skipped and the connect is tried', async () => {
  serving = [page('busy')];
  const browser = await connectOverCDPSafely({
    endpoint,
    limitMs: 100,
    loadWebSocket: async () => {
      throw new Error('no WebSocket class');
    },
    connect: async () => 'browser',
  });
  assert.equal(browser, 'browser');
});

test('a failed connect reports its own error', async () => {
  serving = [page('answers')];
  await assert.rejects(
    connectOverCDPSafely({
      endpoint,
      loadWebSocket: loadFake,
      limitMs: 500,
      connect: async () => {
        throw new Error('connect refused');
      },
    }),
    /connect refused/,
  );
});

// A probe that never settles would otherwise hang the Go test until its own timeout.
const watchdog = setTimeout(() => {
  console.error('connect check did not finish');
  process.exit(1);
}, 30000);

let failed = 0;
for (const { name, fn } of cases) {
  try {
    await fn();
    console.log(`ok - ${name}`);
  } catch (error) {
    failed += 1;
    console.error(`not ok - ${name}\n${error.stack}`);
  }
}
clearTimeout(watchdog);
server.close();
server.closeAllConnections();
// process.exit() here crashed Node on Windows (libuv assertion UV_HANDLE_CLOSING, exit 0xc0000409; nodejs/node#56645).
// Set the status code and let the event loop end instead. The watchdog above still forces an exit if a probe hangs.
process.exitCode = failed === 0 ? 0 : 1;
