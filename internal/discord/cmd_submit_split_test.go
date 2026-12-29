package discord

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"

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
func (b *devBot) split(user, value, with, drop string) string {
	options := []*discordgo.ApplicationCommandInteractionDataOption{textOption("value", value), screenshotOption(), textOption("with", with)}
	if drop != "" {
		options = append(options, textOption("drop", drop))
	}
	return b.command(user, "submit-split", options...)
}

// sendSplit sends in a split that is accepted, and returns the ID of the post.
func (b *devBot) sendSplit(t *testing.T, user, value, drop string, with ...string) string {
	t.Helper()
	wantContains(t, "/submit-split answer", b.split(user, value, tags(with...), drop), "✅ Your split waits for an admin.")
	return b.lastProof(t)
}

func (b *devBot) wantNothingSentIn(t *testing.T) {
	t.Helper()
	if posts := b.discord.messages(t, submissionsName); len(posts) != 0 {
		t.Errorf("#submissions = %+v, want nothing", posts)
	}
	if waiting, err := b.store.PendingSplits(t.Context(), "g1"); err != nil || len(waiting) != 0 {
		t.Errorf("PendingSplits() = %v, %v, want none", waiting, err)
	}
}

func TestSubmitSplit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		answer := b.split(ada, "1,6b", "<@12> and <@!19>", "**Twisted bow** @everyone")
		want := "✅ Your split waits for an admin.\n**Drop split: Twisted bow everyone** · 1.6B (1,600,000,000 gp)\nShared by <@11>, <@12>, <@19>\n" +
			"After an admin approves: **+5,000 points each**\n⚠️ Not signed up: <@19>. They get points if they join with `/add` before an admin approves."
		if answer != want {
			t.Errorf("answer = %q, want %q", answer, want)
		}
		posts := b.discord.messages(t, submissionsName)
		if len(posts) != 1 || len(posts[0].embeds) != 1 || posts[0].content != "" || posts[0].reactions != 2 {
			t.Fatalf("#submissions = %+v, want one post with two reactions", posts)
		}
		if card := posts[0].embeds[0]; card.Title != "Drop Split Review" || card.Image == nil || card.Image.URL != screenshot || card.Description !=
			"**Drop split: Twisted bow everyone**\n**Players:** Ada, Bram, Nora\n**Total value:** 1.6B (1,600,000,000 gp)\n**Points:** +5,000 points each\n\nReact with ✅ to accept or ❌ to reject." {
			t.Errorf("post = %+v", card)
		}

		// Nora joins in time, and Bram leaves.
		if err := b.store.EnsureParticipant(t.Context(), nora, "g1"); err != nil {
			t.Fatal(err)
		}
		b.command(bram, "exit")
		b.approve(t, posts[0].id, "✅ **Drop split: Twisted bow everyone** · Ada, Bram, Nora · 1.6B · +5,000 points for Ada and Nora",
			"+5,000 points for <@11> and <@19>, nothing for <@12> (not signed up)")
	})
}

func TestSubmitSplitRefusals(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.discord.bots["16"] = true
		b.discord.gone["17"] = true
		var ten []string
		for _, id := range "0123456789" {
			ten = append(ten, "2"+string(id))
		}
		for _, test := range []struct{ value, with, want string }{
			{"45", tags(bram), "❌ Not sent in: the bot does not understand that value. Write the total value like `45m`, `1.2b` or `45,000,000`"},
			{"1200b", tags(bram), "like `45m`"},
			{"999,999", tags(bram), "a split starts at 1M"},
			{"45m", tags(ada), "tag only the others"},
			{"45m", tags(bram, ada), "tag only the others"},
			{"45m", tags(bram, cleo, bram), "<@12> is tagged twice"},
			{"45m", tags("16"), "<@16> is a bot"},
			{"45m", tags(bram, "17"), "<@17> is not in this server"},
			{"45m", tags(ten...), "at most 9 members"},
			{"45m", "Bram", "tag the clan members"},
			{"45m", "<@&12>", "tag the clan members"},
		} {
			wantContains(t, "answer to "+test.value+" "+test.with, b.split(ada, test.value, test.with, ""), "❌ Not sent in: ", test.want)
		}
		if answer := b.split(nora, "45m", tags(ada), ""); answer != "You are not signed up yet. Join with `/add`." {
			t.Errorf("answer to someone who is not signed up = %q", answer)
		}
		b.discord.setFail(func(_, path, _ string) (int, string) {
			if strings.HasSuffix(path, "/members/12") {
				return http.StatusInternalServerError, ""
			}
			return 0, ""
		})
		wantContains(t, "answer while Discord is down", b.split(ada, "45m", tags(bram), ""), "could not look up <@12>")
		b.wantNothingSentIn(t)
		b.discord.setFail(nil)
		wantContains(t, "answer with nine tags", b.split(ada, "45m", tags(ten[:9]...), ""), "✅", "Shared by <@11>, <@20>")
	})
}

func TestSubmitSplitWithAFileThatIsNotAPicture(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		file := func(name string) *discordgo.ApplicationCommandInteractionDataOption {
			return &discordgo.ApplicationCommandInteractionDataOption{Name: "attachment", Type: discordgo.ApplicationCommandOptionAttachment, Value: name}
		}
		if got := b.command(ada, "submit-split", textOption("value", "45m"), file("video"), textOption("with", tags(bram))); got != "❌ Not sent in: that file is not a picture. Attach a screenshot of the drop and the split" {
			t.Errorf("answer to a video = %q", got)
		}
		b.wantNothingSentIn(t)
		wantContains(t, "answer to a picture", b.command(ada, "submit-split", textOption("value", "45m"), file("picture"), textOption("with", tags(bram))), "✅")
		wantContains(t, "/submit-pb with a video", b.command(ada, "submit-pb", textOption("category", "vorkath"), file("video"), textOption("time", "01:00.00")), "queued")
	})
}

func TestSubmitSplitBeforeThePointsStart(t *testing.T) {
	runProofsFrom(t, time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC), func(t *testing.T, b *devBot) {
		wantContains(t, "answer", b.split(ada, "45m", tags(bram), ""), "Splits pay points, and those have not started yet. Points start <t:")
		b.wantNothingSentIn(t)
	})
	runProofsFrom(t, time.Time{}, func(t *testing.T, b *devBot) {
		wantContains(t, "answer without a date", b.split(ada, "45m", tags(bram), ""), "Points start later.")
		b.wantNothingSentIn(t)
	})
}

func TestSplitThatCannotBePosted(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.useStorage(t, &brokenStorage{broken: true})
		wantContains(t, "answer", b.split(ada, "45m", tags(bram), ""), "your screenshot could not be saved")
		b.wantNothingSentIn(t)

		storage := &memoryStorage{map[string]bool{}}
		b.useStorage(t, storage)
		b.discord.setFail(func(method, path, name string) (int, string) {
			if name == "Drop Split Review" {
				return http.StatusForbidden, missingPermissions
			}
			return 0, ""
		})
		wantContains(t, "answer", b.split(ada, "45m", tags(bram), ""), "the bot could not post it for the admins: Missing Permissions")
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
		rejected := b.sendSplit(t, ada, "9,999,999", "", bram)
		b.react(t, ada, pb.ApproveEmoji, rejected) // not an admin
		b.wantLogLines(t)
		b.react(t, "owner", pb.RejectEmoji, rejected)
		b.wantLogLines(t, "❌ <@owner> rejected the **Drop split** · 9.99M of <@11>, <@12>.")
		if got := slices.Collect(maps.Keys(storage.stored)); len(got) != 1 || got[0] != "1" {
			t.Errorf("stored screenshots = %q, want only that of the PB", got)
		}
		if posts := b.discord.messages(t, submissionsName); len(posts) != 1 || posts[0].id == rejected {
			t.Errorf("#submissions = %+v, want only the PB", posts)
		}

		own := b.sendSplit(t, "owner", "10m", "Dragon claws", bram)
		b.react(t, "owner", pb.ApproveEmoji, own)
		b.wantLogLines(t, "✅ <@owner> approved the **Drop split: Dragon claws** · 10M of <@owner>, <@12>: +1,000 points for <@owner> and <@12>.")
		b.react(t, "owner", pb.ApproveEmoji, own)
		b.react(t, "owner", pb.RejectEmoji, own)
		b.wantLogLines(t)
		if got := b.discord.messages(t, submissionsName)[1].content; got != "✅ **Drop split: Dragon claws** · Olaf, Bram · 10M · +1,000 points each · [screenshot](<"+screenshot+">)" {
			t.Errorf("line = %q", got)
		}
		b.wantTotals(t, map[string]int{"owner": 1000, bram: 1000, ada: 0})
	})
}

// The bot stopped after the decision and before the post changed.
func TestClickFinishesASplitReviewThatBrokeOff(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendSplit(t, ada, "250m", "", bram, nora)
		split, err := b.splitService.ByProofMessage(t.Context(), "g1", post)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.splitService.Approve(t.Context(), split, "owner"); err != nil {
			t.Fatal(err)
		}
		b.restart(t)
		b.react(t, "owner", pb.ApproveEmoji, post)
		if got := b.discord.messages(t, submissionsName)[0].content; got != "✅ **Drop split** · Ada, Bram, Nora · 250M · +3,500 points for Ada and Bram · [screenshot](<"+screenshot+">)" {
			t.Errorf("line = %q", got)
		}
		b.wantTotals(t, map[string]int{ada: 3500, bram: 3500, nora: 0})
	})
}

func TestSplitsAndPBsShareTheLimit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		for range 5 {
			b.approve(t, b.sendSplit(t, ada, "1b", "", bram), "✅ **Drop split** · Ada, Bram · 1B · +5,000 points each", "+5,000 points for <@11> and <@12>")
		}
		b.approve(t, b.sendSplit(t, ada, "1b", "", cleo), "✅ **Drop split** · Ada, Cleo · 1B · +5,000 points for Cleo",
			"nothing for <@11> (limit of 25,000 a quarter), +5,000 points for <@13>")
		b.approvePB(t, bram, "vorkath", "01:00.00", "✅ **Vorkath** · Bram · 01:00.00", "nothing for <@12> (limit of 25,000 a quarter)")
		b.approvePB(t, cleo, "zulrah", "01:00.00", "✅ **Zulrah** · Cleo · 01:00.00 · 🥇 +3,000 points", "+3,000 points for <@13>")
		waiting := b.sendSplit(t, ada, "1b", "", bram)
		b.jump("owner", "sunday")
		b.approve(t, waiting, "✅ **Drop split** · Ada, Bram · 1B · +5,000 points each", "+5,000 points for <@11> and <@12>")
	})
}

func TestReminderCountsSplits(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		split := b.sendSplit(t, ada, "45m", "Dragon claws", bram)
		time.Sleep(time.Hour)
		proof := b.sendPB(t, ada, "vorkath", "01:00.00")
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		b.wantAdminLog(t, " 📋 **2 proofs wait for review**\n- [Drop split: Dragon claws]("+b.postLink(t, split)+")\n- [vorkath]("+b.postLink(t, proof)+")\n")
	})
}

func TestWholeRoundWithPBAndSplit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.payFrom(t, database.PointSourceCorrection, ada, 5_000)
		b.startOfMinute(t)

		b.approvePB(t, ada, "vorkath", "00:52.20", "✅ **Vorkath** · Ada, Bram · 00:52.20 · 🥇 +3,000 points each", "+3,000 points for <@11> and <@12>", bram)
		b.approve(t, b.sendSplit(t, bram, "1.6b", "Twisted bow", ada, cleo), "✅ **Drop split: Twisted bow** · Bram, Ada, Cleo · 1.6B · +5,000 points each",
			"+5,000 points for <@12>, <@11> and <@13>")
		time.Sleep(10 * time.Second)
		synctest.Wait()
		b.wantTotals(t, map[string]int{ada: 13_000, bram: 8000, cleo: 5000})
		b.wantRankPosts(t, emeraldPost(ada, "Acc 11"))
		b.wantRoles(t, "11: Emerald", "12: Sapphire", "13: Sapphire")
		wantContains(t, "weekly post", b.card(t, "🏆").Description, "🥇 **<@11>** · 13,000 points\n🥈 **<@12>** · 8,000 points\n🥉 **<@13>** · 5,000 points", "or a drop split with `/submit-split`")
		wantContains(t, "rules", b.discord.messages(t, "pb-leaderboard")[0].embeds[0].Description, "**8.** Once the points have started, a PB in the clan top 3 pays 3,000 / 2,000 / 1,000 points")

		b.jump("owner", "sunday")
		letSchedulerRun()
		if got := b.quarterPoints(t, "2026-Q4", cleo); got < 5000 {
			t.Errorf("points of Cleo in the finished quarter = %d, want at least 5000", got)
		}
	})
}
