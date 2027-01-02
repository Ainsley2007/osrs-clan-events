package database

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// rankPer returns a rankOf with a rank per number of points, from rank 1.
func rankPer(points int) func(int) int {
	return func(total int) int { return max(total, 0)/points + 1 }
}

func TestRanksNeverDropExceptByACorrection(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1")
	mustSaveParticipant(t, store, "u1", "g1")
	pay := func(amount int) {
		t.Helper()
		if err := store.SavePointPayout(ctx, &PointPayout{GuildID: "g1", DiscordUserID: "u1", Source: PointSourceBOTWMinimum, Amount: amount}); err != nil {
			t.Fatal(err)
		}
	}
	correct := func(amount, pointsPerRank int, wantChanged bool) {
		t.Helper()
		changed, err := store.SaveCorrection(ctx, &PointPayout{GuildID: "g1", DiscordUserID: "u1", Source: PointSourceCorrection, Amount: amount}, rankPer(pointsPerRank))
		if err != nil {
			t.Fatal(err)
		}
		if changed != wantChanged {
			t.Errorf("SaveCorrection(%d) = %v, want %v", amount, changed, wantChanged)
		}
	}
	want := func(what string, pointsPerRank, rank, told int) {
		t.Helper()
		if err := store.SettleRanks(ctx, rankPer(pointsPerRank)); err != nil {
			t.Fatal(err)
		}
		got, err := store.MemberRank(ctx, "g1", "u1")
		if err != nil {
			t.Fatal(err)
		}
		if got.Rank != rank || got.ToldRank != told {
			t.Errorf("%s: rank %d, told %d, want %d and %d", what, got.Rank, got.ToldRank, rank, told)
		}
	}

	pay(250)
	want("first time", 100, 3, 3)
	pay(100)
	want("rank-up", 100, 4, 3)
	want("ranks twice as expensive", 200, 4, 3)
	correct(-10, 200, false)
	want("correction that crosses no border", 200, 4, 3)
	correct(-200, 200, true) // 140 points
	want("correction over a border", 200, 1, 3)
	correct(-1000, 200, false)
	want("below zero", 200, 1, 3)
	correct(2000, 200, true) // 1140 points
	want("back up", 200, 6, 3)

	if err := store.DeleteParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatal(err)
	}
	if members, err := store.MembersWithOtherRole(ctx, "g1"); err != nil || len(members) != 1 || members[0].Rank != 6 {
		t.Errorf("MembersWithOtherRole() = %v, %v, want the former member, who keeps rank 6", members, err)
	}
	if err := store.SetRoleRank(ctx, "g1", "u1", 6); err != nil {
		t.Fatal(err)
	}
	if members, err := store.MembersWithOtherRole(ctx, "g1"); err != nil || len(members) != 0 {
		t.Errorf("MembersWithOtherRole() = %v, %v, want nobody: the former member has their role", members, err)
	}
	if added, err := store.EnsureMember(ctx, "g1", "u1", rankPer(1)); err != nil || !added {
		t.Fatalf("EnsureMember() = %v, %v, want a new row", added, err)
	}
	want("back in the server", 200, 6, 3)
	if _, err := store.MemberRank(ctx, "g1", "u2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("MemberRank(stranger) error = %v, want ErrNotFound", err)
	}
}

func TestRankRoleColorMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	// What the version before the colors sends.
	const oldSave = `
		INSERT INTO rank_roles (guild_id, rank, role_id, name, picture_id) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(guild_id, rank) DO UPDATE SET
			role_id = excluded.role_id, name = excluded.name, picture_id = excluded.picture_id`
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`ALTER TABLE rank_roles DROP COLUMN color`)
	exec(`INSERT INTO guilds (guild_id) VALUES ('g1')`)
	exec(oldSave, "g1", 1, "r1", "Sapphire", "p1")
	exec(oldSave, "g1", 2, "r2", "Emerald", "")
	store.Close()

	if store, err = NewSQLiteStore(path); err != nil {
		t.Fatalf("NewSQLiteStore on the old database: %v", err)
	}
	defer func() { store.Close() }()
	want := map[int]*RankRole{
		1: {GuildID: "g1", Rank: 1, RoleID: "r1", Name: "Sapphire", PictureID: "p1"},
		2: {GuildID: "g1", Rank: 2, RoleID: "r2", Name: "Emerald"},
	}
	check := func(what string) {
		t.Helper()
		got, err := store.RankRoles(ctx, "g1")
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s: RankRoles() mismatch (-want +got):\n%s", what, diff)
		}
	}
	check("after the migration")

	want[1].Color = 0x123456
	if err := store.SaveRankRole(ctx, want[1]); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if store, err = NewSQLiteStore(path); err != nil {
		t.Fatalf("second start: %v", err)
	}
	check("after a second start")

	exec(oldSave, "g1", 1, "r1", "Blue", "p1")
	exec(oldSave, "g1", 3, "r3", "Ruby", "")
	want[1].Name = "Blue"
	want[3] = &RankRole{GuildID: "g1", Rank: 3, RoleID: "r3", Name: "Ruby"}
	check("after the old version used it")
}

func TestAParticipantOfAMissingGuildDoesNotStopTheRanks(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1")
	mustSaveParticipant(t, store, "u1", "g1")
	conn, err := store.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`PRAGMA foreign_keys = OFF`,
		`INSERT INTO participants (discord_user_id, guild_id) VALUES ('u0', 'gone')`,
		`PRAGMA foreign_keys = ON`,
	} {
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	conn.Close()
	if err := store.SettleRanks(ctx, rankPer(100)); err != nil {
		t.Fatalf("SettleRanks: %v", err)
	}
	if got, err := store.MemberRank(ctx, "g1", "u1"); err != nil || got.Rank != 1 {
		t.Errorf("MemberRank() = %+v, %v, want rank 1", got, err)
	}
}
