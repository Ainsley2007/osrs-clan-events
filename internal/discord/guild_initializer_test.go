package discord

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
)

var wantSetup = []string{"Clan Events", "weekly-boss-and-skill", "pb-and-split-proofs", "pb-leaderboard"}

// setupOrder sorts channels before messages.
func setupOrder(name string) int {
	if i := slices.Index(wantSetup, name); i >= 0 {
		return i
	}
	return len(wantSetup)
}

// newServerBot is a bot that has just joined g1, with an empty database.
func newServerBot(t *testing.T) (*devBot, *fakeDiscord) {
	t.Helper()
	store, err := database.NewSQLiteStore(filepath.Join(t.TempDir(), "new.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	server := newFakeDiscord()
	b := &devBot{store: store, discord: server, hiscores: &fakeHiscores{}, clock: filepath.Join(t.TempDir(), "dev-clock.txt")}
	b.build(t)
	t.Cleanup(func() { store.Close() })
	return b, server
}

// wantComplete checks that everything was made once, in order, and is saved.
func wantComplete(t *testing.T, b *devBot, server *fakeDiscord) {
	t.Helper()
	board := b.pbBoard
	groups, err := board.allLeaderboardGroups(t.Context())
	if err != nil {
		t.Fatalf("allLeaderboardGroups: %v", err)
	}
	want := slices.Clone(wantSetup)
	for _, group := range groups {
		want = append(want, board.buildGroupBundleContent(group.Name))
	}
	want = append(want, QuickLinksEmbedTitle)
	made := slices.Clone(server.made) // a channel that failed is made after the others
	slices.SortStableFunc(made, func(a, b string) int { return setupOrder(a) - setupOrder(b) })
	if diff := cmp.Diff(want, made); diff != "" {
		t.Errorf("made on Discord (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"logs", "Clan Events", "Clan Events/weekly-boss-and-skill", "Clan Events/pb-and-split-proofs", "Clan Events/pb-leaderboard"}, server.tree()); diff != "" {
		t.Errorf("channels (-want +got):\n%s", diff)
	}

	g, err := b.store.Guild(t.Context(), "g1")
	if err != nil {
		t.Fatalf("Guild: %v", err)
	}
	var saved []string
	for _, id := range []string{g.EventsCategoryID, g.EventsChannelID, g.PBProofsChannelID, g.PBLeaderboardChannelID} {
		if channel := server.channel(id); channel != nil {
			saved = append(saved, channel.Name)
		}
	}
	if diff := cmp.Diff(wantSetup, saved); diff != "" {
		t.Errorf("saved in guilds (-want +got):\n%s", diff)
	}
	if old := g.BOTWCategoryID + g.BOTWChannelID + g.BOTWOverallChannelID + g.SOTWCategoryID + g.SOTWChannelID + g.SOTWOverallChannelID + g.PBCategoryID; old != "" {
		t.Errorf("saved old channels: %+v", g)
	}

	states, err := b.store.ListPBGroupBundleMessagesByGuild(t.Context(), "g1")
	if err != nil {
		t.Fatalf("ListPBGroupBundleMessagesByGuild: %v", err)
	}
	savedBoards := map[string]string{}
	for _, state := range states {
		for _, message := range server.messages(t, pbLeaderboardName) {
			if message.id == state.MessageID {
				savedBoards[state.GroupName] = message.content
				if message.content == "" {
					savedBoards[state.GroupName] = message.embeds[0].Title
				}
			}
		}
	}
	wantBoards := map[string]string{pb.QuickLinksStateGroupName: QuickLinksEmbedTitle}
	for _, group := range groups {
		wantBoards[group.Name] = board.buildGroupBundleContent(group.Name)
	}
	if diff := cmp.Diff(wantBoards, savedBoards); diff != "" {
		t.Errorf("saved PB boards (-want +got):\n%s", diff)
	}
}

func TestInitializeNewServer(t *testing.T) {
	b, server := newServerBot(t)
	if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("first run: %v", err)
	}
	wantComplete(t, b, server)

	server.changes = nil
	if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("second run: %v", err)
	}
	wantComplete(t, b, server)
	for _, change := range server.changes {
		if !strings.HasPrefix(change, "PATCH /channels/") || !strings.Contains(change, "/messages/") {
			t.Errorf("the second run did %s, want only updates of messages", change)
		}
	}
}

func TestInitializeContinuesAfterARefusal(t *testing.T) {
	for _, refused := range []string{
		"Clan Events",
		"weekly-boss-and-skill",
		"pb-and-split-proofs",
		"pb-leaderboard",
		"# " + pb.SubmissionRulesGroupName,
		"# Tombs of Amascut",
		QuickLinksEmbedTitle,
	} {
		t.Run(strings.TrimPrefix(refused, "# "), func(t *testing.T) {
			b, server := newServerBot(t)
			server.fail = func(method, _, name string) (int, string) {
				if method == http.MethodPost && name == refused {
					return http.StatusForbidden, missingPermissions
				}
				return 0, ""
			}
			err := b.initializer.InitializeGuild(t.Context(), "g1")
			if err == nil || !strings.Contains(err.Error(), "Missing Permissions") {
				t.Fatalf("refused run error = %v, want the error of Discord", err)
			}
			if slices.Contains(server.made, refused) {
				t.Fatalf("%q was made", refused)
			}

			server.fail = nil
			if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
				t.Fatalf("next run: %v", err)
			}
			wantComplete(t, b, server)
		})
	}
}

func TestInitializeContinuesAfterATimeout(t *testing.T) {
	for _, last := range []string{"weekly-boss-and-skill", "# Tombs of Amascut", QuickLinksEmbedTitle} {
		t.Run(strings.TrimPrefix(last, "# "), func(t *testing.T) {
			b, server := newServerBot(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			server.onCreate = func(name string) {
				if name == last {
					cancel()
				}
			}
			// The last message can still be saved, so that run may succeed.
			if err := b.initializer.InitializeGuild(ctx, "g1"); err != nil && !errors.Is(err, context.Canceled) {
				t.Fatalf("timed out run error = %v, want context.Canceled", err)
			}
			if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
				t.Fatalf("next run: %v", err)
			}
			wantComplete(t, b, server)
		})
	}
}

func TestInitializeKeepsTheServerWhenItCannotBeRead(t *testing.T) {
	b, server := newServerBot(t)
	if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("InitializeGuild: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.initializer.InitializeGuild(ctx, "g1"); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	wantComplete(t, b, server)
}

type failingSave struct{ guildInitializerStore }

var errSave = errors.New("disk full")

func (failingSave) SaveGuild(context.Context, *database.Guild) error { return errSave }

func TestInitializeStopsWhenSavingFails(t *testing.T) {
	b, server := newServerBot(t)
	if err := b.store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1"}); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	b.initializer.store = failingSave{b.store}
	if err := b.initializer.InitializeGuild(t.Context(), "g1"); !errors.Is(err, errSave) {
		t.Errorf("error = %v, want %v", err, errSave)
	}
	if diff := cmp.Diff(wantSetup[:1], server.made); diff != "" {
		t.Errorf("made on Discord (-want +got):\n%s", diff)
	}
}

func TestInitializeIgnoresASecondJoinEvent(t *testing.T) {
	b, server := newServerBot(t)
	server.onCreate = func(string) { b.initializeGuildAsync("g1") }
	b.initializeGuildAsync("g1")
	wantComplete(t, b, server)
}

func TestInitializeRebuildsTheBoardsWhenOneWasDeleted(t *testing.T) {
	b, server := newServerBot(t)
	if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("InitializeGuild: %v", err)
	}
	boards := slices.Clone(server.made[len(wantSetup):])
	channel := server.channelNamed(pbLeaderboardName)
	channel.messages = slices.DeleteFunc(channel.messages, func(m *fakeMessage) bool { return m.content == "# Tombs of Amascut" })
	server.made = nil

	if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("next run: %v", err)
	}
	if diff := cmp.Diff(boards, server.made); diff != "" {
		t.Errorf("made on Discord (-want +got):\n%s", diff)
	}
	if got, want := len(channel.messages), len(boards); got != want {
		t.Errorf("%d messages in #pb-leaderboard, want %d", got, want)
	}
}
