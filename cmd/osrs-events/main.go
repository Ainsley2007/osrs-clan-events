// Command osrs-events runs the OSRS clan events Discord bot: weekly Boss of
// the Week and Skill of the Week competitions and PB leaderboards. Configuration comes from the
// environment; see README.md.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"osrs-events/internal/clock"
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

	// ─── Dev mode (a clock that /dev-jump moves forward) ───────────
	var devClock *clock.Jumper
	if cfg.DevMode {
		devClock = restoreDevClock(filepath.Dir(cfg.DatabasePath))
	}

	log.Println(pointsStartText(cfg.PointsStart))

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

	// ─── Proof storage (Cloudflare R2, except in dev mode) ─────────
	proofStore, err := newProofStore(cfg)
	if err != nil {
		return fmt.Errorf("initialize proof storage: %w", err)
	}
	log.Println("Proof storage initialized successfully")

	// ─── Discord bot ──────────────────────────────────────────────
	bot, err := discord.New(cfg.DiscordToken, db, osrsClient, remoteConfigClient, proofStore, devClock, cfg.PointsStart)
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

// restoreDevClock returns the dev bot's clock, continuing from the jumps saved
// in dataDir.
func restoreDevClock(dataDir string) *clock.Jumper {
	jumper := clock.NewJumper(filepath.Join(dataDir, "dev-clock.txt"))
	if err := jumper.Restore(); err != nil {
		log.Printf("WARNING: the saved /dev-jump cannot be used, so the bot starts with the real time: %v", err)
	}
	log.Printf("DEV MODE: for the bot it is now %s", clock.Now().Format(time.RFC1123))
	return jumper
}

func newProofStore(cfg *config.Config) (proofstorage.Store, error) {
	if cfg.DevMode {
		return proofstorage.OriginalLinks{}, nil
	}
	return proofstorage.NewR2Store(cfg.R2)
}

func pointsStartText(start time.Time) string {
	if start.IsZero() {
		return "POINTS_START is not set: the boss and the skill pay no points"
	}
	return "The boss and the skill pay points from the week that starts on " + start.Format("Monday 2 January 2006")
}
