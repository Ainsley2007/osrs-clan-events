package database

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestDonations(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1", "g2")
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	older := &Donation{GuildID: "g1", DiscordUserID: "u1", Amount: 10_000_000, CreatedAt: base, CreatedBy: "admin"}
	newer := &Donation{GuildID: "g1", DiscordUserID: "u1", Amount: 5_000_000, CreatedAt: base.Add(time.Hour), CreatedBy: "admin"}
	otherUser := &Donation{GuildID: "g1", DiscordUserID: "u2", Amount: 1_000_000, CreatedAt: base.Add(30 * time.Minute), CreatedBy: "admin"}
	otherGuild := &Donation{GuildID: "g2", DiscordUserID: "u1", Amount: 99_000_000, CreatedAt: base, CreatedBy: "admin"}
	for _, d := range []*Donation{older, newer, otherUser, otherGuild} {
		if err := store.SaveDonation(ctx, d); err != nil {
			t.Fatalf("SaveDonation(%+v): %v", d, err)
		}
		if d.ID == 0 {
			t.Fatalf("SaveDonation() left ID = 0, want the new row ID")
		}
	}

	got, err := store.DonationsByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("DonationsByGuild: %v", err)
	}
	if diff := cmp.Diff([]*Donation{newer, otherUser, older}, got); diff != "" {
		t.Errorf("DonationsByGuild() (newest first) mismatch (-want +got):\n%s", diff)
	}

	total, err := store.TotalDonatedByUser(ctx, "g1", "u1")
	if err != nil {
		t.Fatalf("TotalDonatedByUser: %v", err)
	}
	if total != 15_000_000 {
		t.Errorf("TotalDonatedByUser(g1, u1) = %d, want 15000000", total)
	}
	total, err = store.TotalDonatedByUser(ctx, "g1", "nobody")
	if err != nil {
		t.Fatalf("TotalDonatedByUser(nobody): %v", err)
	}
	if total != 0 {
		t.Errorf("TotalDonatedByUser(g1, nobody) = %d, want 0", total)
	}
}

func TestDonationSpending(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1", "g2")

	spent, err := store.TotalSpent(ctx, "g1")
	if err != nil {
		t.Fatalf("TotalSpent before spending: %v", err)
	}
	if spent != 0 {
		t.Errorf("TotalSpent() before spending = %d, want 0", spent)
	}

	for _, s := range []*DonationSpending{
		{GuildID: "g1", Amount: 2_000_000, Description: "prizes", CreatedAt: time.Now().UTC(), CreatedBy: "admin"},
		{GuildID: "g1", Amount: 3_000_000, Description: "giveaway", CreatedAt: time.Now().UTC(), CreatedBy: "admin"},
		{GuildID: "g2", Amount: 7_000_000, Description: "other guild", CreatedAt: time.Now().UTC(), CreatedBy: "admin"},
	} {
		if err := store.SaveDonationSpending(ctx, s); err != nil {
			t.Fatalf("SaveDonationSpending(%+v): %v", s, err)
		}
		if s.ID == 0 {
			t.Fatalf("SaveDonationSpending() left ID = 0, want the new row ID")
		}
	}

	spent, err = store.TotalSpent(ctx, "g1")
	if err != nil {
		t.Fatalf("TotalSpent: %v", err)
	}
	if spent != 5_000_000 {
		t.Errorf("TotalSpent(g1) = %d, want 5000000", spent)
	}
}

func TestUpdateDonationChannelAndMessage(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1")
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1", LogChannelID: "log"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}

	if err := store.UpdateDonationChannel(ctx, "g1", "donations"); err != nil {
		t.Fatalf("UpdateDonationChannel: %v", err)
	}
	if err := store.UpdateDonationMessageID(ctx, "g1", "msg-1"); err != nil {
		t.Fatalf("UpdateDonationMessageID: %v", err)
	}

	g, err := store.Guild(ctx, "g1")
	if err != nil {
		t.Fatalf("Guild: %v", err)
	}
	if g.DonationChannelID != "donations" || g.DonationMsgID != "msg-1" || g.LogChannelID != "log" {
		t.Errorf("Guild() = {DonationChannelID: %q, DonationMsgID: %q, LogChannelID: %q}, want {donations, msg-1, log}",
			g.DonationChannelID, g.DonationMsgID, g.LogChannelID)
	}

	if err := store.UpdateDonationChannel(ctx, "missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateDonationChannel(missing guild) error = %v, want ErrNotFound", err)
	}
	if err := store.UpdateDonationMessageID(ctx, "missing", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateDonationMessageID(missing guild) error = %v, want ErrNotFound", err)
	}
}
