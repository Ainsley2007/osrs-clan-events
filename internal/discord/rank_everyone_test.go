package discord

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/ranks"
)

const (
	switchIsOff = " ⚠️ The bot can't see who is in the server, so not everyone has a rank role, and someone who leaves stays on the lists. Turn on **Server Members Intent** in the [developer portal](https://discord.com/developers/applications), on the page **Bot**. The bot keeps trying."
	switchIsOn  = " ✅ The bot sees everyone in the server now."
)

// nextCheckOfEverybody waits until everybody in the server was compared again.
func nextCheckOfEverybody() {
	time.Sleep(11 * time.Minute)
	synctest.Wait()
}

// takeListed returns how often the bot asked for the list of members.
func (d *fakeDiscord) takeListed() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	listed := d.listed
	d.listed = 0
	return listed
}

// mixedServer has one of every kind: with points, someone who left, two
// without an account, a bot, and someone who did not accept the rules yet.
func (b *devBot) mixedServer(t *testing.T) {
	t.Helper()
	b.member(t, "rich", 40_000)
	b.member(t, "left", 13_000)
	b.discord.join("", "guest1", "guest2")
	b.discord.join("bot", "robot")
	b.discord.join("pending", "reader")
	if err := b.store.SettleRanks(t.Context(), ranks.For); err != nil {
		t.Fatal(err)
	}
	b.discord.leave("left")
	b.discord.takeAdminLog()
}

// wantIn checks who takes part.
func (b *devBot) wantIn(t *testing.T, want ...string) {
	t.Helper()
	participants, err := b.store.ParticipantsByGuild(t.Context(), "g1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, participant := range participants {
		got = append(got, participant.DiscordUserID)
	}
	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("who takes part (-want +got):\n%s", diff)
	}
}

func TestEverybodyInTheServerHasARankRole(t *testing.T) {
	var out bytes.Buffer
	before := log.Writer()
	log.SetOutput(&out)
	defer log.SetOutput(before)
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.stop()
		b.mixedServer(t)
		b.start(t)
		letSchedulerRun()
		all := []string{"user: Sapphire", "rich: Ruby", "left:", "guest1: Sapphire", "guest2: Sapphire", "robot:", "reader:"}
		b.wantRoles(t, all...)
		b.wantAdminLog(t, ranksLine+"5 members got their rank.")
		if rank, err := b.store.MemberRank(t.Context(), "g1", "guest1"); err != nil || rank.Rank != 1 || rank.ToldRank != 1 {
			t.Errorf("MemberRank(guest1) = %+v, %v, want the first rank", rank, err)
		}
		b.wantIn(t, "user", "owner", "rich", "guest1", "guest2", "reader")
		if lines := out.String(); strings.Count(lines, "Gave a rank role to 5 people") != 1 || strings.Contains(lines, "guest") {
			t.Errorf("the bot's own log must have the number once, and no names:\n%s", lines)
		}
		b.discord.takeRoleChanges()

		b.restart(t)
		b.wantRoleChanges(t)
		b.wantAdminLog(t)

		// By hand: another role, a second one and none.
		b.discord.giveByHand("guest1", b.rankRole(t, 10))
		b.discord.giveByHand("guest2", b.rankRole(t, 1), b.rankRole(t, 5))
		b.discord.giveByHand("rich")
		b.discord.join("", "late", "reader") // the reader accepted the rules
		nextCheckOfEverybody()
		b.wantRoles(t, append(all[:6], "reader: Sapphire", "late: Sapphire")...)
		b.wantRoleChanges(t, "+Sapphire guest1", "-Myth guest1", "-Dragonstone guest2", "+Ruby rich", "+Sapphire late", "+Sapphire reader")
		b.wantAdminLog(t)

		b.discord.takeListed()
		time.Sleep(time.Hour)
		synctest.Wait()
		if n := b.discord.takeListed(); n < 5 || n > 7 {
			t.Errorf("the bot asked for the list %d times in an hour, want about every 10 minutes", n)
		}
		b.wantRoleChanges(t)
	})
}

// At the first start everybody needs a role, which takes a while.
func TestABigServerAtTheFirstStart(t *testing.T) {
	const people = 2_300
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.skipRanksLine(t)
		id := func(i int) string { return fmt.Sprint(99_999_999_999_998_000 + i) } // of 17 and 18 digits
		for i := range people {
			b.discord.join("", id(i))
		}
		letSchedulerRun()
		began := time.Now()
		b.addPoints("user", 13_000)
		if took := time.Since(began); took > 2*time.Second {
			t.Errorf("a command took %v", took)
		}
		time.Sleep(5 * time.Second)
		b.wantRoles(t, "user: Emerald")
		b.wantRankPosts(t, emeraldPost("user", "Zezima"))
		if b.discord.rolesOf(id(0)) != "" && b.discord.rolesOf(id(people-1)) != "" {
			t.Fatal("everybody has a role already, so this test shows nothing")
		}
		time.Sleep(40 * time.Minute)
		synctest.Wait()
		for i := range people {
			if got := b.discord.rolesOf(id(i)); got != "Sapphire" {
				t.Fatalf("roles of person %d = %q, want Sapphire", i, got)
			}
		}
		b.discord.takeRoleChanges()
		b.discord.takeListed()
		b.restart(t)
		b.wantRoleChanges(t)
		if n := b.discord.takeListed(); n != 3 {
			t.Errorf("%d requests for the list, want one for each 1,000 people", n)
		}
		b.wantRankPosts(t, emeraldPost("user", "Zezima"))
	})
}

func TestWithoutServerMembersIntent(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.discord.noList = true
		b.mixedServer(t)
		letSchedulerRun()
		b.wantRoles(t, "user: Sapphire", "rich: Ruby", "guest1:", "guest2:", "robot:", "reader:")
		b.wantAdminLog(t, switchIsOff, ranksLine+"2 members got their rank.")
		b.pay(t, "user", 13_000)
		letSchedulerRun()
		b.wantRoles(t, "user: Emerald")
		b.discord.takeAdminLog()

		b.discord.giveByHand("rich")
		b.restart(t)
		b.wantRoles(t, "rich: Ruby") // checked at every start, as before
		nextCheckOfEverybody()
		b.wantAdminLog(t)

		b.discord.mu.Lock()
		b.discord.noList = false
		b.discord.mu.Unlock()
		nextCheckOfEverybody()
		b.wantRoles(t, "user: Emerald", "rich: Ruby", "left:", "guest1: Sapphire", "guest2: Sapphire", "robot:", "reader:")
		b.wantAdminLog(t, switchIsOn)
		b.restart(t)
		nextCheckOfEverybody()
		b.wantAdminLog(t)
	})
}

func TestExistingRankRolesBecomeGroups(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		letSchedulerRun()
		b.stop()
		var changes []string
		for i, name := range rolesFromTheTop {
			b.rankRole(t, 10-i).Hoist = false // as the version before made them
			changes = append(changes, "group "+name)
		}
		b.discord.addRole("Goblin")
		order := b.discord.roleNames()
		b.discord.takeRoleChanges()

		b.start(t)
		letSchedulerRun()
		b.wantRoleChanges(t, changes...)
		if got := b.discord.roleNames(); strings.Join(got, " ") != strings.Join(order, " ") {
			t.Errorf("roles from the top = %q, want %q", got, order)
		}
		for _, role := range b.discord.roles {
			if role.Hoist != (role.Name != "Goblin") {
				t.Errorf("%s: shown separately = %v", role.Name, role.Hoist)
			}
		}
		b.restart(t)
		nextCheckOfEverybody()
		b.wantRoleChanges(t)
	})
}

// The second page of the list does not come.
func TestHalfAListTakesNoRoleAway(t *testing.T) {
	const people = 1_500
	for name, trouble := range map[string]func(r *http.Request) (*http.Response, error){
		"error": func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusBadGateway, "", nil), nil
		},
		"no answer": func(*http.Request) (*http.Response, error) { return nil, errors.New("connection reset") },
		"rate limit": func(r *http.Request) (*http.Response, error) {
			return fakeReply(r, http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":300,"global":false}`,
				map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset-After": "300"}), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.skipRanksLine(t)
				letSchedulerRun()
				id := func(i int) string { return fmt.Sprint(100_000_000_000_000_000 + i) }
				first := b.rankRole(t, 1)
				for i := range people {
					b.discord.join("", id(i))
					b.discord.giveByHand(id(i), first)
				}
				b.discord.giveByHand(id(people - 1)) // on the second page
				b.discord.takeRoleChanges()
				b.setIntercept(func(r *http.Request) (*http.Response, error) {
					if after := r.URL.Query().Get("after"); !strings.HasSuffix(r.URL.Path, "/members") || after == "0" {
						return nil, nil
					}
					return trouble(r)
				})
				nextCheckOfEverybody()
				b.wantRoleChanges(t)
				b.pay(t, "user", 13_000) // does not wait for the list
				letSchedulerRun()
				b.wantRoleChanges(t, "+Emerald user", "-Sapphire user")

				b.setIntercept(nil)
				time.Sleep(7 * time.Minute)
				synctest.Wait()
				b.wantRoleChanges(t, "+Sapphire "+id(people-1))
				if posts := b.discord.takeAdminLog(); len(posts) != 1 {
					t.Errorf("admin log = %q, want only the new rank", posts)
				}
			})
		})
	}
}
