package discord

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/google/go-cmp/cmp"

	"osrs-events/internal/clock"
	"osrs-events/internal/database"
	"osrs-events/internal/ranks"
)

var rolesFromTheTop = []string{"Myth", "Legend", "Hero", "Zenyte", "Onyx", "Dragonstone", "Diamond", "Ruby", "Emerald", "Sapphire"}

const ranksLine = " 🏅 The ranks are on: "

// skipRanksLine lets the bot think that it told the admins about the ranks.
func (b *devBot) skipRanksLine(t *testing.T) {
	t.Helper()
	if err := b.store.SaveAdminProblem(t.Context(), "g1", announcedRanks, clock.Now()); err != nil {
		t.Fatalf("SaveAdminProblem: %v", err)
	}
}

// member signs up a member with one account and points.
func (b *devBot) member(t *testing.T, user string, points int) {
	t.Helper()
	b.discord.join("", user)
	if err := b.store.EnsureParticipant(t.Context(), user, "g1"); err != nil {
		t.Fatalf("EnsureParticipant: %v", err)
	}
	if err := b.store.SaveAccount(t.Context(), &database.Account{RSN: "Acc " + user, DiscordUserID: user, IsActive: true}); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}
	if points != 0 {
		b.pay(t, user, points)
	}
}

func (b *devBot) pay(t *testing.T, user string, points int) {
	t.Helper()
	if err := b.store.SavePointPayout(t.Context(), &database.PointPayout{GuildID: "g1", DiscordUserID: user, Source: database.PointSourceBOTWMinimum, Amount: points, Quarter: "2026-Q4", PaidAt: clock.Now()}); err != nil {
		t.Fatalf("SavePointPayout: %v", err)
	}
}

func (b *devBot) addPoints(user string, amount int) string {
	return b.command("owner", "addpoints",
		&discordgo.ApplicationCommandInteractionDataOption{Name: "user", Type: discordgo.ApplicationCommandOptionUser, Value: user},
		&discordgo.ApplicationCommandInteractionDataOption{Name: "amount", Type: discordgo.ApplicationCommandOptionInteger, Value: float64(amount)})
}

func (b *devBot) restart(t *testing.T) {
	t.Helper()
	b.stop()
	b.start(t)
	letSchedulerRun()
}

// wantRoles checks the roles of members, given as "user: Role Role".
func (b *devBot) wantRoles(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	for _, line := range want {
		user, _, _ := strings.Cut(line, ":")
		got = append(got, strings.TrimSpace(user+": "+b.discord.rolesOf(user)))
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("roles of the members (-want +got):\n%s", diff)
	}
}

func (b *devBot) wantAdminLog(t *testing.T, want ...string) {
	t.Helper()
	if diff := cmp.Diff(want, b.discord.takeAdminLog()); diff != "" {
		t.Errorf("admin log (-want +got):\n%s", diff)
	}
}

func (b *devBot) wantRoleChanges(t *testing.T, want ...string) {
	t.Helper()
	got := b.discord.takeRoleChanges()
	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("changes of roles (-want +got):\n%s", diff)
	}
}

func (b *devBot) rankRole(t *testing.T, number int) *discordgo.Role {
	t.Helper()
	saved, err := b.store.RankRoles(t.Context(), "g1")
	if err != nil || saved[number] == nil {
		t.Fatalf("RankRoles() = %v, %v, want a role for rank %d", saved, err, number)
	}
	return b.discord.role(saved[number].RoleID)
}

// giveByHand does what an admin can do in Discord.
func (d *fakeDiscord) giveByHand(user string, roles ...*discordgo.Role) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.members[user] = nil
	for _, role := range roles {
		d.members[user] = append(d.members[user], role.ID)
	}
}

func TestFirstStartWithRanks(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		goblin, adminRuby := b.discord.addRole("Goblin"), b.discord.addRole("Ruby")
		b.discord.giveByHand("rich", goblin, adminRuby)
		b.member(t, "rich", 2_000_000)
		b.member(t, "edge", 12_500)
		b.member(t, "under", 12_499)
		b.member(t, "away", 80_000)
		b.discord.gone["away"] = true
		b.players("owner", "add")
		b.discord.takeAdminLog()
		letSchedulerRun()

		b.wantRoles(t, "user: Sapphire", "rich: Goblin Myth Ruby", "edge: Emerald", "under: Sapphire")
		b.wantAdminLog(t, ranksLine+"4 members got their rank.")
		got := b.discord.roleNames()
		want := append([]string{"Ruby", "Goblin"}, rolesFromTheTop...)
		if !slices.Equal(got, want) && !slices.Equal(got, append([]string{"Goblin", "Ruby"}, rolesFromTheTop...)) {
			t.Errorf("roles from the top = %q, want %q", got, want)
		}
		for number := range ranks.All {
			if role := b.rankRole(t, number+1); role.Permissions != 0 || role.Color != ranks.Get(number+1).Color || !role.Hoist || role.Mentionable {
				t.Errorf("role = %+v, want no rights, the color of the list, listed separately and no pings", role)
			}
		}
		for _, change := range b.discord.takeRoleChanges() {
			if strings.Contains(change, "test:") || change == "order" || strings.HasPrefix(change, "color ") {
				t.Errorf("%q: the bot must not ask about test players, change the order or color a new role again", change)
			}
		}

		b.restart(t)
		b.wantRoleChanges(t)
		b.wantAdminLog(t)
	})
}

func TestRolesFollowThePoints(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		letSchedulerRun()
		b.discord.takeRoleChanges()
		b.discord.giveByHand("user", b.discord.addRole("Champion"), b.rankRole(t, 1))

		b.pay(t, "user", 40_000)
		letSchedulerRun()
		if diff := cmp.Diff([]string{"+Ruby user", "-Sapphire user"}, b.discord.takeRoleChanges()); diff != "" {
			t.Errorf("the new role must come first (-want +got):\n%s", diff)
		}
		b.addPoints("user", 35_000)
		letSchedulerRun()
		b.wantRoles(t, "user: Champion Diamond")
		b.addPoints("user", -50_000)
		letSchedulerRun()
		b.wantRoles(t, "user: Champion Emerald")

		b.command("user", "exit")
		letSchedulerRun()
		b.wantRoles(t, "user: Champion Emerald") // a rank never drops
		b.command("user", "add", &discordgo.ApplicationCommandInteractionDataOption{Name: "rsn", Type: discordgo.ApplicationCommandOptionString, Value: "Zezima"})
		letSchedulerRun()
		b.wantRoles(t, "user: Champion Emerald")
		if n := len(b.discord.takeRoleChanges()); n != 4 {
			t.Errorf("%d changes, want only those of the two corrections", n)
		}
	})
}

func TestRolesAreRepaired(t *testing.T) {
	for _, when := range []string{"start", "week change"} {
		t.Run(when, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.member(t, "robbed", 0)
				b.member(t, "gifted", 0)
				b.member(t, "back", 0)
				b.discord.gone["back"] = true
				b.command("owner", "start")
				letSchedulerRun()
				b.discord.giveByHand("robbed")
				b.discord.giveByHand("gifted", b.rankRole(t, 1), b.rankRole(t, 10))
				b.discord.gone["back"] = false
				b.discord.takeRoleChanges()

				if when == "start" {
					b.restart(t)
				} else {
					b.jump("owner", "sunday")
					letSchedulerRun()
				}
				b.wantRoles(t, "robbed: Sapphire", "gifted: Sapphire", "back: Sapphire", "user: Sapphire")
				b.wantRoleChanges(t, "+Sapphire robbed", "-Myth gifted", "+Sapphire back")
			})
		})
	}
}

func TestDeletedRoleComesBack(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.member(t, "e1", 12_500)
		b.member(t, "e2", 12_500)
		b.member(t, "r", 40_000)
		letSchedulerRun()
		b.discord.deleteRole(b.rankRole(t, 2).ID)
		b.discord.takeRoleChanges()

		b.pay(t, "user", 13_000) // needs the deleted role
		for range 3 {
			letSchedulerRun()
		}
		b.wantRoles(t, "e1: Emerald", "e2: Emerald", "r: Ruby", "user: Emerald")
		b.wantRoleChanges(t, "make a role", "name Emerald", "+Emerald e1", "+Emerald e2", "+Emerald user", "-Sapphire user")
		b.wantListColors(t)
	})
}

// loseAnswer lets the next request with a method and the end of a path get no
// answer. If arrives is set, it does reach Discord.
func (b *devBot) loseAnswer(method, pathEnd string, arrives bool) {
	b.discord.mu.Lock()
	defer b.discord.mu.Unlock()
	b.discord.intercept = func(r *http.Request) (*http.Response, error) {
		if r.Method != method || !strings.HasSuffix(r.URL.Path, pathEnd) {
			return nil, nil
		}
		b.discord.intercept = nil
		if arrives {
			if _, err := b.discord.RoundTrip(r); err != nil {
				return nil, err
			}
		}
		return nil, errors.New("connection reset")
	}
}

func TestLostAnswerDoesNotGiveASecondRole(t *testing.T) {
	for _, arrives := range []bool{true, false} {
		t.Run(fmt.Sprintf("arrives %v", arrives), func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.stop()
				mine := b.discord.addRole("Myth") // of an admin, just before
				b.start(t)
				b.loseAnswer(http.MethodPost, "/guilds/g1/roles", arrives)
				time.Sleep(time.Minute + time.Second)
				synctest.Wait()
				if made := len(b.discord.roleNames()); arrives && made != 2 || !arrives && made != 1 {
					t.Fatalf("%d roles, want the bot to be between two attempts", made)
				}
				late := b.discord.addRole("Myth") // of an admin, with the same settings as the one of the bot
				b.restart(t)
				var made int
				names := b.discord.roleNames()
				for _, name := range names {
					if name == "Myth" {
						made++
					}
				}
				if made != 3 || len(names) != 12 {
					t.Errorf("roles = %q, want two named Myth of admins and ten of the bot", names)
				}
				if id := b.rankRole(t, 10).ID; id == mine.ID || id == late.ID {
					t.Error("the bot took the role of an admin")
				}
				b.wantRoles(t, "user: Sapphire")
				b.wantListColors(t)
			})
		})
	}
}

// A new role has a name that only the bot knows until it is renamed.
func TestNewRolesGetTheirNameLater(t *testing.T) {
	for _, refused := range []bool{true, false} {
		t.Run(fmt.Sprintf("refused %v", refused), func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.skipRanksLine(t)
				b.discord.mu.Lock()
				b.discord.intercept = func(r *http.Request) (*http.Response, error) {
					switch {
					case r.Method != http.MethodPatch || !strings.Contains(r.URL.Path, "/roles/"):
						return nil, nil
					case refused:
						return fakeReply(r, http.StatusForbidden, missingPermissions, nil), nil
					}
					return nil, errors.New("connection reset")
				}
				b.discord.mu.Unlock()
				letSchedulerRun()
				first := b.rankRole(t, 1)
				if names := b.discord.roleNames(); len(names) != 10 || slices.Contains(names, "Sapphire") {
					t.Fatalf("roles = %q, want ten without their real name", names)
				}
				if refused { // the bot goes on
					b.wantRoles(t, "user: "+first.Name)
					if log := b.discord.takeAdminLog(); len(log) != 1 || !strings.Contains(log[0], "Manage Roles") ||
						!strings.Contains(log[0], "set the name of the role Sapphire: ") || strings.Contains(log[0], "Rank role ") {
						t.Errorf("admin log = %q, want one message about the rights with the names of the ranks", log)
					}
				}

				b.discord.mu.Lock()
				b.discord.intercept = nil
				b.discord.mu.Unlock()
				if refused {
					letSchedulerRun()
					b.wantAdminLog(t, " ✅ The bot can make and give the rank roles again.")
				} else {
					b.restart(t)
				}
				if got := b.discord.roleNames(); !slices.Equal(got, rolesFromTheTop) {
					t.Errorf("roles from the top = %q", got)
				}
				if got := b.rankRole(t, 1).ID; got != first.ID {
					t.Error("the bot made another role")
				}
				b.wantRoles(t, "user: Sapphire")
			})
		})
	}
}

// Every second or third change is cut off, and the bot restarts every time.
func TestCrashesHalfwayLeaveNothingDoubleOrLost(t *testing.T) {
	for _, every := range []int{2, 3} {
		for _, arrives := range []bool{true, false} {
			t.Run(fmt.Sprintf("every %d, arrives %v", every, arrives), func(t *testing.T) {
				runDevBot(t, func(t *testing.T, b *devBot) {
					b.member(t, "a", 13_000)
					b.member(t, "b", 40_000)
					requests := 0
					cutOff := func(r *http.Request) (*http.Response, error) {
						if r.Method == http.MethodGet || !strings.Contains(r.URL.Path, "/roles") {
							return nil, nil
						}
						if requests++; requests%every != 0 {
							return nil, nil
						}
						if arrives {
							body, _ := r.GetBody()
							copied := r.Clone(r.Context())
							copied.Body = body
							path := strings.TrimPrefix(r.URL.Path, "/api/v"+discordgo.APIVersion)
							data := make([]byte, r.ContentLength)
							_, _ = body.Read(data)
							b.discord.answer(copied, path, data)
						}
						return nil, errors.New("connection reset")
					}
					b.discord.intercept = cutOff
					for range 20 {
						b.restart(t)
					}
					b.pay(t, "a", 1_000_000)
					b.command("user", "exit")
					for range 10 {
						b.restart(t)
					}
					b.discord.intercept = nil
					b.restart(t)
					if got := b.discord.roleNames(); !slices.Equal(got, rolesFromTheTop) {
						t.Errorf("roles from the top = %q", got)
					}
					b.wantRoles(t, "a: Legend", "b: Ruby", "user: Sapphire")
					log := strings.Join(b.discord.takeAdminLog(), "\n")
					if n := strings.Count(log, ranksLine); n != 1 || strings.Contains(log, "⚠️") {
						t.Errorf("admin log = %s, want the line about the ranks once and no problems", log)
					}
				})
			})
		}
	}
}

// changeList changes the list of ranks for this test.
func changeList(t *testing.T, change func(list []ranks.Rank)) {
	t.Helper()
	old := slices.Clone(ranks.All)
	t.Cleanup(func() { copy(ranks.All, old) })
	change(ranks.All)
}

func TestChangesInTheListChangeTheRoles(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.discord.hasIcons = true
		b.member(t, "r", 40_000)
		letSchedulerRun()
		ruby, emerald := b.rankRole(t, 3), b.rankRole(t, 2)
		id := ruby.ID
		b.discord.mu.Lock()
		ruby.Color, ruby.Hoist, ruby.Position = 0xABCDEF, true, 50
		emerald.Name = "Name by an admin"
		b.discord.mu.Unlock()
		b.discord.takeRoleChanges()

		b.stop()
		changeList(t, func(list []ranks.Rank) {
			list[2].Name = "Red Ruby"
			list[3].Picture = list[0].Picture
			list[2].Points = 60_000 // more expensive
		})
		b.start(t)
		letSchedulerRun()
		b.wantRoleChanges(t, "name Red Ruby", "icon Diamond")
		if ruby := b.rankRole(t, 3); ruby.ID != id || ruby.Name != "Red Ruby" || ruby.Color != 0xABCDEF || !ruby.Hoist || ruby.Position != 50 {
			t.Errorf("role = %+v, want the same role with only a new name", ruby)
		}
		b.wantRoles(t, "r: Red Ruby")
		b.addPoints("r", -100) // not below a border, so the old rank stays
		letSchedulerRun()
		b.wantRoles(t, "r: Red Ruby")
		b.restart(t)
		b.wantRoleChanges(t)
	})
}

// An update changes the points of the ranks. The database is from before it.
func TestOtherPointsInTheListOnlyRaiseRanks(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.skipRanksLine(t)
		for user, points := range map[string]int{"a": 60_000, "b": 104_000, "c": 118_000, "d": 134_000, "e": 28_000, "f": 980_000, "g": 1_400_000} {
			b.member(t, user, points)
		}
		letSchedulerRun()
		b.wantRoles(t, "a: Ruby", "b: Diamond", "c: Diamond", "d: Dragonstone", "e: Emerald", "f: Legend", "g: Myth")
		b.wantRankPosts(t)
		b.discord.takeRoleChanges()

		b.stop()
		changeList(t, func(list []ranks.Rank) {
			for i, points := range []int{0, 10_000, 30_000, 60_000, 100_000, 200_000, 350_000, 600_000, 1_000_000, 2_000_000} {
				list[i].Points = points
			}
		})
		b.start(t)
		letSchedulerRun()
		posts := []string{
			"⬆️ New rank: Diamond\n<@a> was Ruby\nGive `Acc a` this rank in the game",
			"⬆️ New rank: Dragonstone\n<@b> was Diamond\nGive `Acc b` this rank in the game",
			"⬆️ New rank: Dragonstone\n<@c> was Diamond\nGive `Acc c` this rank in the game",
		}
		b.wantRankPosts(t, posts...)
		b.wantRoles(t, "a: Diamond", "b: Dragonstone", "c: Dragonstone", "d: Dragonstone", "e: Emerald", "f: Legend", "g: Myth")
		b.wantRoleChanges(t, "+Diamond a", "-Ruby a", "+Dragonstone b", "-Diamond b", "+Dragonstone c", "-Diamond c")

		b.restart(t)
		b.wantRankPosts(t, posts...)
		b.wantRoleChanges(t)
	})
}

// An update puts a new name first, so the names of the first seven ranks move by
// one place. The roles stay where they are.
func TestNamesThatMoveInTheListKeepTheRoles(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.discord.hasIcons = true
		b.skipRanksLine(t)
		for i, rank := range ranks.All {
			b.member(t, fmt.Sprintf("m%d", i+1), rank.Points)
		}
		letSchedulerRun()
		b.wantRoles(t, "m1: Sapphire", "m2: Emerald", "m7: Zenyte", "m8: Hero", "m10: Myth")
		ids := func() (roles []string, members map[string][]string) {
			for i := range ranks.All {
				roles = append(roles, b.rankRole(t, i+1).ID)
			}
			b.discord.mu.Lock()
			defer b.discord.mu.Unlock()
			members = map[string][]string{}
			for user, has := range b.discord.members {
				members[user] = slices.Clone(has)
			}
			return roles, members
		}
		oldRoles, oldMembers := ids()
		b.discord.takeRoleChanges()
		b.discord.takeAdminLog()

		b.stop()
		changeList(t, func(list []ranks.Rank) {
			old := slices.Clone(list)
			for i := 1; i < 7; i++ {
				list[i].Name, list[i].Picture, list[i].Color = old[i-1].Name, old[i-1].Picture, old[i-1].Color
			}
			list[0].Name, list[0].Picture, list[0].Color = "Goblin", old[6].Picture, 0xA3CE27
		})
		b.start(t)
		letSchedulerRun()
		var changes []string
		for i, name := range []string{"Goblin", "Sapphire", "Emerald", "Ruby", "Diamond", "Dragonstone", "Onyx", "Hero", "Legend", "Myth"} {
			if got := b.rankRole(t, i+1).Name; got != name {
				t.Errorf("role %d = %q, want %q", i+1, got, name)
			}
			if i < 7 {
				changes = append(changes, "name "+name, "color "+name, "icon "+name)
			}
		}
		b.wantRoleChanges(t, changes...)
		b.wantListColors(t)
		wantSame := func() {
			t.Helper()
			roles, members := ids()
			if diff := cmp.Diff(oldRoles, roles); diff != "" {
				t.Errorf("IDs of the ten roles (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(oldMembers, members); diff != "" {
				t.Errorf("roles of the members (-want +got):\n%s", diff)
			}
			b.wantAdminLog(t)
		}
		wantSame()

		b.restart(t)
		b.wantRoleChanges(t)
		wantSame()
	})
}

func (b *devBot) wantListColors(t *testing.T) {
	t.Helper()
	for i, rank := range ranks.All {
		if got := b.rankRole(t, i+1).Color; got != rank.Color {
			t.Errorf("color of %s = #%06X, want #%06X", rank.Name, got, rank.Color)
		}
	}
}

// withoutColors stops the bot and leaves the ten roles as the version before the
// colors made them. An admin changed the rest of one.
func (b *devBot) withoutColors(t *testing.T) {
	t.Helper()
	letSchedulerRun()
	b.stop()
	saved, err := b.store.RankRoles(t.Context(), "g1")
	if err != nil || len(saved) != 10 {
		t.Fatalf("RankRoles() = %v, %v, want ten", saved, err)
	}
	for number, role := range saved {
		b.discord.role(role.RoleID).Color = 0
		role.Color = 0
		if err := b.store.SaveRankRole(t.Context(), role); err != nil {
			t.Fatalf("SaveRankRole(%d): %v", number, err)
		}
	}
	role := b.rankRole(t, 3)
	role.Name, role.Hoist, role.Mentionable, role.Position, role.Permissions = "Name by an admin", true, true, 50, 2048
	b.discord.takeRoleChanges()
	b.discord.takeAdminLog()
}

func TestExistingRolesGetTheirColor(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.discord.addRole("Goblin")
		b.withoutColors(t)
		want := map[string]discordgo.Role{}
		for _, role := range b.discord.roles {
			want[role.ID] = *role
		}
		var changes []string
		for i, rank := range ranks.All {
			role := b.rankRole(t, i+1)
			changes = append(changes, "color "+role.Name)
			colored := *role
			colored.Color = rank.Color
			want[role.ID] = colored
		}

		b.start(t)
		letSchedulerRun()
		b.wantRoleChanges(t, changes...)
		got := map[string]discordgo.Role{}
		for _, role := range b.discord.roles {
			got[role.ID] = *role
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("only the colors of the ten roles may change (-want +got):\n%s", diff)
		}

		b.restart(t)
		b.wantRoleChanges(t)
		b.wantAdminLog(t)
	})
}

func TestAnotherColorInTheListChangesTheRole(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		letSchedulerRun()
		b.discord.mu.Lock()
		b.rankRole(t, 1).Color, b.rankRole(t, 2).Color = 0x111111, 0x222222 // by an admin
		b.discord.mu.Unlock()
		b.discord.takeRoleChanges()
		b.stop()
		changeList(t, func(list []ranks.Rank) { list[1].Color, list[2].Color = 0x333333, 0x444444 })
		b.start(t)
		letSchedulerRun()
		b.wantRoleChanges(t, "color Emerald", "color Ruby")
		for number, want := range map[int]int{1: 0x111111, 2: 0x333333, 3: 0x444444} {
			if got := b.rankRole(t, number).Color; got != want {
				t.Errorf("color of rank %d = #%06X, want #%06X", number, got, want)
			}
		}
	})
}

func TestARefusedColorDoesNotStopTheOthers(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.withoutColors(t)
		refused := b.rankRole(t, 5)
		b.discord.setFail(func(method, path, _ string) (int, string) {
			if method == http.MethodPatch && path == "/guilds/g1/roles/"+refused.ID {
				return http.StatusForbidden, missingPermissions
			}
			return 0, ""
		})
		b.start(t)
		for range 3 {
			letSchedulerRun()
		}
		b.restart(t)
		if n := len(b.discord.takeRoleChanges()); n != 9 || refused.Color != 0 {
			t.Errorf("%d colors set, want the nine others", n)
		}
		if log := b.discord.takeAdminLog(); len(log) != 1 || !strings.Contains(log[0], "set the color of the role Dragonstone: Missing Permissions") || !strings.Contains(log[0], "Manage Roles") {
			t.Errorf("admin log = %q, want one message about the rights", log)
		}

		b.discord.setFail(nil)
		letSchedulerRun()
		letSchedulerRun()
		b.wantAdminLog(t, " ✅ The bot can make and give the rank roles again.")
		b.wantListColors(t)
	})
}

func TestIconsNeedBoosts(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		letSchedulerRun()
		b.wantAdminLog(t, ranksLine+"1 member got their rank.")
		b.discord.mu.Lock()
		if len(b.discord.roleIcons) != 0 {
			t.Error("icons without the feature")
		}
		b.discord.hasIcons = true
		b.discord.mu.Unlock()
		b.discord.takeRoleChanges()
		b.restart(t)
		if icon := b.discord.roleIcons[b.rankRole(t, 3).ID]; len(b.discord.roleIcons) != 10 || !strings.HasPrefix(icon, "data:image/png;base64,iVBOR") {
			t.Errorf("%d icons, the one of Ruby is %.40q, want 10 PNG files", len(b.discord.roleIcons), icon)
		}
		b.wantAdminLog(t)
	})
}

func TestRefusedRolesAreReportedOnceAndWhenSolved(t *testing.T) {
	for _, tt := range []struct {
		name, method, path, body string
		want, solved             string
	}{
		{"no Manage Roles", http.MethodPost, "/guilds/g1/roles", missingPermissions, "Missing Permissions. In the server settings under Roles, give the bot **Manage Roles**, and put its own role above", "✅ The bot can make and give the rank roles again."},
		{"role of the bot too low", http.MethodPut, "/guilds/g1/members/", missingPermissions, "Missing Permissions. In the server settings under Roles", "✅ The bot can make and give the rank roles again."},
		{"250 roles", http.MethodPost, "/guilds/g1/roles", tooManyRoles, "Maximum number of server roles reached (250)", "✅ The rank roles are up to date again."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runDevBot(t, func(t *testing.T, b *devBot) {
				b.member(t, "r", 40_000)
				b.discord.setFail(func(method, path, _ string) (int, string) {
					if method == tt.method && strings.HasPrefix(path, tt.path) {
						return http.StatusForbidden, tt.body
					}
					return 0, ""
				})
				b.command("owner", "start")
				b.jump("owner", "sunday")
				b.discord.takeAdminLog()
				for range 5 {
					letSchedulerRun()
				}
				b.restart(t)
				b.wantWeek(t, 2, "2027-01-03 00:00:00", database.PickedByRandom) // the rest of the bot goes on
				got := slices.DeleteFunc(b.discord.takeAdminLog(), func(line string) bool { return strings.HasPrefix(line, "🔄") })
				if len(got) != 1 || !strings.Contains(got[0], tt.want) {
					t.Errorf("admin log = %q, want one message with %q", got, tt.want)
				}

				b.discord.setFail(nil)
				letSchedulerRun()
				letSchedulerRun()
				b.wantAdminLog(t, " "+tt.solved, ranksLine+"2 members got their rank.")
				b.wantRoles(t, "user: Sapphire", "r: Ruby")
			})
		})
	}
}

func TestRateLimitsAreWaitedFor(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		for i := range 12 {
			b.member(t, fmt.Sprintf("m%d", i), 13_000)
		}
		b.skipRanksLine(t)
		limited := map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset-After": "20"}
		requests := 0
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPut {
				return nil, nil
			}
			if requests++; requests%5 == 0 {
				return fakeReply(r, http.StatusTooManyRequests, `{"message":"You are being rate limited.","retry_after":20,"global":false}`, limited), nil
			}
			return nil, nil
		}
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		for i := range 12 {
			b.wantRoles(t, fmt.Sprintf("m%d: Emerald", i))
		}
		b.wantAdminLog(t)
	})
}

func TestRemovedMembersStayRemoved(t *testing.T) {
	runDevBot(t, func(t *testing.T, b *devBot) {
		b.players("owner", "add")
		b.discord.mu.Lock()
		b.discord.intercept = func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPut { // while the bot gives a role
				b.discord.intercept = nil
				if _, err := b.devPlayers.Remove(t.Context(), "g1"); err != nil {
					t.Errorf("Remove: %v", err)
				}
				if err := b.store.DeleteParticipant(t.Context(), "user", "g1"); err != nil {
					t.Errorf("DeleteParticipant: %v", err)
				}
			}
			return nil, nil
		}
		b.discord.mu.Unlock()
		letSchedulerRun()
		letSchedulerRun()
		wantNoTestPlayers(t, b)
		b.wantRoles(t, "user: Sapphire")
		if members, err := b.store.MemberRanks(t.Context(), "g1"); err != nil || len(members) != 0 {
			t.Errorf("MemberRanks() = %v, %v, want nobody", members, err)
		}

		if err := b.guildService.DeleteGuild(t.Context(), "g1"); err != nil {
			t.Fatalf("DeleteGuild: %v", err)
		}
		if roles, err := b.store.RankRoles(t.Context(), "g1"); err != nil || len(roles) != 0 {
			t.Errorf("RankRoles() after the bot left = %v, %v, want none", roles, err)
		}
		if _, err := b.store.MemberRank(t.Context(), "g1", "user"); !errors.Is(err, database.ErrNotFound) {
			t.Errorf("MemberRank() after the bot left: %v, want ErrNotFound", err)
		}
	})
}
