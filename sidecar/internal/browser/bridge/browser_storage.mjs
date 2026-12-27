const HTTP_PROTOCOLS = new Set(['http:', 'https:']);

export async function storageV2(context, page, { area, action, args }) {
  if (area === 'cookie') return cookies(context, page, action, args);
  return page.evaluate(({ area, action, key, value }) => {
    const store = area === 'localstorage' ? localStorage : sessionStorage;
    if (action === 'list') return { entries: Object.fromEntries(Object.keys(store).map(k => [k, store.getItem(k)])) };
    if (action === 'get') { const v = store.getItem(key); return { found: v !== null, value: v }; }
    if (action === 'set') { store.setItem(key, value); return { completed: true, affected: 1 }; }
    const affected = action === 'clear' ? store.length : Number(store.getItem(key) !== null);
    if (action === 'clear') store.clear();
    else if (action === 'delete') store.removeItem(key);
    else throw new Error('unsupported storage operation');
    return { completed: true, affected };
  }, { area, action, key: args.key, value: args.value });
}

function parseHttpOrigin(rawUrl, contextLabel) {
  let parsed;
  try {
    parsed = new URL(rawUrl);
  } catch {
    throw new Error(`${contextLabel}: invalid HTTP(S) URL`);
  }
  if (!HTTP_PROTOCOLS.has(parsed.protocol) || !parsed.hostname) {
    throw new Error(`${contextLabel}: requires an http(s) URL`);
  }
  return parsed.origin;
}

function matchCookies(entries, args, strict) {
  return entries.filter(cookie => {
    if (cookie.name !== args.name) return false;
    if (strict || args.domain !== undefined) {
      if (cookie.domain !== args.domain) return false;
    }
    if (strict || args.path !== undefined) {
      if (cookie.path !== args.path) return false;
    }
    if (strict || args.partition_key !== undefined) {
      if (cookie.partitionKey !== args.partition_key) return false;
    }
    return true;
  });
}

async function getCookie(context, page, args) {
  const scoped = args.domain === undefined;
  let entries;
  if (scoped) {
    parseHttpOrigin(page.url(), 'cookie_get without domain');
    entries = await context.cookies([page.url()]);
  } else {
    entries = await context.cookies();
  }
  const matches = matchCookies(entries, args, false);
  if (matches.length > 1) {
    const locations = matches.map(c => `${c.domain}${c.path}`).join(', ');
    throw new Error(`ambiguous_cookie: multiple cookies match "${args.name}" (${locations}); specify domain and path`);
  }
  return { found: matches.length === 1, value: matches[0] ?? null };
}

async function deleteCookies(context, matches) {
  // CDP can address partitioned cookies precisely; clearCookies cannot.
  const client = await context.newCDPSession(context.pages()[0]);
  try {
    for (const cookie of matches) {
      const params = { name: cookie.name, domain: cookie.domain, path: cookie.path };
      if (cookie.partitionKey) {
        params.partitionKey = { topLevelSite: cookie.partitionKey, hasCrossSiteAncestor: cookie.hasCrossSiteAncestor ?? false };
      }
      await client.send('Network.deleteCookies', params);
    }
  } finally { await client.detach(); }
  return { completed: true, affected: matches.length };
}

async function cookies(context, page, action, args) {
  if (action === 'get') return getCookie(context, page, args);
  const entries = await context.cookies(args.urls);
  if (action === 'list') return { entries };
  if (action === 'set') { await context.addCookies([args.cookie]); return { completed: true, affected: 1 }; }
  if (action === 'clear') { await context.clearCookies(); return { completed: true, affected: entries.length }; }
  if (action !== 'delete') throw new Error('unsupported cookie operation');
  return deleteCookies(context, matchCookies(entries, args, true));
}

function normalizeImportCookie(cookie) {
  const copy = { ...cookie };
  if (copy.partitionKey === undefined) delete copy.hasCrossSiteAncestor;
  return copy;
}

function currentPageOrigin(page) {
  try {
    const parsed = new URL(page.url());
    return HTTP_PROTOCOLS.has(parsed.protocol) ? parsed.origin : null;
  } catch {
    return null;
  }
}

function validateImportOrigins(origins, currentOrigin) {
  for (const entry of origins) {
    const canonical = parseHttpOrigin(entry.origin, 'storage_state_import origin');
    if (canonical !== entry.origin) {
      throw new Error(`storage_state_import origin must be a bare origin without path or query: ${entry.origin}`);
    }
    if (Array.isArray(entry.sessionStorage) && entry.sessionStorage.length > 0 && currentOrigin !== entry.origin) {
      throw new Error(`sessionStorage import requires the current page to be on ${entry.origin}`);
    }
  }
}

async function writeOriginStorage(targetPage, entry, clearExisting) {
  return targetPage.evaluate(({ localItems, sessionItems, clearExisting }) => {
    let localCount = 0;
    let sessionCount = 0;
    if (Array.isArray(localItems)) {
      if (clearExisting) localStorage.clear();
      for (const item of localItems) {
        localStorage.setItem(item.name, item.value);
        localCount += 1;
      }
    }
    if (Array.isArray(sessionItems)) {
      if (clearExisting) sessionStorage.clear();
      for (const item of sessionItems) {
        sessionStorage.setItem(item.name, item.value);
        sessionCount += 1;
      }
    }
    return { localCount, sessionCount };
  }, { localItems: entry.localStorage ?? null, sessionItems: entry.sessionStorage ?? null, clearExisting });
}

async function importCrossOriginLocalStorage(context, entry, clearExisting) {
  const probeUrl = `${entry.origin}/__xsec_storage_state_import`;
  const tempPage = await context.newPage();
  let primaryError = null;
  try {
    await tempPage.route(probeUrl, route => route.fulfill({
      status: 200,
      contentType: 'text/html; charset=utf-8',
      body: '<!doctype html><title>xsec-storage-import</title>',
    }));
    await tempPage.goto(probeUrl, { waitUntil: 'domcontentloaded' });
    return await writeOriginStorage(tempPage, entry, clearExisting);
  } catch (error) {
    primaryError = error;
    throw error;
  } finally {
    if (!tempPage.isClosed()) {
      try {
        await tempPage.close();
      } catch (closeError) {
        if (!primaryError) throw closeError;
      }
    }
  }
}

export async function importStorageState(context, page, args) {
  const origins = Array.isArray(args.origins) ? args.origins : [];
  const currentOrigin = currentPageOrigin(page);
  validateImportOrigins(origins, currentOrigin);
  const clearExisting = args.clear_existing === true;
  let cookiesImported = 0;
  if (Array.isArray(args.cookies)) {
    if (clearExisting) await context.clearCookies();
    if (args.cookies.length > 0) {
      await context.addCookies(args.cookies.map(normalizeImportCookie));
      cookiesImported = args.cookies.length;
    }
  }
  let localStorageEntries = 0;
  let sessionStorageEntries = 0;
  for (const entry of origins) {
    const counts = entry.origin === currentOrigin
      ? await writeOriginStorage(page, entry, clearExisting)
      : await importCrossOriginLocalStorage(context, entry, clearExisting);
    localStorageEntries += counts.localCount;
    sessionStorageEntries += counts.sessionCount;
  }
  return {
    completed: true,
    cookies_imported: cookiesImported,
    origins_imported: origins.length,
    localstorage_entries: localStorageEntries,
    sessionstorage_entries: sessionStorageEntries,
  };
}
