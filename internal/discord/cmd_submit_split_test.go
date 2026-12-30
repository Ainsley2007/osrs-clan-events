package discord

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"
	"osrs-events/internal/proofstorage"
)

// memoryStorage remembers which screenshots are stored.
type memoryStorage struct{ stored map[string]bool }

func (s *memoryStorage) PersistFromURL(_ context.Context, name, _ string) (string, error) {
	s.stored[name] = true
	return screenshot, nil
}

func (s *memoryStorage) Delete(_ context.Context, name string) error {
	delete(s.stored, name)
	return nil
}

func (s *memoryStorage) Owns(string) bool { return true }

func (b *devBot) useStorage(t *testing.T, storage proofstorage.Store) {
	t.Helper()
	b.stop()
	b.proofStore = storage
	b.start(t)
	b.startOfMinute(t)
}

// split runs /submit-split and returns the answer.
func (b *devBot) split(user, value, drop string) string {
	options := []*discordgo.ApplicationCommandInteractionDataOption{textOption("value", value), screenshotOption()}
	if drop != "" {
		options = append(options, textOption("drop", drop))
	}
	return b.command(user, "submit-split", options...)
}

// sendSplit sends in a split that is accepted, and returns the ID of the post.
func (b *devBot) sendSplit(t *testing.T, user, value, drop string) string {
	t.Helper()
	wantContains(t, "/submit-split answer", b.split(user, value, drop), "⏳ Your split waits for an admin\n")
	return b.lastProof(t)
}

func (b *devBot) wantNothingSentIn(t *testing.T) {
	t.Helper()
	if posts := b.discord.messages(t, proofsName); len(posts) != 0 {
		t.Errorf("#pb-and-split-proofs = %+v, want nothing", posts)
	}
	if waiting, err := b.store.PendingSplits(t.Context(), "g1"); err != nil || len(waiting) != 0 {
		t.Errorf("PendingSplits() = %v, %v, want none", waiting, err)
	}
}

func TestSubmitSplitFields(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		var got []string
		for _, option := range b.submitSplitCommand().Definition.Options {
			got = append(got, fmt.Sprintf("%s, required %t: %s", option.Name, option.Required, option.Description))
		}
		want := []string{
			"value, required true: The total value of the drop, like 45m or 1.2b",
			"attachment, required true: Screenshot that shows the drop and the split",
			"drop, required false: What the drop was, like Twisted bow",
		}
		if !slices.Equal(got, want) {
			t.Errorf("fields = %q, want %q", got, want)
		}
	})
}

func TestSubmitSplit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		answer := b.split(ada, "45m", "**Twisted bow** <@12>")
		if want := "⏳ Your split waits for an admin\n**Twisted bow 12** · 45M (45,000,000 gp) · +1,000 points"; answer != want {
			t.Errorf("answer = %q, want %q", answer, want)
		}
		posts := b.discord.messages(t, proofsName)
		if len(posts) != 1 || len(posts[0].embeds) != 1 || posts[0].content != "" || posts[0].reactions != 2 {
			t.Fatalf("#pb-and-split-proofs = %+v, want one post with two reactions", posts)
		}
		want := &discordgo.MessageEmbed{Type: "rich", Title: "⏳ Drop split: Twisted bow 12", Description: "Ada · 45M (45,000,000 gp)", Color: 0xF97316,
			Image: &discordgo.MessageEmbedImage{URL: screenshot}, Footer: &discordgo.MessageEmbedFooter{Text: "Admins: ✅ approves, ❌ rejects"}}
		if diff := cmp.Diff(want, posts[0].embeds[0]); diff != "" {
			t.Errorf("post (-want +got):\n%s", diff)
		}
		b.discord.takeAdminLog()
		b.react(t, "owner", pb.ApproveEmoji, posts[0].id)
		b.wantLogLines(t, "✅ **Drop split approved: Twisted bow 12** · 45M\n<@11>: +1,000 points\nApproved by <@owner>")
		b.wantApproved(t, posts[0].id, "✅ Drop split: Twisted bow 12 · 45M\nAda · +1,000 points")
		b.wantTotals(t, map[string]int{ada: 1000, bram: 0, cleo: 0, dirk: 0, emma: 0, nora: 0})
	})
}

func TestSplitOfAMemberWhoLeft(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendSplit(t, ada, "45m", "")
		b.command(ada, "exit")
		b.approve(t, post, "✅ Drop split · 45M\nAda", "<@11>: nothing, not signed up")
		b.wantTotals(t, map[string]int{ada: 0})
	})
}

// An earlier version let the sender tag members, stored them after the sender
// and paid them too.
func TestSplitsThatWereSentInWithTags(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		db, err := sql.Open("sqlite", filepath.Join(filepath.Dir(b.clock), "dev.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		exec := func(query string, args ...any) {
			t.Helper()
			if _, err := db.Exec(query, args...); err != nil {
				t.Fatalf("%s: %v", query, err)
			}
		}
		sendTagged := func() (post string, id int64) {
			t.Helper()
			post = b.sendSplit(t, cleo, "1b", "")
			split, err := b.splitService.ByProofMessage(t.Context(), "g1", post)
			if err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO split_members (submission_id, position, discord_user_id, display_name) VALUES (?, 1, ?, 'Ada'), (?, 2, ?, 'Bram')`, split.ID, ada, split.ID, bram)
			return post, split.ID
		}
		approveAsBefore := func(id int64) {
			t.Helper()
			exec(`UPDATE drop_splits SET status = ?, reviewed_by_discord_id = 'owner' WHERE id = ?`, database.PBSubmissionAccepted, id)
			for _, user := range []string{ada, bram, cleo} {
				if err := b.store.SavePointPayout(t.Context(), &database.PointPayout{GuildID: "g1", DiscordUserID: user, Source: database.PointSourceSplit, Amount: 5000,
					Quarter: "2026-Q4", OnceKey: fmt.Sprint(id), PaidAt: clock.Now()}); err != nil {
					t.Fatal(err)
				}
			}
		}
		finished, finishedID := sendTagged()
		approveAsBefore(finishedID)
		const oldLine = "✅ **Drop split** · Cleo, Ada, Bram · 1B · +5,000 points each"
		b.discord.mu.Lock()
		message := b.discord.channelNamed(proofsName).messages[0]
		message.content, message.embeds, message.reactions = oldLine, nil, 0
		b.discord.mu.Unlock()
		brokenOff, brokenOffID := sendTagged()
		approveAsBefore(brokenOffID)
		waiting, _ := sendTagged()
		b.restart(t)
		b.startOfMinute(t)
		b.discord.takeAdminLog()

		b.react(t, "owner", pb.ApproveEmoji, finished)
		b.wantLogLines(t)
		if got := b.discord.messages(t, proofsName)[0].content; got != oldLine {
			t.Errorf("line of the finished split = %q, want it as it was", got)
		}
		b.react(t, "owner", pb.ApproveEmoji, brokenOff)
		b.wantLogLines(t, "✅ **Drop split approved** · 1B\n<@13>: +5,000 points\nApproved by <@owner>, earlier")
		b.wantTotals(t, map[string]int{ada: 10_000, bram: 10_000, cleo: 10_000})

		b.approve(t, waiting, "✅ Drop split · 1B\nCleo · +5,000 points", "<@13>: +5,000 points")
		for _, post := range []string{finished, brokenOff, waiting} {
			b.react(t, "owner", pb.ApproveEmoji, post)
		}
		b.wantTotals(t, map[string]int{ada: 10_000, bram: 10_000, cleo: 15_000})
	})
}

func TestSubmitSplitRefusals(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		for _, test := range []struct{ value, want string }{
			{"45", "❌ Not sent in: write the total value like `45m`, `1.2b` or `45,000,000`"},
			{"1200b", "like `45m`"},
			{"999,999", "a split starts at 1M"},
		} {
			wantContains(t, "answer to "+test.value, b.split(ada, test.value, ""), "❌ Not sent in: ", test.want)
		}
		if answer := b.split(nora, "45m", ""); answer != "You are not signed up yet. Join with `/add`." {
			t.Errorf("answer to someone who is not signed up = %q", answer)
		}
		b.wantNothingSentIn(t)
	})
}

func TestSubmitSplitWithAFileThatIsNotAPicture(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		file := func(name string) *discordgo.ApplicationCommandInteractionDataOption {
			return &discordgo.ApplicationCommandInteractionDataOption{Name: "attachment", Type: discordgo.ApplicationCommandOptionAttachment, Value: name}
		}
		if got := b.command(ada, "submit-split", textOption("value", "45m"), file("video")); got != "❌ Not sent in: that file is not a picture" {
			t.Errorf("answer to a video = %q", got)
		}
		b.wantNothingSentIn(t)
		wantContains(t, "answer to a picture", b.command(ada, "submit-split", textOption("value", "45m"), file("picture")), "⏳")
		pbWith := func(name string) string {
			return b.command(ada, "submit-pb", textOption("category", "vorkath"), file(name), textOption("time", "01:00.00"))
		}
		if got := pbWith("video"); got != "❌ Not sent in: that file is not a picture" {
			t.Errorf("answer to a PB with a video = %q", got)
		}
		wantContains(t, "answer to a PB with a picture", pbWith("picture"), "⏳")
	})
}

func TestSubmitSplitBeforeThePointsStart(t *testing.T) {
	runProofsFrom(t, time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC), func(t *testing.T, b *devBot) {
		wantContains(t, "answer", b.split(ada, "45m", ""), "❌ Not sent in: splits give points, and those start <t:1798934400:R>")
		b.wantNothingSentIn(t)
	})
	runProofsFrom(t, time.Time{}, func(t *testing.T, b *devBot) {
		wantContains(t, "answer without a date", b.split(ada, "45m", ""), "❌ Not sent in: splits give points, and those have not started yet")
		b.wantNothingSentIn(t)
	})
}

func TestSplitThatCannotBePosted(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.useStorage(t, &brokenStorage{broken: true})
		wantContains(t, "answer", b.split(ada, "45m", ""), "❌ Not sent in: the screenshot could not be saved. Try again")
		b.wantNothingSentIn(t)

		storage := &memoryStorage{map[string]bool{}}
		b.useStorage(t, storage)
		b.discord.setFail(func(method, path, name string) (int, string) {
			if name == "⏳ Drop split" {
				return http.StatusForbidden, missingPermissions
			}
			return 0, ""
		})
		wantContains(t, "answer", b.split(ada, "45m", ""), somethingWrong)
		b.discord.setFail(nil)
		b.wantNothingSentIn(t)
		if len(storage.stored) != 0 {
			t.Errorf("stored screenshots = %v, want none", storage.stored)
		}
	})
}

func TestReviewOfASplit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		storage := &memoryStorage{map[string]bool{}}
		b.useStorage(t, storage)
		b.discord.names["owner"] = "Olaf"
		b.member(t, "owner", 0)
		b.sendPB(t, ada, "vorkath", "01:00.00") // has number 1 too
		rejected := b.sendSplit(t, ada, "9,999,999", "")
		b.react(t, ada, pb.ApproveEmoji, rejected) // not an admin
		b.wantLogLines(t)
		b.react(t, "owner", pb.RejectEmoji, rejected)
		b.wantLogLines(t, "❌ **Drop split rejected** · 9.99M\n<@11>\nRejected by <@owner>")
		if got := slices.Collect(maps.Keys(storage.stored)); len(got) != 1 || got[0] != "1" {
			t.Errorf("stored screenshots = %q, want only that of the PB", got)
		}
		if posts := b.discord.messages(t, proofsName); len(posts) != 1 || posts[0].id == rejected {
			t.Errorf("#pb-and-split-proofs = %+v, want only the PB", posts)
		}

		own := b.sendSplit(t, "owner", "10m", "Dragon claws")
		b.react(t, "owner", pb.ApproveEmoji, own)
		b.wantLogLines(t, "✅ **Drop split approved: Dragon claws** · 10M\n<@owner>: +1,000 points\nApproved by <@owner>")
		b.react(t, "owner", pb.ApproveEmoji, own)
		b.react(t, "owner", pb.RejectEmoji, own)
		b.wantLogLines(t)
		b.wantApproved(t, own, "✅ Drop split: Dragon claws · 10M\nOlaf · +1,000 points")
		b.wantTotals(t, map[string]int{"owner": 1000, bram: 0, ada: 0})
	})
}

// The bot stopped after the decision and before the post changed.
func TestClickFinishesASplitReviewThatBrokeOff(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendSplit(t, ada, "250m", "")
		split, err := b.splitService.ByProofMessage(t.Context(), "g1", post)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.splitService.Approve(t.Context(), split, "owner"); err != nil {
			t.Fatal(err)
		}
		b.restart(t)
		b.react(t, "owner", pb.ApproveEmoji, post)
		b.wantApproved(t, post, "✅ Drop split · 250M\nAda · +3,500 points")
		b.wantTotals(t, map[string]int{ada: 3500, bram: 0})
	})
}

func TestSplitsAndPBsShareTheLimit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.approvePB(t, ada, "vorkath", "01:00.00", "✅ Vorkath · 01:00.00\nAda · 🥇 +3,000 points", "<@11>: +3,000 points")
		for range 4 {
			b.approve(t, b.sendSplit(t, ada, "1b", ""), "✅ Drop split · 1B\nAda · +5,000 points", "<@11>: +5,000 points")
		}
		b.approve(t, b.sendSplit(t, ada, "1b", ""), "✅ Drop split · 1B\nAda · +2,000 points", "<@11>: +2,000 points, limit of 25,000 a quarter")
		b.approve(t, b.sendSplit(t, ada, "1b", ""), "✅ Drop split · 1B\nAda", "<@11>: nothing, limit of 25,000 a quarter")
		b.approvePB(t, ada, "zulrah", "01:00.00", "✅ Zulrah · 01:00.00\nAda", "<@11>: nothing, limit of 25,000 a quarter")
		b.approve(t, b.sendSplit(t, cleo, "1b", ""), "✅ Drop split · 1B\nCleo · +5,000 points", "<@13>: +5,000 points")
		waiting := b.sendSplit(t, ada, "1b", "")
		b.jump("owner", "sunday")
		b.approve(t, waiting, "✅ Drop split · 1B\nAda · +5,000 points", "<@11>: +5,000 points")
	})
}

func TestReminderCountsSplits(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		split := b.sendSplit(t, ada, "45m", "Dragon claws")
		time.Sleep(time.Hour)
		proof := b.sendPB(t, ada, "vorkath", "01:00.00")
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		b.wantAdminLog(t, " 📋 **2 proofs wait for an admin**\n- [Drop split: Dragon claws]("+b.postLink(t, split)+")\n- [Vorkath]("+b.postLink(t, proof)+")\n")
	})
}

func TestWholeRoundWithPBAndSplit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.payFrom(t, database.PointSourceCorrection, ada, 5_000)
		b.startOfMinute(t)

		b.approvePB(t, ada, "vorkath", "00:52.20", "✅ Vorkath · 00:52.20\nAda, Bram · 🥇 +3,000 points each", "<@11>, <@12>: +3,000 points each", bram)
		b.approve(t, b.sendSplit(t, bram, "1.6b", "Twisted bow"), "✅ Drop split: Twisted bow · 1.6B\nBram · +5,000 points",
			"<@12>: +5,000 points")
		b.approve(t, b.sendSplit(t, ada, "1b", ""), "✅ Drop split · 1B\nAda · +5,000 points", "<@11>: +5,000 points")
		b.approve(t, b.sendSplit(t, cleo, "1b", ""), "✅ Drop split · 1B\nCleo · +5,000 points", "<@13>: +5,000 points")
		time.Sleep(10 * time.Second)
		synctest.Wait()
		b.wantTotals(t, map[string]int{ada: 13_000, bram: 8000, cleo: 5000})
		b.wantRankPosts(t, emeraldPost(ada, "Acc 11"))
		b.wantRoles(t, "11: Emerald", "12: Sapphire", "13: Sapphire")
		wantContains(t, "weekly post", b.card(t, "🏆").Description, "🥇 **<@11>** · 13,000 points\n🥈 **<@12>** · 8,000 points\n🥉 **<@13>** · 5,000 points", "or a drop split (`/submit-split`)")
		wantContains(t, "rules", b.discord.messages(t, "pb-leaderboard")[0].embeds[0].Description, "**Points:** 1st, 2nd or 3rd place gives 3,000 / 2,000 / 1,000 to everyone on the team who joined with `/add`.")

		b.jump("owner", "sunday")
		letSchedulerRun()
		if got := b.quarterPoints(t, "2026-Q4", cleo); got < 5000 {
			t.Errorf("points of Cleo in the finished quarter = %d, want at least 5000", got)
		}
	})
}
