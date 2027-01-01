package discord

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/osrs"
)

const viewChannel = discordgo.PermissionViewChannel

// wantVote checks whether members see the channel for the vote and the line
// about it in the weekly post.
func (b *devBot) wantVote(t *testing.T, when string, open bool) {
	t.Helper()
	b.discord.mu.Lock()
	channel := b.discord.channelNamed(voteName)
	visible, bot, id := channel.isVisibleTo("user"), channel.isVisibleTo("bot"), channel.ID
	b.discord.mu.Unlock()
	if visible != open || !bot {
		t.Errorf("%s: members see the channel: %v, want %v; the bot sees it: %v", when, visible, open, bot)
	}
	lines := strings.Split(b.discord.weeklyPost(t).content, "\n")
	line := "👉 Vote for next week in <#" + id + ">"
	if got := len(lines) > 2 && lines[2] == line; got != open || strings.Count(strings.Join(lines, "\n"), "👉") > 1 {
		t.Errorf("%s: weekly post = %q, want the line about the vote: %v", when, lines, open)
	}
}

// takeSteps returns what the bot did since the last call, except the updates of
// PB boards.
func (b *devBot) takeSteps(t *testing.T) []string {
	t.Helper()
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	vote, events := b.discord.channelNamed(voteName).ID, b.discord.channelNamed(eventsName).ID
	var steps []string
	for _, change := range b.discord.changes {
		method, path, _ := strings.Cut(change, " ")
		what := ""
		switch {
		case strings.HasPrefix(path, "/channels/"+vote+"/permissions/"):
			what = "rights of the vote"
		case strings.HasPrefix(path, "/channels/"+vote+"/"):
			what = method + " in the vote"
		case strings.HasPrefix(path, "/channels/"+events+"/messages"):
			what = method + " in the weekly channel"
		}
		if what != "" && (len(steps) == 0 || steps[len(steps)-1] != what) {
			steps = append(steps, what)
		}
	}
	b.discord.changes = nil
	return steps
}

func TestTheVoteChannelIsThereWhileYouCanVote(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.startWeek(t)
		b.wantVote(t, "on Wednesday", false)

		// Whatever else an admin sets stays.
		b.discord.mu.Lock()
		for _, rights := range b.discord.channelNamed(voteName).PermissionOverwrites {
			if rights.ID == "g1" {
				rights.Allow |= discordgo.PermissionAddReactions
			}
		}
		b.discord.mu.Unlock()
		wantRights := func(allow, deny int64) {
			t.Helper()
			own := int64(viewChannel | discordgo.PermissionSendMessages)
			b.wantRights(t, voteName,
				&discordgo.PermissionOverwrite{ID: "g1", Allow: discordgo.PermissionAddReactions | allow, Deny: discordgo.PermissionSendMessages | allThreads | deny},
				&discordgo.PermissionOverwrite{ID: "bot", Type: discordgo.PermissionOverwriteTypeMember, Allow: own},
				&discordgo.PermissionOverwrite{ID: "owner", Type: discordgo.PermissionOverwriteTypeMember, Allow: own})
		}
		wantRights(0, viewChannel)

		time.Sleep(time.Until(time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)))
		synctest.Wait()
		b.wantVote(t, "just before Friday", false)
		b.takeSteps(t)
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		b.wantVote(t, "on Friday", true)
		wantRights(viewChannel, 0)
		steps := b.takeSteps(t)
		// The hourly update comes at the same moment, anywhere between these.
		opened := slices.Index(steps, "rights of the vote")
		if opened < 0 || !slices.Contains(steps[:opened], "POST in the vote") || slices.Contains(steps[opened:], "POST in the vote") || !slices.Contains(steps[opened:], "PATCH in the weekly channel") {
			t.Errorf("steps on Friday = %q, want the polls, then the rights of the channel, then the weekly post", steps)
		}

		// A restart and the updates of a day change nothing.
		b.stop()
		b.start(t)
		b.mustInitialize(t)
		b.leaderboardService.RefreshLeaderboards(t.Context(), "g1")
		b.wantVote(t, "after a restart", true)
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if steps := b.takeSteps(t); slices.Contains(steps, "rights of the vote") {
			t.Errorf("steps during the vote = %q, want no change of the rights", steps)
		}

		// The new week can't start, but the vote is over.
		b.hiscores.errs = map[string]error{"Zezima": &osrs.APIError{StatusCode: http.StatusServiceUnavailable}}
		time.Sleep(time.Until(time.Date(2027, 1, 3, 0, 3, 0, 0, time.UTC)))
		synctest.Wait()
		b.wantVote(t, "when the new week can't start", false)
		wantRights(0, viewChannel)
		if steps := b.takeSteps(t); slices.Contains(steps, "DELETE in the vote") {
			t.Errorf("steps = %q, want the polls to stay until the week changes", steps)
		}
		if n := len(b.discord.messages(t, voteName)); n < 2 {
			t.Errorf("%d messages in the channel for the vote, want the polls", n)
		}
		b.hiscores.errs = nil
		letSchedulerRun()
		letSchedulerRun()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByMystery)
		b.wantVote(t, "in the new week", false)
		if n := len(b.discord.messages(t, voteName)); n != 0 {
			t.Errorf("%d messages in the channel for the vote after the week change, want none", n)
		}
	})
}

func TestTheVoteChannelClosesBeforeThePollsGo(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.startWeek(t)
		b.jump("owner", "friday")
		letSchedulerRun()
		letSchedulerRun()
		b.wantVote(t, "on Friday", true)
		b.jump("owner", "sunday")
		b.takeSteps(t)
		letSchedulerRun()
		letSchedulerRun()
		steps := b.takeSteps(t)
		closed, removed := slices.Index(steps, "rights of the vote"), slices.Index(steps, "DELETE in the vote")
		if closed < 0 || removed < closed {
			t.Errorf("steps on Sunday = %q, want the channel hidden before the polls go", steps)
		}
		b.wantVote(t, "on Sunday", false)
	})
}

// While hiding gets no answer, members do not see an empty channel.
func TestThePollsStayUntilTheVoteChannelIsHidden(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.startWeek(t)
		b.jump("owner", "friday")
		letSchedulerRun()
		letSchedulerRun()
		b.wantVote(t, "on Friday", true)
		tries := b.giveNoAnswer(func(_, path, _ string) bool { return strings.Contains(path, "/permissions/") })
		b.jump("owner", "sunday")
		time.Sleep(2 * time.Minute)
		for range 10 {
			time.Sleep(time.Minute)
			synctest.Wait()
			if n := len(b.discord.messages(t, voteName)); n < 2 {
				t.Fatalf("%d messages in the channel that everybody sees, want the polls", n)
			}
		}
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByMystery)
		if tries() == 0 {
			t.Fatal("hiding was not tried, so this test shows nothing")
		}
		b.answerAgain()
		letSchedulerRun()
		letSchedulerRun()
		b.wantVote(t, "when Discord answers again", false)
		if n := len(b.discord.messages(t, voteName)); n != 0 {
			t.Errorf("%d messages in the hidden channel, want none", n)
		}
	})
}

// refuseRights makes Discord refuse changes of who sees the channel for the vote.
func (b *devBot) refuseRights() {
	b.discord.setFail(func(_, path, name string) (int, string) {
		if name == voteName && strings.Contains(path, "/permissions/") {
			return http.StatusForbidden, missingPermissions
		}
		return 0, ""
	})
}

func TestRefusedRightsOfTheVoteChannel(t *testing.T) {
	texts := func(b *devBot, t *testing.T) (refused, works string) {
		id := b.guild(t).VoteChannelID
		return fmt.Sprintf(" ⚠️ The bot can't open or hide <#%s>: missing permissions. Give it **Manage Roles**. The bot keeps trying.", id),
			fmt.Sprintf(" ✅ The bot can open and hide <#%s> again.", id)
	}
	about := func(b *devBot) (lines []string) {
		for _, line := range b.discord.takeAdminLog() {
			if strings.Contains(line, "open") && strings.Contains(line, "hide") {
				lines = append(lines, line)
			}
		}
		return lines
	}
	t.Run("from the start", func(t *testing.T) {
		runDevBot(t, func(t *testing.T, b *devBot) {
			b.refuseRights()
			b.mustInitialize(t)
			b.startWeek(t)
			time.Sleep(3 * time.Hour)
			synctest.Wait()
			refused, works := texts(b, t)
			if diff := cmp.Diff([]string{refused}, about(b)); diff != "" {
				t.Errorf("admin log (-want +got):\n%s", diff)
			}
			if !b.discord.channelNamed(voteName).isVisibleTo("user") {
				t.Error("nobody sees the channel for the vote, want everybody to")
			}
			if strings.Contains(b.discord.weeklyPost(t).content, "👉") {
				t.Error("the weekly post asks to vote without a poll")
			}
			b.jump("owner", "friday")
			letSchedulerRun()
			letSchedulerRun()
			b.wantVote(t, "on Friday", true)
			b.jump("owner", "sunday")
			letSchedulerRun()
			letSchedulerRun()
			b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByMystery)
			if n := len(b.discord.messages(t, voteName)); n < 2 {
				t.Errorf("%d messages in the channel that everybody sees, want the polls", n)
			}
			time.Sleep(54 * time.Minute)
			synctest.Wait()
			if n := len(b.discord.messages(t, voteName)); n < 2 {
				t.Errorf("%d messages after 57 minutes, want the polls", n)
			}
			time.Sleep(5 * time.Minute)
			synctest.Wait()
			if n := len(b.discord.messages(t, voteName)); n != 0 {
				t.Errorf("%d messages in the channel for the vote after an hour, want the polls gone", n)
			}
			if got := about(b); len(got) != 0 {
				t.Errorf("admin log = %q, want nothing new", got)
			}
			b.discord.setFail(nil)
			time.Sleep(2 * time.Hour)
			synctest.Wait()
			if diff := cmp.Diff([]string{works}, about(b)); diff != "" {
				t.Errorf("admin log (-want +got):\n%s", diff)
			}
			b.wantVote(t, "after that", false)
		})
	})
	t.Run("on Friday", func(t *testing.T) {
		runDevBot(t, func(t *testing.T, b *devBot) {
			b.mustInitialize(t)
			b.startWeek(t)
			b.refuseRights()
			b.jump("owner", "friday")
			letSchedulerRun()
			letSchedulerRun()
			b.wantVote(t, "while it can't be opened", false)
			if n := len(b.discord.polls); n != 2 {
				t.Errorf("%d polls, want 2", n)
			}
			refused, works := texts(b, t)
			if diff := cmp.Diff([]string{refused}, about(b)); diff != "" {
				t.Errorf("admin log (-want +got):\n%s", diff)
			}
			b.discord.setFail(nil)
			time.Sleep(2 * time.Hour)
			synctest.Wait()
			b.wantVote(t, "later on Friday", true)
			if diff := cmp.Diff([]string{works}, about(b)); diff != "" {
				t.Errorf("admin log (-want +got):\n%s", diff)
			}
		})
	})
}

func TestTheBotNeverLocksItselfOut(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.openWithNames(t, categoryName, eventsName, proofsName, pbLeaderboardName)
		b.changeGuild(t, func(g *database.Guild) {
			g.VoteChannelID = b.discord.add(voteName, g.EventsCategoryID, discordgo.ChannelTypeGuildText).ID
		})
		b.start(t)
		b.mustInitialize(t)
		b.wantRights(t, voteName, &discordgo.PermissionOverwrite{ID: "g1", Deny: allThreads})
	})
}

func TestTheVoteChannelAsAdminLog(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.changeGuild(t, func(g *database.Guild) { g.LogChannelID = g.VoteChannelID })
		b.discord.mu.Lock()
		b.discord.changes = nil
		b.discord.mu.Unlock()
		b.mustInitialize(t)
		b.startWeek(t)
		b.jump("owner", "friday")
		letSchedulerRun()
		letSchedulerRun()
		if got := b.discord.rightChanges(); len(got) != 0 {
			t.Errorf("changes of rights = %q, want none", got)
		}
	})
}

func TestTheVoteChannelIsDeletedDuringTheVote(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.startWeek(t)
		b.jump("owner", "friday")
		letSchedulerRun()
		letSchedulerRun()
		b.discord.mu.Lock()
		b.discord.delete(b.guild(t).VoteChannelID)
		b.discord.mu.Unlock()
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		b.wantTree(t, newTree...)
		b.wantVote(t, "in the new channel", false)
		if n := len(b.discord.polls); n != 2 {
			t.Errorf("%d polls, want no new ones", n)
		}
		b.jump("owner", "sunday")
		letSchedulerRun()
		letSchedulerRun()
		wantContains(t, "admin log", strings.Join(b.discord.takeAdminLog(), "\n"), "⚠️ The poll for the Boss of the Week is gone, so its votes do not count.")
	})
}

func TestUpdateDuringTheVote(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.openWithNames(t, "Clan Events", "weekly-boss-and-skill", "submissions", "pb-leaderboard")
		if _, err := b.eventService.StartWeek(t.Context(), "g1", new(sync.Mutex)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Until(time.Date(2027, 1, 1, 13, 0, 0, 0, time.UTC)))
		b.openOldPolls(t, b.guild(t).EventsChannelID)
		b.start(t)
		b.mustInitialize(t)
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		b.wantTree(t, newTree...)
		b.wantVote(t, "after the update", false)
		if n := len(b.discord.polls); n != 2 {
			t.Errorf("%d polls, want no second ones", n)
		}
		time.Sleep(time.Until(time.Date(2027, 1, 3, 0, 3, 0, 0, time.UTC)))
		synctest.Wait()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRepeat)
		for _, message := range b.discord.messages(t, eventsName) {
			if message.poll != nil || message.resultOf != "" {
				t.Errorf("%+v is still in the weekly channel", message)
			}
		}
		b.wantVote(t, "in the new week", false)
		b.jump("owner", "friday")
		letSchedulerRun()
		letSchedulerRun()
		b.wantVote(t, "on the next Friday", true)
	})
}

func TestForceNextAndTheVote(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.startWeek(t)
		b.wantAnswer(t, "✅ Next Boss of the Week: **Zulrah**, starts <t:1798934400:R>", "owner", "force-next", textOption("boss", "Zulrah"))
		b.jump("owner", "friday")
		letSchedulerRun()
		letSchedulerRun()
		b.wantVote(t, "with one poll", true)
		if n := len(b.discord.polls); n != 1 || !strings.Contains(b.discord.polls[0].question, "skill") {
			t.Errorf("%d polls, want only the one for the skill", n)
		}
		open := fmt.Sprintf("<t:%d:R>", time.Now().Add(47*time.Hour+57*time.Minute).Unix()) // the clock jumped
		b.wantAnswer(t, "✅ Next Boss of the Week: **Hydra**, starts "+open, "owner", "force-next", textOption("boss", "Hydra"))
		b.wantAnswer(t, "✅ Next Skill of the Week: **Mining**, starts "+open+"\nThe vote is open already, your pick wins", "owner", "force-next", textOption("skill", "Mining"))

		b.jump("owner", "sunday")
		letSchedulerRun()
		letSchedulerRun()
		if boss, skill := b.event(t, database.EventTypeBOTW), b.event(t, database.EventTypeSOTW); boss.MetricJSONID != "Hydra" || skill.MetricJSONID != "Mining" {
			t.Errorf("new week = %s and %s, want the picks", boss.MetricJSONID, skill.MetricJSONID)
		}
		b.command("owner", "force-next", textOption("boss", "Zulrah"), textOption("skill", "Attack"))
		b.jump("owner", "friday")
		letSchedulerRun()
		letSchedulerRun()
		b.wantVote(t, "with both picked", false)
		if n := len(b.discord.polls); n != 1 {
			t.Errorf("%d polls, want no new ones", n-1)
		}
	})
}
