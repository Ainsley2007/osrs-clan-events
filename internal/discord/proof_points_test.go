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

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"
)

// The members in the tests about points for proofs. All but Nora have an account.
const (
	ada  = "11"
	bram = "12"
	cleo = "13"
	dirk = "14"
	emma = "15"
	nora = "19"
)

// runProofs runs test on a bot whose points started on 27 December 2026.
func runProofs(t *testing.T, test func(t *testing.T, b *devBot)) {
	runProofsFrom(t, time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC), test)
}

func runProofsFrom(t *testing.T, pointsStart time.Time, test func(t *testing.T, b *devBot)) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.pointsStart = pointsStart
		for id, name := range map[string]string{ada: "Ada", bram: "Bram", cleo: "Cleo", dirk: "Dirk", emma: "Emma", nora: "Nora"} {
			b.discord.names[id] = name
			if id != nora {
				b.member(t, id, 0)
			}
		}
		b.start(t)
		b.mustInitialize(t)
		b.startOfMinute(t)
		test(t, b)
	})
}

func textOption(name, value string) *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: discordgo.ApplicationCommandOptionString, Value: value}
}

func screenshotOption() *discordgo.ApplicationCommandInteractionDataOption {
	return &discordgo.ApplicationCommandInteractionDataOption{Name: "attachment", Type: discordgo.ApplicationCommandOptionAttachment, Value: "shot"}
}

func tags(users ...string) string {
	var out string
	for _, user := range users {
		out += "<@" + user + "> "
	}
	return out
}

// lastProof returns the ID of the newest post in #pb-and-split-proofs.
func (b *devBot) lastProof(t *testing.T) string {
	t.Helper()
	posts := b.discord.messages(t, proofsName)
	return posts[len(posts)-1].id
}

// sendPB runs /submit-pb and returns the ID of the post.
func (b *devBot) sendPB(t *testing.T, user, category, timeText string, teammates ...string) string {
	t.Helper()
	options := []*discordgo.ApplicationCommandInteractionDataOption{textOption("category", category), screenshotOption(), textOption("time", timeText)}
	if len(teammates) > 0 {
		options = append(options, textOption("teammates", tags(teammates...)))
	}
	wantContains(t, "/submit-pb reply", b.command(user, "submit-pb", options...), "⏳ Your PB awaits admin approval\n")
	return b.lastProof(t)
}

// approve approves a proof and checks the card that stays, as its title and its
// text, and the lines about points in the admin log.
func (b *devBot) approve(t *testing.T, messageID, card, points string) {
	t.Helper()
	b.discord.takeAdminLog()
	b.react(t, "owner", pb.ApproveEmoji, messageID)
	// A rank-up post of the approval before this one can come in between.
	log := slices.DeleteFunc(b.discord.takeAdminLog(), func(line string) bool { return strings.HasPrefix(line, "⬆️") })
	title, _, _ := strings.Cut(strings.TrimPrefix(card, "✅ "), "\n")
	name, value, _ := strings.Cut(title, " · ")
	what := "PB approved: " + name
	if drop, ok := strings.CutPrefix(name, "Drop split"); ok {
		what = "Drop split approved" + drop
	}
	if got, want := strings.Join(log, "\n"), " ✅ **"+what+"** · "+value+"\n"+points+"\nApproved by <@owner>"; got != want {
		t.Errorf("admin log = %q, want %q", got, want)
	}
	b.wantApproved(t, messageID, card)
}

// wantApproved checks the finished post of a proof: a green card with the
// screenshot, and nothing else.
func (b *devBot) wantApproved(t *testing.T, messageID, card string) {
	t.Helper()
	posts := b.discord.messages(t, proofsName)
	i := slices.IndexFunc(posts, func(m fakeMessage) bool { return m.id == messageID })
	if i < 0 {
		t.Fatalf("the post of %q is gone", card)
	}
	title, text, _ := strings.Cut(card, "\n")
	want := []*discordgo.MessageEmbed{{Title: title, Description: text, Color: 0x57F287, Image: &discordgo.MessageEmbedImage{URL: screenshot}}}
	if diff := cmp.Diff(want, posts[i].embeds); diff != "" {
		t.Errorf("finished post (-want +got):\n%s", diff)
	}
	if posts[i].content != "" || posts[i].reactions != 0 {
		t.Errorf("finished post has the text %q and %d reactions, want none", posts[i].content, posts[i].reactions)
	}
}

func (b *devBot) approvePB(t *testing.T, user, category, timeText, card, points string, teammates ...string) {
	t.Helper()
	b.approve(t, b.sendPB(t, user, category, timeText, teammates...), card, points)
}

func (b *devBot) wantTotals(t *testing.T, want map[string]int) {
	t.Helper()
	for user, points := range want {
		if got, err := b.store.TotalPoints(t.Context(), "g1", user); err != nil || got != points {
			t.Errorf("points of %s = %d, %v, want %d", b.discord.names[user], got, err, points)
		}
	}
}

func TestPBPointsPerPlace(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.approvePB(t, ada, "vorkath", "01:00.00", "✅ Vorkath · 01:00.00\nAda · 🥇 +3,000 points", "<@11>: +3,000 points")
		b.approvePB(t, bram, "vorkath", "01:10.00", "✅ Vorkath · 01:10.00\nBram · 🥈 +2,000 points", "<@12>: +2,000 points")
		b.approvePB(t, cleo, "vorkath", "01:20.00", "✅ Vorkath · 01:20.00\nCleo · 🥉 +1,000 points", "<@13>: +1,000 points")
		b.approvePB(t, dirk, "vorkath", "01:30.00", "✅ Vorkath · 01:30.00\nDirk", "<@14>: no points, not in the top 3")
		b.approvePB(t, emma, "vorkath", "01:00.00", "✅ Vorkath · 01:00.00\nEmma · 🥇 +3,000 points", "<@15>: +3,000 points")
		// Whoever is pushed off the board keeps the points.
		b.approvePB(t, dirk, "vorkath", "00:52.20", "✅ Vorkath · 00:52.20\nDirk · 🥇 +3,000 points", "<@14>: +3,000 points")
		b.wantTotals(t, map[string]int{ada: 3000, bram: 2000, cleo: 1000, dirk: 3000, emma: 3000})
	})
}

func TestPBPointsForTheWholeTeam(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.approvePB(t, ada, "vorkath", "01:00.00", "✅ Vorkath · 01:00.00\nAda, Bram, Cleo, Dirk, Emma · 🥇 +3,000 points each",
			"<@11>, <@12>, <@13>, <@14>, <@15>: +3,000 points each", bram, cleo, dirk, emma)
		b.approvePB(t, ada, "zulrah", "01:00.00", "✅ Zulrah · 01:00.00\nAda, Nora · 🥇 +3,000 points each",
			"<@11>, <@19>: +3,000 points each", nora)
		b.approvePB(t, nora, "vorkath", "00:50.00", "✅ Vorkath · 00:50.00\nNora · 🥇 +3,000 points", "<@19>: +3,000 points")
		b.wantTotals(t, map[string]int{ada: 6000, bram: 3000, cleo: 3000, dirk: 3000, emma: 3000, nora: 6000})

		// What counts is who is in the server at the moment of the approval.
		post := b.sendPB(t, cleo, "zulrah", "00:40.00", emma, dirk)
		b.discord.leave(dirk)
		b.approve(t, post, "✅ Zulrah · 00:40.00\nCleo, Emma, Dirk · 🥇 +3,000 points for Cleo and Emma",
			"<@13>, <@15>: +3,000 points each\n<@14>: nothing, not in the server")
		post = b.sendPB(t, dirk, "zulrah", "00:30.00", cleo)
		b.approve(t, post, "✅ Zulrah · 00:30.00\nDirk, Cleo", "<@14>: nothing, not in the server\n<@13>: nothing, already got 3,000 for this category this quarter")
	})
}

func TestPBPointsOncePerCategoryPerQuarter(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.approvePB(t, bram, "vorkath", "01:00.00", "✅ Vorkath · 01:00.00\nBram · 🥇 +3,000 points", "<@12>: +3,000 points")
		b.approvePB(t, cleo, "vorkath", "01:10.00", "✅ Vorkath · 01:10.00\nCleo · 🥈 +2,000 points", "<@13>: +2,000 points")
		b.approvePB(t, ada, "vorkath", "01:20.00", "✅ Vorkath · 01:20.00\nAda · 🥉 +1,000 points", "<@11>: +1,000 points")
		b.approvePB(t, ada, "vorkath", "00:50.00", "✅ Vorkath · 00:50.00\nAda · 🥇 +2,000 points",
			"<@11>: +2,000 points, already got 1,000 for this category this quarter")
		b.approvePB(t, ada, "vorkath", "00:49.00", "✅ Vorkath · 00:49.00\nAda", "<@11>: nothing, already got 3,000 for this category this quarter")
		// Not everyone the same, and a teammate with a PB of their own.
		b.approvePB(t, dirk, "vorkath", "00:45.00", "✅ Vorkath · 00:45.00\nDirk, Cleo, Ada · 🥇 +3,000 points for Dirk, +1,000 for Cleo",
			"<@14>: +3,000 points\n<@13>: +1,000 points, already got 2,000 for this category this quarter\n<@11>: nothing, already got 3,000 for this category this quarter", cleo, ada)
		b.approvePB(t, ada, "zulrah", "00:49.00", "✅ Zulrah · 00:49.00\nAda · 🥇 +3,000 points", "<@11>: +3,000 points")

		b.jump("owner", "sunday") // the first minute of 2027-Q1
		b.approvePB(t, ada, "vorkath", "00:40.00", "✅ Vorkath · 00:40.00\nAda · 🥇 +3,000 points", "<@11>: +3,000 points")
		for quarter, want := range map[string]int{"2026-Q4": 6000, "2027-Q1": 3000} {
			if got := b.quarterPoints(t, quarter, ada); got != want {
				t.Errorf("points of Ada in %s = %d, want %d", quarter, got, want)
			}
		}
	})
}

func (b *devBot) quarterPoints(t *testing.T, quarter, user string) int {
	t.Helper()
	standings, err := b.store.QuarterScores(t.Context(), "g1", quarter)
	if err != nil {
		t.Fatalf("QuarterScores: %v", err)
	}
	for _, standing := range standings {
		if standing.DiscordUserID == user {
			return standing.Points
		}
	}
	return 0
}

func (b *devBot) payFrom(t *testing.T, source database.PointSource, user string, points int) {
	t.Helper()
	if err := b.store.SavePointPayout(t.Context(), &database.PointPayout{GuildID: "g1", DiscordUserID: user, Source: source, Amount: points,
		Quarter: "2026-Q4", OnceKey: "earlier", PaidAt: clock.Now()}); err != nil {
		t.Fatalf("SavePointPayout: %v", err)
	}
}

// The points of the boss and the skill start later, or never.
func TestProofsPayWithoutAStart(t *testing.T) {
	for name, start := range map[string]time.Time{"later": time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC), "not set": {}} {
		t.Run(name, func(t *testing.T) {
			runProofsFrom(t, start, func(t *testing.T, b *devBot) {
				b.command("owner", "start")
				b.startOfMinute(t)
				b.gain(t, "Acc 12", 100_000)
				b.approvePB(t, ada, "zulrah", "01:05.00", "✅ Zulrah · 01:05.00\nAda · 🥇 +3,000 points", "<@11>: +3,000 points")
				b.approvePB(t, ada, "vorkath", "01:00.00", "✅ Vorkath · 01:00.00\nAda, Cleo · 🥇 +3,000 points each", "<@11>, <@13>: +3,000 points each", cleo)
				b.approve(t, b.sendSplit(t, ada, "45m", ""), "✅ Drop split · 45M\nAda · +1,000 points", "<@11>: +1,000 points")
				time.Sleep(10 * time.Second)
				synctest.Wait()
				post := b.discord.weeklyPost(t)
				wantContains(t, "weekly post", post.content, "\nPoints for the boss and the skill start ")
				if len(post.embeds) != 2 {
					t.Errorf("%d cards, want the boss and the skill without the quarter", len(post.embeds))
				}

				b.jump("owner", "sunday")
				letSchedulerRun()
				b.wantTotals(t, map[string]int{ada: 7000, bram: 0, cleo: 3000}) // nothing for the boss and the skill of Bram
				if waiting, err := b.store.UnsettledQuarters(t.Context()); err != nil || len(waiting) != 0 {
					t.Errorf("UnsettledQuarters() = %v, %v, want none", waiting, err)
				}
				post = b.discord.weeklyPost(t)
				if strings.Contains(post.content, "🏆") || len(post.embeds) != 2 {
					t.Errorf("post after a quarter with only proofs = %+v, want no winners and no card of the quarter", post)
				}
			})
		})
	}
}

func TestPointsFromBeforeTheStartAreOnTheQuarterCard(t *testing.T) {
	runProofsFrom(t, time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC), func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.jump("owner", "sunday")
		letSchedulerRun()
		b.approvePB(t, ada, "zulrah", "01:05.00", "✅ Zulrah · 01:05.00\nAda · 🥇 +3,000 points", "<@11>: +3,000 points")
		b.jump("owner", "sunday")
		letSchedulerRun()
		wantContains(t, "card of the quarter", b.card(t, "🏆").Description, "🥇 **<@11>** · 3,000 points")
	})
}

// Before this version the bot only stored the names of the teammates.
func TestPBWithoutStoredTeammates(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		text, centis, now := "01:00.00", int64(6000), clock.Now()
		submission := &database.PBSubmission{GuildID: "g1", CategorySlug: "vorkath", DiscordUserID: ada, DisplayName: "Ada", LeaderboardDisplayName: "Ada, Bram",
			TimeText: &text, TimeCentiseconds: &centis, ProofURL: screenshot, Status: database.PBSubmissionPending, CreatedAt: now, UpdatedAt: now}
		if err := b.store.CreatePBSubmission(t.Context(), submission); err != nil {
			t.Fatal(err)
		}
		messageID, err := b.pbBoard.PostForReview(b.guild(t).PBProofsChannelID, submission, &database.PBCategory{DisplayName: "Vorkath"})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.store.UpdatePBSubmissionProofMessageID(t.Context(), submission.ID, messageID, now); err != nil {
			t.Fatal(err)
		}
		b.approve(t, messageID, "✅ Vorkath · 01:00.00\nAda, Bram · 🥇 +3,000 points for Ada",
			"<@11>: +3,000 points\nThe teammates get nothing: the bot did not store who they are")
		b.wantTotals(t, map[string]int{ada: 3000, bram: 0})
	})
}

func TestApprovalPaysOnce(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "vorkath", "01:00.00", bram)
		// Not through review, which makes clicks wait for each other.
		var wg sync.WaitGroup
		var mu sync.Mutex
		approved := 0
		for i := range 10 {
			wg.Go(func() {
				if _, err := b.pbService.HandleApproval(t.Context(), "g1", post, fmt.Sprintf("admin%d", i)); err == nil {
					mu.Lock()
					defer mu.Unlock()
					approved++
				}
			})
		}
		wg.Wait()
		if approved != 1 {
			t.Errorf("%d approvals went through, want 1", approved)
		}
		b.restart(t)
		b.react(t, "owner", pb.ApproveEmoji, post) // the post still looks like it waits
		b.react(t, "owner", pb.ApproveEmoji, post)
		b.wantApproved(t, post, "✅ Vorkath · 01:00.00\nAda, Bram · +3,000 points each")
		b.wantTotals(t, map[string]int{ada: 3000, bram: 3000})
	})
}

func TestApprovalPassesABorder(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.pay(t, ada, 11_000)
		b.pay(t, bram, 12_000)
		letSchedulerRun()
		b.discord.takeAdminLog()
		posts := len(b.discord.messages(t, "logs"))
		post := b.sendPB(t, ada, "vorkath", "01:00.00", bram, cleo)
		b.react(t, "owner", pb.ApproveEmoji, post)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		b.wantRankPosts(t, emeraldPost(ada, "Acc 11"), emeraldPost(bram, "Acc 12"))
		b.wantRoles(t, "11: Emerald", "12: Emerald", "13: Sapphire")
		if log := b.discord.messages(t, "logs")[posts:]; len(log) != 3 || !strings.Contains(log[0].embeds[0].Description, "PB approved") {
			t.Errorf("%d messages in the admin log, want the approval first and then two rank-up posts", len(log))
		}
	})
}

func TestWeeklyPostShowsNewPointsSoon(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		letSchedulerRun()
		var posts []string
		for i, user := range []string{ada, bram, cleo, dirk, emma} {
			posts = append(posts, b.sendPB(t, user, "vorkath", fmt.Sprintf("01:%d0.00", i)))
		}
		edits := 0
		b.discord.mu.Lock()
		events := b.discord.channelNamed(eventsName).ID
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/channels/"+events+"/messages/") {
				edits++
			}
			return nil, nil
		}
		b.discord.mu.Unlock()
		for _, post := range posts {
			b.react(t, "owner", pb.ApproveEmoji, post)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if edits != 1 {
			t.Errorf("%d updates of the weekly post for 5 approvals, want 1", edits)
		}
		wantContains(t, "board", b.card(t, "🏆").Description, "🥇 **<@11>** · 3,000 points", "🥈 **<@12>** · 2,000 points")
	})
}
