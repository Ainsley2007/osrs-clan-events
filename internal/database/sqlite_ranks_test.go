package database

import (
	"errors"
	"testing"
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
	correct := func(amount, pointsPerRank int) {
		t.Helper()
		if err := store.SaveCorrection(ctx, &PointPayout{GuildID: "g1", DiscordUserID: "u1", Source: PointSourceCorrection, Amount: amount}, rankPer(pointsPerRank)); err != nil {
			t.Fatal(err)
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
	correct(-10, 200)
	want("correction that crosses no border", 200, 4, 3)
	correct(-200, 200) // 140 points
	want("correction over a border", 200, 1, 3)
	correct(-1000, 200)
	want("below zero", 200, 1, 3)
	correct(2000, 200) // 1140 points
	want("back up", 200, 6, 3)

	if err := store.DeleteParticipant(ctx, "u1", "g1"); err != nil {
		t.Fatal(err)
	}
	if members, err := store.MembersWithOtherRole(ctx, "g1"); err != nil || len(members) != 0 {
		t.Errorf("MembersWithOtherRole() = %v, %v, want nobody: a former member without a role is right", members, err)
	}
	mustSaveParticipant(t, store, "u1", "g1")
	if err := store.SettleNewMemberRank(ctx, "g1", "u1", rankPer(1)); err != nil {
		t.Fatal(err)
	}
	want("back after /exit", 200, 6, 3)
	if _, err := store.MemberRank(ctx, "g1", "u2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("MemberRank(stranger) error = %v, want ErrNotFound", err)
	}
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
