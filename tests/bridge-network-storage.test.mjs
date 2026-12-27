import { test } from "node:test";
import assert from "node:assert/strict";
import { encodeCapturedBody, createNetworkCapture } from "../sidecar/internal/browser/bridge/browser_network.mjs";

test("encodeCapturedBody returns utf-8 for text and JSON payloads with truncation", () => {
  const payload = Buffer.from('{"status":"ok","note":"中文测试"}', "utf8");
  const full = encodeCapturedBody(
    { buffer: payload, sizeBytes: payload.length, truncated: false },
    null,
    { "content-type": "application/json; charset=utf-8" },
    262_144,
  );
  assert.equal(full.body_encoding, "utf-8");
  assert.equal(full.body, '{"status":"ok","note":"中文测试"}');
  assert.equal(full.body_size_bytes, payload.length);
  assert.equal(full.body_truncated, false);

  // Cutting mid-multibyte UTF-8 sequence trims cleanly to valid UTF-8 and marks truncated.
  const cutBytes = Buffer.byteLength('{"status":"ok","note":"', "utf8") + 2;
  const cut = encodeCapturedBody(
    { buffer: payload, sizeBytes: payload.length, truncated: false },
    null,
    { "content-type": "application/json" },
    cutBytes,
  );
  assert.equal(cut.body_encoding, "utf-8");
  assert.equal(cut.body, '{"status":"ok","note":"');
  assert.equal(cut.body_size_bytes, payload.length);
  assert.equal(cut.body_truncated, true);
});

test("encodeCapturedBody returns base64 for binary payloads and explicit reason when unavailable", () => {
  const pngHeader = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff]);
  const bin = encodeCapturedBody(
    { buffer: pngHeader, sizeBytes: pngHeader.length, truncated: false },
    null,
    { "content-type": "image/png" },
    262_144,
  );
  assert.equal(bin.body_encoding, "base64");
  assert.equal(bin.body, pngHeader.toString("base64"));
  assert.equal(bin.body_size_bytes, pngHeader.length);
  assert.equal(bin.body_truncated, false);

  // Missing or unknown Content-Type must be encoded as base64 even when bytes are valid UTF-8.
  const asciiBytes = Buffer.from("ABCD1234", "utf8");
  for (const headers of [{}, { "content-type": "application/vnd.custom-binary" }]) {
    const encoded = encodeCapturedBody(
      { buffer: asciiBytes, sizeBytes: asciiBytes.length, truncated: false },
      null,
      headers,
      262_144,
    );
    assert.equal(encoded.body_encoding, "base64");
    assert.equal(encoded.body, asciiBytes.toString("base64"));
  }

  const unavailable = encodeCapturedBody(null, "Response body is unavailable for redirect responses", {}, 262_144);
  assert.equal(unavailable.body, null);
  assert.equal(unavailable.body_encoding, null);
  assert.equal(unavailable.body_unavailable_reason, "Response body is unavailable for redirect responses");

  const empty = encodeCapturedBody(null, null, {}, 262_144);
  assert.equal(empty.body, null);
  assert.equal(empty.body_size_bytes, 0);
  assert.equal(empty.body_unavailable_reason, undefined);
});

test("createNetworkCapture evicts oldest bodies when total body buffer exceeds budget", async () => {
  const capture = createNetworkCapture(100);
  const listeners = new Map();
  const page = {
    on(event, handler) {
      listeners.set(event, handler);
    },
  };
  capture.wirePage(page);

  const big = Buffer.alloc(1_048_576, 0x41);
  for (let i = 0; i < 18; i += 1) {
    const req = {
      url: () => `https://example.test/${i}`,
      method: () => "POST",
      resourceType: () => "fetch",
      headers: () => ({ "content-type": "text/plain" }),
      postDataBuffer: () => big,
      allHeaders: async () => ({ "content-type": "text/plain" }),
    };
    listeners.get("request")(req);
  }
  await capture.waitForHeaders(capture.entries, 1000);
  assert.equal(capture.entries[0].requestBody, null);
  assert.equal(capture.entries[0].requestBodyUnavailable, "evicted_by_buffer_limit");
  assert.ok(capture.entries.at(-1).requestBody !== null);
});

test("createNetworkCapture ignores late responses for dropped entries and detaches oversized buffers", async () => {
  const capture = createNetworkCapture(2);
  const listeners = new Map();
  const page = { on(event, handler) { listeners.set(event, handler); } };
  capture.wirePage(page);

  // Synthetic storage import probe requests must not pollute captured traffic.
  listeners.get("request")({
    url: () => "https://example.test/__xsec_storage_state_import",
    method: () => "GET",
    resourceType: () => "document",
    headers: () => ({}),
    postDataBuffer: () => null,
    allHeaders: async () => ({}),
  });
  assert.equal(capture.entries.length, 0);

  // Fire 20 requests so the first 18 are dropped from entries, then deliver 1 MiB responses to 17 dropped requests.
  const droppedReqs = [];
  for (let i = 0; i < 20; i += 1) {
    const req = {
      url: () => `https://example.test/req-${i}`,
      method: () => "GET",
      resourceType: () => "fetch",
      headers: () => ({}),
      postDataBuffer: () => null,
      allHeaders: async () => ({}),
    };
    droppedReqs.push(req);
    listeners.get("request")(req);
  }
  const oneMiB = Buffer.alloc(1_048_576, 0x42);
  for (let i = 0; i < 17; i += 1) {
    listeners.get("response")({
      request: () => droppedReqs[i],
      status: () => 200,
      allHeaders: async () => ({ "content-type": "text/plain" }),
      body: async () => oneMiB,
    });
  }
  // Now fire 2 live requests (one with a 4 MiB body) and verify live entries are NOT falsely evicted and slice does not pin 4 MiB.
  const fourMiB = Buffer.alloc(4 * 1_048_576, 0x43);
  const liveSmall = {
    url: () => "https://example.test/live-small",
    method: () => "POST",
    resourceType: () => "fetch",
    headers: () => ({ "content-type": "text/plain" }),
    postDataBuffer: () => Buffer.from("hello", "utf8"),
    allHeaders: async () => ({ "content-type": "text/plain" }),
  };
  const liveBig = {
    url: () => "https://example.test/live-big",
    method: () => "POST",
    resourceType: () => "fetch",
    headers: () => ({ "content-type": "text/plain" }),
    postDataBuffer: () => fourMiB,
    allHeaders: async () => ({ "content-type": "text/plain" }),
  };
  listeners.get("request")(liveSmall);
  listeners.get("request")(liveBig);
  await capture.waitForHeaders(capture.entries, 1000);

  assert.equal(capture.entries.length, 2);
  assert.equal(capture.entries[0].requestBodyUnavailable, null);
  assert.equal(capture.entries[0].requestBody.buffer.toString("utf8"), "hello");
  assert.equal(capture.entries[1].requestBody.truncated, true);
  assert.equal(capture.entries[1].requestBody.sizeBytes, fourMiB.length);
  assert.equal(capture.entries[1].requestBody.buffer.length, 1_048_576);
  assert.equal(capture.entries[1].requestBody.buffer.buffer.byteLength, 1_048_576);
});
