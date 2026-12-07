-- 0019 (M10c-B3, TODO 28/29/31): push notifications through Firebase Cloud Messaging.
-- push_devices = one row per app install that allowed notifications (FCM registration token). A token moves to
-- the user who signed in last on that install. Off (rows kept, nothing sent) until FCM_SERVICE_ACCOUNT is set.
CREATE TABLE push_devices (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token         text NOT NULL UNIQUE CHECK (length(token) BETWEEN 20 AND 4096),
  platform      text NOT NULL CHECK (platform IN ('android','ios','web')),
  created_at    timestamptz NOT NULL DEFAULT now(),
  last_seen_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX push_devices_user ON push_devices(user_id);
COMMENT ON COLUMN push_devices.token IS 'pii=device_identifier(T1) basis=contract retention=until sign-out, uninstall (FCM says unregistered) or 270 days unused';
COMMENT ON COLUMN push_devices.platform IS 'pii=device_info(T1) basis=contract retention=with token';

-- Per-person notification choices (default: alerts and the morning digest on).
ALTER TABLE users ADD COLUMN notify_prefs jsonb NOT NULL DEFAULT '{}'::jsonb;
COMMENT ON COLUMN users.notify_prefs IS 'pii=preference(T1) basis=contract retention=account';

-- Daily digest: the org-local day it was last sent to this member (one per day).
ALTER TABLE memberships ADD COLUMN digest_sent_on date;

-- An alert is pushed once, when it opens.
ALTER TABLE alerts ADD COLUMN pushed_at timestamptz;
