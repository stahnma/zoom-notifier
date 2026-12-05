package config

import (
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

type Config struct {
	Server   ServerConfig
	Database DatabaseConfig
	Zoom     ZoomConfig
	Slack    SlackConfig
	Admin    AdminConfig
	Log      LogConfig
}

type ServerConfig struct {
	Port int
	Host string
	URL  string
	// ClientIPHeader names a request header carrying the real client IP, set
	// by a trusted reverse proxy (e.g. "CF-Connecting-IP" behind Cloudflare,
	// "Fly-Client-IP" on Fly.io). Empty uses the TCP peer address.
	ClientIPHeader string
}

// envBindings maps config keys to the environment variables that set them.
var envBindings = map[string]string{
	"server.host":             "ZOOMNOTIFIER_HOST",
	"server.port":             "ZOOMNOTIFIER_PORT",
	"server.url":              "ZOOMNOTIFIER_URL",
	"server.client_ip_header": "ZOOMNOTIFIER_CLIENT_IP_HEADER",
	"database.path":           "ZOOMNOTIFIER_DB_PATH",
	"database.encryption_key": "ZOOMNOTIFIER_ENCRYPTION_KEY",
	"zoom.webhook_secret":     "ZOOM_SECRET",
	"zoom.account_id":         "ZOOM_ACCOUNT_ID",
	"zoom.client_id":          "ZOOM_CLIENT_ID",
	"zoom.client_secret":      "ZOOM_CLIENT_SECRET",
	"slack.client_id":         "SLACK_CLIENT_ID",
	"slack.client_secret":     "SLACK_CLIENT_SECRET",
	"slack.signing_secret":    "SLACK_SIGNING_SECRET",
	"admin.api_key":           "ZOOMNOTIFIER_ADMIN_KEY",
	"log.level":               "ZOOMNOTIFIER_LOG_LEVEL",
	"log.format":              "ZOOMNOTIFIER_LOG_FORMAT",
}

type DatabaseConfig struct {
	Path string
	// EncryptionKey is a hex-encoded 32-byte key used to encrypt secrets
	// (bot tokens, API keys, Zoom client secrets, IRC passwords) at rest.
	// Empty disables encryption. Losing this key makes stored secrets
	// unrecoverable.
	EncryptionKey string
}

type ZoomConfig struct {
	WebhookSecret string
	AccountID     string
	ClientID      string
	ClientSecret  string
}

type SlackConfig struct {
	ClientID      string
	ClientSecret  string
	SigningSecret string
}

type AdminConfig struct {
	APIKey string
}

type LogConfig struct {
	Level  string
	Format string // "text" (default) or "json"
}

// Validate checks that all required configuration fields are set.
// Returns an error listing all missing fields.
func (c *Config) Validate() error {
	var missing []string
	if c.Zoom.WebhookSecret == "" {
		missing = append(missing, "zoom.webhook_secret")
	}
	if c.Zoom.AccountID == "" {
		missing = append(missing, "zoom.account_id")
	}
	if c.Slack.ClientID == "" {
		missing = append(missing, "slack.client_id")
	}
	if c.Slack.ClientSecret == "" {
		missing = append(missing, "slack.client_secret")
	}
	if c.Slack.SigningSecret == "" {
		missing = append(missing, "slack.signing_secret")
	}
	if c.Admin.APIKey == "" {
		missing = append(missing, "admin.api_key")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required config: %s", strings.Join(missing, ", "))
	}
	if c.Log.Format != "text" && c.Log.Format != "json" {
		return fmt.Errorf("invalid log.format %q: must be \"text\" or \"json\"", c.Log.Format)
	}
	return nil
}

func Load(configPath string) (*Config, error) {
	v := viper.New()
	v.SetConfigType("toml")

	// Defaults
	v.SetDefault("server.port", 8888)
	v.SetDefault("server.host", "localhost")
	v.SetDefault("database.path", "./zoom-notifier.db")
	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "text")

	// Environment variable bindings
	for key, env := range envBindings {
		if err := v.BindEnv(key, env); err != nil {
			return nil, fmt.Errorf("bind env %s to %s: %w", env, key, err)
		}
	}

	// Load config file
	if configPath != "" {
		v.SetConfigFile(configPath)
	} else {
		v.SetConfigName("config")
		v.AddConfigPath(".")
		v.AddConfigPath("$HOME/.config/zoom-notifier")
		v.AddConfigPath("/etc/zoom-notifier")
	}

	// Read config file (ignore "not found" errors — env/defaults are fine)
	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok && configPath != "" {
			return nil, err
		}
	}

	cfg := &Config{}
	cfg.Server.Port = v.GetInt("server.port")
	cfg.Server.Host = v.GetString("server.host")
	cfg.Server.URL = v.GetString("server.url")
	cfg.Server.ClientIPHeader = v.GetString("server.client_ip_header")
	cfg.Database.Path = v.GetString("database.path")
	cfg.Database.EncryptionKey = v.GetString("database.encryption_key")
	cfg.Zoom.WebhookSecret = v.GetString("zoom.webhook_secret")
	cfg.Zoom.AccountID = v.GetString("zoom.account_id")
	cfg.Zoom.ClientID = v.GetString("zoom.client_id")
	cfg.Zoom.ClientSecret = v.GetString("zoom.client_secret")
	cfg.Slack.ClientID = v.GetString("slack.client_id")
	cfg.Slack.ClientSecret = v.GetString("slack.client_secret")
	cfg.Slack.SigningSecret = v.GetString("slack.signing_secret")
	cfg.Admin.APIKey = v.GetString("admin.api_key")
	cfg.Log.Level = v.GetString("log.level")
	cfg.Log.Format = v.GetString("log.format")

	return cfg, nil
}
