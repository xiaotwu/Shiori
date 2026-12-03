// Shiori's service worker makes the web app installable and keeps a copy of
// the app shell so it opens fast and shows a clear message when the server
// is unreachable. It never caches API responses, sockets or private files:
// those always come from the server with the user's session.
const SHELL_CACHE = 'shiori-shell-v1';
const ASSET_CACHE = 'shiori-assets-v1';
const CACHES = [SHELL_CACHE, ASSET_CACHE];
// Old releases leave hashed files behind; keep the cache from growing forever.
const ASSET_LIMIT = 400;

async function rememberAsset(request, response) {
  const cache = await caches.open(ASSET_CACHE);
  await cache.put(request, response);
  const keys = await cache.keys();
  for (const stale of keys.slice(0, Math.max(0, keys.length - ASSET_LIMIT))) await cache.delete(stale);
}

self.addEventListener('install', event => {
  event.waitUntil(caches.open(SHELL_CACHE).then(cache => cache.add('/')).catch(() => undefined));
  self.skipWaiting();
});

self.addEventListener('activate', event => {
  event.waitUntil((async () => {
    for (const name of await caches.keys()) {
      if (!CACHES.includes(name)) await caches.delete(name);
    }
    await self.clients.claim();
  })());
});

function offlinePage() {
  return new Response(
    '<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">' +
    '<title>Shiori</title><body style="font:16px system-ui;display:grid;place-items:center;min-height:90vh;margin:0">' +
    '<div style="max-width:28rem;padding:1rem;text-align:center"><h1 style="font-size:1.3rem">Shiori is unreachable</h1>' +
    '<p>Check your connection or ask your administrator whether the server is running, then reload.</p></div>',
    { status: 503, headers: { 'Content-Type': 'text/html; charset=utf-8' } },
  );
}

self.addEventListener('fetch', event => {
  const request = event.request;
  if (request.method !== 'GET') return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;

  // Page loads: always ask the server first so a new release shows at once;
  // fall back to the last shell, then to an offline message.
  if (request.mode === 'navigate') {
    event.respondWith((async () => {
      try {
        const response = await fetch(request);
        if (response.ok && response.headers.get('Content-Type')?.includes('text/html')) {
          const copy = response.clone();
          caches.open(SHELL_CACHE).then(cache => cache.put('/', copy)).catch(() => undefined);
        }
        return response;
      } catch {
        return (await caches.match('/')) ?? offlinePage();
      }
    })());
    return;
  }

  // Built files have content hashes in their names, so a cached copy is
  // never stale. Icons change rarely and are public.
  if (url.pathname.startsWith('/assets/') || url.pathname.startsWith('/icons/')) {
    event.respondWith((async () => {
      const cached = await caches.match(request);
      if (cached) return cached;
      const response = await fetch(request);
      if (response.ok) rememberAsset(request, response.clone()).catch(() => undefined);
      return response;
    })());
  }
});
