package config

import (
	"bytes"
	"strings"
	"testing"
)

// prodConfig returns a production config that passes validation.
func prodConfig() *Config {
	return &Config{
		Env:           "production",
		JWTSecret:     bytes.Repeat([]byte("j"), 48),
		DataEncKey:    bytes.Repeat([]byte("e"), 32),
		DataIndexKey:  bytes.Repeat([]byte("i"), 32),
		EmailProvider: "smtp",
		S3AccessKey:   "real-access",
		S3SecretKey:   "real-secret",
		CORSOrigins:   []string{"https://app.example.com"},

		AnthropicEndpoint:   "https://api.anthropic.com",
		OpenWeatherEndpoint: "https://api.openweathermap.org",
		AgmarknetEndpoint:   "https://api.data.gov.in",
	}
}

func TestValidateProdAcceptsRealSecrets(t *testing.T) {
	t.Setenv("DATA_ENC_KEY", "cmVhbA==")
	t.Setenv("DATA_INDEX_KEY", "cmVhbA==")
	if err := prodConfig().validate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// The repo is public, so every sample value from .env.example must be rejected in production.
func TestValidateProdRejectsPublicSampleValues(t *testing.T) {
	cases := map[string]func(c *Config){
		"jwt":       func(c *Config) { c.JWTSecret = []byte("DEV-ONLY-jwt-secret-change-me-0123456789abcdef") },
		"enc key":   func(c *Config) { t.Setenv("DATA_ENC_KEY", "REVWLU9OTFktRU5DLUtFWS0wMTIzNDU2Nzg5YWJjZGU=") },
		"index key": func(c *Config) { t.Setenv("DATA_INDEX_KEY", "REVWLU9OTFktSURYLUtFWS0wMTIzNDU2Nzg5YWJjZGU=") },
		"s3 secret": func(c *Config) { c.S3SecretKey = "minioadmin" },
		"s3 access": func(c *Config) { c.S3AccessKey = "minioadmin" },
		"email":     func(c *Config) { c.EmailProvider = "console" },
		"cors":      func(c *Config) { c.CORSOrigins = []string{"*"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATA_ENC_KEY", "cmVhbA==")
			t.Setenv("DATA_INDEX_KEY", "cmVhbA==")
			c := prodConfig()
			mutate(c)
			if err := c.validate(); err == nil {
				t.Fatal("expected production validation to fail")
			}
		})
	}
}

func TestValidateDevAllowsSampleValues(t *testing.T) {
	c := prodConfig()
	c.Env = "development"
	c.JWTSecret = []byte("DEV-ONLY-jwt-secret-change-me-0123456789abcdef")
	c.S3SecretKey = "minioadmin"
	c.EmailProvider = "console"
	if err := c.validate(); err != nil && strings.Contains(err.Error(), "production") {
		t.Fatalf("dev should allow sample values: %v", err)
	}
}

func TestValidateFCMServiceAccount(t *testing.T) {
	t.Setenv("DATA_ENC_KEY", "cmVhbA==")
	t.Setenv("DATA_INDEX_KEY", "cmVhbA==")
	good := `{"project_id":"p","client_email":"x@p.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----\n"}`
	c := prodConfig()
	c.FCMServiceAccount, c.FCMEndpoint = good, "https://fcm.googleapis.com"
	if err := c.validate(); err != nil {
		t.Fatalf("real key rejected: %v", err)
	}
	for name, mod := range map[string]func(*Config){
		"broken json":   func(c *Config) { c.FCMServiceAccount = "{nope" },
		"no key":        func(c *Config) { c.FCMServiceAccount = `{"project_id":"p","client_email":"e"}` },
		"dev marker":    func(c *Config) { c.FCMServiceAccount = strings.Replace(good, `"p"`, `"DEV-ONLY"`, 1) },
		"fake endpoint": func(c *Config) { c.FCMEndpoint = "http://127.0.0.1:9999" },
	} {
		c := prodConfig()
		c.FCMServiceAccount, c.FCMEndpoint = good, "https://fcm.googleapis.com"
		mod(c)
		if c.validate() == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}

func TestValidateIntegrationsProd(t *testing.T) {
	t.Setenv("DATA_ENC_KEY", "cmVhbA==")
	t.Setenv("DATA_INDEX_KEY", "cmVhbA==")
	c := prodConfig()
	c.AnthropicKey = "sk-ant-real"
	c.DemoEnabled, c.DemoPassword = true, "a-real-demo-password"
	if err := c.validate(); err != nil {
		t.Fatalf("real key rejected: %v", err)
	}
	for name, mod := range map[string]func(*Config){
		"anthropic dev key":       func(c *Config) { c.AnthropicKey = "DEV-ONLY" },
		"anthropic fake endpoint": func(c *Config) { c.AnthropicEndpoint = "http://127.0.0.1:9999" },
		"owm fake endpoint":       func(c *Config) { c.OpenWeatherEndpoint = "http://127.0.0.1:9999" },
		"agmarknet fake endpoint": func(c *Config) { c.AgmarknetEndpoint = "http://127.0.0.1:9999" },
		"agmarknet sample key":    func(c *Config) { c.AgmarknetKey = "DEV-ONLY" },
		"vendor private":          func(c *Config) { c.VendorAllowPrivate = true },
		"demo without password":   func(c *Config) { c.DemoEnabled = true },
		"demo short password":     func(c *Config) { c.DemoEnabled = true; c.DemoPassword = "short" },
		"demo sample password":    func(c *Config) { c.DemoEnabled = true; c.DemoPassword = "DEV-ONLY-demo-pass" },
	} {
		c := prodConfig()
		mod(c)
		if c.validate() == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}
