package discord

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
)

var (
	oldTree = []string{"logs", "BOTW", "BOTW/botw-weekly", "BOTW/botw-overall", "SOTW", "SOTW/sotw-weekly", "SOTW/sotw-overall", "PB Leaderboards", "PB Leaderboards/🏅・pb-leaderboard", "PB Leaderboards/📸・pb-proofs"}
	newTree = append([]string{"logs"}, clanCategory...)
	// clanCategory is the category of the bot with its channels, in the order that members see.
	clanCategory = []string{"╔═══Clan Competition═══╗", "╔═══Clan Competition═══╗/📊・leaderboards", "╔═══Clan Competition═══╗/🗳️・weekly-vote", "╔═══Clan Competition═══╗/📸・pbs-and-splits", "╔═══Clan Competition═══╗/🏅・pb-leaderboard"}
)

// runUpgrade runs test on a server as the version before the category
// of the bot left it on Friday 1 January 2027 13:00 UTC, in the middle of a week.
// The new version has just started, but not its scheduler.
func runUpgrade(t *testing.T, test func(t *testing.T, b *devBot)) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		d := b.discord
		botw := d.add("BOTW", "", discordgo.ChannelTypeGuildCategory).ID
		sotw := d.add("SOTW", "", discordgo.ChannelTypeGuildCategory).ID
		pbs := d.add("PB Leaderboards", "", discordgo.ChannelTypeGuildCategory).ID
		text := func(name, category string) string { return d.add(name, category, discordgo.ChannelTypeGuildText).ID }
		b.changeGuild(t, func(g *database.Guild) {
			g.BOTWCategoryID, g.SOTWCategoryID, g.PBCategoryID = botw, sotw, pbs
			g.BOTWChannelID, g.BOTWOverallChannelID = text("botw-weekly", botw), text("botw-overall", botw)
			g.SOTWChannelID, g.SOTWOverallChannelID = text("sotw-weekly", sotw), text("sotw-overall", sotw)
			g.PBLeaderboardChannelID, g.PBProofsChannelID = text("🏅・pb-leaderboard", pbs), text("📸・pb-proofs", pbs)
		})
		if diff := cmp.Diff(oldTree, d.tree()); diff != "" {
			t.Fatalf("old server (-want +got):\n%s", diff)
		}
		if err := b.pbBoard.GlobalRebuildGroupBundles(t.Context(), "g1"); err != nil {
			t.Fatalf("GlobalRebuildGroupBundles: %v", err)
		}
		if _, err := b.eventService.StartWeek(t.Context(), "g1"); err != nil {
			t.Fatalf("StartWeek: %v", err)
		}
		time.Sleep(time.Until(time.Date(2027, 1, 1, 13, 0, 0, 0, time.UTC)))
		d.made, d.changes = nil, nil
		b.build(t)
		test(t, b)
	})
}

func (b *devBot) guild(t *testing.T) *database.Guild {
	t.Helper()
	guild, err := b.store.Guild(t.Context(), "g1")
	if err != nil {
		t.Fatalf("Guild: %v", err)
	}
	return guild
}

func (b *devBot) changeGuild(t *testing.T, change func(g *database.Guild)) {
	t.Helper()
	guild := b.guild(t)
	change(guild)
	if err := b.store.SaveGuild(t.Context(), guild); err != nil {
		t.Fatalf("SaveGuild: %v", err)
	}
	if err := b.store.SetLogChannel(t.Context(), "g1", guild.LogChannelID); err != nil {
		t.Fatalf("SetLogChannel: %v", err)
	}
}

// initialize does what the bot does at its start.
func (b *devBot) initialize(t *testing.T) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	return b.initializer.InitializeGuild(ctx, "g1")
}

func (b *devBot) mustInitialize(t *testing.T) {
	t.Helper()
	if err := b.initialize(t); err != nil {
		t.Fatalf("InitializeGuild: %v", err)
	}
}

func (b *devBot) wantTree(t *testing.T, want ...string) {
	t.Helper()
	if diff := cmp.Diff(slices.Sorted(slices.Values(want)), slices.Sorted(slices.Values(b.discord.tree()))); diff != "" {
		t.Errorf("channels (-want +got):\n%s", diff)
	}
}

// openOldPolls posts the two polls of the running week in a channel, with the
// question that the version before used.
func (b *devBot) openOldPolls(t *testing.T, channelID string) {
	t.Helper()
	closesAt := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	for eventType, question := range map[database.EventType]string{
		database.EventTypeBOTW: "Boss of the Week from 3 January 2027?",
		database.EventTypeSOTW: "Skill of the Week from 3 January 2027?",
	} {
		messageID, err := (&voteBoard{api: b.api}).PostPoll(t.Context(), channelID, question, []string{"Run it back: Zulrah", "Mystery pick"}, 35)
		if err != nil {
			t.Fatalf("PostPoll: %v", err)
		}
		poll := &database.MetricPoll{GuildID: "g1", Type: eventType, ClosesAt: closesAt, ChannelID: channelID, MessageID: messageID, Status: database.MetricPollOpen,
			RepeatMetric: b.event(t, eventType).MetricJSONID, MysteryMetric: "Hydra"}
		if err := b.store.CreateMetricPoll(t.Context(), poll); err != nil {
			t.Fatalf("CreateMetricPoll: %v", err)
		}
		if err := b.store.UpdateMetricPoll(t.Context(), poll); err != nil {
			t.Fatalf("UpdateMetricPoll: %v", err)
		}
	}
	for _, poll := range b.discord.polls {
		poll.votes = map[string]int{"Run it back": 5, "Mystery pick": 1}
	}
	b.discord.made, b.discord.changes = nil, nil
}

func TestUpgradeInTheMiddleOfAWeek(t *testing.T) {
	runUpgrade(t, func(t *testing.T, b *devBot) {
		d := b.discord
		b.openOldPolls(t, b.guild(t).BOTWChannelID)
		boards := d.messages(t, "🏅・pb-leaderboard")
		proofs := d.channelNamed("📸・pb-proofs")
		proofs.messages = append(proofs.messages, &fakeMessage{id: d.newID(), author: "bot", reactions: 2})
		old := b.guild(t)
		submission := &database.PBSubmission{GuildID: "g1", CategorySlug: "vorkath", DiscordUserID: "user", DisplayName: "A", ProofMessageID: &proofs.messages[0].id, Status: database.PBSubmissionPending, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		if err := b.store.CreatePBSubmission(t.Context(), submission); err != nil {
			t.Fatalf("CreatePBSubmission: %v", err)
		}
		if err := b.store.UpdatePBSubmissionProofMessageID(t.Context(), submission.ID, proofs.messages[0].id, time.Now()); err != nil {
			t.Fatalf("UpdatePBSubmissionProofMessageID: %v", err)
		}

		b.mustInitialize(t)
		withPolls := append(slices.Clone(newTree), "BOTW", "BOTW/botw-weekly")
		b.wantTree(t, withPolls...)
		title, _, _ := strings.Cut(d.weeklyPost(t).content, "\n")
		if diff := cmp.Diff([]string{categoryName, eventsName, voteName, title + strings.TrimPrefix(d.weeklyPost(t).content, title)}, d.made); diff != "" {
			t.Errorf("made (-want +got):\n%s", diff)
		}
		guild := b.guild(t)
		if guild.PBProofsChannelID != old.PBProofsChannelID || guild.PBLeaderboardChannelID != old.PBLeaderboardChannelID {
			t.Error("the PB channels were made again instead of moved")
		}
		var ids, idsBefore []string
		for _, message := range boards {
			idsBefore = append(idsBefore, message.id)
		}
		for _, message := range d.messages(t, pbLeaderboardName) {
			ids = append(ids, message.id)
		}
		if diff := cmp.Diff(idsBefore, ids); diff != "" {
			t.Errorf("messages in the PB channel (-before +after):\n%s", diff)
		}
		if got := d.messages(t, proofsName); len(got) != 1 || got[0].reactions != 2 {
			t.Errorf("proofs = %+v, want the waiting proof with its reactions", got)
		}
		if pending, err := b.store.PendingPBSubmissionByProofMessageID(t.Context(), "g1", proofs.messages[0].id); err != nil || pending == nil {
			t.Errorf("the waiting proof is gone: %v, %v", pending, err)
		}

		// A second start changes and posts nothing.
		again := func() {
			t.Helper()
			d.made, d.changes = nil, nil
			b.stop()
			b.start(t)
			b.mustInitialize(t)
			for _, change := range d.changes {
				if !strings.HasPrefix(change, "PATCH /channels/") || !strings.Contains(change, "/messages/") {
					t.Errorf("the second start did %s, want only updates of messages", change)
				}
			}
			if len(d.made) != 0 {
				t.Errorf("the second start made %q", d.made)
			}
		}
		again()

		// The week change uses the polls, and removes their channel.
		time.Sleep(time.Until(time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)))
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRepeat)
		b.wantTree(t, newTree...)
		if diff := cmp.Diff(newTree, d.tree()); diff != "" {
			t.Errorf("order of the channels (-want +got):\n%s", diff)
		}
		if guild := b.guild(t); guild.BOTWChannelID+guild.BOTWOverallChannelID+guild.SOTWChannelID+guild.SOTWOverallChannelID+guild.BOTWCategoryID+guild.SOTWCategoryID+guild.PBCategoryID != "" {
			t.Errorf("the guild still has old channels: %+v", guild)
		}
		if n := len(d.messages(t, eventsName)); n != 2 {
			t.Errorf("%d messages in the weekly channel, want the finished card and the new post", n)
		}
		again()
	})
}

func TestUpgradeWithoutPollsRemovesEverythingOldAtOnce(t *testing.T) {
	runUpgrade(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.wantTree(t, newTree...)
	})
}

func TestOldChannelsThatStay(t *testing.T) {
	without := func(tree []string, names ...string) []string {
		return slices.DeleteFunc(slices.Clone(tree), func(name string) bool { return slices.Contains(names, name) })
	}
	tests := []struct {
		name    string
		prepare func(t *testing.T, b *devBot)
		want    []string // besides the new channels
	}{
		{"the admin log is one of them", func(t *testing.T, b *devBot) {
			b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = g.SOTWOverallChannelID })
		}, []string{"SOTW", "SOTW/sotw-overall"}},
		{"a channel of someone else, with the name of an old one, in an old category", func(t *testing.T, b *devBot) {
			b.discord.add("botw-weekly", b.guild(t).PBCategoryID, discordgo.ChannelTypeGuildText)
		}, []string{"PB Leaderboards", "PB Leaderboards/botw-weekly"}},
		{"a channel that the bot cannot see, in an old category", func(t *testing.T, b *devBot) {
			b.discord.add("staff-only", b.guild(t).SOTWCategoryID, discordgo.ChannelTypeGuildText).hidden = true
		}, []string{"SOTW", "SOTW/staff-only"}},
		{"a poll whose result is not used yet", func(t *testing.T, b *devBot) {
			b.openOldPolls(t, b.guild(t).BOTWChannelID)
			for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
				polls, err := b.store.MetricPolls(t.Context(), "g1", eventType)
				if err != nil {
					t.Fatal(err)
				}
				polls[0].Status = database.MetricPollClosed
				if err := b.store.UpdateMetricPoll(t.Context(), polls[0]); err != nil {
					t.Fatal(err)
				}
			}
		}, []string{"BOTW", "BOTW/botw-weekly"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runUpgrade(t, func(t *testing.T, b *devBot) {
				tt.prepare(t, b)
				for range 2 {
					b.mustInitialize(t)
					b.wantTree(t, append(slices.Clone(newTree), tt.want...)...)
				}
				if got := b.discord.takeAdminLog(); len(got) != 0 {
					t.Errorf("admin log = %q, want nothing, because this is normal", got)
				}
			})
		})
	}

	for what, missing := range map[string]string{"category": categoryName, "channel": eventsName, "weekly post": "# "} {
		t.Run("while the "+what+" cannot be made", func(t *testing.T) {
			runUpgrade(t, func(t *testing.T, b *devBot) {
				b.discord.setFail(func(method, _, name string) (int, string) {
					if method == http.MethodPost && strings.HasPrefix(name, missing) {
						return http.StatusForbidden, missingPermissions
					}
					return 0, ""
				})
				if err := b.initialize(t); err == nil {
					t.Error("InitializeGuild: no error")
				}
				got := b.discord.tree()
				for _, name := range without(oldTree, "PB Leaderboards/🏅・pb-leaderboard", "PB Leaderboards/📸・pb-proofs") {
					if !slices.Contains(got, name) {
						t.Errorf("%s was deleted while something new is missing", name)
					}
				}
				b.discord.setFail(nil)
				b.mustInitialize(t)
				b.wantTree(t, newTree...)
			})
		})
	}

	t.Run("without a running week, until it starts", func(t *testing.T) {
		runUpgrade(t, func(t *testing.T, b *devBot) {
			for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
				if err := b.store.DeactivateEvent(t.Context(), b.event(t, eventType).ID); err != nil {
					t.Fatal(err)
				}
			}
			b.mustInitialize(t)
			if !slices.Contains(b.discord.tree(), "BOTW/botw-weekly") {
				t.Error("the old channels are gone without a weekly post")
			}
			wantContains(t, "/start reply", b.command("owner", "start"), "✅ **The week started**")
			b.wantTree(t, newTree...)
		})
	})
}

func TestOldCategoriesWaitForTheGateway(t *testing.T) {
	for name, forget := range map[string]func(state *discordgo.State) error{
		"server not sent": func(state *discordgo.State) error { return state.GuildRemove(&discordgo.Guild{ID: "g1"}) },
		"only its ID": func(state *discordgo.State) error {
			return state.GuildAdd(&discordgo.Guild{ID: "g1", Unavailable: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			runUpgrade(t, func(t *testing.T, b *devBot) {
				b.discord.gateway = nil
				if err := forget(b.session.State); err != nil {
					t.Fatal(err)
				}
				if err := b.initialize(t); err == nil {
					t.Error("InitializeGuild: no error, so it is not tried again soon")
				}
				b.wantTree(t, append(slices.Clone(newTree), "BOTW", "SOTW", "PB Leaderboards")...)
				if err := b.discord.connect(b.session.State); err != nil {
					t.Fatal(err)
				}
				b.mustInitialize(t)
				b.wantTree(t, newTree...)
			})
		})
	}
}

func TestLostReplyDoesNotGiveASecondChannel(t *testing.T) {
	for _, name := range wantSetup {
		t.Run(name, func(t *testing.T) {
			b, server := newServerBot(t)
			server.intercept = func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/guilds/g1/channels") {
					return nil, nil
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
				if !strings.Contains(string(body), `"name":"`+name+`"`) {
					return nil, nil
				}
				server.intercept = nil
				if _, err := server.RoundTrip(r); err != nil {
					t.Error(err)
				}
				return nil, errors.New("connection reset")
			}
			if err := b.initialize(t); err == nil {
				t.Error("InitializeGuild: no error")
			}
			b.mustInitialize(t)
			wantComplete(t, b, server)
		})
	}
}

func TestSetupLeavesACategoryInUseAlone(t *testing.T) {
	b, server := newServerBot(t)
	for _, hidden := range []bool{false, true} {
		category := server.add(categoryName, "", discordgo.ChannelTypeGuildCategory)
		server.add("staff", category.ID, discordgo.ChannelTypeGuildText).hidden = hidden
	}
	b.mustInitialize(t)
	b.wantTree(t, append(slices.Clone(newTree), categoryName, categoryName+"/staff", categoryName, categoryName+"/staff")...)
}

func TestRefusedDeletionIsReportedOnce(t *testing.T) {
	runUpgrade(t, func(t *testing.T, b *devBot) {
		b.skipRanksLine(t)
		b.discord.setFail(func(method, _, name string) (int, string) {
			if method == http.MethodDelete && name == "sotw-overall" {
				return http.StatusForbidden, missingPermissions
			}
			return 0, ""
		})
		b.mustInitialize(t)
		b.wantTree(t, append(slices.Clone(newTree), "SOTW", "SOTW/sotw-overall")...)
		b.start(t)
		b.mustInitialize(t)
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		if len(b.discord.colors) != 1 || b.discord.colors[0] != colorProblem {
			t.Errorf("colours = %x, want one red message", b.discord.colors)
		}
		if got := b.discord.takeAdminLog(); len(got) != 1 || !strings.Contains(got[0], "**sotw-overall**: Missing Permissions") {
			t.Errorf("admin log = %q, want one message about sotw-overall", got)
		}

		b.discord.setFail(nil)
		b.mustInitialize(t)
		b.wantTree(t, newTree...)
		if got := b.discord.takeAdminLog(); len(got) != 1 || !strings.Contains(got[0], "✅ The old channel **sotw-overall** is deleted now.") {
			t.Errorf("admin log = %q, want that it is solved", got)
		}
	})
}

func TestChannelsAreOnlyMadeAgainWhenTheyDoNotExist(t *testing.T) {
	serverError := func(match func(method, path string) bool) func(method, path, name string) (int, string) {
		return func(method, path, _ string) (int, string) {
			if match(method, path) {
				return http.StatusInternalServerError, `{}`
			}
			return 0, ""
		}
	}
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		b.discord.made = nil
		for name, fail := range map[string]func(method, path, name string) (int, string){
			"the list":     serverError(func(method, path string) bool { return method == http.MethodGet && path == "/guilds/g1/channels" }),
			"the messages": serverError(func(_, path string) bool { return strings.Contains(path, "/messages/") }),
			"no access": func(method, path, _ string) (int, string) {
				if strings.HasPrefix(path, "/channels/") && method != http.MethodPost {
					return http.StatusForbidden, missingAccess
				}
				return 0, ""
			},
		} {
			b.discord.setFail(fail)
			_ = b.initialize(t)
			if len(b.discord.made) != 0 {
				t.Errorf("%s failed: made %q again", name, b.discord.made)
			}
		}
		b.discord.setFail(nil)
		b.mustInitialize(t)
		if len(b.discord.made) != 0 {
			t.Errorf("made %q after the trouble, want nothing", b.discord.made)
		}

		// Deleted by hand.
		events := b.guild(t).EventsChannelID
		b.discord.delete(b.guild(t).EventsCategoryID)
		b.discord.delete(events)
		b.discord.delete(b.guild(t).PBLeaderboardChannelID)
		b.mustInitialize(t)
		if diff := cmp.Diff(newTree, b.discord.tree()); diff != "" {
			t.Errorf("channels (-want +got):\n%s", diff)
		}
		b.discord.weeklyPost(t)
		if len(b.discord.messages(t, pbLeaderboardName)) == 0 {
			t.Error("the PB boards were not posted again")
		}
	})
}

func TestTheSetupNeverMovesOrRenamesTheAdminLog(t *testing.T) {
	runUpgrade(t, func(t *testing.T, b *devBot) {
		b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = g.PBProofsChannelID })
		b.mustInitialize(t)
		if tree := b.discord.tree(); !slices.Contains(tree, "PB Leaderboards/📸・pb-proofs") {
			t.Errorf("channels = %q, want the admin log where it was", tree)
		}
	})
}

func TestAChannelNameCanWait(t *testing.T) {
	runUpgrade(t, func(t *testing.T, b *devBot) {
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/channels/"+b.guild(t).PBProofsChannelID) {
				b.discord.mu.Lock()
				moved := b.discord.channelNamed("📸・pb-proofs").ParentID == b.guild(t).EventsCategoryID
				b.discord.mu.Unlock()
				if moved {
					return fakeReply(r, http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":440}`, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset-After": "440"}), nil
				}
			}
			return nil, nil
		}
		start := time.Now()
		b.mustInitialize(t)
		if took := time.Since(start); took > time.Minute {
			t.Errorf("the setup took %v, want it not to wait for the rename", took)
		}
		b.wantTree(t, append(slices.DeleteFunc(slices.Clone(newTree), func(s string) bool { return s == categoryName+"/"+proofsName }), categoryName+"/📸・pb-proofs")...)

		b.discord.intercept = nil
		b.start(t)
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		b.wantTree(t, newTree...)
	})
}

// openWithNames makes the server of the version before this one, where an admin
// may have renamed the channels. The bot does not run yet, because it would make
// its own channels at the same time.
func (b *devBot) openWithNames(t *testing.T, categoryName, events, proofs, boards string) {
	t.Helper()
	b.stop()
	d := b.discord
	d.mu.Lock()
	d.channels = slices.DeleteFunc(d.channels, func(c *fakeChannel) bool { return c.ID != "logs" }) // the bot may have begun
	d.changes = nil
	d.mu.Unlock()
	category := d.add(categoryName, "", discordgo.ChannelTypeGuildCategory).ID
	b.changeGuild(t, func(g *database.Guild) {
		g.EventsCategoryID, g.VoteChannelID = category, ""
		g.EventsChannelID = d.add(events, category, discordgo.ChannelTypeGuildText).ID
		g.PBProofsChannelID = d.add(proofs, category, discordgo.ChannelTypeGuildText).ID
		g.PBLeaderboardChannelID = d.add(boards, category, discordgo.ChannelTypeGuildText).ID
	})
	for _, id := range []string{b.guild(t).EventsChannelID, b.guild(t).PBProofsChannelID} {
		channel := d.channel(id)
		channel.messages = append(channel.messages, &fakeMessage{id: d.newID(), author: "member", content: "old message"})
		channel.PermissionOverwrites = []*discordgo.PermissionOverwrite{{ID: "admins", Allow: 1}}
	}
}

func TestChannelsGetTheirNewNames(t *testing.T) {
	type names struct{ category, events, proofs, boards string }
	current := names{categoryName, eventsName, proofsName, pbLeaderboardName}
	for _, tt := range []struct {
		name      string
		old, want names
	}{
		{"of the version before", names{"Clan Events", "weekly-boss-and-skill", "submissions", "pb-leaderboard"}, current},
		{"of an older version", names{"Clan Events", "events", "pb-and-split-proofs", "pb-leaderboard"}, current},
		{"of the first version", names{"Clan Events", "events", "pb-proofs", "pb-leaderboard"}, current},
		{"of the clan bot", names{"Clan Events", "events", "📸・pb-proofs", "🏅・pb-leaderboard"}, current},
		{"chosen by an admin", names{"Our clan", "weekly", "proof-pics", "best-times"}, names{"Our clan", "weekly", "proof-pics", "best-times"}},
		{"the old name of the other channel", names{"Clan Events", "submissions", "events", "pb-leaderboard"}, names{categoryName, "submissions", "events", pbLeaderboardName}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.openWithNames(t, tt.old.category, tt.old.events, tt.old.proofs, tt.old.boards)
				before := b.guild(t)
				b.start(t)
				for range 2 {
					b.mustInitialize(t)
					want := []string{"logs", tt.want.category, tt.want.category + "/" + tt.want.events, tt.want.category + "/" + voteName, tt.want.category + "/" + tt.want.proofs, tt.want.category + "/" + tt.want.boards}
					if diff := cmp.Diff(want, b.discord.tree()); diff != "" {
						t.Errorf("channels (-want +got):\n%s", diff)
					}
				}
				after := b.guild(t)
				if after.EventsChannelID != before.EventsChannelID || after.PBProofsChannelID != before.PBProofsChannelID || after.PBLeaderboardChannelID != before.PBLeaderboardChannelID || after.EventsCategoryID != before.EventsCategoryID {
					t.Error("a channel was made again")
				}
				for _, id := range []string{before.EventsChannelID, before.PBProofsChannelID} {
					channel := b.discord.channel(id)
					if channel.messages[0].content != "old message" || !cmp.Equal(channel.PermissionOverwrites[0], &discordgo.PermissionOverwrite{ID: "admins", Allow: 1}) {
						t.Errorf("#%s lost its message or its rights", channel.Name)
					}
				}
			})
		})
	}
}

// The clan finds the new category where the old one was.
func TestTheNewCategoryTakesThePlaceOfTheOldOne(t *testing.T) {
	for name, position := range map[string]int{"in the middle": 1, "at the top": 0} {
		t.Run(name, func(t *testing.T) {
			runUpgrade(t, func(t *testing.T, b *devBot) {
				b.discord.channelNamed("BOTW").Position = position
				b.discord.channelNamed("logs").Position = 1 - position
				b.discord.add("Voice", "", discordgo.ChannelTypeGuildCategory)
				b.mustInitialize(t)
				want := append([]string{"logs"}, clanCategory...)
				if position == 0 {
					want = append(slices.Clone(clanCategory), "logs")
				}
				if diff := cmp.Diff(append(want, "Voice"), b.discord.tree()); diff != "" {
					t.Errorf("channels (-want +got):\n%s", diff)
				}
			})
		})
	}
}

func TestRefusedNamesHoldUpNothing(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.openWithNames(t, "Clan Events", "events", "pb-and-split-proofs", "pb-leaderboard")
		b.discord.setFail(func(method, path, _ string) (int, string) {
			if method == http.MethodPatch && strings.HasPrefix(path, "/channels/") && !strings.Contains(path, "/messages") {
				return http.StatusForbidden, missingPermissions
			}
			return 0, ""
		})
		b.start(t)
		b.mustInitialize(t)
		b.command("owner", "start")
		b.wantTree(t, "logs", "Clan Events", "Clan Events/events", "Clan Events/"+voteName, "Clan Events/pb-and-split-proofs", "Clan Events/pb-leaderboard")
		if n := len(b.discord.messages(t, "events")); n != 2 {
			t.Errorf("%d messages in #events, want the weekly post after the old message", n)
		}
		b.discord.setFail(nil)
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		b.wantTree(t, newTree...)
	})
}
