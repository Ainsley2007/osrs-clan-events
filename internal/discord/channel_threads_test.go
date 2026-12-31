package discord

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"osrs-events/internal/database"
)

const (
	publicThreads  = discordgo.PermissionCreatePublicThreads
	privateThreads = discordgo.PermissionCreatePrivateThreads
	writeInThreads = discordgo.PermissionSendMessagesInThreads
	allThreads     = publicThreads | privateThreads | writeInThreads
)

func (d *fakeDiscord) rightChanges() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(d.changes), func(change string) bool { return !strings.Contains(change, "/permissions/") })
}

func (b *devBot) wantRights(t *testing.T, channel string, want ...*discordgo.PermissionOverwrite) {
	t.Helper()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	byID := cmpopts.SortSlices(func(a, b *discordgo.PermissionOverwrite) bool { return a.ID < b.ID })
	if diff := cmp.Diff(want, b.discord.channelNamed(channel).PermissionOverwrites, byID); diff != "" {
		t.Errorf("rights in #%s (-want +got):\n%s", channel, diff)
	}
}

func TestNewChannelsHaveNoThreads(t *testing.T) {
	b, server := newServerBot(t)
	if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
		t.Fatal(err)
	}
	for _, name := range wantSetup[1:] {
		everyone := &discordgo.PermissionOverwrite{ID: "g1", Allow: discordgo.PermissionViewChannel, Deny: discordgo.PermissionSendMessages | allThreads}
		if name == voteName {
			everyone.Allow, everyone.Deny = 0, everyone.Deny|discordgo.PermissionViewChannel
		}
		b.wantRights(t, name, everyone,
			&discordgo.PermissionOverwrite{ID: "bot", Type: discordgo.PermissionOverwriteTypeMember, Allow: discordgo.PermissionViewChannel | discordgo.PermissionSendMessages},
			&discordgo.PermissionOverwrite{ID: "owner", Type: discordgo.PermissionOverwriteTypeMember, Allow: discordgo.PermissionViewChannel | discordgo.PermissionSendMessages})
	}
	if got := server.rightChanges(); len(got) != 5 {
		t.Errorf("changes of rights = %q, want one per channel, and one that hides the vote", got)
	}
}

func TestThreadsInChannelsThatExist(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.openWithNames(t, categoryName, eventsName, "pb-and-split-proofs", pbLeaderboardName)
		admins := &discordgo.PermissionOverwrite{ID: "admins", Allow: 1}
		b.discord.channelNamed("pb-and-split-proofs").PermissionOverwrites = []*discordgo.PermissionOverwrite{admins,
			{ID: "g1", Allow: discordgo.PermissionViewChannel | publicThreads, Deny: discordgo.PermissionSendMessages}}
		b.discord.channelNamed(pbLeaderboardName).PermissionOverwrites = []*discordgo.PermissionOverwrite{{ID: "g1", Allow: publicThreads | privateThreads, Deny: writeInThreads}}
		b.start(t)
		for range 2 {
			b.mustInitialize(t)
			b.wantRights(t, eventsName, admins, &discordgo.PermissionOverwrite{ID: "g1", Deny: allThreads})
			b.wantRights(t, proofsName, admins, &discordgo.PermissionOverwrite{ID: "g1", Allow: discordgo.PermissionViewChannel | publicThreads, Deny: discordgo.PermissionSendMessages | privateThreads | writeInThreads})
			b.wantRights(t, pbLeaderboardName, &discordgo.PermissionOverwrite{ID: "g1", Allow: publicThreads | privateThreads, Deny: writeInThreads})
		}
		if got := b.discord.rightChanges(); len(got) != 4 {
			t.Errorf("changes of rights = %q, want one for each of two channels, and two for the new one", got)
		}
	})
}

func TestThreadsAfterAWeekChangeOnly(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		b.discord.mu.Lock()
		b.discord.channelNamed(eventsName).PermissionOverwrites = nil
		b.discord.changes = nil
		b.discord.mu.Unlock()
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		if got := b.discord.rightChanges(); len(got) != 0 {
			t.Errorf("changes of rights within the week = %q, want none", got)
		}
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantRights(t, eventsName, &discordgo.PermissionOverwrite{ID: "g1", Deny: allThreads})

		b.discord.mu.Lock()
		b.discord.delete(b.discord.channelNamed(pbLeaderboardName).ID)
		b.discord.changes = nil
		b.discord.mu.Unlock()
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if got := b.discord.rightChanges(); len(got) != 1 {
			t.Errorf("changes of rights for a channel that is made again = %q, want one", got)
		}
	})
}

func TestThreadsStayInTheChannelOfTheAdmins(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.openWithNames(t, categoryName, eventsName, "pb-and-split-proofs", pbLeaderboardName)
		b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = g.PBProofsChannelID })
		b.start(t)
		b.mustInitialize(t)
		b.wantRights(t, "pb-and-split-proofs", &discordgo.PermissionOverwrite{ID: "admins", Allow: 1})
		if got := b.discord.rightChanges(); len(got) != 4 {
			t.Errorf("changes of rights = %q, want the two other channels, and two for the new one", got)
		}
	})
}

func TestRefusedThreadRightsHoldUpNothing(t *testing.T) {
	for name, intercept := range map[string]func(r *http.Request) (*http.Response, error){
		"refused": func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusForbidden, missingPermissions, nil), nil
		},
		"no answer": func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, server := newServerBot(t)
				if err := b.store.SaveGuild(t.Context(), &database.Guild{GuildID: "g1", LogChannelID: "logs"}); err != nil {
					t.Fatal(err)
				}
				b.setIntercept(func(r *http.Request) (*http.Response, error) {
					vote := server.channelNamed(voteName)
					if !strings.Contains(r.URL.Path, "/permissions/") || vote != nil && strings.Contains(r.URL.Path, vote.ID) {
						return nil, nil
					}
					return intercept(r)
				})
				start := time.Now()
				out := logged(func() {
					if err := b.initializer.InitializeGuild(t.Context(), "g1"); err != nil {
						t.Errorf("InitializeGuild: %v", err)
					}
				})
				if took := time.Since(start); took > time.Minute {
					t.Errorf("the setup took %v", took)
				}
				wantComplete(t, b, server)
				if n := strings.Count(out, "threads"); n != 1 {
					t.Errorf("%d lines about threads in the program log, want 1:\n%s", n, out)
				}
				if log := server.takeAdminLog(); len(log) != 0 {
					t.Errorf("admin log = %q, want nothing", log)
				}
			})
		})
	}
}
