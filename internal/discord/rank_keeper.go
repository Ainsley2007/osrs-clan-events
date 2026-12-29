package discord

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"osrs-events/internal/database"
	"osrs-events/internal/devplayers"
	"osrs-events/internal/ranks"

	"github.com/bwmarrin/discordgo"
)

const (
	// rankTimeout limits a round of role changes in one guild, and one of posts.
	// The next round goes on where it stopped.
	rankTimeout = time.Minute
	// memberPause leaves room for the commands, which share Discord's limits.
	memberPause = 500 * time.Millisecond

	problemRankRights = "rank-roles/rights"
	problemRankRoles  = "rank-roles"
	announcedRanks    = "ranks-on"
)

// rankKeeper gives every member who is signed up the Discord role of their rank,
// and tells the admins about changes of rank. It implements scheduler.Ranks. It
// only touches the roles that it made itself.
type rankKeeper struct {
	store    rankStore
	api      api
	problems *problemLog
	due      chan struct{} // see Due

	mu    sync.Mutex
	tasks map[string]*rankTasks // by guild
}

// rankTasks is what must be compared with Discord in a guild. It is not stored,
// because everything is compared after a start.
type rankTasks struct {
	roles   bool            // the ten roles
	all     bool            // every member
	members map[string]bool // user IDs
}

type rankStore interface {
	Guild(ctx context.Context, guildID string) (*database.Guild, error)
	ListGuildIDs(ctx context.Context) ([]string, error)
	SettleRanks(ctx context.Context, rankOf func(points int) int) error
	MemberRank(ctx context.Context, guildID, discordUserID string) (*database.MemberRank, error)
	MemberRanks(ctx context.Context, guildID string) ([]*database.MemberRank, error)
	MembersWithOtherRole(ctx context.Context, guildID string) ([]*database.MemberRank, error)
	SetRoleRank(ctx context.Context, guildID, discordUserID string, roleRank int) error
	AccountsByDiscordID(ctx context.Context, discordUserID string) ([]*database.Account, error)
	UntoldMemberRanks(ctx context.Context, guildID string) ([]*database.MemberRank, error)
	BeginRankPost(ctx context.Context, m *database.MemberRank) (bool, error)
	FinishRankPost(ctx context.Context, guildID, postKey string) error
	CancelRankPost(ctx context.Context, guildID, postKey string) error
	RankRoles(ctx context.Context, guildID string) (map[int]*database.RankRole, error)
	SaveRankRole(ctx context.Context, role *database.RankRole) error
}

func newRankKeeper(store rankStore, api api, problems *problemLog) *rankKeeper {
	return &rankKeeper{store: store, api: api, problems: problems, due: make(chan struct{}, 1), tasks: make(map[string]*rankTasks)}
}

// Settle gives every member the rank of their points, without asking Discord.
func (k *rankKeeper) Settle(ctx context.Context) error {
	return k.store.SettleRanks(ctx, ranks.For)
}

// CheckAll makes the next Publish compare the roles of a guild and of all its
// members with Discord.
func (k *rankKeeper) CheckAll(guildID string) {
	k.change(guildID, func(tasks *rankTasks) { tasks.roles, tasks.all = true, true })
}

// checkMember makes the next Publish compare the roles of one member with Discord.
func (k *rankKeeper) checkMember(guildID, userID string) {
	k.change(guildID, func(tasks *rankTasks) { tasks.members[userID] = true })
}

// Due receives when the next Publish must not wait for the next minute.
func (k *rankKeeper) Due() <-chan struct{} { return k.due }

// publishSoon asks for a Publish right now, or right after the one that runs.
func (k *rankKeeper) publishSoon() {
	select {
	case k.due <- struct{}{}:
	default: // the next one has not begun yet
	}
}

func (k *rankKeeper) change(guildID string, change func(tasks *rankTasks)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tasks[guildID] == nil {
		k.tasks[guildID] = &rankTasks{roles: true, all: true, members: make(map[string]bool)}
	}
	change(k.tasks[guildID])
}

// Publish shows the ranks on Discord. What fails or takes too long is done by
// the next Publish.
func (k *rankKeeper) Publish(ctx context.Context) {
	guildIDs, err := k.store.ListGuildIDs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("Error listing guilds for the ranks: %v", err)
		}
		return
	}
	for _, guildID := range guildIDs {
		if ctx.Err() != nil {
			return
		}
		k.limited(ctx, guildID, "rank-up posts", k.postChanges)
		k.limited(ctx, guildID, "rank roles", k.giveRoles)
	}
}

// limited runs work with a time limit of its own. An error goes to the bot's own
// log if it is a new one.
func (k *rankKeeper) limited(ctx context.Context, guildID, what string, work func(ctx context.Context, guildID string) error) {
	limited, cancel := context.WithTimeout(ctx, rankTimeout)
	defer cancel()
	err := work(limited, guildID)
	if limited.Err() != nil {
		return // out of time; the next round goes on
	}
	failure := ""
	if err != nil {
		failure = err.Error()
	}
	if k.problems.changed(guildID, "log/"+what, failure) && err != nil {
		log.Printf("[Guild %s] Could not finish the %s, trying again in a minute: %v", guildID, what, err)
	}
}

// giveRoles makes the roles of a guild and gives them to its members, as far as
// there is something to do. It returns an error if it had to stop halfway.
func (k *rankKeeper) giveRoles(ctx context.Context, guildID string) error {
	var checkRoles bool
	k.change(guildID, func(tasks *rankTasks) { checkRoles, tasks.roles = tasks.roles, false })
	done := false
	defer func() {
		if !done {
			k.change(guildID, func(tasks *rankTasks) { tasks.roles = tasks.roles || checkRoles })
		}
	}()

	members, err := k.membersToCheck(ctx, guildID)
	if err != nil {
		return err
	}
	if checkRoles || len(members) > 0 {
		checkRoles = true
		roles, refusals, err := k.keepRoles(ctx, guildID)
		if err == nil {
			members, err = k.membersToCheck(ctx, guildID)
		}
		if err == nil {
			var refused []error
			refused, err = k.keepMembers(ctx, guildID, members, roles)
			refusals = append(refusals, refused...)
		}
		k.report(ctx, guildID, refusals)
		if err != nil || len(refusals) > 0 {
			return err
		}
	}
	done = true
	k.problems.Solve(ctx, guildID, problemRankRights, "✅ The bot can make and give the rank roles again.")
	k.problems.Solve(ctx, guildID, problemRankRoles, "✅ The rank roles are up to date again.")
	k.announce(ctx, guildID)
	return nil
}

// membersToCheck returns the members whose roles must be compared.
func (k *rankKeeper) membersToCheck(ctx context.Context, guildID string) ([]string, error) {
	var all bool
	k.change(guildID, func(tasks *rankTasks) { all, tasks.all = tasks.all, false })
	members, err := k.store.MembersWithOtherRole(ctx, guildID)
	if err == nil && all {
		var signedUp []*database.MemberRank
		signedUp, err = k.store.MemberRanks(ctx, guildID)
		members = append(members, signedUp...)
	}
	if err != nil {
		k.change(guildID, func(tasks *rankTasks) { tasks.all = tasks.all || all })
		return nil, fmt.Errorf("load the ranks: %w", err)
	}
	var userIDs []string
	k.change(guildID, func(tasks *rankTasks) {
		for _, member := range members {
			tasks.members[member.DiscordUserID] = true
		}
		for userID := range tasks.members {
			userIDs = append(userIDs, userID)
		}
	})
	return userIDs, nil
}

// report tells the admins what Discord does not allow.
func (k *rankKeeper) report(ctx context.Context, guildID string, refusals []error) {
	isRights := func(err error) bool { return hasCode(err, discordgo.ErrCodeMissingPermissions) }
	if i := slices.IndexFunc(refusals, isRights); i >= 0 {
		k.problems.Report(ctx, guildID, problemRankRights, fmt.Sprintf(
			"⚠️ The bot may not make or give the rank roles: %v. In the server settings under Roles, give the bot **Manage Roles**, and put its own role above the ten rank roles. The bot keeps trying.", refusals[i]))
	}
	if i := slices.IndexFunc(refusals, func(err error) bool { return !isRights(err) }); i >= 0 {
		k.problems.Report(ctx, guildID, problemRankRoles, fmt.Sprintf(
			"⚠️ The bot could not make or give all rank roles: %v. The bot keeps trying.", refusals[i]))
	}
}

// announce tells the admins once that everyone has a rank.
func (k *rankKeeper) announce(ctx context.Context, guildID string) {
	k.problems.withProblems(ctx, guildID, func(ctx context.Context, reported map[string]time.Time) {
		if _, ok := reported[announcedRanks]; ok {
			return
		}
		members, err := k.store.MemberRanks(ctx, guildID)
		if err != nil || len(members) == 0 {
			return
		}
		text := fmt.Sprintf("🏅 The ranks are on: %d members got their rank.", len(members))
		if len(members) == 1 {
			text = "🏅 The ranks are on: 1 member got their rank."
		}
		if k.problems.post(ctx, guildID, text, colorInfo) {
			k.problems.save(ctx, guildID, announcedRanks)
		}
	})
}

// errNoRole means that the role of a rank could not be made.
var errNoRole = errors.New("the role of the rank does not exist")

// keepMembers compares the roles of members and repairs what is wrong. roles has
// the role IDs by the number of the rank. It goes on after a refusal of Discord,
// and stops with err after another problem.
func (k *rankKeeper) keepMembers(ctx context.Context, guildID string, userIDs []string, roles map[int]string) (refusals []error, err error) {
	refused := make(map[string]error) // by role
	for _, userID := range userIDs {
		asked, err := k.keepMember(ctx, guildID, userID, roles, refused)
		switch {
		case err == nil:
			k.change(guildID, func(tasks *rankTasks) { delete(tasks.members, userID) })
		case errors.Is(err, errNoRole): // the refusal to make it is known
		case hasCode(err, discordgo.ErrCodeUnknownRole):
			return refusals, err // deleted just now; the next round makes it again
		case isRefused(err):
			refusals = append(refusals, err)
		default:
			return refusals, err
		}
		if asked {
			if err := sleep(ctx, memberPause); err != nil {
				return refusals, err
			}
		}
	}
	return refusals, nil
}

// keepMember makes sure that a member has the role of their rank and none of the
// other nine. asked tells whether Discord was needed for that. A role that
// Discord does not let the bot give or take is added to refused, and then not
// tried again.
func (k *rankKeeper) keepMember(ctx context.Context, guildID, userID string, roles map[int]string, refused map[string]error) (asked bool, err error) {
	saved, err := k.store.MemberRank(ctx, guildID, userID)
	if errors.Is(err, database.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	wanted := saved.WantedRoleRank()
	setRoleRank := func(roleRank int) error {
		if saved.RoleRank == roleRank {
			return nil
		}
		saved.RoleRank = roleRank
		return k.store.SetRoleRank(context.WithoutCancel(ctx), guildID, userID, roleRank)
	}
	if _, isTestPlayer := devplayers.Name(userID); isTestPlayer {
		return false, setRoleRank(wanted)
	}
	wantedID := roles[wanted]
	if wanted != 0 && wantedID == "" {
		return false, errNoRole
	}
	if err := refused[wantedID]; err != nil {
		return false, err
	}

	var member *discordgo.Member
	err = patiently(ctx, func() (err error) {
		member, err = k.api.memberForRanks(ctx, guildID, userID)
		return err
	})
	if isNoMember(err) {
		return true, setRoleRank(wanted) // they get it when they come back
	}
	if err != nil {
		return true, fmt.Errorf("look up a member: %w", err)
	}
	var others []string
	for _, roleID := range roles {
		if roleID != wantedID && slices.Contains(member.Roles, roleID) {
			others = append(others, roleID)
		}
	}
	missing := wantedID != "" && !slices.Contains(member.Roles, wantedID)
	if missing || len(others) > 0 {
		// After a crash halfway the next check must not trust what is stored.
		if err := setRoleRank(database.RoleRankUnknown); err != nil {
			return true, err
		}
	}
	if missing {
		err := patiently(ctx, func() error { return k.api.addRole(ctx, guildID, userID, wantedID) })
		if isNoMember(err) {
			return true, setRoleRank(wanted)
		}
		if err != nil {
			if isRefused(err) {
				refused[wantedID] = err
			}
			return true, fmt.Errorf("give the role %s: %w", ranks.Get(wanted).Name, err)
		}
	}
	for _, roleID := range others {
		if err := refused[roleID]; err != nil {
			return true, err
		}
		err := patiently(ctx, func() error { return k.api.removeRole(ctx, guildID, userID, roleID) })
		if err != nil && !isNoMember(err) && !hasCode(err, discordgo.ErrCodeUnknownRole) {
			if isRefused(err) {
				refused[roleID] = err
			}
			return true, fmt.Errorf("take a rank role away: %w", err)
		}
	}
	return true, setRoleRank(wanted)
}

// isNoMember reports whether Discord says that someone is not in the server.
func isNoMember(err error) bool {
	return hasCode(err, discordgo.ErrCodeUnknownMember, discordgo.ErrCodeUnknownUser)
}
