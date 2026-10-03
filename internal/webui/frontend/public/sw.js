// Service worker for Llamington Remote. Registered with scope /remote only,
// so the desktop web UI at / is never intercepted.
//
// It does two things: show push notifications from the hub, and bring the
// app to the front when one is tapped. It caches nothing: the app is served
// by the hub on the tailnet, and a stale cache would be worse than a slow
// load.

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));

self.addEventListener('push', (e) => {
  let data = {};
  try { data = e.data ? e.data.json() : {}; } catch { data = { title: 'Llamington', body: e.data ? e.data.text() : '' }; }
  e.waitUntil((async () => {
    // The app is on screen: it is already showing the sheet, so a system
    // notification would only duplicate it. Tell the page instead.
    const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    if (windows.some((c) => c.visibilityState === 'visible')) {
      for (const c of windows) c.postMessage({ type: 'push', data });
      return;
    }
    await self.registration.showNotification(data.title || 'Llamington', {
      body: data.body || '',
      tag: data.tag || 'llamington',
      renotify: true,
      icon: '/icons/icon-192.png',
      badge: '/icons/icon-192.png',
      data: { url: data.url || '/remote' },
    });
  })());
});

self.addEventListener('notificationclick', (e) => {
  e.notification.close();
  const url = (e.notification.data && e.notification.data.url) || '/remote';
  e.waitUntil((async () => {
    const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const c of windows) {
      if ('focus' in c) {
        await c.focus();
        // The page is already open: tell it which session the notification
        // was about rather than reloading it.
        c.postMessage({ type: 'open', url });
        return;
      }
    }
    await self.clients.openWindow(url);
  })());
});
