const MAX_SOURCE_BYTES = 64 * 1024;
const MAX_RESULT_BYTES = 1024 * 1024;

// The declaration is compiled by Chrome, never by the Node host.
function declaration(source) {
  return `async function(argument) {
    const result = await (${source})(argument);
    const seen = new Set();
    function validate(value) {
      if (value === null || typeof value === 'string' || typeof value === 'boolean') return;
      if (typeof value === 'number' && Number.isFinite(value)) return;
      if (typeof value !== 'object') throw new Error('evaluation result is not JSON serializable');
      if (seen.has(value)) throw new Error('evaluation result contains a cycle');
      if (!Array.isArray(value) && Object.getPrototypeOf(value) !== Object.prototype)
        throw new Error('evaluation result must contain plain JSON objects');
      seen.add(value);
      for (const key of Reflect.ownKeys(value)) {
        if (typeof key === 'symbol') throw new Error('evaluation result contains symbol keys');
        const descriptor = Object.getOwnPropertyDescriptor(value,key);
        if (descriptor.get || descriptor.set) throw new Error('evaluation result contains accessors');
        validate(descriptor.value);
      }
      seen.delete(value);
    }
    const normalized = result === undefined ? null : result;
    validate(normalized);
    const text = JSON.stringify(normalized);
    if (new TextEncoder().encode(text).length > ${MAX_RESULT_BYTES}) throw new Error('evaluation result exceeds byte limit');
    return text;
  }`;
}

export async function evaluatePage(context, page, { args, timeout, execution }) {
  if (Buffer.byteLength(args.function) > MAX_SOURCE_BYTES) throw new Error('evaluation source exceeds byte limit');
  if (!/^\s*(?:async\s+)?(?:function\b|\([^)]*\)\s*=>|[A-Za-z_$][\w$]*\s*=>)/.test(args.function))
    throw new Error('function must be a JavaScript function');
  const control = await context.newCDPSession(page);
  let timer;
  let timedOut = false;
  try {
    const root = await execution.send('Runtime.evaluate', { expression: 'globalThis' });
    if (!root.result.objectId) throw new Error('page execution context unavailable');
    const operation = execution.send('Runtime.callFunctionOn', {
      objectId: root.result.objectId, functionDeclaration: declaration(args.function),
      arguments: [{ value: args.arg ?? null }], awaitPromise: true, returnByValue: true,
    });
    const deadline = new Promise((_, reject) => {
      timer = setTimeout(() => { timedOut = true; reject(new Error(`evaluation timed out after ${timeout} ms; target page closed`)); }, timeout);
    });
    const result = await Promise.race([operation, deadline]);
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description ?? result.exceptionDetails.text);
    if (typeof result.result.value !== 'string') throw new Error('evaluation returned an invalid protocol value');
    if (Buffer.byteLength(result.result.value) > MAX_RESULT_BYTES) throw new Error('evaluation result exceeds byte limit');
    return JSON.parse(result.result.value);
  } finally {
    clearTimeout(timer);
    if (timedOut) {
      try { await control.send('Runtime.terminateExecution'); }
      finally { await page.close({ runBeforeUnload: false }); }
    } else {
      await control.detach();
    }
  }
}
