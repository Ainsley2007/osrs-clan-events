package database_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/proofstorage"
)

// The database that this version finds at its first start has approved PBs and
// PBs that wait, without who the teammates are.
func TestStartOnADatabaseOfAnEarlierVersion(t *testing.T) {
	for _, version := range []string{"main", "develop"} {
		t.Run(version, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "bot.db")
			schema, err := os.ReadFile(filepath.Join("testdata", version+".sql"))
			if err != nil {
				t.Fatal(err)
			}
			old, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			for _, query := range []string{
				string(schema),
				`INSERT INTO guilds (guild_id, pb_proofs_channel_id) VALUES ('g1', 'proofs')`,
				`INSERT INTO participants (guild_id, discord_user_id) VALUES ('g1', 'ada'), ('g1', 'bram'), ('g1', 'cleo')`,
				`INSERT INTO accounts (id, rsn, discord_user_id, error_count, is_active) VALUES (1, 'Cleo Main', 'cleo', 0, 1)`,
				`INSERT INTO pb_categories (slug, display_name) VALUES ('vorkath', 'Vorkath')`,
				`INSERT INTO pb_submissions (id, guild_id, category_slug, discord_user_id, display_name, leaderboard_display_name, time_text, time_centiseconds, proof_url, proof_message_id, status, created_at, updated_at) VALUES
					(1, 'g1', 'vorkath', 'bram', 'Bram', 'Bram', '01:00.00', 6000, 'https://proofs.example/1.png', 'm1', 'accepted', '2027-02-08 12:00:00 +0000 UTC', '2027-02-08 12:00:00 +0000 UTC'),
					(2, 'g1', 'vorkath', 'ada', 'Ada', 'Ada, Bram', '00:50.00', 5000, 'https://proofs.example/2.png', 'm2', 'pending', '2027-02-08 12:00:00 +0000 UTC', '2027-02-08 12:00:00 +0000 UTC')`,
				`INSERT INTO pb_records (guild_id, category_slug, discord_user_id, display_name, time_text, time_centiseconds, proof_submission_id, proof_url, updated_at, created_at) VALUES
					('g1', 'vorkath', 'bram', 'Bram', '01:00.00', 6000, 1, 'https://proofs.example/1.png', '2027-02-08 12:00:00 +0000 UTC', '2027-02-08 12:00:00 +0000 UTC')`,
			} {
				if _, err := old.Exec(query); err != nil {
					t.Fatalf("%.80s: %v", query, err)
				}
			}
			if err := old.Close(); err != nil {
				t.Fatal(err)
			}

			var store *database.SQLiteStore
			for range 2 { // the second start finds the new tables
				if store != nil {
					store.Close()
				}
				if store, err = database.NewSQLiteStore(path); err != nil {
					t.Fatalf("NewSQLiteStore: %v", err)
				}
				// Cleo is not in the server any more, and Dirk never had a row.
				if _, err := store.SyncMembers(ctx, "g1", []string{"ada", "bram", "dirk"}, func(string) bool { return false }, func(int) int { return 1 }); err != nil {
					t.Fatalf("SyncMembers: %v", err)
				}
			}
			defer store.Close()

			points := competition.NewPointsService(store, time.Date(2027, 2, 7, 0, 0, 0, 0, time.UTC))
			service := pb.NewService(store, proofstorage.OriginalLinks{}, nil, points)
			result, err := service.HandleApproval(ctx, "g1", "m2", "admin")
			if err != nil {
				t.Fatalf("approve the PB that waited: %v", err)
			}
			if result.Place != 1 || !pb.HasUnknownTeammates(result.Submission) {
				t.Errorf("result = %+v, want place 1 and teammates the bot does not know", result)
			}
			for user, want := range map[string]int{"ada": 3000, "bram": 0} {
				if got, err := store.TotalPoints(ctx, "g1", user); err != nil || got != want {
					t.Errorf("points of %s = %d, %v, want %d", user, got, err, want)
				}
			}
			if accounts, err := store.AccountsByDiscordID(ctx, "cleo"); err != nil || len(accounts) != 1 {
				t.Errorf("accounts of who left = %v, %v, want the one from before", accounts, err)
			}
			if ranks, err := store.MemberRanks(ctx, "g1"); err != nil || len(ranks) != 3 {
				t.Errorf("%d participants with a rank, %v, want 3", len(ranks), err)
			}
			records, err := store.PBRecordsByCategory(ctx, "g1", "vorkath")
			if err != nil || len(records) != 2 || records[0].DisplayName != "Ada, Bram" || records[1].DisplayName != "Bram" {
				t.Errorf("board = %+v, %v, want Ada, Bram and then Bram", records, err)
			}
			now := time.Now().UTC()
			if err := store.CreateSplit(ctx, &database.Split{GuildID: "g1", Value: 45_000_000, Status: database.PBSubmissionPending, CreatedAt: now,
				Member: database.ProofMember{DiscordUserID: "ada", DisplayName: "Ada"}}); err != nil {
				t.Errorf("CreateSplit: %v", err)
			}
		})
	}
}
