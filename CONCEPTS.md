# Concepts

> Shared domain vocabulary for this project — entities, named processes, and status concepts with project-specific meaning. Seeded with core domain vocabulary, then accretes as ce-compound and ce-compound-refresh process learnings; direct edits are fine. Glossary only, not a spec or catch-all.

This context defines the domain language for guild-managed competition features in the bot. It exists to keep feature naming consistent as BOTW/SOTW and PB systems evolve.

## Language

### Personal Best Domain

**PB Category**:
A named leaderboard lane for one activity (for example `inferno`) with its own review queue and ranking.
_Avoid_: Event type, boss category

**Leaderboard Group**:
A named bundle rendered together in one Discord message (for example `Minigames`, `Tombs of Amascut`), made up of PB Category boards and optionally other fixed content.
_Avoid_: Category, channel section

**Submission Rules**:
The informational Leaderboard Group at the top of the PB leaderboard channel, which members see as "PB rules": one Rules Embed with how to send in a PB, not a ranked PB Category.
_Avoid_: PB Category, proof post, Accepted PB

**Rules Embed**:
The single static embed in the Submission Rules Leaderboard Group; not tied to rankings or the Proof Queue.
_Avoid_: Group Bundle Message for bosses, Pending Submission

**Group Bundle Message**:
The single Discord message for one Leaderboard Group, containing group header text and its embeds (category boards and/or a Rules Embed).
_Avoid_: Per-category message, proof post

**Quick Links**:
The message at the bottom of the PB leaderboard channel: one section per Leaderboard Group with a jump link and a list of PB Categories in that group so players can navigate the channel and see which bosses each section contains.
_Avoid_: Leaderboard title, per-category jump links, proof post

**Global Rebuild**:
A recovery action that removes all PB group bundle messages and Quick Links for a guild, then recreates them from persisted state.
_Avoid_: Partial fix, single-message patch

**PB Submission**:
A user-submitted proof payload for a PB Category, containing Proof Media and a declared time until moderation resolves it; only Improving Submissions are accepted.
_Avoid_: Run record, final PB

**Improving Submission**:
A PB Submission whose Valid Declared Time is strictly faster than the PB Submitter's current Accepted PB in that PB Category, or the submitter has no Accepted PB yet.
_Avoid_: Non-improving submission, equal-time resubmit

**Proof Media**:
The screenshot image attached to a PB Submission as evidence of the run.
_Avoid_: Discord attachment, embed thumbnail

**Proof URL**:
The durable public URL to Proof Media for an Accepted PB, assigned when the submission is approved and retained for the life of that record.
_Avoid_: Discord CDN link, submission attachment URL

**Legacy Proof URL**:
A Proof URL on an Accepted PB that still points at a Discord attachment from before durable storage was introduced; not backfilled and may no longer work.
_Avoid_: Migration target, pending submission link

**Valid Declared Time**:
A declared time that matches the standard in-game time format and can be ranked on the leaderboard.
_Avoid_: Free-text guess, moderator-edited time

**Pending Submission**:
An Improving Submission in the Proof Queue awaiting moderator decision; Proof Media is shown via the Discord attachment URL from submit until moderation resolves.
_Avoid_: Approved submission, archived submission, non-improving submission

**PB Submitter**:
The Discord member who runs `/submit-pb` and owns the submission for ranking purposes.
_Avoid_: Any teammate, moderator

**PB Teammate**:
An optional additional clan member tagged on a submission as having participated in a group PB; must be a member of the same Discord server as the submission.
_Avoid_: PB Submitter, moderator, users outside the server

**Leaderboard Display Name**:
The name line shown on a PB Category board: PB Submitter first, then PB Teammates when present (for example `Alice, Bob, Charlie`).
_Avoid_: RSN, Discord handle only

**Accepted PB**:
The fastest approved time for one PB Submitter in one guild and one PB Category, shown on the board with its Leaderboard Display Name and Proof URL.
_Avoid_: Latest PB, any approved run

**Superseded Proof Media**:
Proof Media for a player's previous Accepted PB in the same PB Category, replaced when a faster time is approved. It stays in durable storage, because its post in the Proof Queue still shows it.
_Avoid_: Rejected submission proof, Legacy Proof URL

**PB Leaderboard Place**:
One of the top three rank positions shown on a PB Category board (1st, 2nd, or 3rd place).
_Avoid_: Top three records, row limit

**Vacant PB Leaderboard Place**:
A top-three place on a PB Category board with no Accepted PB yet, shown as an explicit open slot (`🥈 nobody yet`) rather than leaving a gap.
_Avoid_: Empty board, Pending Submission

**PB Place Tie**:
When multiple Accepted PBs share the same canonical time at one PB Leaderboard Place, all tied players are shown for that place and the visible row count can exceed three.
_Avoid_: Hidden tie, single winner per place

**PB Category Variant**:
A separate PB Category for an alternate ruleset of the same activity (for example `duke_sucellus_awakened` alongside `duke_sucellus`, or Expert 300 Solo vs Expert 500 Solo under **Tombs of Amascut**), with its own ranking and Accepted PB.
_Avoid_: Shared leaderboard lane, mode flag on one category

**Proof Queue**:
The moderation stream of Pending Submissions and Drop Splits shown in the `📸・pbs-and-splits` channel. The post of an approved one stays there, green and with its picture.
_Avoid_: Leaderboard feed, audit log

**PB Moderation Reaction**:
An admin ✅ or ❌ reaction on the post of a Pending Submission or a Drop Split in the Proof Queue; reactions elsewhere are ignored. Admins may review their own.
_Avoid_: General emoji use, leaderboard reactions

**Private Result**:
The private message right after a PB Moderation Reaction that counted: to everyone on the team of a PB who is in the server, and to the sender of a Drop Split. It is sent once and never later.
_Avoid_: Notification, Missing Account Notification

**Unavailable Submission Proof**:
Proof Media that cannot be persisted for an Accepted PB at approval time—because the Discord attachment is no longer available or durable storage upload failed; approval is blocked, the Pending Submission stays in the Proof Queue, and moderators may retry approval or reject for resubmission.
_Avoid_: Accepted PB without proof, silent approval

**Reviewed Submission**:
A PB Submission that already has a final moderation decision and can no longer be decided again.
_Avoid_: Pending submission, duplicate decision

**PB Leaderboard Message State**:
Persisted mapping from guild and Leaderboard Group to the Group Bundle Message ID used for updates.
_Avoid_: Per-category state, proof message

### Weekly Competition Domain

**Weekly Competition**:
A time-bounded guild contest tracked by the bot, currently either Boss of the Week (BOTW) or Skill of the Week (SOTW).
_Avoid_: Event, season, PB category

**BOTW**:
Boss of the Week; a Weekly Competition where progress is measured in boss kill count against a selected boss metric.
_Avoid_: PB Category, boss PB

**SOTW**:
Skill of the Week; a Weekly Competition where progress is measured in experience gained for a selected skill metric.
_Avoid_: PB Category, skill training PB

**Competition Metric**:
The boss or skill chosen for one Weekly Competition week (for example Fletching or Vorkath).
_Avoid_: PB Category, activity slug

**Metric Pool**:
The configured set of bosses or skills eligible to be chosen as the Competition Metric for a new week, with their goals and pictures. It is in Firebase Remote Config.
_Avoid_: Leaderboard group, command choices

**Weekly Post**:
The one message per week in the `📊・leaderboards` channel with the live standings of BOTW, SOTW and the Quarter, and the buttons My accounts and My rank. When the week ends it shrinks to the Finished Card without buttons, and the next week gets a new message.
_Avoid_: Dashboard, weekly board, leaderboard message

**Finished Card**:
What a Weekly Post shows after its week: the winners per medal and how many members reached a goal.
_Avoid_: Archive, summary post

**Warm-up Week**:
A week before the points for the boss and the skill start. It has a Weekly Post but pays nothing for them and has no Quarter leaderboard. PBs and Drop Splits that are approved in it do pay.
_Avoid_: Test week, trial

**Weekly Poll**:
The Discord poll in which the clan votes for the next Competition Metric, one for BOTW and one for SOTW, open from Friday to Sunday 00:00 UTC in the Vote Channel. There is none for a type that has a Forced Pick already. Its options are Crowd Favourite, Run It Back and Mystery Pick.
_Avoid_: Survey, ballot

**Vote Channel**:
The `🗳️・weekly-vote` channel with the Weekly Polls. Members see it only while a poll in it is open.
_Avoid_: Poll post, Weekly Post

**Crowd Favourite**:
The Weekly Poll option for the Competition Metric with the highest score: votes in past Weekly Polls plus members who reached the minimum in past weeks. Never the current Competition Metric; left out when nothing has a score.
_Avoid_: Most popular, top boss

**Run It Back**:
The Weekly Poll option that repeats the current Competition Metric.
_Avoid_: Rerun, replay

**Mystery Pick**:
The Weekly Poll option for a randomly drawn Competition Metric that stays hidden until the week starts. It also wins ties and polls without votes; its votes do not count for the metric behind it.
_Avoid_: Random option, surprise boss

**Forced Pick**:
The next Competition Metric chosen by an admin with `/force-next`; it beats the Weekly Poll and applies to one week.
_Avoid_: Override, admin queue

**Recent Metric History**:
The record of Competition Metrics used in prior weeks for one guild and one competition type, used when picking the next metric.
_Avoid_: PB records, proof queue

**Metric Down-weighting**:
Selection bias that lowers the chance a metric is picked again when it appears often in Recent Metric History, without removing it from the pool.
_Avoid_: Ban list, guaranteed rotation, PB tie logic

**Point Payout**:
One stored amount of points for one member, with its source, reason and Quarter: a weekly minimum, a weekly top 3 place, a PB, a Drop Split, a Quarter Bonus or an admin correction. A member's total and the Quarter leaderboard are sums of Point Payouts.
_Avoid_: Points per KC, points per XP, score

**Drop Split**:
A drop whose value a member shared with clan members, sent in with `/submit-split`, from 10M in total. An approved one pays points only to the member who sent it in, if they are in the server.
_Avoid_: Loot, PB Submission, share

**Quarter**:
The season of the points leaderboard, from the first Sunday of January, April, July or October 00:00 UTC to the next one. A week belongs to the Quarter in which it starts, even if it is paid later.
_Avoid_: Season, calendar quarter

**Joined Week**:
A week in which a member reached the BOTW or the SOTW minimum and was paid for it. Both in one week count once.
_Avoid_: Active week, participation

**Quarter Bonus**:
The points for the top 3 of a Quarter among members with at least 4 Joined Weeks, paid after the last week of that Quarter is paid.
_Avoid_: Season prize

**Winners Post**:
The message in the `📊・leaderboards` channel about who got a Quarter Bonus, posted once when the Quarter has closed and never changed. It notifies the winners.
_Avoid_: Finished Card, announcement

**Participant**:
Everybody in the server, except bots, with or without an account. The bot reads the full member list to know them. Whoever leaves the server is no longer a Participant, but their accounts, points and Rank are kept for when they come back.
_Avoid_: Signed-up member, player with an account

**Rank**:
One of ten steps that a Participant reaches with their total points over all Quarters, starting with the first. It never drops, except when an admin correction takes points away.
_Avoid_: Level, tier, PB Leaderboard Place

**Rank Role**:
The Discord role of a Rank, made by the bot. Everybody in the server has exactly one, except bots and people who did not accept the rules of the server yet. The member list is grouped by them. Other roles with the name of a Rank are not Rank Roles.
_Avoid_: Clan rank, in-game rank

**Rank-up Post**:
The log-channel message that tells admins which Rank to give in the game, with a button to mark it as done. Members who go up at the same moment share one. A lowered Rank always has one of its own.
_Avoid_: Announcement, congratulation

**First Start**:
The start of a Weekly Competition outside a Rollover, by the bot itself: the first week in a server, or what a Rollover that broke off left. Drawn at random, until the next Sunday 00:00 UTC.
_Avoid_: Rollover, pending start

**Rollover**:
The end-of-week transition that completes the current Weekly Competition, pays points, and starts the next week with the Forced Pick, else the Weekly Poll result, else a random draw.
_Avoid_: Global Rebuild, guild initialization

**Rollover Preparation**:
Validating that Rollover can complete and selecting the next Competition Metrics before any competition state changes.
_Avoid_: Phase A, mid-rollover metric selection

**Rollover Commit**:
Persisting completed Weekly Competitions and starting the next Synchronized Competition Period using data already fetched.
_Avoid_: Phase B, per-type commit

**Synchronized Competition Period**:
The shared start and end instant for a guild's active BOTW and SOTW in the same week; both competitions are expected to begin and end together. A guild's Rollover completes both Weekly Competitions in the same tick or leaves both unchanged for retry.
_Avoid_: Staggered rollover, per-type schedule, partial rollover

**Rollover Log**:
The single guild log-channel message that reports completed and newly started BOTW and SOTW together after Rollover, tells per completed competition how many members got points or why nobody did, and when any remain unresolved lists Missing Account Notifications for admin visibility.
_Avoid_: Per-competition completion message, separate weekly missing-accounts message, per-account log embed

**Missing Account Notification**:
A persisted record that a participant's RSN could not be found on Hiscores; the affected player is notified by DM, with a button to change the name. A new name closes the record, so a later miss is a new one.
_Avoid_: Account Not Found log embed, per-account log warning, hourly log spam

**Parked Account**:
An account whose unresolved Missing Account Notification is at least 48 hours old (for its current RSN). The hourly snapshot update leaves it out and only rechecks it once a day; a new name or a successful recheck brings it back. A guild never has more than half its accounts parked, so a hiscores outage still blocks Rollover.
_Avoid_: Disabled account, removed account

**Deactivated Account**:
A Parked Account still missing four weeks after its first failure (and confirmed missing in the last 48 hours). It is no longer fetched or snapshotted, its Missing Account Notification is resolved so the Rollover Log stops listing it, and `/accounts` shows it with ⚠️. Adding it again or renaming it reactivates it.
_Avoid_: Removed account, deleted account

## Example Dialogue

Dev: "A user posted a run in `📸・pbs-and-splits`; is that already their PB?"  
Domain expert: "No, that is a **Pending Submission** in the **Proof Queue**. It becomes an **Accepted PB** only after moderator approval."  
Dev: "So the public board updates from the accepted value, not from every submission?"  
Domain expert: "Exactly. The **Group Bundle Message** reflects **Accepted PB** times per **PB Category** within its **Leaderboard Group**."

Dev: "User typed `12:34` on `/submit-pb` — does that land in the Proof Queue?"  
Domain expert: "Only if it is an **Improving Submission**: valid format and strictly faster than their current **Accepted PB** in that category, or they have no record yet. Otherwise they get a command error before moderation."  
Dev: "What if the time parses but doesn't match the screenshot?"  
Domain expert: "That is moderation. **Valid Declared Time** means format, not proof accuracy — moderators reject factual mismatches."

Dev: "Fletching was SOTW twice already — why did it get picked again?"  
Domain expert: "**Metric Down-weighting** reduces the chance, it does not block repeats. Fletching still had a share of the **Metric Pool** because only **Recent Metric History** for that guild matters, and untouched skills stay more likely than heavily used ones."  
Dev: "So new bosses and skills in the pool get a better shot?"  
Domain expert: "Yes. Metrics that rarely or never appear in **Recent Metric History** are favored when **Rollover** selects the next **Competition Metric**."
