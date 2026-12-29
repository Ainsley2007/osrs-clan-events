package discord

import (
	"strings"

	"osrs-events/internal/competition"
	"osrs-events/internal/database"
)

// publicPoints tells who got points, or returns "" if nobody did. everyone is
// false if someone who took part is not among the members.
func publicPoints(members []database.MemberAward, everyone bool) string {
	var groups pointGroups
	for _, member := range members {
		if member.Points == 0 {
			everyone = false
			continue
		}
		groups.add(member.Points, "", escapeMarkdown(member.DisplayName))
	}
	if len(groups) == 1 && everyone {
		points := pointsWon(groups[0].points)
		if len(members) > 1 {
			points += " each"
		}
		return points
	}
	return groups.String()
}

// adminPoints also tells why someone got less or nothing.
func adminPoints(members []database.MemberAward) string {
	var groups pointGroups
	for _, member := range members {
		var why []string
		if !member.SignedUp {
			why = append(why, "not signed up")
		}
		if member.PaidBefore > 0 {
			why = append(why, "already got "+formatNumber(int64(member.PaidBefore))+" for this category this quarter")
		}
		if member.Limited {
			why = append(why, "limit of "+formatNumber(competition.ProofQuarterLimit)+" a quarter")
		}
		groups.add(member.Points, strings.Join(why, ", "), memberLabel(member.DiscordUserID))
	}
	return groups.String()
}

// earlierPoints tells the admins who got points for an earlier approval. Why
// someone got less is not stored.
func earlierPoints(paid []database.MemberAward) string {
	var groups pointGroups
	total := 0
	for _, member := range paid {
		groups.add(member.Points, "", memberLabel(member.DiscordUserID))
		total += member.Points
	}
	if total == 0 {
		return "nobody got points"
	}
	return groups.String()
}

// pointGroups are members with the same points for the same reason.
type pointGroups []pointGroup

type pointGroup struct {
	points int
	why    string
	names  []string
}

func (g *pointGroups) add(points int, why, name string) {
	for i, group := range *g {
		if group.points == points && group.why == why {
			(*g)[i].names = append(group.names, name)
			return
		}
	}
	*g = append(*g, pointGroup{points, why, []string{name}})
}

// String writes "+3,000 points for A, +1,000 for B and C, nothing for D (why)".
func (g pointGroups) String() string {
	var parts []string
	unit := false
	for _, group := range g {
		part := "nothing"
		if group.points > 0 && !unit {
			part, unit = pointsWon(group.points), true
		} else if group.points > 0 {
			part = "+" + formatNumber(int64(group.points))
		}
		names := group.names[0]
		if last := len(group.names) - 1; last > 0 {
			names = strings.Join(group.names[:last], ", ") + " and " + group.names[last]
		}
		part += " for " + names
		if group.why != "" {
			part += " (" + group.why + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

func pointsWon(points int) string { return "+" + pointsText(points) }

// whyBeforeStart tells why a proof from before the start of the points pays nothing.
func (b *Bot) whyBeforeStart() string {
	if !b.pointsService.PaysProofs() {
		return "no points, because points have not started yet"
	}
	return "no points, because it was sent in before the points started"
}

func mentions(members []database.ProofMember) string {
	var labels []string
	for _, member := range members {
		labels = append(labels, memberLabel(member.DiscordUserID))
	}
	return strings.Join(labels, ", ")
}

var markdown = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `_`, `\_`, `~`, `\~`, "`", "\\`", `|`, `\|`, `[`, `\[`, `<`, `\<`)

// escapeMarkdown makes Discord show a name as it is.
func escapeMarkdown(name string) string { return markdown.Replace(name) }
