-- Platform settings edited by staff in the admin panel (not per org). First key: 'legal', the operator and contact
-- details the public privacy policy and terms pages are rendered with (backend/internal/legal).
CREATE TABLE platform_settings (
  key         text PRIMARY KEY CHECK (key ~ '^[a-z_]{2,40}$'),
  value       jsonb NOT NULL DEFAULT '{}',
  version     int NOT NULL DEFAULT 1,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid REFERENCES users(id)
);
INSERT INTO platform_settings(key) VALUES ('legal');
COMMENT ON COLUMN platform_settings.value IS 'pii=contact(Grievance Officer name, email and postal address published in the privacy policy as the law requires) basis=legal_obligation retention=until replaced';
