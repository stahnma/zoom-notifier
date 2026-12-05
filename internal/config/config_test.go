package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Port != 8888 {
		t.Errorf("expected default port 8888, got %d", cfg.Server.Port)
	}
	if cfg.Server.Host != "localhost" {
		t.Errorf("expected default host localhost, got %s", cfg.Server.Host)
	}
	if cfg.Database.Path != "./zoom-notifier.db" {
		t.Errorf("expected default db path, got %s", cfg.Database.Path)
	}
	if cfg.Log.Level != "info" {
		t.Errorf("expected default log level info, got %s", cfg.Log.Level)
	}
	if cfg.Log.Format != "text" {
		t.Errorf("expected default log format text, got %s", cfg.Log.Format)
	}
}

func TestLoadLogFormatFromTOML(t *testing.T) {
	dir := t.TempDir()
	tomlPath := filepath.Join(dir, "config.toml")
	err := os.WriteFile(tomlPath, []byte(`
[log]
format = "json"
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Log.Format != "json" {
		t.Errorf("expected log format json, got %s", cfg.Log.Format)
	}
}

func TestLoadFromTOMLFile(t *testing.T) {
	dir := t.TempDir()
	tomlPath := filepath.Join(dir, "config.toml")
	err := os.WriteFile(tomlPath, []byte(`
[server]
port = 9999
host = "0.0.0.0"

[log]
level = "debug"
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(tomlPath)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Port != 9999 {
		t.Errorf("expected port 9999, got %d", cfg.Server.Port)
	}
	if cfg.Server.Host != "0.0.0.0" {
		t.Errorf("expected host 0.0.0.0, got %s", cfg.Server.Host)
	}
	if cfg.Log.Level != "debug" {
		t.Errorf("expected log level debug, got %s", cfg.Log.Level)
	}
}

func TestLoadFromEnvVars(t *testing.T) {
	t.Setenv("ZOOM_SECRET", "testsecret")
	t.Setenv("ZOOMNOTIFIER_ADMIN_KEY", "testadminkey")
	t.Setenv("ZOOMNOTIFIER_ENCRYPTION_KEY", "deadbeef")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Zoom.WebhookSecret != "testsecret" {
		t.Errorf("expected zoom secret testsecret, got %s", cfg.Zoom.WebhookSecret)
	}
	if cfg.Admin.APIKey != "testadminkey" {
		t.Errorf("expected admin key testadminkey, got %s", cfg.Admin.APIKey)
	}
	if cfg.Database.EncryptionKey != "deadbeef" {
		t.Errorf("expected encryption key deadbeef, got %s", cfg.Database.EncryptionKey)
	}
}

// Everything a container deployment needs can be set without a config file.
func TestLoadDeploymentSettingsFromEnvVars(t *testing.T) {
	env := map[string]string{
		"ZOOMNOTIFIER_HOST":             "0.0.0.0",
		"ZOOMNOTIFIER_PORT":             "8080",
		"ZOOMNOTIFIER_URL":              "https://zoom.example.com",
		"ZOOMNOTIFIER_CLIENT_IP_HEADER": "CF-Connecting-IP",
		"ZOOMNOTIFIER_DB_PATH":          "/data/zoom-notifier.db",
		"ZOOMNOTIFIER_LOG_LEVEL":        "debug",
		"ZOOMNOTIFIER_LOG_FORMAT":       "json",
		"ZOOM_ACCOUNT_ID":               "acct-1",
		"ZOOM_CLIENT_ID":                "zcid",
		"ZOOM_CLIENT_SECRET":            "zcsec",
	}
	for k, v := range env {
		t.Setenv(k, v)
	}

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	checks := []struct{ name, got, want string }{
		{"server.host", cfg.Server.Host, "0.0.0.0"},
		{"server.url", cfg.Server.URL, "https://zoom.example.com"},
		{"server.client_ip_header", cfg.Server.ClientIPHeader, "CF-Connecting-IP"},
		{"database.path", cfg.Database.Path, "/data/zoom-notifier.db"},
		{"log.level", cfg.Log.Level, "debug"},
		{"log.format", cfg.Log.Format, "json"},
		{"zoom.account_id", cfg.Zoom.AccountID, "acct-1"},
		{"zoom.client_id", cfg.Zoom.ClientID, "zcid"},
		{"zoom.client_secret", cfg.Zoom.ClientSecret, "zcsec"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
	if cfg.Server.Port != 8080 {
		t.Errorf("server.port = %d, want 8080", cfg.Server.Port)
	}
}

func validConfig() *Config {
	return &Config{
		Zoom:  ZoomConfig{WebhookSecret: "secret", AccountID: "acct"},
		Slack: SlackConfig{ClientID: "cid", ClientSecret: "csec", SigningSecret: "ssec"},
		Admin: AdminConfig{APIKey: "key"},
		Log:   LogConfig{Format: "text"},
	}
}

func TestValidate_AllPresent(t *testing.T) {
	cfg := validConfig()
	if err := cfg.Validate(); err != nil {
		t.Errorf("expected no error, got: %v", err)
	}
}

func TestValidate_MissingWebhookSecret(t *testing.T) {
	cfg := validConfig()
	cfg.Zoom.WebhookSecret = ""
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for missing webhook secret")
	}
	if !contains(err.Error(), "zoom.webhook_secret") {
		t.Errorf("expected error to mention zoom.webhook_secret, got: %v", err)
	}
}

func TestValidate_MissingAccountID(t *testing.T) {
	cfg := validConfig()
	cfg.Zoom.AccountID = ""
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for missing account ID")
	}
	if !contains(err.Error(), "zoom.account_id") {
		t.Errorf("expected error to mention zoom.account_id, got: %v", err)
	}
}

func TestValidate_MissingSlackClientID(t *testing.T) {
	cfg := validConfig()
	cfg.Slack.ClientID = ""
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for missing Slack client ID")
	}
	if !contains(err.Error(), "slack.client_id") {
		t.Errorf("expected error to mention slack.client_id, got: %v", err)
	}
}

func TestValidate_MissingSlackClientSecret(t *testing.T) {
	cfg := validConfig()
	cfg.Slack.ClientSecret = ""
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for missing Slack client secret")
	}
	if !contains(err.Error(), "slack.client_secret") {
		t.Errorf("expected error to mention slack.client_secret, got: %v", err)
	}
}

func TestValidate_MissingSigningSecret(t *testing.T) {
	cfg := validConfig()
	cfg.Slack.SigningSecret = ""
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for missing signing secret")
	}
	if !contains(err.Error(), "slack.signing_secret") {
		t.Errorf("expected error to mention slack.signing_secret, got: %v", err)
	}
}

func TestValidate_MissingAdminKey(t *testing.T) {
	cfg := validConfig()
	cfg.Admin.APIKey = ""
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for missing admin key")
	}
	if !contains(err.Error(), "admin.api_key") {
		t.Errorf("expected error to mention admin.api_key, got: %v", err)
	}
}

func TestValidate_MultipleFieldsMissing(t *testing.T) {
	cfg := &Config{}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for empty config")
	}
	// Should mention all missing fields
	for _, field := range []string{"zoom.webhook_secret", "zoom.account_id", "slack.client_id", "slack.client_secret", "slack.signing_secret", "admin.api_key"} {
		if !contains(err.Error(), field) {
			t.Errorf("expected error to mention %s, got: %v", field, err)
		}
	}
}

func TestValidate_InvalidLogFormat(t *testing.T) {
	cfg := validConfig()
	cfg.Log.Format = "xml"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for invalid log format")
	}
	if !contains(err.Error(), "log.format") {
		t.Errorf("expected error to mention log.format, got: %v", err)
	}
}

func TestValidate_JSONLogFormat(t *testing.T) {
	cfg := validConfig()
	cfg.Log.Format = "json"
	if err := cfg.Validate(); err != nil {
		t.Errorf("expected no error for json format, got: %v", err)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchString(s, substr)
}

func searchString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
