package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var allKeys = []string{
	"DISCORD_TOKEN", "DATABASE_PATH", "GOOGLE_APPLICATION_CREDENTIALS",
	"R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET", "R2_PUBLIC_BASE_URL",
}

// isolate runs the test in an empty directory with every config variable
// unset, restoring the real environment afterwards.
func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	for _, k := range allKeys {
		t.Setenv(k, "") // registers restore
		os.Unsetenv(k)  // godotenv only fills variables that are truly unset
	}
	return dir
}

func TestLoad_ReadsEnvironmentAndDefaults(t *testing.T) {
	isolate(t)
	t.Setenv("DISCORD_TOKEN", "tok")
	t.Setenv("R2_PUBLIC_BASE_URL", "https://proofs.example")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DiscordToken != "tok" || cfg.R2.PublicBaseURL != "https://proofs.example" {
		t.Errorf("env values not read: %+v", cfg)
	}
	if cfg.DatabasePath != "osrs_events.db" || cfg.R2.Bucket != "pb-challenge" {
		t.Errorf("defaults not applied: DatabasePath=%q Bucket=%q", cfg.DatabasePath, cfg.R2.Bucket)
	}
}

func TestLoad_DotEnvFileFillsUnsetVariablesOnly(t *testing.T) {
	dir := isolate(t)
	t.Setenv("DATABASE_PATH", "from-env.db")
	dotenv := "DISCORD_TOKEN=from-file\nDATABASE_PATH=from-file.db\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DiscordToken != "from-file" {
		t.Errorf("DiscordToken = %q, want value from .env", cfg.DiscordToken)
	}
	if cfg.DatabasePath != "from-env.db" {
		t.Errorf("DatabasePath = %q, want the environment to win over .env", cfg.DatabasePath)
	}
}

func TestLoad_MalformedDotEnvIsAnError(t *testing.T) {
	dir := isolate(t)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DISCORD_TOKEN=\"unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("Load with a malformed .env succeeded, want an error")
	}
}

func TestValidate(t *testing.T) {
	complete := Config{DiscordToken: "tok", GoogleApplicationCredentials: "creds.json"}
	complete.R2.AccountID = "acct"
	complete.R2.AccessKeyID = "key"
	complete.R2.SecretAccessKey = "secret"
	complete.R2.Bucket = "bucket"
	complete.R2.PublicBaseURL = "https://proofs.example"
	if err := complete.Validate(); err != nil {
		t.Errorf("Validate(complete config) = %v, want nil", err)
	}

	err := (&Config{DiscordToken: "  "}).Validate()
	if err == nil {
		t.Fatal("Validate(empty config) = nil, want an error")
	}
	for _, name := range []string{"DISCORD_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS", "R2_ACCOUNT_ID", "R2_PUBLIC_BASE_URL"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("Validate error %q does not mention %s", err, name)
		}
	}
}
