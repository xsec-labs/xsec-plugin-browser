const DEFAULT_MAX_BODY_BYTES = 262_144;
const MAX_ALLOWED_BODY_BYTES = 1_048_576;
const MAX_STORED_BODY_BYTES = 1_048_576;
const MAX_TOTAL_BODY_BUFFER_BYTES = 16 * 1024 * 1024;
const DEFAULT_HEADER_TIMEOUT_MS = 1_500;
const MAX_HEADER_TIMEOUT_MS = 5_000;
const MAX_UTF8_CHAR_BYTES = 4;
const INTERNAL_STORAGE_IMPORT_PATH = "/__xsec_storage_state_import";
const UTF8_DECODER = new TextDecoder("utf-8", { fatal: true });

function clampTimeout(rawValue) {
  const numeric = Number(rawValue ?? DEFAULT_HEADER_TIMEOUT_MS);
  if (!Number.isFinite(numeric)) return DEFAULT_HEADER_TIMEOUT_MS;
  return Math.min(MAX_HEADER_TIMEOUT_MS, Math.max(0, numeric));
}

function clampMaxBodyBytes(rawValue) {
  const numeric = Number(rawValue ?? DEFAULT_MAX_BODY_BYTES);
  if (!Number.isFinite(numeric)) return DEFAULT_MAX_BODY_BYTES;
  return Math.min(MAX_ALLOWED_BODY_BYTES, Math.max(1, Math.floor(numeric)));
}

function headerValue(headers, targetName) {
  const lowered = targetName.toLowerCase();
  for (const [key, value] of Object.entries(headers ?? {})) {
    if (key.toLowerCase() === lowered) return String(value ?? "");
  }
  return "";
}

function isTextMediaType(contentType) {
  const media = contentType.split(";")[0].trim().toLowerCase();
  if (!media) return false;
  if (media.startsWith("text/")) return true;
  if (media.endsWith("+json") || media.endsWith("+xml")) return true;
  return [
    "application/json",
    "application/xml",
    "application/x-www-form-urlencoded",
    "application/javascript",
    "application/ecmascript",
    "application/graphql",
    "application/xhtml+xml",
  ].includes(media);
}

function decodeValidUtf8(slice, allowTrailingCut) {
  const maxTrim = allowTrailingCut ? Math.min(MAX_UTF8_CHAR_BYTES - 1, slice.length) : 0;
  for (let trim = 0; trim <= maxTrim; trim += 1) {
    const view = trim === 0 ? slice : slice.subarray(0, slice.length - trim);
    try {
      const text = UTF8_DECODER.decode(view);
      if (!text.includes("\u0000")) return text;
      return null;
    } catch {
      // Retry trimming up to 3 trailing bytes when truncated mid-sequence.
    }
  }
  return null;
}

export function encodeCapturedBody(record, unavailableReason, headers, maxBytes) {
  if (unavailableReason) {
    return {
      body: null,
      body_encoding: null,
      body_size_bytes: null,
      body_truncated: false,
      body_unavailable_reason: unavailableReason,
    };
  }
  if (!record) {
    return { body: null, body_encoding: null, body_size_bytes: 0, body_truncated: false };
  }
  const truncated = record.truncated || record.buffer.length > maxBytes;
  const slice = record.buffer.length > maxBytes ? record.buffer.subarray(0, maxBytes) : record.buffer;
  if (isTextMediaType(headerValue(headers, "content-type")) && !slice.includes(0)) {
    const text = decodeValidUtf8(slice, truncated);
    if (text !== null) {
      return {
        body: text,
        body_encoding: "utf-8",
        body_size_bytes: record.sizeBytes,
        body_truncated: truncated,
      };
    }
  }
  return {
    body: slice.toString("base64"),
    body_encoding: "base64",
    body_size_bytes: record.sizeBytes,
    body_truncated: truncated,
  };
}

export function createNetworkCapture(maxEntries) {
  const entries = [];
  const requestEntries = new WeakMap();
  let nextIndex = 1;
  let totalBodyBytes = 0;

  function releaseEntryBodies(entry) {
    entry.dropped = true;
    for (const field of ["requestBody", "responseBody"]) {
      if (!entry[field]) continue;
      totalBodyBytes -= entry[field].buffer.length;
      entry[field] = null;
    }
  }

  function evictOldBodies(protectedEntry) {
    for (const entry of entries) {
      if (totalBodyBytes <= MAX_TOTAL_BODY_BUFFER_BYTES) return;
      if (entry === protectedEntry) continue;
      for (const field of ["requestBody", "responseBody"]) {
        if (!entry[field]) continue;
        totalBodyBytes -= entry[field].buffer.length;
        entry[field] = null;
        entry[`${field}Unavailable`] = "evicted_by_buffer_limit";
        if (totalBodyBytes <= MAX_TOTAL_BODY_BUFFER_BYTES) return;
      }
    }
  }

  function cacheBody(entry, field, buffer) {
    if (entry.dropped) return;
    const truncated = buffer.length > MAX_STORED_BODY_BYTES;
    // Copy the bounded slice so a large upstream response cannot pin its full backing ArrayBuffer in memory.
    const stored = truncated ? Buffer.from(buffer.subarray(0, MAX_STORED_BODY_BYTES)) : buffer;
    if (entry[field]) totalBodyBytes -= entry[field].buffer.length;
    entry[field] = { buffer: stored, sizeBytes: buffer.length, truncated };
    entry[`${field}Unavailable`] = null;
    totalBodyBytes += stored.length;
    if (totalBodyBytes > MAX_TOTAL_BODY_BUFFER_BYTES) evictOldBodies(entry);
  }

  function trackTask(entry, pendingKey, listKey, task) {
    entry[pendingKey] += 1;
    const tracked = Promise.resolve(task)
      .finally(() => { entry[pendingKey] -= 1; });
    entry[listKey].push(tracked);
    return tracked;
  }

  async function captureHeaders(entry, field, promise) {
    try {
      entry[field] = await promise;
    } catch (error) {
      entry.headersUnavailable = error?.message ?? String(error);
    }
  }

  async function waitTasks(targetEntries, listKey, timeoutMs) {
    const tasks = targetEntries.flatMap((entry) => entry[listKey]);
    if (tasks.length === 0 || timeoutMs === 0) return;
    await Promise.race([
      Promise.all(tasks),
      new Promise((resolve) => setTimeout(resolve, timeoutMs)),
    ]);
  }

  function captureRequestBody(entry, request) {
    try {
      const buf = request.postDataBuffer();
      if (buf !== null && buf !== undefined) cacheBody(entry, "requestBody", buf);
    } catch (error) {
      entry.requestBodyUnavailable = error?.message ?? String(error);
    }
  }

  async function captureResponseBody(entry, response) {
    try {
      const buf = await response.body();
      cacheBody(entry, "responseBody", buf);
    } catch (error) {
      entry.responseBodyUnavailable = error?.message ?? String(error);
    }
  }

  function isInternalImportProbe(url) {
    try {
      return new URL(url).pathname === INTERNAL_STORAGE_IMPORT_PATH;
    } catch {
      return false;
    }
  }

  function wirePage(page) {
    if (page.__xsecNetworkWired) return;
    page.__xsecNetworkWired = true;
    page.on("request", (request) => {
      if (isInternalImportProbe(request.url())) return;
      const entry = {
        index: nextIndex++,
        url: request.url(),
        method: request.method(),
        resourceType: request.resourceType(),
        requestHeaders: request.headers(),
        status: null,
        responseHeaders: {},
        pendingHeaderTasks: 0,
        pendingBodyTasks: 0,
        requestBody: null,
        requestBodyUnavailable: null,
        responseBody: null,
        responseBodyUnavailable: null,
        dropped: false,
      };
      Object.defineProperty(entry, "headerTasks", { value: [], enumerable: false });
      Object.defineProperty(entry, "bodyTasks", { value: [], enumerable: false });
      captureRequestBody(entry, request);
      entries.push(entry);
      if (entries.length > maxEntries) {
        const dropped = entries.splice(0, entries.length - maxEntries);
        dropped.forEach(releaseEntryBodies);
      }
      requestEntries.set(request, entry);
      trackTask(entry, "pendingHeaderTasks", "headerTasks",
        captureHeaders(entry, "requestHeaders", request.allHeaders()));
    });
    page.on("response", (response) => {
      const item = requestEntries.get(response.request());
      if (!item || item.dropped) return;
      item.status = response.status();
      trackTask(item, "pendingHeaderTasks", "headerTasks",
        captureHeaders(item, "responseHeaders", response.allHeaders()));
      trackTask(item, "pendingBodyTasks", "bodyTasks", captureResponseBody(item, response));
    });
  }

  return {
    entries,
    wirePage,
    waitForHeaders: (targetEntries, timeoutMs) => waitTasks(targetEntries, "headerTasks", timeoutMs),
    waitForBodies: (targetEntries, timeoutMs) => waitTasks(targetEntries, "bodyTasks", timeoutMs),
    clampTimeout,
    clampMaxBodyBytes,
  };
}
