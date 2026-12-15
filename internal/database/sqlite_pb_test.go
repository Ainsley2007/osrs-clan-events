package database

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestPBSubmissionModerationLifecycle(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("save guild: %v", err)
	}

	now := time.Now().UTC()
	timeText := "01:02.34"
	timeCS := int64(6234)
	sub := &PBSubmission{
		GuildID:                "g1",
		CategorySlug:           "inferno",
		DiscordUserID:          "u1",
		DisplayName:            "PlayerOne",
		LeaderboardDisplayName: "PlayerOne",
		TimeText:               &timeText,
		TimeCentiseconds:       &timeCS,
		ProofURL:               "https://example.com/proof.png",
		Status:                 PBSubmissionPending,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := store.CreatePBSubmission(ctx, sub); err != nil {
		t.Fatalf("create submission: %v", err)
	}
	if err := store.UpdatePBSubmissionProofMessageID(ctx, sub.ID, "msg-1", now); err != nil {
		t.Fatalf("update proof message id: %v", err)
	}

	pending, err := store.PendingPBSubmissionByProofMessageID(ctx, "g1", "msg-1")
	if err != nil {
		t.Fatalf("PendingPBSubmissionByProofMessageID(msg-1) error = %v", err)
	}
	if pending.ID != sub.ID {
		t.Fatalf("PendingPBSubmissionByProofMessageID(msg-1).ID = %d, want %d", pending.ID, sub.ID)
	}

	if err := store.RejectPBSubmission(ctx, sub.ID, "admin-1", now); err != nil {
		t.Fatalf("reject submission: %v", err)
	}
	if _, err := store.PendingPBSubmissionByProofMessageID(ctx, "g1", "msg-1"); err == nil {
		t.Fatal("PendingPBSubmissionByProofMessageID(msg-1) after reject succeeded, want an error")
	}

	if err := store.RejectPBSubmission(ctx, sub.ID, "admin-1", now); !errors.Is(err, ErrPBSubmissionNotPending) {
		t.Fatalf("second RejectPBSubmission() error = %v, want %v", err, ErrPBSubmissionNotPending)
	}
}

func TestPBRecordByUserAndCategory(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	now := time.Now().UTC()
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}

	sub := &PBSubmission{
		GuildID:                "g1",
		CategorySlug:           "inferno",
		DiscordUserID:          "user-1",
		DisplayName:            "Alice",
		LeaderboardDisplayName: "Alice",
		TimeText:               strPtr("01:00.00"),
		TimeCentiseconds:       int64Ptr(6000),
		ProofURL:               "https://example.com/proof.png",
		Status:                 PBSubmissionPending,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := store.CreatePBSubmission(ctx, sub); err != nil {
		t.Fatalf("CreatePBSubmission: %v", err)
	}

	if _, err := store.PBRecordByUserAndCategory(ctx, "g1", "inferno", "user-1"); !errors.Is(err, ErrPBRecordNotFound) {
		t.Fatalf("PBRecordByUserAndCategory() before insert error = %v, want %v", err, ErrPBRecordNotFound)
	}

	inserted, err := store.UpsertPBRecordIfBetter(ctx, &PBRecord{
		GuildID:           "g1",
		CategorySlug:      "inferno",
		DiscordUserID:     "user-1",
		DisplayName:       "Alice",
		TimeText:          "01:00.00",
		TimeCentiseconds:  6000,
		ProofSubmissionID: sub.ID,
		ProofURL:          "https://proof.example/1.png",
		UpdatedAt:         now,
		CreatedAt:         now,
	})
	if err != nil || !inserted {
		t.Fatalf("UpsertPBRecordIfBetter() = %v, %v; want true, nil", inserted, err)
	}

	got, err := store.PBRecordByUserAndCategory(ctx, "g1", "inferno", "user-1")
	if err != nil {
		t.Fatalf("PBRecordByUserAndCategory: %v", err)
	}
	if want := "https://proof.example/1.png"; got.ProofURL != want {
		t.Errorf("PBRecordByUserAndCategory().ProofURL = %q, want %q", got.ProofURL, want)
	}
}

func TestUpsertPBRecordIfBetter(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("save guild: %v", err)
	}

	now := time.Now().UTC()
	baseTimeText := "01:02.34"
	baseTimeCS := int64(6234)
	sub := &PBSubmission{
		GuildID:                "g1",
		CategorySlug:           "inferno",
		DiscordUserID:          "u1",
		DisplayName:            "PlayerOne",
		LeaderboardDisplayName: "PlayerOne",
		TimeText:               &baseTimeText,
		TimeCentiseconds:       &baseTimeCS,
		ProofURL:               "https://example.com/proof-base.png",
		Status:                 PBSubmissionAccepted,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := store.CreatePBSubmission(ctx, sub); err != nil {
		t.Fatalf("create base submission: %v", err)
	}

	inserted, err := store.UpsertPBRecordIfBetter(ctx, &PBRecord{
		GuildID:           "g1",
		CategorySlug:      "inferno",
		DiscordUserID:     "u1",
		DisplayName:       "PlayerOne",
		TimeText:          baseTimeText,
		TimeCentiseconds:  baseTimeCS,
		ProofSubmissionID: sub.ID,
		ProofURL:          sub.ProofURL,
		CreatedAt:         now,
		UpdatedAt:         now,
	})
	if err != nil {
		t.Fatalf("insert record: %v", err)
	}
	if !inserted {
		t.Fatal("UpsertPBRecordIfBetter(first record) = false, want true")
	}

	slowerUpdated, err := store.UpsertPBRecordIfBetter(ctx, &PBRecord{
		GuildID:           "g1",
		CategorySlug:      "inferno",
		DiscordUserID:     "u1",
		DisplayName:       "PlayerOne",
		TimeText:          "01:05.00",
		TimeCentiseconds:  6500,
		ProofSubmissionID: sub.ID,
		ProofURL:          "https://example.com/proof-slower.png",
		CreatedAt:         now,
		UpdatedAt:         now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("upsert slower record: %v", err)
	}
	if slowerUpdated {
		t.Error("UpsertPBRecordIfBetter(slower time) = true, want false")
	}

	fasterUpdated, err := store.UpsertPBRecordIfBetter(ctx, &PBRecord{
		GuildID:           "g1",
		CategorySlug:      "inferno",
		DiscordUserID:     "u1",
		DisplayName:       "PlayerOne",
		TimeText:          "01:01.00",
		TimeCentiseconds:  6100,
		ProofSubmissionID: sub.ID,
		ProofURL:          "https://example.com/proof-faster.png",
		CreatedAt:         now,
		UpdatedAt:         now.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("upsert faster record: %v", err)
	}
	if !fasterUpdated {
		t.Error("UpsertPBRecordIfBetter(faster time) = false, want true")
	}

	records, err := store.PBRecordsByCategory(ctx, "g1", "inferno")
	if err != nil {
		t.Fatalf("get top records: %v", err)
	}
	if len(records) != 1 || records[0].TimeCentiseconds != 6100 {
		t.Errorf("PBRecordsByCategory() = %v, want one record of 6100cs", records)
	}
}

func TestActivePBCategoriesGroupedOrder(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	categories, err := store.ActivePBCategories(ctx)
	if err != nil {
		t.Fatalf("ActivePBCategories() error = %v", err)
	}

	// Leaderboard groups in display order, each with its categories in
	// display order.
	groups := []struct {
		name  string
		slugs []string
	}{
		{"Minigames", []string{"inferno", "fortis_colosseum", "fight_caves"}},
		{"DT2 Bosses", []string{
			"duke_sucellus", "duke_sucellus_awakened",
			"the_leviathan", "the_leviathan_awakened",
			"vardorvis", "vardorvis_awakened",
			"the_whisperer", "the_whisperer_awakened",
		}},
		{"Solo & Duo Bosses (A-Z)", []string{
			"corrupted_gauntlet", "demonic_brutus", "doom_of_mokhaiotl",
			"gauntlet", "maggot_king", "phosanis_nightmare", "yama",
		}},
		{"Slayer Bosses (A-Z)", []string{
			"alchemical_hydra", "araxxor", "grotesque_guardians",
			"phantom_muspah", "vorkath", "zulrah",
		}},
		{"Chambers of Xeric - Normal", []string{"cox_solo", "cox_trio"}},
		{"Chambers of Xeric - Challenge Mode", []string{"cox_cm_solo", "cox_cm_trio"}},
		{"Tombs of Amascut", []string{"toa_expert_300_solo", "toa_expert_500_solo", "toa_expert_400_4man"}},
		{"The Fractured Archive", []string{"tfa_duo", "tfa_trio", "tfa_4man", "tfa_5man"}},
	}

	type position struct {
		Slug         string
		GroupName    string
		GroupOrder   int
		DisplayOrder int
	}
	var want []position
	for i, g := range groups {
		for j, slug := range g.slugs {
			want = append(want, position{slug, g.name, i + 1, j + 1})
		}
	}
	var got []position
	imageBySlug := make(map[string]string)
	for _, c := range categories {
		got = append(got, position{c.Slug, c.GroupName, c.GroupOrder, c.DisplayOrder})
		imageBySlug[c.Slug] = c.EmbedImageURL
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ActivePBCategories() positions mismatch (-want +got):\n%s", diff)
	}

	if got, want := imageBySlug["duke_sucellus_awakened"], imageBySlug["duke_sucellus"]; got != want {
		t.Errorf("duke_sucellus_awakened image = %q, want the duke_sucellus image %q", got, want)
	}
}

func TestPBGroupBundleMessageStateLifecycle(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("save guild: %v", err)
	}

	now := time.Now().UTC()
	state := &PBLeaderboardMessage{
		GuildID:   "g1",
		GroupName: "Minigames",
		ChannelID: "ch-1",
		MessageID: "msg-1",
		UpdatedAt: now,
	}
	if err := store.UpsertPBGroupBundleMessage(ctx, state); err != nil {
		t.Fatalf("upsert group state: %v", err)
	}

	loaded, err := store.PBGroupBundleMessage(ctx, "g1", "Minigames")
	if err != nil {
		t.Fatalf("get group state: %v", err)
	}
	if loaded.MessageID != "msg-1" {
		t.Fatalf("PBGroupBundleMessage().MessageID = %q, want %q", loaded.MessageID, "msg-1")
	}

	loaded.MessageID = "msg-2"
	loaded.UpdatedAt = now.Add(time.Minute)
	if err := store.UpsertPBGroupBundleMessage(ctx, loaded); err != nil {
		t.Fatalf("update group state: %v", err)
	}

	all, err := store.ListPBGroupBundleMessagesByGuild(ctx, "g1")
	if err != nil {
		t.Fatalf("list group states: %v", err)
	}
	if len(all) != 1 || all[0].MessageID != "msg-2" {
		t.Errorf("ListPBGroupBundleMessagesByGuild() = %+v, want one message msg-2", all)
	}
}

func TestPBRecordsByCategorySorted(t *testing.T) {
	ctx := t.Context()
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	if err := store.SaveGuild(ctx, &Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("save guild: %v", err)
	}

	now := time.Now().UTC()
	submissions := []*PBSubmission{
		{
			GuildID: "g1", CategorySlug: "inferno", DiscordUserID: "u1",
			DisplayName: "Alice", LeaderboardDisplayName: "Alice",
			TimeText: strPtr("01:00.00"), TimeCentiseconds: int64Ptr(6000), ProofURL: "https://a",
			Status: PBSubmissionAccepted, CreatedAt: now, UpdatedAt: now,
		},
		{
			GuildID: "g1", CategorySlug: "inferno", DiscordUserID: "u2",
			DisplayName: "Bob", LeaderboardDisplayName: "Bob",
			TimeText: strPtr("01:00.00"), TimeCentiseconds: int64Ptr(6000), ProofURL: "https://b",
			Status: PBSubmissionAccepted, CreatedAt: now, UpdatedAt: now.Add(time.Minute),
		},
		{
			GuildID: "g1", CategorySlug: "inferno", DiscordUserID: "u3",
			DisplayName: "Charlie", LeaderboardDisplayName: "Charlie",
			TimeText: strPtr("01:01.00"), TimeCentiseconds: int64Ptr(6100), ProofURL: "https://c",
			Status: PBSubmissionAccepted, CreatedAt: now, UpdatedAt: now.Add(2 * time.Minute),
		},
	}
	for _, submission := range submissions {
		if err := store.CreatePBSubmission(ctx, submission); err != nil {
			t.Fatalf("create submission for %s: %v", submission.DisplayName, err)
		}
	}

	records := []*PBRecord{
		{
			GuildID: "g1", CategorySlug: "inferno", DiscordUserID: "u1", DisplayName: "Alice",
			TimeText: "01:00.00", TimeCentiseconds: 6000, ProofSubmissionID: submissions[0].ID, ProofURL: "https://a",
			CreatedAt: now, UpdatedAt: now,
		},
		{
			GuildID: "g1", CategorySlug: "inferno", DiscordUserID: "u2", DisplayName: "Bob",
			TimeText: "01:00.00", TimeCentiseconds: 6000, ProofSubmissionID: submissions[1].ID, ProofURL: "https://b",
			CreatedAt: now, UpdatedAt: now.Add(time.Minute),
		},
		{
			GuildID: "g1", CategorySlug: "inferno", DiscordUserID: "u3", DisplayName: "Charlie",
			TimeText: "01:01.00", TimeCentiseconds: 6100, ProofSubmissionID: submissions[2].ID, ProofURL: "https://c",
			CreatedAt: now, UpdatedAt: now.Add(2 * time.Minute),
		},
	}
	for _, record := range records {
		if _, err := store.UpsertPBRecordIfBetter(ctx, record); err != nil {
			t.Fatalf("upsert record for %s: %v", record.DisplayName, err)
		}
	}

	got, err := store.PBRecordsByCategory(ctx, "g1", "inferno")
	if err != nil {
		t.Fatalf("PBRecordsByCategory: %v", err)
	}
	var names []string
	for _, r := range got {
		names = append(names, r.DisplayName)
	}
	// Fastest first; ties go to whoever set the time first.
	if diff := cmp.Diff([]string{"Alice", "Bob", "Charlie"}, names); diff != "" {
		t.Errorf("PBRecordsByCategory() order mismatch (-want +got):\n%s", diff)
	}
}

func strPtr(value string) *string {
	return &value
}

func int64Ptr(value int64) *int64 {
	return &value
}

func TestPBCategoryBySlug(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)

	got, err := store.PBCategoryBySlug(ctx, "inferno")
	if err != nil {
		t.Fatalf("PBCategoryBySlug(inferno): %v", err)
	}
	if got.Slug != "inferno" || got.DisplayName == "" || got.GroupName == "" {
		t.Errorf("PBCategoryBySlug(inferno) = %+v, want the seeded inferno category", got)
	}

	if _, err := store.PBCategoryBySlug(ctx, "no-such-boss"); !errors.Is(err, ErrNotFound) {
		t.Errorf("PBCategoryBySlug(unknown) error = %v, want ErrNotFound", err)
	}
}

func TestUpdatePBSubmissionProofURL(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1")
	sub := newPendingPBSubmission(t, store, "msg-1", 12345)

	if err := store.UpdatePBSubmissionProofURL(ctx, sub.ID, "https://r2.example/proof.png", time.Now().UTC()); err != nil {
		t.Fatalf("UpdatePBSubmissionProofURL: %v", err)
	}

	got, err := store.PendingPBSubmissionByProofMessageID(ctx, "g1", "msg-1")
	if err != nil {
		t.Fatalf("PendingPBSubmissionByProofMessageID: %v", err)
	}
	if got.ProofURL != "https://r2.example/proof.png" {
		t.Errorf("ProofURL = %q, want %q", got.ProofURL, "https://r2.example/proof.png")
	}
}

func TestDeletePBGroupBundleMessagesByGuild(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t, "g1", "g2")
	for _, m := range []*PBLeaderboardMessage{
		{GuildID: "g1", GroupName: "Raids", ChannelID: "c", MessageID: "m1", UpdatedAt: time.Now().UTC()},
		{GuildID: "g1", GroupName: "Minigames", ChannelID: "c", MessageID: "m2", UpdatedAt: time.Now().UTC()},
		{GuildID: "g2", GroupName: "Raids", ChannelID: "c", MessageID: "m3", UpdatedAt: time.Now().UTC()},
	} {
		if err := store.UpsertPBGroupBundleMessage(ctx, m); err != nil {
			t.Fatalf("UpsertPBGroupBundleMessage(%+v): %v", m, err)
		}
	}

	if err := store.DeletePBGroupBundleMessagesByGuild(ctx, "g1"); err != nil {
		t.Fatalf("DeletePBGroupBundleMessagesByGuild: %v", err)
	}

	for guild, want := range map[string]int{"g1": 0, "g2": 1} {
		got, err := store.ListPBGroupBundleMessagesByGuild(ctx, guild)
		if err != nil {
			t.Fatalf("ListPBGroupBundleMessagesByGuild(%q): %v", guild, err)
		}
		if len(got) != want {
			t.Errorf("ListPBGroupBundleMessagesByGuild(%q) = %d messages, want %d", guild, len(got), want)
		}
	}
}
