package discord

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/pb"
)

func (b *devBot) setIntercept(intercept func(r *http.Request) (*http.Response, error)) {
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	b.discord.intercept = intercept
}

func isFor(r *http.Request, channelID string) bool {
	return strings.Contains(r.URL.Path, "/channels/"+channelID+"/")
}

// hang makes Discord give no answer about a channel.
func (b *devBot) hang(channelID string) {
	b.setIntercept(func(r *http.Request) (*http.Response, error) {
		if !isFor(r, channelID) {
			return nil, nil
		}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
}

// failLines makes the log channel answer with a status until a number of
// requests failed.
func (b *devBot) failLines(status int, body string, times int) {
	b.setIntercept(func(r *http.Request) (*http.Response, error) {
		if times == 0 || !isFor(r, "logs") {
			return nil, nil
		}
		times--
		return fakeReply(r, status, body, nil), nil
	})
}

// limitRequests allows 5 messages and 5 edits per channel in 5 seconds.
func (b *devBot) limitRequests() {
	var mu sync.Mutex
	sent := map[string][]time.Time{}
	b.setIntercept(func(r *http.Request) (*http.Response, error) {
		channel, _, isMessage := strings.Cut(r.URL.Path, "/messages")
		if !isMessage || r.Method != http.MethodPost && r.Method != http.MethodPatch {
			return nil, nil
		}
		mu.Lock()
		defer mu.Unlock()
		key := r.Method + channel
		recent := slices.DeleteFunc(sent[key], func(at time.Time) bool { return time.Since(at) >= 5*time.Second })
		if len(recent) >= 5 {
			return fakeReply(r, http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":4,"global":false}`, nil), nil
		}
		sent[key] = append(recent, time.Now())
		return nil, nil
	})
}

// clickAll clicks on all posts at the same moment.
func (b *devBot) clickAll(t *testing.T, emoji string, posts ...string) {
	t.Helper()
	channelID := b.guild(t).PBProofsChannelID
	for _, post := range posts {
		b.wg.Go(func() { b.review("g1", channelID, post, "owner", emoji) })
	}
}

// waits reports whether a post looks like an admin still has to decide.
func (m fakeMessage) waits() bool {
	return len(m.embeds) > 0 && !strings.HasPrefix(m.embeds[0].Title, "✅")
}

// waitingPosts returns the posts in #pb-and-split-proofs that look like they wait.
func (b *devBot) waitingPosts(t *testing.T) []string {
	t.Helper()
	var waiting []string
	for _, message := range b.discord.messages(t, proofsName) {
		if message.waits() {
			waiting = append(waiting, message.id)
		}
	}
	return waiting
}

func TestStopWhileDiscordGivesNoAnswer(t *testing.T) {
	for _, channel := range []string{"logs", proofsName} {
		t.Run(channel, func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				var approve, reject []string
				for i := range 24 {
					user := fmt.Sprint(200 + i)
					b.member(t, user, 0)
					post := ""
					if i%2 == 0 {
						post = *b.addProofOf(t, user, time.Now()).ProofMessageID
					} else {
						post = b.sendSplit(t, user, "200m", "")
					}
					if i < 12 {
						approve = append(approve, post)
					} else {
						reject = append(reject, post)
					}
				}
				b.discord.takeAdminLog()
				wantPaid := func() {
					t.Helper()
					total := 0
					for i := range 24 {
						points, err := b.store.TotalPoints(t.Context(), "g1", fmt.Sprint(200+i))
						if want := []int{3000, 3500}[i%2]; err != nil || i < 12 && points != want || i >= 12 && points != 0 {
							t.Errorf("member %d has %d points, %v", i, points, err)
						}
						total += points
					}
					if total != 6*3000+6*3500 {
						t.Errorf("%d points in all", total)
					}
				}

				hung := channel
				if channel == proofsName {
					hung = b.guild(t).PBProofsChannelID
				}
				b.hang(hung)
				b.clickAll(t, pb.ApproveEmoji, approve...)
				b.clickAll(t, pb.RejectEmoji, reject...)
				time.Sleep(5 * time.Second)
				start := time.Now()
				if err := b.Stop(); err != nil {
					t.Fatal(err)
				}
				took := time.Since(start)
				t.Logf("the stop took %v", took)
				if took > time.Minute {
					t.Error("want at most a minute")
				}
				b.stop()
				wantPaid()
				if got := len(b.waitingPosts(t)); got != 24 {
					t.Errorf("%d posts look like they wait, want all 24", got)
				}

				b.setIntercept(nil)
				b.start(t)
				letSchedulerRun()
				lines := b.reviewLines()
				if channel == "logs" && len(lines) != 0 || channel != "logs" && len(lines) != 24 {
					t.Errorf("%d lines before the new clicks", len(lines))
				}
				for _, post := range slices.Concat(approve, reject) {
					b.react(t, "owner", pb.ApproveEmoji, post)
				}
				late := b.reviewLines()
				if len(late) != 24 || !strings.HasSuffix(late[0], ", earlier") {
					t.Errorf("%d lines after a click per post, want 24 that say they are late: %q", len(late), late)
				}
				wantPaid()
				if got := b.waitingPosts(t); len(got) != 0 {
					t.Errorf("posts %v still look like they wait", got)
				}
				if got := len(b.discord.messages(t, proofsName)); got != 12 {
					t.Errorf("%d posts left, want only the approved proofs", got)
				}
			})
		})
	}
}

// reviewLines takes the lines about reviews from the admin log.
func (b *devBot) reviewLines() []string {
	return slices.DeleteFunc(b.discord.takeAdminLog(), func(line string) bool {
		return !strings.Contains(line, "\nApproved by ") && !strings.Contains(line, "\nRejected by ")
	})
}

func TestLineIsTriedAgain(t *testing.T) {
	for name, trouble := range map[string]func(b *devBot){
		"one error":            func(b *devBot) { b.failLines(http.StatusInternalServerError, "", 1) },
		"errors for a while":   func(b *devBot) { b.failLines(http.StatusBadGateway, "", 5) },
		"the answer got lost":  func(b *devBot) { b.loseAnswer(http.MethodPost, "/channels/logs/messages", true) },
		"the request got lost": func(b *devBot) { b.loseAnswer(http.MethodPost, "/channels/logs/messages", false) },
	} {
		t.Run(name, func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				approved, rejected := b.sendPB(t, ada, "vorkath", "01:00.00"), b.sendSplit(t, ada, "1b", "")
				trouble(b)
				b.react(t, "owner", pb.ApproveEmoji, approved)
				b.wantLogLines(t, "✅ **PB approved: Vorkath** · 01:00.00\n<@11>: +3,000 points\nApproved by <@owner>")
				trouble(b)
				b.react(t, "owner", pb.RejectEmoji, rejected)
				b.wantLogLines(t, "❌ **Drop split rejected** · 1B\n<@11>\nRejected by <@owner>")
				if posts := b.discord.messages(t, proofsName); len(posts) != 1 || posts[0].waits() {
					t.Errorf("#pb-and-split-proofs = %+v, want one finished post", posts)
				}
			})
		})
	}
}

func TestLogChannelThatRefusesHoldsNothingUp(t *testing.T) {
	for name, trouble := range map[string]func(t *testing.T, b *devBot){
		"no rights": func(_ *testing.T, b *devBot) { b.failLines(http.StatusForbidden, missingPermissions, -1) },
		"gone":      func(_ *testing.T, b *devBot) { b.failLines(http.StatusNotFound, unknownChannel, -1) },
		"not set": func(t *testing.T, b *devBot) {
			if err := b.store.SetLogChannel(t.Context(), "g1", ""); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			runProofs(t, func(t *testing.T, b *devBot) {
				approved, rejected := b.sendSplit(t, ada, "1b", ""), b.sendPB(t, ada, "vorkath", "01:00.00")
				trouble(t, b)
				start := time.Now()
				b.react(t, "owner", pb.ApproveEmoji, approved)
				b.react(t, "owner", pb.RejectEmoji, rejected)
				if took := time.Since(start); took > 5*time.Second {
					t.Errorf("two reviews took %v", took)
				}
				if posts := b.discord.messages(t, proofsName); len(posts) != 1 || posts[0].waits() {
					t.Errorf("#pb-and-split-proofs = %+v, want one finished post", posts)
				}
			})
		})
	}
}

// The line does not get through, and later the admin clicks again.
func TestPostStaysUntilTheLineIsThere(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.pay(t, ada, 11_000)
		b.startOfMinute(t)
		approved, rejected := b.sendPB(t, ada, "vorkath", "01:00.00", nora), b.sendSplit(t, ada, "1b", "Bow")
		b.failLines(http.StatusInternalServerError, "", -1)
		b.react(t, "owner", pb.ApproveEmoji, approved)
		b.react(t, "owner", pb.RejectEmoji, rejected)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		b.wantRoles(t, "11: Emerald") // goes on without the line
		for _, post := range b.discord.messages(t, proofsName) {
			if !post.waits() || post.reactions != 2 {
				t.Errorf("post = %+v, want it as it was", post)
			}
		}
		b.setIntercept(nil)
		letSchedulerRun()
		b.discord.takeAdminLog()
		b.react(t, "admin", pb.ApproveEmoji, approved) // not an admin
		b.react(t, "owner", pb.RejectEmoji, approved)
		b.react(t, "owner", pb.ApproveEmoji, rejected)
		b.wantLogLines(t,
			"✅ **PB approved: Vorkath** · 01:00.00\n<@11>, <@19>: +3,000 points each\nApproved by <@owner>, earlier",
			"❌ **Drop split rejected: Bow** · 1B\n<@11>\nRejected by <@owner>, earlier")
		if posts := b.discord.messages(t, proofsName); len(posts) != 1 || posts[0].waits() {
			t.Errorf("#pb-and-split-proofs = %+v, want one finished post", posts)
		}
		b.wantTotals(t, map[string]int{ada: 14_000, bram: 0})
	})
}

func TestClickAfterAStopRightAfterTheDecision(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		ctx := t.Context()
		approvedPB, rejectedPB, closedPB := b.sendPB(t, ada, "vorkath", "01:00.00"), b.sendPB(t, bram, "vorkath", "01:00.00"), b.addProofOf(t, cleo, time.Now())
		approvedSplit, rejectedSplit := b.sendSplit(t, ada, "1b", ""), b.sendSplit(t, ada, "1b", "")
		if _, err := b.pbService.HandleApproval(ctx, "g1", approvedPB, "boss"); err != nil {
			t.Fatal(err)
		}
		if _, err := b.pbService.HandleRejection(ctx, "g1", rejectedPB, "boss"); err != nil {
			t.Fatal(err)
		}
		if err := b.store.RejectPBSubmission(ctx, closedPB.ID, database.SystemReviewerID, time.Now()); err != nil {
			t.Fatal(err)
		}
		split := func(post string) *database.Split {
			split, err := b.splitService.ByProofMessage(ctx, "g1", post)
			if err != nil {
				t.Fatal(err)
			}
			return split
		}
		if _, err := b.splitService.Approve(ctx, split(approvedSplit), "boss"); err != nil {
			t.Fatal(err)
		}
		if err := b.splitService.Reject(ctx, split(rejectedSplit), "boss"); err != nil {
			t.Fatal(err)
		}
		b.restart(t)
		b.startOfMinute(t)
		for post, want := range map[string]string{
			approvedPB:               "✅ **PB approved: Vorkath** · 01:00.00\n<@11>: +3,000 points\nApproved by <@boss>, earlier",
			rejectedPB:               "❌ **PB rejected: Vorkath** · 01:00.00\n<@12>\nRejected by <@boss>, earlier",
			*closedPB.ProofMessageID: "❌ **PB rejected: Vorkath** · 1:02.40\n<@13>\nRejected by the bot, earlier",
			approvedSplit:            "✅ **Drop split approved** · 1B\n<@11>: +5,000 points\nApproved by <@boss>, earlier",
			rejectedSplit:            "❌ **Drop split rejected** · 1B\n<@11>\nRejected by <@boss>, earlier",
		} {
			b.clickAll(t, pb.ApproveEmoji, post)
			b.clickAll(t, pb.RejectEmoji, post)
			b.wg.Wait()
			b.wantLogLines(t, want)
		}
		if got := b.discord.messages(t, proofsName); len(got) != 2 || len(b.waitingPosts(t)) != 0 {
			t.Errorf("#pb-and-split-proofs = %+v, want two finished posts", got)
		}
		b.wantTotals(t, map[string]int{ada: 8000, bram: 0, cleo: 0})
	})
}

func TestTwoClicksAtTheSameMoment(t *testing.T) {
	for _, emojis := range [][2]string{{pb.RejectEmoji, pb.RejectEmoji}, {pb.ApproveEmoji, pb.RejectEmoji}, {pb.ApproveEmoji, pb.ApproveEmoji}} {
		runProofs(t, func(t *testing.T, b *devBot) {
			post := b.sendPB(t, ada, "vorkath", "01:00.00")
			b.clickAll(t, emojis[0], post)
			b.clickAll(t, emojis[1], post)
			b.wg.Wait()
			lines := b.reviewLines()
			points, err := b.store.TotalPoints(t.Context(), "g1", ada)
			if err != nil || len(lines) != 1 || strings.Contains(lines[0], "earlier") || strings.Contains(lines[0], " approved: ") != (points == 3000) {
				t.Errorf("%v: lines %q and %d points, %v, want one decision", emojis, lines, points, err)
			}
		})
	}
}

// Discord allows 5 messages and 5 edits in 5 seconds.
func TestManyApprovalsAtTheSameMoment(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.mustInitialize(t)
		b.startOfMinute(t)
		var posts []string
		for i := range 30 {
			posts = append(posts, *b.addProofOf(t, fmt.Sprintf("m%d", i), time.Now()).ProofMessageID)
		}
		b.limitRequests()
		b.clickAll(t, pb.ApproveEmoji, posts...)
		b.wg.Wait()
		if got := b.reviewLines(); len(got) != 30 {
			t.Errorf("%d lines in the admin log, want 30", len(got))
		}
		if got := b.waitingPosts(t); len(got) != 0 {
			t.Errorf("%d posts still look like they wait", len(got))
		}
	})
}

func TestCommandsWriteTheirLineAfterTheirTime(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.command("owner", "start")
		b.startOfMinute(t)
		slowLog := func() {
			until := time.Now().Add(cmdTimeout + 5*time.Second)
			b.setIntercept(func(r *http.Request) (*http.Response, error) {
				if time.Now().Before(until) && isFor(r, "logs") {
					return nil, errors.New("connection reset")
				}
				return nil, nil
			})
		}
		slowLog()
		start := time.Now()
		b.beginJoin(t, ada, "Second")
		time.Sleep(5 * time.Second)
		synctest.Wait()
		b.discord.mu.Lock()
		if got := b.discord.replies[len(b.discord.replies)-1]; got != "Your accounts\n✅ `Acc 11`\n✅ `Second` · new" {
			t.Errorf("answer while the log channel is slow = %q", got)
		}
		b.discord.mu.Unlock()
		b.wg.Wait()
		if time.Since(start) < cmdTimeout {
			t.Fatal("the command did not use up its time")
		}
		b.wantLogLines(t, "➕ Added `Second`")
		slowLog()
		b.addPoints(ada, 40)
		b.wantLogLines(t, "➕ <@owner> gave <@11> 40 points")
		wantContains(t, "weekly post", b.card(t, "🏆").Description, "**<@11>** · 40 points")
	})
}

// A line that was never sent has no post that brings it back.
func TestStopStillSendsTheLineOfACommand(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.beginJoin(t, ada, "Second")
		if err := b.Stop(); err != nil {
			t.Fatal(err)
		}
		b.wantLogLines(t, "➕ Added `Second`")
	})
}

func TestClickOnAFinishedPost(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "vorkath", "01:00.00")
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/reactions") {
				return fakeReply(r, http.StatusInternalServerError, "", nil), nil
			}
			return nil, nil
		})
		b.react(t, "owner", pb.ApproveEmoji, post)
		b.setIntercept(nil)
		b.discord.takeAdminLog()
		finished := func() fakeMessage { return b.discord.messages(t, proofsName)[0] }
		if got := finished(); got.waits() || got.reactions != 2 {
			t.Fatalf("post = %+v, want a finished post that still has the reactions of the bot", got)
		}
		b.react(t, "owner", pb.ApproveEmoji, post)
		if got := finished(); got.reactions != 0 {
			t.Errorf("%d reactions of the bot after the next click, want none", got.reactions)
		}

		b.discord.mu.Lock()
		b.discord.channelNamed(proofsName).messages[0].party = true
		b.discord.mu.Unlock()
		b.react(t, "owner", pb.ApproveEmoji, post)
		if !finished().party {
			t.Error("the click took the 🎉 of a member away")
		}
		b.wantLogLines(t)
	})
}

// hangMember makes Discord give no answer about one member.
func (b *devBot) hangMember(userID string) {
	b.setIntercept(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Path, "/members/"+userID) {
			return nil, nil
		}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
}

// What is stored counts, also for the members after the one that hangs.
func TestApprovalWhileDiscordHangsOnAMember(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		team, split := b.sendPB(t, ada, "vorkath", "01:00.00", bram), b.sendSplit(t, ada, "45m", "")
		b.hangMember(ada)
		b.approve(t, team, "✅ Vorkath · 01:00.00\nAda, Bram · 🥇 +3,000 points each", "<@11>, <@12>: +3,000 points each")
		b.approve(t, split, "✅ Drop split · 45M\nAda · +1,000 points", "<@11>: +1,000 points")
		b.wantTotals(t, map[string]int{ada: 4000, bram: 3000})
	})
}

// Everyone on the team hangs, and the approval still has time left.
func TestLargeTeamSharesOneLimit(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "vorkath", "01:00.00", bram, cleo, dirk, emma)
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if !strings.Contains(r.URL.Path, "/members/") {
				return nil, nil
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		b.approve(t, post, "✅ Vorkath · 01:00.00\nAda, Bram, Cleo, Dirk, Emma · 🥇 +3,000 points each",
			"<@11>, <@12>, <@13>, <@14>, <@15>: +3,000 points each")
	})
}

// Without an answer and without a row, the bot can't know who to pay.
func TestApprovalWaitsForSomebodyUnknown(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		post := b.sendPB(t, ada, "vorkath", "01:00.00", bram)
		b.exec(t, `DELETE FROM participants WHERE discord_user_id = ?`, bram)
		b.hangMember(bram)
		b.discord.takeAdminLog()
		b.react(t, "owner", pb.ApproveEmoji, post)
		if log := b.discord.takeAdminLog(); len(log) != 1 || !strings.Contains(log[0], "Not approved") {
			t.Errorf("admin log = %q, want that it did not count", log)
		}
		b.wantTotals(t, map[string]int{ada: 0, bram: 0})
		b.setIntercept(nil)
		b.approve(t, post, "✅ Vorkath · 01:00.00\nAda, Bram · 🥇 +3,000 points each", "<@11>, <@12>: +3,000 points each")
	})
}

// Four slow answers take longer than the database gets, which must not matter.
func TestSubmitPBWhileDiscordIsSlow(t *testing.T) {
	runProofs(t, func(t *testing.T, b *devBot) {
		b.setIntercept(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/members/") {
				time.Sleep(8 * time.Second)
			}
			return nil, nil
		})
		b.sendPB(t, ada, "vorkath", "01:00.00", bram, cleo, dirk, emma)
	})
}
