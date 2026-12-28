// Package config loads the bot's settings from environment variables,
// optionally seeded from a .env file in the working directory.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"osrs-events/internal/proofstorage"

	"github.com/joho/godotenv"
)

// Config holds every setting the bot reads from the environment.
type Config struct {
	DiscordToken                 string
	DatabasePath                 string
	GoogleApplicationCredentials string
	// DevMode runs the bot as the dev bot: with a clock that can jump forward and
	// without proof storage.
	DevMode bool
	R2      proofstorage.R2Config // empty in dev mode
}

// Load reads settings from the environment. A .env file in the working
// directory is loaded first if present; values already set in the
// environment take precedence. A missing .env file is not an error, but an
// unreadable or malformed one is. Load does not check that required values
// are set; call Validate for that.
func Load() (*Config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("load .env: %w", err)
	}

	cfg := &Config{
		DiscordToken:                 os.Getenv("DISCORD_TOKEN"),
		DatabasePath:                 envOrDefault("DATABASE_PATH", "osrs_events.db"),
		GoogleApplicationCredentials: os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"),
		DevMode:                      os.Getenv("DEV_MODE") == "true",
	}
	if !cfg.DevMode {
		cfg.R2 = proofstorage.R2Config{
			AccountID:       os.Getenv("R2_ACCOUNT_ID"),
			AccessKeyID:     os.Getenv("R2_ACCESS_KEY_ID"),
			SecretAccessKey: os.Getenv("R2_SECRET_ACCESS_KEY"),
			Bucket:          envOrDefault("R2_BUCKET", "pb-challenge"),
			PublicBaseURL:   os.Getenv("R2_PUBLIC_BASE_URL"),
		}
	}
	return cfg, nil
}

// Validate reports every required setting the bot needs that is missing, in
// one error, so a misconfigured deploy can be fixed in a single pass.
func (c *Config) Validate() error {
	var missing []string
	if strings.TrimSpace(c.DiscordToken) == "" {
		missing = append(missing, "DISCORD_TOKEN")
	}
	if strings.TrimSpace(c.GoogleApplicationCredentials) == "" {
		missing = append(missing, "GOOGLE_APPLICATION_CREDENTIALS")
	}
	if !c.DevMode {
		missing = append(missing, c.R2.MissingEnvVars()...)
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing or empty environment variables: %s", strings.Join(missing, ", "))
	}
	return nil
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
