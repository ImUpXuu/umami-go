// Package config reads the environment the same way the reference implementation
// does: every switch is "set = enabled", with the handful of defaults documented in
// src/lib/config.ts, src/lib/api-key.ts, src/lib/two-factor/crypto.ts and
// scripts/check-env.js.
package config

import (
	"fmt"
	"os"
	"strings"
)

type Config struct {
	AppSecret         string
	DatabaseURL       string
	DirectDatabaseURL string

	TwoFactorKey string

	CloudMode bool
	BasePath  string

	DisableBotCheck  bool
	DisableLogin     bool
	DisableTelemetry bool
	DisableUpdates   bool
	PrivateMode      bool
	ForceSSL         bool
	CORSMaxAge       string

	TrustedProxies string
	ClientIPHeader string

	MigrateOnStart bool

	// FrontendURL points at the Next standalone process; when set, every
	// non-API request is reverse-proxied there (stage 6). FrontendRoot is the
	// standalone directory whose public/ holds the tracker scripts.
	FrontendURL  string
	FrontendRoot string
}

func envFlag(name string) bool {
	v := strings.TrimSpace(os.Getenv(name))
	return v != "" && v != "0" && !strings.EqualFold(v, "false")
}

// Load validates the required values the way src/lib/app-secret.ts does and
// returns the runtime configuration.
func Load() (*Config, error) {
	secret := strings.TrimSpace(os.Getenv("APP_SECRET"))
	if secret == "" || secret == "replace-me-with-a-random-string" {
		return nil, fmt.Errorf(
			"APP_SECRET must be set to a non-empty secret and cannot use the default placeholder. " +
				"Generate one with \"openssl rand -hex 32\" and set APP_SECRET in your environment or .env file.")
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is not set")
	}
	if strings.HasPrefix(dbURL, "mysql") || strings.HasPrefix(dbURL, "clickhouse") {
		return nil, fmt.Errorf("unsupported DATABASE_URL scheme: only postgresql is implemented (v3.5.0 has no MySQL schema)")
	}

	corsMaxAge := os.Getenv("CORS_MAX_AGE")
	if corsMaxAge == "" {
		corsMaxAge = "86400"
	}

	return &Config{
		AppSecret:         secret,
		DatabaseURL:       dbURL,
		DirectDatabaseURL: firstNonEmpty(os.Getenv("DIRECT_DATABASE_URL"), dbURL),
		TwoFactorKey:      os.Getenv("TWO_FACTOR_ENCRYPTION_KEY"),
		CloudMode:         envFlag("CLOUD_MODE"),
		BasePath:          strings.TrimRight(os.Getenv("BASE_PATH"), "/"),
		DisableBotCheck:   envFlag("DISABLE_BOT_CHECK"),
		DisableLogin:      envFlag("DISABLE_LOGIN"),
		DisableTelemetry:  envFlag("DISABLE_TELEMETRY"),
		DisableUpdates:    envFlag("DISABLE_UPDATES"),
		PrivateMode:       envFlag("PRIVATE_MODE"),
		ForceSSL:          envFlag("FORCE_SSL"),
		CORSMaxAge:        corsMaxAge,
		TrustedProxies:    os.Getenv("TRUSTED_PROXIES"),
		ClientIPHeader:    os.Getenv("CLIENT_IP_HEADER"),
		MigrateOnStart:    !envFlag("SKIP_DB_MIGRATION"),
		FrontendURL:       strings.TrimRight(os.Getenv("FRONTEND_URL"), "/"),
		FrontendRoot:      strings.TrimRight(os.Getenv("FRONTEND_ROOT"), "/"),
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// IsTwoFactorConfigured mirrors src/lib/two-factor/crypto.ts: a 64 hex character key.
func (c *Config) IsTwoFactorConfigured() bool {
	if len(c.TwoFactorKey) != 64 {
		return false
	}
	for _, r := range c.TwoFactorKey {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// IsAPIAKeyEnabled mirrors src/lib/api-key.ts isApiKeyEnabled(): API keys are a
// self-hosted feature and are disabled in cloud mode.
func (c *Config) IsAPIKeyEnabled() bool {
	return !c.CloudMode
}
