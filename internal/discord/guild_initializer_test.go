package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
)

// fakeServer remembers the channels and messages the bot makes in g1.
type fakeServer struct {
	mu       sync.Mutex
	made     []string          // names of channels and messages, in order
	live     map[string]string // path -> name of what exists
	refuse   string            // name of what Discord refuses to make
	onCreate func(name string) // runs before something is made
}

func (d *fakeServer) answer(method, path string, body []byte) (int, string) {
	creates := method == http.MethodPost && (path == "/guilds/g1/channels" || strings.HasSuffix(path, "/messages"))
	if !creates {
		d.mu.Lock()
		defer d.mu.Unlock()
		switch {
		case path == "/guilds/g1":
			return http.StatusOK, `{"id":"g1","owner_id":"owner"}`
		case d.live[path] == "":
			return http.StatusNotFound, `{"message":"Unknown","code":10003}`
		case method == http.MethodDelete:
			delete(d.live, path)
		}
		return http.StatusOK, `{"id":"found"}`
	}

	var sent struct {
		Name, Content string
		Embeds        []struct{ Title string }
	}
	_ = json.Unmarshal(body, &sent)
	name := sent.Name + sent.Content
	if name == "" && len(sent.Embeds) > 0 {
		name = sent.Embeds[0].Title
	}
	if d.onCreate != nil {
		d.onCreate(name)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if name == d.refuse {
		return http.StatusForbidden, `{"message":"Missing Permissions","code":50013}`
	}
	d.made = append(d.made, name)
	id := fmt.Sprintf("id%d", len(d.made))
	parent := "/channels"
	if strings.HasSuffix(path, "/messages") {
		parent = path
	}
	d.live[parent+"/"+id] = name
	return http.StatusOK, fmt.Sprintf(`{"id":%q}`, id)
}

var wantSetup = []string{
	"╔═══BOTW═══╗", "╔═══SOTW═══╗", "pb Leaderboards",
	"botw-weekly", "botw-overall", "sotw-weekly", "sotw-overall", "pb-leaderboard", "pb-proofs",
	"BOTW Weekly Dashboard", "BOTW Overall Dashboard", "SOTW Weekly Dashboard", "SOTW Overall Dashboard",
}

// newServerBot is a bot that has just joined g1, with an empty database.
func newServerBot(t *testing.T) (*devBot, *fakeServer) {
	t.Helper()
	store, err := database.NewSQLiteStore(filepath.Join(t.TempDir(), "new.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	server := &fakeServer{live: map[string]string{}}
	b := &devBot{store: store, discord: &pollDiscord{setup: server}, hiscores: &fakeHiscores{}, clock: filepath.Join(t.TempDir(), "dev-clock.txt")}
	b.start(t)
	b.stop()
	t.Cleanup(func() { store.Close() })
	return b, server
}

// wantComplete checks that everything was made once, in order, and is saved.
func wantComplete(t *testing.T, b *devBot, server *fakeServer) {
	t.Helper()
	board := newPBBoard(b.store, b.session)
	groups, err := board.allLeaderboardGroups(t.Context())
	if err != nil {
		t.Fatalf("allLeaderboardGroups: %v", err)
	}
	want := slices.Clone(wantSetup)
	for _, group := range groups {
		want = append(want, board.buildGroupBundleContent(group.Name))
	}
	want = append(want, QuickLinksEmbedTitle)
	if diff := cmp.Diff(want, server.made); diff != "" {
		t.Errorf("made on Discord (-want +got):\n%s", diff)
	}

	g, err := b.store.Guild(t.Context(), "g1")
	if err != nil {
		t.Fatalf("Guild: %v", err)
	}
	saved := []string{
		server.live["/channels/"+g.BOTWCategoryID], server.live["/channels/"+g.SOTWCategoryID], server.live["/channels/"+g.PBCategoryID],
		server.live["/channels/"+g.BOTWChannelID], server.live["/channels/"+g.BOTWOverallChannelID],
		server.live["/channels/"+g.SOTWChannelID], server.live["/channels/"+g.SOTWOverallChannelID],
		server.live["/channels/"+g.PBLeaderboardChannelID], server.live["/channels/"+g.PBProofsChannelID],
		server.live["/channels/"+g.BOTWChannelID+"/messages/"+g.BOTWMsgID],
		server.live["/channels/"+g.BOTWOverallChannelID+"/messages/"+g.BOTWOverallMsgID],
		server.live["/channels/"+g.SOTWChannelID+"/messages/"+g.SOTWMsgID],
		server.live["/channels/"+g.SOTWOverallChannelID+"/messages/"+g.SOTWOverallMsgID],
	}
	if diff := cmp.Diff(wantSetup, saved); diff != "" {
		t.Errorf("saved in guilds (-want +got):\n%s", diff)
	}

	states, err := b.store.ListPBGroupBundleMessagesByGuild(t.Context(), "g1")
	if err != nil {
		t.Fatalf("ListPBGroupBundleMessagesByGuild: %v", err)
	}
	savedBoards := map[string]string{}
	for _, state := range states {
		savedBoards[state.GroupName] = server.live["/channels/"+g.PBLeaderboardChannelID+"/messages/"+state.MessageID]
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
	if err := b.initializerService.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("first run: %v", err)
	}
	wantComplete(t, b, server)

	live := maps.Clone(server.live)
	if err := b.initializerService.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("second run: %v", err)
	}
	wantComplete(t, b, server)
	if diff := cmp.Diff(live, server.live); diff != "" {
		t.Errorf("the second run changed the server (-before +after):\n%s", diff)
	}
}

func TestInitializeContinuesAfterARefusal(t *testing.T) {
	for _, refused := range []string{
		"╔═══SOTW═══╗",
		"sotw-overall",
		"SOTW Weekly Dashboard",
		"# " + pb.SubmissionRulesGroupName,
		"# Tombs of Amascut",
		QuickLinksEmbedTitle,
	} {
		t.Run(refused, func(t *testing.T) {
			b, server := newServerBot(t)
			server.refuse = refused
			err := b.initializerService.InitializeGuild(t.Context(), "g1")
			if err == nil || !strings.Contains(err.Error(), "Missing Permissions") {
				t.Fatalf("refused run error = %v, want the error of Discord", err)
			}
			if slices.Contains(server.made, refused) {
				t.Fatalf("%q was made", refused)
			}

			server.refuse = ""
			if err := b.initializerService.InitializeGuild(t.Context(), "g1"); err != nil {
				t.Fatalf("next run: %v", err)
			}
			wantComplete(t, b, server)
		})
	}
}

func TestInitializeContinuesAfterATimeout(t *testing.T) {
	for _, last := range []string{"sotw-overall", "# Tombs of Amascut", QuickLinksEmbedTitle} {
		t.Run(last, func(t *testing.T) {
			b, server := newServerBot(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			server.onCreate = func(name string) {
				if name == last {
					cancel()
				}
			}
			// The last message can still be saved, so that run may succeed.
			if err := b.initializerService.InitializeGuild(ctx, "g1"); err != nil && !errors.Is(err, context.Canceled) {
				t.Fatalf("timed out run error = %v, want context.Canceled", err)
			}
			if err := b.initializerService.InitializeGuild(t.Context(), "g1"); err != nil {
				t.Fatalf("next run: %v", err)
			}
			wantComplete(t, b, server)
		})
	}
}

func TestInitializeKeepsTheServerWhenItCannotBeRead(t *testing.T) {
	b, server := newServerBot(t)
	if err := b.initializerService.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("InitializeGuild: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.initializerService.InitializeGuild(ctx, "g1"); !errors.Is(err, context.Canceled) {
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
	b.initializerService.store = failingSave{b.store}
	if err := b.initializerService.InitializeGuild(t.Context(), "g1"); !errors.Is(err, errSave) {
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
	if err := b.initializerService.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("InitializeGuild: %v", err)
	}
	boards := slices.Clone(server.made[len(wantSetup):])
	maps.DeleteFunc(server.live, func(_, name string) bool { return name == "# Tombs of Amascut" })
	server.made = nil

	if err := b.initializerService.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatalf("next run: %v", err)
	}
	if diff := cmp.Diff(boards, server.made); diff != "" {
		t.Errorf("made on Discord (-want +got):\n%s", diff)
	}
	if got, want := len(server.live), len(wantSetup)+len(boards); got != want {
		t.Errorf("%d channels and messages on the server, want %d", got, want)
	}
}
