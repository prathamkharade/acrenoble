// Package push sends phone notifications through Firebase Cloud Messaging (HTTP v1 API).
//
// It is off (nothing is sent, nothing fails) until FCM_SERVICE_ACCOUNT holds a Google service-account JSON key.
// Writers never call FCM: they enqueue a "push.send" job (Notify, Alert, EventAlert) in their own transaction and
// the worker sends it, so an FCM outage never blocks a request.
package push

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Message is what a phone shows. Data carries ids for the app to open the right screen (strings only, FCM rule).
type Message struct {
	Title string            `json:"title"`
	Body  string            `json:"body"`
	Data  map[string]string `json:"data,omitempty"`
}

// Sender delivers one message to one registration token.
type Sender interface {
	Send(ctx context.Context, token string, m Message) error
}

// ErrUnregistered: the token is dead (app uninstalled, token rotated); delete it.
var ErrUnregistered = errors.New("push: token unregistered")

// ServiceAccount is the part of a Google service-account key the client needs.
type ServiceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// ParseServiceAccount accepts the key file's JSON, or the same JSON base64-encoded (easier in .env files).
func ParseServiceAccount(s string) (ServiceAccount, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return ServiceAccount{}, errors.New("FCM_SERVICE_ACCOUNT is neither JSON nor base64 JSON")
		}
		s = string(b)
	}
	var sa ServiceAccount
	if err := json.Unmarshal([]byte(s), &sa); err != nil {
		return sa, fmt.Errorf("FCM_SERVICE_ACCOUNT: %w", err)
	}
	if sa.ProjectID == "" || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return sa, errors.New("FCM_SERVICE_ACCOUNT needs project_id, client_email and private_key")
	}
	if sa.TokenURI == "" {
		sa.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return sa, nil
}

// FCM is the HTTP v1 client. Base is the API origin (tests point it at a fake server).
type FCM struct {
	Base   string
	sa     ServiceAccount
	key    *rsa.PrivateKey
	hc     *http.Client
	mu     sync.Mutex
	access string
	exp    time.Time
}

// NewFCM returns nil (push off) when serviceAccount is empty.
func NewFCM(serviceAccount, base string) (*FCM, error) {
	if strings.TrimSpace(serviceAccount) == "" {
		return nil, nil
	}
	sa, err := ParseServiceAccount(serviceAccount)
	if err != nil {
		return nil, err
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(sa.PrivateKey))
	if err != nil {
		return nil, fmt.Errorf("FCM_SERVICE_ACCOUNT private_key: %w", err)
	}
	if base == "" {
		base = "https://fcm.googleapis.com"
	}
	return &FCM{Base: strings.TrimRight(base, "/"), sa: sa, key: key, hc: &http.Client{Timeout: 15 * time.Second}}, nil
}

// token returns a cached OAuth access token, fetching a new one (signed JWT grant) when it is near expiry.
func (f *FCM) token(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.access != "" && time.Now().Before(f.exp.Add(-2*time.Minute)) {
		return f.access, nil
	}
	now := time.Now()
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": f.sa.ClientEmail, "scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud": f.sa.TokenURI, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}).SignedString(f.key)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.sa.TokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := f.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("push: token endpoint answered %d", res.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || out.AccessToken == "" {
		return "", errors.New("push: token endpoint answered without access_token")
	}
	f.access, f.exp = out.AccessToken, now.Add(time.Duration(max(out.ExpiresIn, 60))*time.Second)
	return f.access, nil
}

// Send posts one message. 404/UNREGISTERED and an invalid token → ErrUnregistered; 401 drops the cached token.
func (f *FCM) Send(ctx context.Context, token string, m Message) error {
	access, err := f.token(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"message": map[string]any{
		"token":        token,
		"notification": map[string]string{"title": m.Title, "body": m.Body},
		"data":         m.Data,
		"android":      map[string]any{"priority": "high"},
	}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		f.Base+"/v1/projects/"+url.PathEscape(f.sa.ProjectID)+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	res, err := f.hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	msg := string(raw)
	switch {
	case res.StatusCode == http.StatusNotFound || strings.Contains(msg, "UNREGISTERED"):
		return ErrUnregistered
	case res.StatusCode == http.StatusBadRequest && strings.Contains(msg, "registration token"):
		return ErrUnregistered
	case res.StatusCode == http.StatusUnauthorized:
		f.mu.Lock()
		f.access = ""
		f.mu.Unlock()
	}
	return fmt.Errorf("push: FCM answered %d", res.StatusCode) // never log the body: it echoes the token
}
