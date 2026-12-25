export async function storageV2(context, page, { area, action, args }) {
  if (area === 'cookie') return cookies(context, action, args);
  return page.evaluate(({ area, action, key, value }) => {
    const store = area === 'localstorage' ? localStorage : sessionStorage;
    if (action === 'list') return { entries: Object.fromEntries(Object.keys(store).map(key => [key, store.getItem(key)])) };
    if (action === 'get') { const value = store.getItem(key); return { found: value !== null, value }; }
    if (action === 'set') { store.setItem(key, value); return { completed: true, affected: 1 }; }
    const affected = action === 'clear' ? store.length : Number(store.getItem(key) !== null);
    if (action === 'clear') store.clear();
    else if (action === 'delete') store.removeItem(key);
    else throw new Error('unsupported storage operation');
    return { completed: true, affected };
  }, { area, action, key: args.key, value: args.value });
}

async function cookies(context, action, args) {
  const entries = await context.cookies(args.urls);
  if (action === 'list') return { entries };
  if (action === 'set') { await context.addCookies([args.cookie]); return { completed: true, affected: 1 }; }
  if (action === 'clear') { await context.clearCookies(); return { completed: true, affected: entries.length }; }
  const matches = entries.filter(cookie => cookie.name === args.name && cookie.domain === args.domain
    && cookie.path === args.path && cookie.partitionKey === args.partition_key);
  if (action === 'get') return { found: matches.length > 0, value: matches[0] ?? null };
  if (action !== 'delete') throw new Error('unsupported cookie operation');
  // CDP can address partitioned cookies precisely; clearCookies cannot.
  const client = await context.newCDPSession(context.pages()[0]);
  try {
    for (const cookie of matches) {
      const params = { name: cookie.name, domain: cookie.domain, path: cookie.path };
      if (cookie.partitionKey) params.partitionKey = { topLevelSite: cookie.partitionKey, hasCrossSiteAncestor: cookie.hasCrossSiteAncestor ?? false };
      await client.send('Network.deleteCookies', params);
    }
  } finally { await client.detach(); }
  return { completed: true, affected: matches.length };
}
