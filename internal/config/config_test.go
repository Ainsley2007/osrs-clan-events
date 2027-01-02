package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"osrs-events/internal/proofstorage"
)

var allKeys = []string{
	"DISCORD_TOKEN", "DATABASE_PATH", "GOOGLE_APPLICATION_CREDENTIALS",
	"R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET", "R2_PUBLIC_BASE_URL", "DEV_MODE", "POINTS_START",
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

func TestLoad_MalformedDotEnvKeepsSecretsOutOfTheError(t *testing.T) {
	for _, dotenv := range []string{
		"A-B\nDISCORD_TOKEN=made-up-token\nR2_SECRET_ACCESS_KEY=made-up-key\n",
		"DISCORD_TOKEN=\"made-up-token\nR2_SECRET_ACCESS_KEY=made-up-key\n",
	} {
		dir := isolate(t)
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(); err == nil || strings.Contains(err.Error(), "made-up") || !strings.Contains(err.Error(), ".env") {
			t.Errorf("Load() with %q = %v, want an error about .env without the secrets", dotenv, err)
		}
	}
}

func TestDevModeNeedsNoR2AndIgnoresIt(t *testing.T) {
	isolate(t)
	t.Setenv("DISCORD_TOKEN", "tok")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "creds.json")
	load := func() *Config {
		t.Helper()
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return cfg
	}

	for _, off := range []string{"", "false"} {
		t.Setenv("DEV_MODE", off)
		if cfg := load(); cfg.DevMode || cfg.Validate() == nil {
			t.Errorf("DEV_MODE=%q: DevMode = %v, Validate() = %v, want R2 to be required", off, cfg.DevMode, cfg.Validate())
		}
	}

	t.Setenv("DEV_MODE", "true")
	if err := load().Validate(); err != nil {
		t.Errorf("Validate() in dev mode = %v, want nil", err)
	}
	t.Setenv("R2_ACCOUNT_ID", "acct")
	t.Setenv("R2_ACCESS_KEY_ID", "key")
	if cfg := load(); !cfg.DevMode || cfg.R2 != (proofstorage.R2Config{}) {
		t.Errorf("DevMode = %v, R2 = %+v, want dev mode without R2 settings", cfg.DevMode, cfg.R2)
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

func TestPointsStart(t *testing.T) {
	isolate(t)
	tests := []struct{ value, want, wantErr string }{
		{"", "0001-01-01", ""},
		{"2027-02-07", "2027-02-07", ""},
		{" 2026-10-04 ", "2026-10-04", ""},
		{"2027-02-08", "", "POINTS_START is 2027-02-08, which is a Monday; a week starts on a Sunday"},
		{"7 February", "", `POINTS_START is "7 February", which is not a date like 2027-02-07`},
		{"2027-02-30", "", "not a date"},
	}
	for _, tt := range tests {
		t.Setenv("POINTS_START", tt.value)
		cfg, err := Load()
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("POINTS_START=%q: error = %v, want %q", tt.value, err, tt.wantErr)
			}
			continue
		}
		if err != nil || cfg.PointsStart.Format("2006-01-02") != tt.want {
			t.Errorf("POINTS_START=%q: PointsStart = %v, %v, want %s", tt.value, cfg, err, tt.want)
		}
	}
}
