package discord

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
)

// eventsLines describes the messages in the weekly channel by their first line.
func (b *devBot) eventsLines(t *testing.T) []string { return b.linesIn(t, eventsName) }

func (b *devBot) linesIn(t *testing.T, channel string) []string {
	t.Helper()
	var lines []string
	for _, message := range b.discord.messages(t, channel) {
		line, _, _ := strings.Cut(message.content, "\n")
		switch {
		case message.poll != nil:
			line = "poll: " + message.poll.question
		case message.resultOf != "":
			line = "result message"
		case message.container != "":
			line, _, _ = strings.Cut(message.container, "\n")
		case line == "" && len(message.embeds) == 1:
			line = message.embeds[0].Title
		}
		lines = append(lines, line)
	}
	return lines
}

func (b *devBot) wantPolls(t *testing.T, want ...string) {
	t.Helper()
	if diff := cmp.Diff(want, b.linesIn(t, voteName)); diff != "" {
		t.Errorf("the channel for the vote (-want +got):\n%s", diff)
	}
}

func (b *devBot) wantEvents(t *testing.T, want ...string) {
	t.Helper()
	if diff := cmp.Diff(want, b.eventsLines(t)); diff != "" {
		t.Errorf("the weekly channel (-want +got):\n%s", diff)
	}
}

var countdownPattern = regexp.MustCompile(`⏳ Ends <t:(\d+):R>`)

// wantEndsIn checks what the countdown shows to a member, who lives in real time.
func (b *devBot) wantEndsIn(t *testing.T, want time.Duration) {
	t.Helper()
	content := b.discord.weeklyPost(t).content
	match := countdownPattern.FindStringSubmatch(content)
	if match == nil {
		t.Fatalf("no countdown in %q", content)
	}
	unix, _ := strconv.ParseInt(match[1], 10, 64)
	if got := time.Until(time.Unix(unix, 0)); (got - want).Abs() > 2*time.Minute {
		t.Errorf("the countdown says %v, want %v", got, want)
	}
}

// A whole round in dev mode: the weekly post, the polls, the finished card and
// the new post, with a restart at every step.
func TestAWholeRound(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		restart := func() {
			t.Helper()
			b.stop()
			b.start(t)
			b.mustInitialize(t)
			letSchedulerRun()
		}
		b.mustInitialize(t)
		b.command("owner", "start")
		b.players("owner", "add")
		// From Wednesday 30 December 12:00 to Sunday 00:00.
		b.wantEvents(t, "# Quarter 4, week 13 of 13")
		b.wantEndsIn(t, 84*time.Hour)

		b.jump("owner", "friday")
		letSchedulerRun()
		polls := []string{"poll: Which boss for week 1?", "poll: Which skill for week 1?"}
		b.wantEvents(t, "# Quarter 4, week 13 of 13")
		b.wantPolls(t, polls...)
		b.wantEndsIn(t, 48*time.Hour)
		restart()
		b.wantEvents(t, "# Quarter 4, week 13 of 13")
		b.wantPolls(t, polls...)
		post := b.discord.weeklyPost(t)
		if got := len(post.embeds); got != 3 {
			t.Fatalf("%d cards, want 3", got)
		}
		t.Logf("weekly post on Friday:\n%s", render(post))
		for _, poll := range b.discord.polls {
			poll.votes = map[string]int{"Run it back": 3, "Mystery pick": 1}
		}

		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantEvents(t, "✅ Quarter 4, week 13", "# Quarter 1, week 1 of 13")
		b.wantPolls(t)
		b.wantEndsIn(t, 7*24*time.Hour)
		finished := b.discord.messages(t, eventsName)[0]
		if finished.id != post.id {
			t.Error("the finished card is another message than the weekly post")
		}
		wantText(t, "finished card", finished.embeds[0].Description,
			"🎯 **Vorkath** · 🥇 Ada · 🥈 Bram and Cleo",
			"📚 **Mining** · 🥇 Bram · 🥈 Ada · 🥉 Cleo and Dirk",
			"8 members reached a goal")
		fresh := b.discord.weeklyPost(t)
		if want := fmt.Sprintf("# Quarter 1, week 1 of 13\n⏳ Ends %s", countdownPattern.FindString(fresh.content)[len("⏳ Ends "):]); fresh.content != want {
			t.Errorf("text above the cards = %q, want %q", fresh.content, want)
		}
		wantContains(t, "new post", render(fresh), "🎯 Boss of the Week\nVorkath\n", "🏆 Most points in Quarter 1")
		t.Logf("after the week change:\n%s\n\n%s", render(finished), render(fresh))
		restart()
		b.wantEvents(t, "✅ Quarter 4, week 13", "# Quarter 1, week 1 of 13")

		// The votes stay stored.
		for _, eventType := range []database.EventType{database.EventTypeBOTW, database.EventTypeSOTW} {
			polls, err := b.store.MetricPolls(t.Context(), "g1", eventType)
			if err != nil || len(polls) != 1 || polls[0].RepeatVotes != 3 || polls[0].MysteryVotes != 1 {
				t.Errorf("stored %s polls = %+v, %v, want one with 3 and 1 votes", eventType, polls, err)
			}
		}

		// No written dates.
		for _, message := range b.discord.messages(t, eventsName) {
			if date := regexp.MustCompile(`20\d\d|January|December|<t:\d+(:[^R])?>`).FindString(render(message)); date != "" {
				t.Errorf("%q in the weekly channel:\n%s", date, render(message))
			}
		}
	})
}

func render(m fakeMessage) string {
	lines := []string{m.content}
	for _, card := range m.embeds {
		lines = append(lines, "")
		if card.Author != nil {
			lines = append(lines, card.Author.Name)
		}
		lines = append(lines, card.Title, card.Description)
		if card.Footer != nil {
			lines = append(lines, card.Footer.Text)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func TestWeeklyPostIsUpdatedEveryHour(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.players("owner", "add")
		b.command("owner", "start")
		before := b.discord.weeklyPost(t)
		time.Sleep(26 * time.Hour)
		synctest.Wait()
		after := b.discord.weeklyPost(t)
		if before.id != after.id || render(before) == render(after) {
			t.Errorf("the post is not updated:\n%s", render(after))
		}
	})
}

func TestWarmUpWeek(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		text := render(b.discord.weeklyPost(t))
		wantContains(t, "warm-up post", text, "# Warm-up week\n", "\nPoints for the boss and the skill start later")
		if strings.Contains(text, " points") || strings.Contains(text, "Quarter") {
			t.Errorf("the warm-up post shows points or a quarter:\n%s", text)
		}

		b.stop()
		b.pointsStart = time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
		b.start(t)
		b.mustInitialize(t)
		wantContains(t, "warm-up post", b.discord.weeklyPost(t).content, fmt.Sprintf("\nPoints for the boss and the skill start <t:%d:R>", b.pointsStart.Unix()))
	})
}

func TestMissedWeeksAreCaughtUp(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		b.stop()
		time.Sleep(3 * 7 * 24 * time.Hour)
		b.start(t)
		b.mustInitialize(t)
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		b.wantEvents(t, "✅ Quarter 4, week 13", "✅ Quarter 1, week 1", "✅ Quarter 1, week 2", "# Quarter 1, week 3 of 13")
	})
}

func TestDeletedPostAndPollDoNotStopTheBot(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		b.jump("owner", "friday")
		letSchedulerRun()
		events, vote := b.discord.channelNamed(eventsName), b.discord.channelNamed(voteName)
		b.discord.mu.Lock()
		events.messages, vote.messages = nil, vote.messages[1:]
		b.discord.mu.Unlock()
		time.Sleep(time.Hour)
		synctest.Wait()
		b.wantEvents(t, "# Quarter 4, week 13 of 13")
		b.wantPolls(t, "poll: Which skill for week 1?")
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantEvents(t, "✅ Quarter 4, week 13", "# Quarter 1, week 1 of 13")
	})
}

func TestLostReplyDoesNotGiveASecondPost(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		events := b.guild(t).EventsChannelID
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/channels/"+events+"/messages") {
				return nil, nil
			}
			b.discord.intercept = nil
			if _, err := b.discord.RoundTrip(r); err != nil {
				t.Error(err)
			}
			return nil, errors.New("connection reset")
		}
		b.command("owner", "start")
		time.Sleep(time.Hour)
		synctest.Wait()
		b.wantEvents(t, "# Quarter 4, week 13 of 13")
	})
}

func TestBrokenWeeklyPostIsReportedOnceAndWhenSolved(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.skipRanksLine(t)
		b.mustInitialize(t)
		b.command("owner", "start")
		b.discord.takeAdminLog()
		b.discord.setFail(func(method, path, name string) (int, string) {
			if method == http.MethodPatch && name == eventsName {
				return http.StatusInternalServerError, `{}`
			}
			return 0, ""
		})
		time.Sleep(4 * time.Hour)
		synctest.Wait()
		if colors := b.discord.colors; !slices.Equal(colors, []int{colorProblem}) {
			t.Errorf("colours = %x, want one red message", colors)
		}
		if got := b.discord.takeAdminLog(); len(got) != 1 || !strings.Contains(got[0], "The weekly post") {
			t.Errorf("admin log = %q, want one message about the weekly post", got)
		}
		b.discord.setFail(nil)
		time.Sleep(4 * time.Hour)
		synctest.Wait()
		if got := b.discord.takeAdminLog(); len(got) != 1 || !strings.Contains(got[0], "✅ The weekly post is up to date again.") {
			t.Errorf("admin log = %q, want one message that it is solved", got)
		}
	})
}

func TestRefusedPollRemovalGoesOn(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		b.jump("owner", "friday")
		letSchedulerRun()
		b.discord.takeAdminLog()
		b.discord.setFail(func(method, path, _ string) (int, string) {
			if method == http.MethodDelete && strings.Contains(path, "/messages/") {
				return http.StatusForbidden, missingPermissions
			}
			return 0, ""
		})
		b.jump("owner", "sunday")
		letSchedulerRun()
		time.Sleep(5 * time.Hour)
		synctest.Wait()
		b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByMystery)
		if n := strings.Count(strings.Join(b.discord.takeAdminLog(), "\n"), "could not be deleted"); n != 2 {
			t.Errorf("%d messages about the two polls, want one each", n)
		}
	})
}

func TestOnlyOneOfTheTwoEventsRuns(t *testing.T) {
	runWithBoards(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.command("owner", "start")
		if err := b.store.DeactivateEvent(t.Context(), b.event(t, database.EventTypeSOTW).ID); err != nil {
			t.Fatal(err)
		}
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.wantEvents(t, "✅ Quarter 4, week 13", "# Quarter 1, week 1 of 13")
		if got := len(b.discord.weeklyPost(t).embeds); got != 2 {
			t.Errorf("%d cards, want the Boss and the quarter", got)
		}
	})
}

// Discord may refuse, ask to wait or give no answer at all: the new week and its
// points come in the same minute, and Discord shows them later.
func TestDiscordTroubleNeverHoldsUpANewWeek(t *testing.T) {
	limit := map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset-After": "440"}
	for name, answer := range map[string]func(r *http.Request) (*http.Response, error){
		"slow down": func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":440,"global":false}`, limit), nil
		},
		"never answers": func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		},
		"server error": func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusBadGateway, `{}`, nil), nil
		},
		"no access": func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusForbidden, missingAccess, nil), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			runWithBoards(t, func(t *testing.T, b *devBot) {
				b.mustInitialize(t)
				b.players("owner", "add")
				b.command("owner", "start")
				b.jump("owner", "sunday")
				b.discord.mu.Lock()
				b.discord.intercept = func(r *http.Request) (*http.Response, error) { return answer(r) }
				b.discord.mu.Unlock()
				letSchedulerRun()
				b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRandom)
				if scores, err := b.store.QuarterScores(t.Context(), "g1", "2026-Q4"); err != nil || len(scores) == 0 {
					t.Errorf("QuarterScores() = %v, %v, want the points of the week", scores, err)
				}
				if _, err := b.devClock.JumpTo(time.Sunday); err != nil {
					t.Fatalf("JumpTo: %v", err)
				}
				letSchedulerRun()
				b.wantWeek(t, 3, "2027-01-10 00:00:00", database.PickedByRandom)

				b.discord.intercept = nil
				time.Sleep(90 * time.Minute)
				synctest.Wait()
				if got := b.eventsLines(t); got[0] != "✅ Quarter 4, week 13" || got[len(got)-1] != "# Quarter 1, week 2 of 13" {
					t.Errorf("the weekly channel after the trouble = %q", got)
				}
			})
		})
	}
}

func TestSetupLoggingChannel(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		choose := func(id string) string {
			return b.command("owner", "setup-logging-channel", &discordgo.ApplicationCommandInteractionDataOption{
				Name: "channel", Type: discordgo.ApplicationCommandOptionChannel, Value: id})
		}
		closed := b.discord.add("closed", "", discordgo.ChannelTypeGuildText).ID
		b.discord.setFail(func(_, path, _ string) (int, string) {
			if strings.HasPrefix(path, "/channels/"+closed) {
				return http.StatusForbidden, missingAccess
			}
			return 0, ""
		})
		wantContains(t, "refused reply", choose(closed), "❌ The bot has no access to <#"+closed+">, so nothing changed: ", "Missing Access")
		if got := b.guild(t).LogChannelID; got != "logs" {
			t.Errorf("log channel = %q, want the old one", got)
		}

		admins := b.discord.add("admins", "", discordgo.ChannelTypeGuildText)
		wantContains(t, "reply", choose(admins.ID), "✅ Admin messages go to <#"+admins.ID+"> now")
		if got := b.guild(t).LogChannelID; got != admins.ID || len(admins.messages) != 1 {
			t.Errorf("log channel = %q with %d messages, want %q with the test message", got, len(admins.messages), admins.ID)
		}
	})
}

func TestSetupDoesNotOverwriteTheLogChannel(t *testing.T) {
	b, server := newServerBot(t)
	server.onCreate = func(name string) {
		if name != proofsName {
			return
		}
		if err := b.guildService.UpdateLogChannel(t.Context(), "g1", "logs"); err != nil {
			t.Errorf("UpdateLogChannel: %v", err)
		}
	}
	b.mustInitialize(t)
	if got := b.guild(t).LogChannelID; got != "logs" {
		t.Errorf("log channel = %q, want the one that was chosen during the setup", got)
	}
}

// addProof posts a proof in the proofs channel, with the look of the version
// before, and returns the submission.
func (b *devBot) addProof(t *testing.T, created time.Time) *database.PBSubmission {
	t.Helper()
	return b.addProofOf(t, "user", created)
}

func (b *devBot) addProofOf(t *testing.T, user string, created time.Time) *database.PBSubmission {
	t.Helper()
	d := b.discord
	d.mu.Lock()
	channel := d.channelNamed(proofsName)
	message := &fakeMessage{id: d.newID(), author: "bot", embeds: []*discordgo.MessageEmbed{{Title: "PB Submission Review"}}, reactions: 2}
	channel.messages = append(channel.messages, message)
	d.mu.Unlock()
	timeText, centis := "1:02.40", int64(6240)
	submission := &database.PBSubmission{GuildID: "g1", CategorySlug: "vorkath", DiscordUserID: user, DisplayName: "Zezima", LeaderboardDisplayName: "Zezima",
		TimeText: &timeText, TimeCentiseconds: &centis, ProofURL: "https://proofs.example/1.png", Status: database.PBSubmissionPending, CreatedAt: created, UpdatedAt: created}
	if err := b.store.CreatePBSubmission(t.Context(), submission); err != nil {
		t.Fatalf("CreatePBSubmission: %v", err)
	}
	if err := b.store.UpdatePBSubmissionProofMessageID(t.Context(), submission.ID, message.id, created); err != nil {
		t.Fatalf("UpdatePBSubmissionProofMessageID: %v", err)
	}
	submission.ProofMessageID = &message.id
	return submission
}

func TestApprovedAndRejectedProofs(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		approved, rejected := b.addProof(t, time.Now()), b.addProof(t, time.Now())
		channelID := b.guild(t).PBProofsChannelID
		b.review("g1", channelID, *rejected.ProofMessageID, "owner", pb.RejectEmoji)
		b.review("g1", channelID, *approved.ProofMessageID, "owner", pb.ApproveEmoji)
		time.Sleep(time.Minute)
		b.pbBoard.stop()
		messages := b.discord.messages(t, proofsName)
		if len(messages) != 1 {
			t.Fatalf("%d messages in the proofs channel, want only the approved proof", len(messages))
		}
		if got := messages[0]; got.waits() || got.content != "" || got.reactions != 0 || got.embeds[0].Description != "Zezima · 🥇 +3,000 points" || got.embeds[0].Image.URL != "https://proofs.example/1.png" {
			t.Errorf("approved proof = %+v, want its last card with the screenshot", got)
		}
	})
}

func TestWaitingProofsGiveOneReminderADay(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.skipRanksLine(t)
		b.mustInitialize(t)
		first := b.addProof(t, time.Now())
		time.Sleep(20 * time.Hour)
		second := b.addProof(t, time.Now())
		if got := b.discord.takeAdminLog(); len(got) != 0 {
			t.Errorf("admin log after 20 hours = %q, want nothing", got)
		}
		time.Sleep(52 * time.Hour) // 72 hours in all
		b.stop()
		b.start(t) // a restart does not repeat it
		time.Sleep(time.Hour)
		synctest.Wait()
		got := b.discord.takeAdminLog()
		if len(got) < 2 || len(got) > 3 {
			t.Fatalf("%d reminders in 73 hours, want one a day after the first: %q", len(got), got)
		}
		channelID := b.guild(t).PBProofsChannelID
		wantContains(t, "reminder", got[0], "📋 **2 proofs wait for an admin**\n"+
			"- [Vorkath](https://discord.com/channels/g1/"+channelID+"/"+*first.ProofMessageID+")\n- [Vorkath](https://discord.com/channels/g1/"+channelID+"/"+*second.ProofMessageID+")")

		for _, submission := range []*database.PBSubmission{first, second} {
			if err := b.store.RejectPBSubmission(t.Context(), submission.ID, "owner", time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(72 * time.Hour)
		synctest.Wait()
		if got := b.discord.takeAdminLog(); len(got) != 0 {
			t.Errorf("admin log without waiting proofs = %q", got)
		}
	})
}
