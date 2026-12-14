package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"osrs-events/internal/config"
	"osrs-events/internal/database"
	"osrs-events/internal/discord"
	"osrs-events/internal/firebase"
	"osrs-events/internal/logging"
	"osrs-events/internal/osrs"
	"osrs-events/internal/proofstorage"
)

func main() {
	// ─── Configuration ─────────────────────────────────────────────
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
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
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer db.Close()

	// ─── Firebase (Remote Config for event definitions) ─────────────
	fbClient, err := firebase.New(context.Background(), cfg.GoogleApplicationCredentials)
	if err != nil {
		log.Fatalf("Failed to initialize Firebase: %v", err)
	}
	log.Println("Firebase initialized successfully")

	remoteConfigClient, err := firebase.NewRemoteConfigClient(context.Background(), fbClient.App)
	if err != nil {
		log.Fatalf("Failed to initialize Remote Config client: %v", err)
	}
	log.Println("Firebase Remote Config initialized successfully")

	// ─── OSRS API client ───────────────────────────────────────────
	osrsClient := osrs.NewClient()
	log.Println("OSRS API client initialized successfully")

	// ─── Proof storage (Cloudflare R2) ─────────────────────────────
	if missing := cfg.R2.MissingEnvVars(); len(missing) > 0 {
		log.Fatalf("R2 proof storage is required but not configured. Missing or empty: %s", strings.Join(missing, ", "))
	}
	r2Store, err := proofstorage.NewR2Store(cfg.R2)
	if err != nil {
		log.Fatalf("Failed to initialize R2 proof storage: %v", err)
	}
	log.Println("R2 proof storage initialized successfully")

	// ─── Discord bot ──────────────────────────────────────────────
	bot, err := discord.New(cfg.DiscordToken, db, osrsClient, remoteConfigClient, r2Store, appLog)
	if err != nil {
		log.Fatalf("Failed to create Discord bot: %v", err)
	}
	if err := bot.Start(); err != nil {
		log.Fatalf("Failed to start Discord bot: %v", err)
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
}
