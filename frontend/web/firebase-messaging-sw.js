// Web push (M10c-B11). FCM delivers to this worker, registered by the Firebase JS SDK when the app asks for a
// token (only when FIREBASE_VAPID_KEY is set in env/*.env). No Firebase code runs here: the worker shows the
// notification FCM sends and opens the app on a tap. Messages carry no names (see docs/BACKEND.md "Push").
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

self.addEventListener("push", (e) => {
  let msg = {};
  try {
    msg = e.data ? e.data.json() : {};
  } catch (_) {
    return;
  }
  const n = msg.notification || {};
  const data = msg.data || {};
  if (!n.title) return;
  e.waitUntil(
    self.registration.showNotification(n.title, {
      body: n.body || "",
      icon: "/icons/Icon-192.png",
      data,
      tag: data.absence_id || data.alert_id || undefined,
    })
  );
});

// A tap opens (or focuses) the app where the notification leads: alerts → Insights, everything else → Today.
self.addEventListener("notificationclick", (e) => {
  e.notification.close();
  const d = e.notification.data || {};
  const path = d.type === "alert" ? "/settings/insights" : "/";
  e.waitUntil(
    self.clients.matchAll({ type: "window", includeUncontrolled: true }).then((wins) => {
      for (const w of wins) {
        if (new URL(w.url).origin === self.location.origin && "focus" in w) {
          w.navigate(path);
          return w.focus();
        }
      }
      return self.clients.openWindow(path);
    })
  );
});
