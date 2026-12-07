package users

import (
	"slices"

	"github.com/gofiber/fiber/v3"

	"app/internal/platform/httpx"
	"app/internal/platform/push"
)

// Push devices and notification choices (M10c-B3):
//
//	POST   /v1/me/push-devices   {token, platform}  register this install (moves the token to the caller)
//	DELETE /v1/me/push-devices   {token}            forget it (sign-out); the token never goes in a URL
//	GET    /v1/me/notifications                     {alerts, digest, tasks, push_enabled}
//	PUT    /v1/me/notifications  {alerts?, digest?, tasks?}

type deviceIn struct {
	Token    string `json:"token" validate:"required,min=20,max=4096"`
	Platform string `json:"platform" validate:"omitempty,oneof=android ios web"`
}

func (m *Module) addPushDevice(c fiber.Ctx) error {
	var in deviceIn
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Platform == "" {
		return httpx.Err(422, "validation_failed", "platform is required")
	}
	_, err := m.d.DB.Exec(c, `INSERT INTO push_devices(user_id, token, platform) VALUES ($1,$2,$3)
		ON CONFLICT (token) DO UPDATE SET user_id=EXCLUDED.user_id, platform=EXCLUDED.platform, last_seen_at=now()`,
		httpx.UserID(c), in.Token, in.Platform)
	if err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (m *Module) removePushDevice(c fiber.Ctx) error {
	var in struct {
		Token string `json:"token" validate:"required,max=4096"`
	}
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if _, err := m.d.DB.Exec(c, `DELETE FROM push_devices WHERE token=$1 AND user_id=$2`, in.Token, httpx.UserID(c)); err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (m *Module) notifications(c fiber.Ctx) error {
	var prefs map[string]bool
	if err := m.d.DB.QueryRow(c, `SELECT notify_prefs FROM users WHERE id=$1`, httpx.UserID(c)).Scan(&prefs); err != nil {
		return err
	}
	out := fiber.Map{"push_enabled": m.d.Cfg.FCMServiceAccount != ""}
	for _, k := range push.Kinds {
		v, ok := prefs[k]
		out[k] = !ok || v
	}
	return c.JSON(out)
}

func (m *Module) setNotifications(c fiber.Ctx) error {
	var in map[string]any
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	set := map[string]bool{}
	fields := map[string]string{}
	for k, v := range in {
		b, ok := v.(bool)
		switch {
		case !slices.Contains(push.Kinds, k):
			fields[k] = "unknown"
		case !ok:
			fields[k] = "not_bool"
		default:
			set[k] = b
		}
	}
	if len(fields) > 0 {
		return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Invalid notification settings", Fields: fields}
	}
	if _, err := m.d.DB.Exec(c, `UPDATE users SET notify_prefs = notify_prefs || $2 WHERE id=$1`, httpx.UserID(c), set); err != nil {
		return err
	}
	return m.notifications(c)
}
