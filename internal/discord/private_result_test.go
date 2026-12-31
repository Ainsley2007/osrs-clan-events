package discord

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/pb"
)

// wantPrivate checks the private messages since the last call: per user ID the
// title and the text, with "\n---\n" between two of them.
func (b *devBot) wantPrivate(t *testing.T, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	for _, message := range b.privateMessages() {
		if message.content != "" || len(message.rows) != 0 || len(message.embeds) != 1 || message.embeds[0].Image != nil {
			t.Errorf("message to %s = %+v, want one card without a picture and buttons", message.to, message)
			continue
		}
		card := message.embeds[0]
		if color := map[bool]int{true: 0x57F287, false: 0xED4245}[strings.HasPrefix(card.Title, "✅")]; card.Color != color {
			t.Errorf("color of %q = %#x, want %#x", card.Title, card.Color, color)
		}
		text := card.Title + "\n" + card.Description
		if got[message.to] != "" {
			text = got[message.to] + "\n---\n" + text
		}
		got[message.to] = text
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("private messages (-want +got):\n%s", diff)
	}
}

func to(text string, users ...string) map[string]string {
	want := map[string]string{}
	for _, user := range users {
		want[user] = text
	}
	return want
}

func TestPrivateMessageAfterAnApprovedPB(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		approve := func(post string) {
			t.Helper()
			b.react(t, "owner", pb.ApproveEmoji, post)
		}
		approve(b.sendPB(t, ada, "tfa_duo", "01:50.00", bram))
		b.wantPrivate(t, to("✅ Your PB is approved\n**TFA Duo** · 01:50.00 · Ada, Bram\n🥇 1st place · +3,000 points each", ada, bram))
		approve(b.sendPB(t, ada, "vorkath", "01:00.00"))
		b.wantPrivate(t, to("✅ Your PB is approved\n**Vorkath** · 01:00.00 · Ada\n🥇 1st place · +3,000 points", ada))
		approve(b.sendPB(t, bram, "vorkath", "01:10.00"))
		b.wantPrivate(t, to("✅ Your PB is approved\n**Vorkath** · 01:10.00 · Bram\n🥈 2nd place · +2,000 points", bram))
		approve(b.sendPB(t, cleo, "vorkath", "01:20.00"))
		b.wantPrivate(t, to("✅ Your PB is approved\n**Vorkath** · 01:20.00 · Cleo\n🥉 3rd place · +1,000 points", cleo))
		approve(b.sendPB(t, dirk, "vorkath", "01:30.00", emma))
		b.wantPrivate(t, to("✅ Your PB is approved\n**Vorkath** · 01:30.00 · Dirk, Emma\n4th place · only the top 3 gets points", dirk, emma))

		approve(b.sendPB(t, bram, "vorkath", "00:59.00"))
		b.wantPrivate(t, to("✅ Your PB is approved\n**Vorkath** · 00:59.00 · Bram\n🥇 1st place · +1,000 points, because you got 2,000 for this PB already this quarter", bram))
		approve(b.sendPB(t, bram, "vorkath", "00:58.00"))
		b.wantPrivate(t, to("✅ Your PB is approved\n**Vorkath** · 00:58.00 · Bram\n🥇 1st place · no points, because you got 3,000 for this PB already this quarter", bram))
		// Not the same for everyone.
		approve(b.sendPB(t, nora, "vorkath", "00:57.00", cleo, bram))
		line := "✅ Your PB is approved\n**Vorkath** · 00:57.00 · Nora, Cleo, Bram\n🥇 1st place · "
		b.wantPrivate(t, map[string]string{
			nora: line + "+3,000 points for you",
			cleo: line + "+2,000 points for you, because you got 1,000 for this PB already this quarter",
			bram: line + "no points, because you got 3,000 for this PB already this quarter",
		})
	})
}

func TestPrivateMessageToATeamThatGotPointsBefore(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.react(t, "owner", pb.ApproveEmoji, b.sendPB(t, nora, "tfa_duo", "01:50.00"))
		b.react(t, "owner", pb.ApproveEmoji, b.sendPB(t, ada, "tfa_duo", "01:55.00", bram))
		b.privateMessages()
		b.react(t, "owner", pb.ApproveEmoji, b.sendPB(t, ada, "tfa_duo", "01:45.00", bram))
		b.wantPrivate(t, to("✅ Your PB is approved\n**TFA Duo** · 01:45.00 · Ada, Bram\n🥇 1st place · +1,000 points each, because you got 2,000 for this PB already this quarter", ada, bram))
		b.react(t, "owner", pb.ApproveEmoji, b.sendPB(t, ada, "tfa_duo", "01:40.00", bram))
		b.wantPrivate(t, to("✅ Your PB is approved\n**TFA Duo** · 01:40.00 · Ada, Bram\n🥇 1st place · no points, because you got 3,000 for this PB already this quarter", ada, bram))
	})
}

func TestPrivateMessageWithoutStoredTeammates(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		old := func(timeText string) string {
			t.Helper()
			post := b.sendPB(t, ada, "tfa_duo", timeText)
			b.exec(t, `UPDATE pb_submissions SET leaderboard_display_name = 'Ada, Bram' WHERE proof_message_id = ?`, post)
			return post
		}
		b.react(t, "owner", pb.ApproveEmoji, old("01:50.00"))
		b.wantPrivate(t, to("✅ Your PB is approved\n**TFA Duo** · 01:50.00 · Ada, Bram\n🥇 1st place · +3,000 points for you", ada))
		b.react(t, "owner", pb.ApproveEmoji, old("01:40.00"))
		b.wantPrivate(t, to("✅ Your PB is approved\n**TFA Duo** · 01:40.00 · Ada, Bram\n🥇 1st place · no points, because you got 3,000 for this PB already this quarter", ada))
	})
}

func TestPrivateMessageAboutASplit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.react(t, "owner", pb.ApproveEmoji, b.sendSplit(t, ada, "45m", "Masori body"))
		b.wantPrivate(t, to("✅ Your split is approved\n**Masori body** · 45M\n+1,000 points", ada))
		b.react(t, "owner", pb.ApproveEmoji, b.sendSplit(t, ada, "1.2b", ""))
		b.wantPrivate(t, to("✅ Your split is approved\n1.2B\n+5,000 points", ada))
		b.react(t, "owner", pb.ApproveEmoji, b.sendOldSplit(t, ada, 5_000_000))
		b.wantPrivate(t, to("✅ Your split is approved\n5M\nno points, because a split starts at 10M", ada))
		b.react(t, "owner", pb.RejectEmoji, b.sendSplit(t, ada, "45m", "Masori body"))
		b.wantPrivate(t, to("❌ Your split is not approved\n**Masori body** · 45M\nAsk an admin why", ada))
	})
}

func TestWhoGetsThePrivateMessage(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.react(t, "owner", pb.RejectEmoji, b.sendPB(t, ada, "tfa_duo", "01:50.00", bram))
		b.wantPrivate(t, to("❌ Your PB is not approved\n**TFA Duo** · 01:50.00 · Ada, Bram\nAsk an admin why", ada, bram))

		// An admin who approves their own, with a name that looks like formatting.
		b.discord.names["owner"] = "*Ol_af`"
		b.react(t, "owner", pb.ApproveEmoji, b.sendPB(t, "owner", "zulrah", "01:50.00"))
		b.wantPrivate(t, to("✅ Your PB is approved\n**Zulrah** · 01:50.00 · \\*Ol\\_af\\`\n🥇 1st place · +3,000 points", "owner"))

		one, two := b.sendPB(t, ada, "tfa_duo", "01:45.00", bram), b.sendSplit(t, ada, "45m", "")
		b.react(t, "owner", pb.ApproveEmoji, one)
		b.react(t, "owner", pb.RejectEmoji, two)
		b.wantPrivate(t, map[string]string{
			ada:  "✅ Your PB is approved\n**TFA Duo** · 01:45.00 · Ada, Bram\n🥇 1st place · +3,000 points each\n---\n❌ Your split is not approved\n45M\nAsk an admin why",
			bram: "✅ Your PB is approved\n**TFA Duo** · 01:45.00 · Ada, Bram\n🥇 1st place · +3,000 points each",
		})

		first, fourth := b.sendPB(t, ada, "tfa_trio", "01:45.00", bram, cleo), b.sendPB(t, dirk, "tfa_duo", "01:59.00", bram)
		rejected, both := b.sendPB(t, dirk, "tfa_trio", "01:49.00", bram), b.sendPB(t, bram, "tfa_4man", "01:49.00")
		b.discord.leave(bram)
		b.exec(t, `INSERT INTO pb_teammates (submission_id, position, discord_user_id, display_name) SELECT id, 9, 'bot', 'Bot' FROM pb_submissions WHERE proof_message_id = ?`, rejected)
		b.react(t, "owner", pb.ApproveEmoji, first)
		b.wantPrivate(t, to("✅ Your PB is approved\n**TFA Trio** · 01:45.00 · Ada, Bram, Cleo\n🥇 1st place · +3,000 points each", ada, cleo))
		b.react(t, "owner", pb.ApproveEmoji, fourth)
		b.wantPrivate(t, to("✅ Your PB is approved\n**TFA Duo** · 01:59.00 · Dirk, Bram\n🥈 2nd place · +2,000 points", dirk))
		b.react(t, "owner", pb.RejectEmoji, rejected)
		b.wantPrivate(t, to("❌ Your PB is not approved\n**TFA Trio** · 01:49.00 · Dirk, Bram\nAsk an admin why", dirk))
		b.approve(t, both, "✅ TFA 4-man · 01:49.00\nBram", "<@12>: nothing, not in the server")
		b.wantPrivate(t, map[string]string{})
	})
}

func TestNoPrivateMessage(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		approved, rejected, slower := b.sendPB(t, ada, "vorkath", "01:00.00"), b.sendSplit(t, ada, "45m", ""), b.sendPB(t, ada, "vorkath", "01:10.00")
		b.failLines(http.StatusInternalServerError, "", -1) // the posts keep looking like they wait
		b.react(t, "owner", pb.ApproveEmoji, approved)
		b.react(t, "owner", pb.RejectEmoji, rejected)
		if got := len(b.privateMessages()); got != 2 {
			t.Errorf("%d private messages while the log channel fails, want 2", got)
		}
		b.setIntercept(nil)
		b.react(t, "owner", pb.ApproveEmoji, slower) // does not count
		for _, post := range []string{approved, rejected, approved} {
			b.react(t, "owner", pb.ApproveEmoji, post)
			b.react(t, "owner", pb.RejectEmoji, post)
		}
		b.discord.setFail(func(_, _, name string) (int, string) {
			if strings.HasPrefix(name, "⏳ ") {
				return http.StatusForbidden, missingPermissions
			}
			return 0, ""
		})
		wantContains(t, "answer", b.split(ada, "45m", ""), somethingWrong)
		b.wantPrivate(t, map[string]string{})
	})
}

// logged returns what the program logs while run runs.
func logged(run func()) string {
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	run()
	return out.String()
}

func TestMemberWhoTakesNoPrivateMessages(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "tfa_trio", "01:50.00", bram, cleo)
		b.discord.leave(cleo)
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if isFor(r, "dm-"+ada) {
				return fakeReply(r, http.StatusForbidden, `{"message":"Cannot send messages to this user","code":50007}`, nil), nil
			}
			return nil, nil
		})
		out := logged(func() {
			b.approve(t, post, "✅ TFA Trio · 01:50.00\nAda, Bram, Cleo · 🥇 +3,000 points for Ada and Bram", "<@11>, <@12>: +3,000 points each\n<@13>: nothing, not in the server")
		})
		b.wantPrivate(t, to("✅ Your PB is approved\n**TFA Trio** · 01:50.00 · Ada, Bram, Cleo\n🥇 1st place · +3,000 points each", bram))
		lines := slices.DeleteFunc(strings.Split(out, "\n"), func(line string) bool { return !strings.Contains(line, "private message") })
		if len(lines) != 2 || !strings.Contains(out, "send 11 a private message about a proof: Cannot send messages to this user") {
			t.Errorf("lines in the program log = %q, want one about Ada and one about Cleo", lines)
		}
		b.wantTotals(t, map[string]int{ada: 3000, bram: 3000})
	})
}

func TestPrivateMessageIsTriedAgainAndComesOnce(t *testing.T) {
	for _, path := range []string{"/users/@me/channels", "/channels/dm-" + ada + "/messages"} {
		for _, arrives := range []bool{true, false} {
			runProofs(t, func(t *testing.T, b *devBot) {
				post := b.sendSplit(t, ada, "45m", "")
				b.loseAnswer(http.MethodPost, path, arrives)
				b.react(t, "owner", pb.ApproveEmoji, post)
				b.wantPrivate(t, to("✅ Your split is approved\n45M\n+1,000 points", ada))
			})
		}
	}
}

// Discord gives no answer about private messages, and then the bot stops.
func TestPrivateMessageThatHangsHoldsNothingUp(t *testing.T) {
	for _, path := range []string{"/users/@me/channels", "/channels/dm-"} {
		t.Run(path, func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				approved, rejected := b.sendPB(t, ada, "vorkath", "01:00.00", bram), b.sendSplit(t, ada, "45m", "")
				b.discord.takeAdminLog()
				b.setIntercept(func(r *http.Request) (*http.Response, error) {
					if !strings.Contains(r.URL.Path, path) {
						return nil, nil
					}
					<-r.Context().Done()
					return nil, r.Context().Err()
				})
				start, channelID := time.Now(), b.guild(t).PBProofsChannelID
				b.review("g1", channelID, approved, "owner", pb.ApproveEmoji)
				b.review("g1", channelID, rejected, "owner", pb.RejectEmoji)
				if took := time.Since(start); took > time.Second {
					t.Errorf("two reviews took %v", took)
				}
				b.wantLogLines(t, "✅ **PB approved: Vorkath** · 01:00.00\n<@11>, <@12>: +3,000 points each\nApproved by <@owner>", "❌ **Drop split rejected** · 45M\n<@11>\nRejected by <@owner>")
				b.wantApproved(t, approved, "✅ Vorkath · 01:00.00\nAda, Bram · 🥇 +3,000 points each")
				time.Sleep(3 * time.Second)

				start = time.Now()
				if err := b.Stop(); err != nil {
					t.Fatal(err)
				}
				if took := time.Since(start); took > time.Second {
					t.Errorf("the stop took %v", took)
				}
				b.setIntercept(nil)
				b.stop()
				b.start(t)
				letSchedulerRun()
				b.react(t, "owner", pb.ApproveEmoji, approved)
				b.wantPrivate(t, map[string]string{}) // not later either
				b.wantTotals(t, map[string]int{ada: 3000, bram: 3000})
			})
		})
	}
}

// One member hangs, and the others hear it soon.
func TestPrivateMessagesDoNotWaitForEachOther(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "tfa_trio", "01:50.00", bram, cleo)
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if isFor(r, "dm-"+ada) {
				return nil, errors.New("connection reset")
			}
			return nil, nil
		})
		b.review("g1", b.guild(t).PBProofsChannelID, post, "owner", pb.ApproveEmoji)
		time.Sleep(time.Second)
		if got := len(b.privateMessages()); got != 2 {
			t.Errorf("%d messages after a second, want those to Bram and Cleo", got)
		}
		b.wg.Wait()
	})
}

func TestSecondDecisionHasItsOwnMessage(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		forgotten, again := b.sendPB(t, ada, "tfa_duo", "01:50.00"), b.sendPB(t, ada, "tfa_duo", "01:50.00", bram)
		b.react(t, "owner", pb.RejectEmoji, forgotten)
		b.react(t, "owner", pb.ApproveEmoji, again)
		b.wantPrivate(t, map[string]string{
			ada:  "❌ Your PB is not approved\n**TFA Duo** · 01:50.00 · Ada\nAsk an admin why\n---\n✅ Your PB is approved\n**TFA Duo** · 01:50.00 · Ada, Bram\n🥇 1st place · +3,000 points each",
			bram: "✅ Your PB is approved\n**TFA Duo** · 01:50.00 · Ada, Bram\n🥇 1st place · +3,000 points each",
		})
	})
}

// A PB that was sent in before the update pays, whenever that was.
func TestPBFromLongBeforeTheUpdatePays(t *testing.T) {
	runProofsFrom(t, time.Time{}, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "vorkath", "01:00.00", bram)
		b.exec(t, `UPDATE pb_submissions SET created_at = ?`, clock.Now().AddDate(0, -3, 0))
		b.approve(t, post, "✅ Vorkath · 01:00.00\nAda, Bram · 🥇 +3,000 points each", "<@11>, <@12>: +3,000 points each")
		if got := b.quarterPoints(t, "2026-Q4", bram); got != 3000 {
			t.Errorf("points of Bram in the quarter of the approval = %d, want 3000", got)
		}
	})
}

func TestShareText(t *testing.T) {
	member := func(points, before int) database.MemberAward {
		return database.MemberAward{Points: points, PaidBefore: before}
	}
	for want, members := range map[string][]database.MemberAward{
		"":         {member(3000, 0)},
		" each":    {member(1000, 2000), member(1000, 2000)},
		" for you": {member(3000, 0), member(3000, 0), member(1000, 2000)},
	} {
		if got := shareText(members, false); got != want {
			t.Errorf("shareText(%v) = %q, want %q", members, got, want)
		}
	}
}
