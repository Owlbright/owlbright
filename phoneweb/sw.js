// Owlbright phone page: shows Pilot and coding agent notifications. It caches nothing; the
// page always comes from the Mac.
self.addEventListener('install', function () { self.skipWaiting(); });
self.addEventListener('activate', function (e) { e.waitUntil(self.clients.claim()); });
self.addEventListener('push', function (e) {
  var d = {};
  try { d = e.data ? e.data.json() : {}; } catch (err) {}
  e.waitUntil(self.registration.showNotification(d.title || 'Owlbright', {
    body: d.body || '',
    tag: d.tag || 'owlbright',
    icon: '/icon-180.png',
    badge: '/icon-180.png',
    data: { url: !d.tag ? '/' : d.tag.indexOf('pilot') === 0 ? '/#pilot' : d.tag.indexOf('coding-') === 0 ? '/#code=' + d.tag.slice(7) : '/' }
  }));
});
self.addEventListener('notificationclick', function (e) {
  e.notification.close();
  var url = (e.notification.data && e.notification.data.url) || '/';
  e.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(function (list) {
    for (var i = 0; i < list.length; i++) {
      if ('focus' in list[i]) { list[i].navigate(url); return list[i].focus(); }
    }
    return self.clients.openWindow(url);
  }));
});
