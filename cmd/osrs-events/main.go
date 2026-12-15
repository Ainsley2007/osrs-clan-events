// Command osrs-events runs the OSRS clan events Discord bot: weekly Boss of
// the Week and Skill of the Week competitions, PB leaderboards and donation
// tracking. Configuration comes from the environment; see README.md.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"osrs-events/internal/config"
	"osrs-events/internal/database"
	"osrs-events/internal/discord"
	"osrs-events/internal/firebase"
	"osrs-events/internal/logging"
	"osrs-events/internal/osrs"
	"osrs-events/internal/proofstorage"

	_ "modernc.org/sqlite" // registers the "sqlite" driver used by database
)

func main() {
	// run returns instead of calling log.Fatal itself, so its deferred
	// cleanups (database, Discord session, scheduler) always run before the
	// process exits, even when startup fails halfway.
	if err := run(); err != nil {
		log.Fatalf("Startup failed: %v", err)
	}
}

func run() error {
	// ─── Configuration ─────────────────────────────────────────────
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}

	// ─── Logging (colored stdout + plain rotating file) ───────────
	logPath := os.Getenv("LOG_FILE")
	if logPath == "" {
		logPath = "logs/app.log"
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		log.Printf("Warning: could not create log directory: %v", err)
	}
	appLog := logging.New(logPath)
	log.SetFlags(0)
	log.SetOutput(appLog.StdWriter())

	// Cancelled on SIGINT/SIGTERM (docker stop, Watchtower redeploys). Created
	// early so a signal during the scheduler's startup rollover is honoured.
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	// ─── Database ─────────────────────────────────────────────────
	db, err := database.NewSQLiteStore(cfg.DatabasePath)
	if err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	defer db.Close()

	// ─── Firebase (Remote Config for event definitions) ─────────────
	fbClient, err := firebase.New(context.Background(), cfg.GoogleApplicationCredentials)
	if err != nil {
		return fmt.Errorf("initialize Firebase: %w", err)
	}
	log.Println("Firebase initialized successfully")

	remoteConfigClient, err := firebase.NewRemoteConfigClient(context.Background(), fbClient.App)
	if err != nil {
		return fmt.Errorf("initialize Remote Config client: %w", err)
	}
	log.Println("Firebase Remote Config initialized successfully")

	// ─── OSRS API client ───────────────────────────────────────────
	osrsClient := osrs.NewClient()
	log.Println("OSRS API client initialized successfully")

	// ─── Proof storage (Cloudflare R2) ─────────────────────────────
	r2Store, err := proofstorage.NewR2Store(cfg.R2)
	if err != nil {
		return fmt.Errorf("initialize R2 proof storage: %w", err)
	}
	log.Println("R2 proof storage initialized successfully")

	// ─── Discord bot ──────────────────────────────────────────────
	bot, err := discord.New(cfg.DiscordToken, db, osrsClient, remoteConfigClient, r2Store, appLog)
	if err != nil {
		return fmt.Errorf("create Discord bot: %w", err)
	}
	if err := bot.Start(); err != nil {
		return fmt.Errorf("start Discord bot: %w", err)
	}
	defer bot.Stop()
	log.Println("Discord bot is running...")

	// Global commands (""). Use a guild ID for instant updates during development.
	if err := bot.RegisterCommands(""); err != nil {
		log.Printf("Failed to register commands: %v", err)
	}

	// ─── Scheduler (rollover, hourly snapshots, pending starts) ───
	// Deferred calls run in reverse: the scheduler is stopped (and waited
	// for) before the bot disconnects and before the database is closed.
	sched := bot.Scheduler(db)
	sched.Start(ctx)
	defer sched.Stop()
	log.Println("Scheduler started successfully")

	// ─── Run until shutdown signal ─────────────────────────────────
	<-ctx.Done()
	// Restore default signal handling so a second Ctrl+C exits immediately
	// instead of waiting for in-flight work.
	stopSignals()
	log.Println("Shutting down: waiting for in-flight scheduler work...")
	return nil
}
