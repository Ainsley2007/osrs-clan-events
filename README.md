# osrs-events

Discord bot for OSRS clan competitions: weekly Boss of the Week (BOTW) and Skill of the Week (SOTW), and personal best (PB) leaderboards with proof moderation.

## Features

### Weekly competitions (BOTW & SOTW)

- **BOTW** tracks boss kill count for a randomly selected boss each week.
- **SOTW** tracks XP gained in a randomly selected skill each week.
- Competitions run from Sunday 00:00 UTC to the next Sunday 00:00 UTC. BOTW and SOTW for a guild share the same start and end time.
- **The week starts by itself.** When no boss or no skill runs in a server, such as in a new one, the bot starts it within a minute or so: picked at random, until the next Sunday 00:00 UTC, with a start value for every account. That first week can be short. It also starts when nobody has an account yet. Looking up every account takes about a second each. If the hiscores or Firebase fail, nothing starts, the log channel says why once, and the bot tries again about every 10 minutes.
- **Weekly vote** — two Discord polls in `🗳️・weekly-vote`, one for the next boss and one for the next skill, open from Friday to Sunday 00:00 UTC. Members see that channel only while they can vote, and the weekly post then has a link to it. There is no poll for something that an admin picked already with `/force-next`. The bot removes the polls when the new week starts; the votes stay stored:
  - **Crowd favourite**: the highest score, which is votes in past polls plus members who reached the minimum in past weeks. Never this week's boss or skill.
  - **Run it back**: this week's boss or skill again.
  - **Mystery pick**: a random one, revealed when the week starts. It also wins a tie or a poll without votes.
- **Metric selection** uses the pick an admin made with `/force-next`, else the poll result, else a random draw from Firebase Remote Config. Draws down-weight recently used bosses/skills so the pool rotates naturally.
- Without a poll result the next week starts with a random draw, and the log channel says so.
- **Weekly post** — one message a week in `📊・leaderboards` with three cards: the boss, the skill and the leaderboard of the quarter. The cards of the boss and the skill show the goal and the first five members with kills or XP: 🥇 to 5️⃣ reached the goal, ▫️ not yet. It is updated every hour. Under it are two buttons: **My accounts** does what `/accounts` does, **My rank** does what `/rank` does: your rank, how you do this week and your place in the quarter. When the week ends the message shrinks to a small card with the winners and without buttons, and the new week gets a new message.
- **Points** are paid when a week ends, to every member who reached the minimum of the boss or skill. The gains of all accounts of a member count together. A shared place pays everyone on it, and the next place is skipped.

  | Source | Points |
  |---|---|
  | Boss of the Week: reach the minimum | 5,000 |
  | Boss of the Week: weekly top 3, on top of that | 3,000 / 2,000 / 1,000 |
  | Skill of the Week: reach the minimum | 2,000 |
  | Skill of the Week: weekly top 3, on top of that | 1,500 / 1,000 / 500 |
  | PB in the clan top 3, per team member | 3,000 / 2,000 / 1,000 |
  | Drop split by total value, for the member who sends it in: from 10M / 50M / 200M / 1B | 1,000 / 2,000 / 3,500 / 5,000 |
  | Top 3 of the quarter, at the end of the quarter | 30,000 / 20,000 / 10,000 |

- **PBs and drop splits** pay when an admin approves them, also before `POINTS_START` or without it. A PB pays everyone on the team, a drop split only the member who sent it in: the others already got money from the split. Whoever is not in the server at that moment gets nothing. The approval decides the quarter. A PB category pays a member once per quarter; a better place later in that quarter pays the difference. It does not matter when it was sent in. The bot never takes these points back; use `/addpoints` for that.

- **Quarters** start on the first Sunday of January, April, July and October. The leaderboard of the quarter starts at zero; the total of a member keeps counting. The quarter bonus is for members who reached a minimum in at least 4 weeks of that quarter. A week counts for the quarter in which it starts.
- **Winners of a quarter** — when a quarter has closed, its top 3 get a post of their own in `📊・leaderboards`, above the first week of the new quarter. It notifies them and nobody else, and it stays for good.

### Who is in

- Everybody in the server takes part, except bots, without doing anything: they have a rank and get points for PBs, for drop splits and from an admin. An account is only needed for the boss and the skill of the week.
- The bot reads the full list of members at every start and then about every 10 minutes. Whoever is new is in after that, and sooner if they use the bot, are tagged on a PB or get points.
- Whoever leaves the server drops off the weekly post, gets no points or messages any more, and is not looked up on the hiscores. The bot keeps their accounts, points and rank, so when they come back everything is there again, also what they did that week. A PB that they set stays on its board.

### Accounts

- An account belongs to one member, and a member can have 25. Capitals do not matter in a name, and a space, `-` and `_` are the same, as in the game.
- **Add** takes several names at once and looks each of them up on the hiscores. A name that is not there, or that somebody else in the server has, is refused. If the hiscores do not answer, the account is added and the hourly check looks at it later.
- An account of someone who left the server goes to the next member who adds it, and starts fresh for that week.
- **Rename** keeps what the account did this week. If the old name is still on the hiscores, the new one is another account, so it starts at zero and the log channel says so. If the hiscores do not answer, nothing is renamed. **Remove** asks first; the points and the rank of the member stay.
- The log channel gets a card about every change, with the member on top and the admin who did it, if it was not the member.

### Ranks

- The total points of a member, over all quarters, give one of ten ranks. The names, points and colors are in `internal/ranks/ranks.go`. Everyone starts with the first, also without an account.
- A rank never drops, except when an admin takes points away with `/addpoints`.
- **Rank roles** — the bot makes ten Discord roles, and everybody in the server has exactly one of them. Bots get none, and people who still have to accept the rules of the server get theirs after that. A new rank shows within about a minute, after `/addpoints` or an approved PB or split within a few seconds. The bot looks at everybody at every start and then about every 10 minutes, so someone new gets a role, and a rank role that was changed by hand is put right. It never touches a role that it did not make itself. The roles have the colors of the list. The member list shows the members of each rank role separately, in the order that the roles have in the server settings; the bot turns that on again if it is off. Admins may change the color and the place of the ten roles; their color stays until the list gets another one. A deleted role comes back at the bottom of the list; drag it to its place.
- **Rank-up posts** — the log channel hears about every change of rank, just as fast, with the account names to give the rank in the game. Members who go up at the same moment are in one message, the highest rank first. One member alone, and a lower rank, get a card with the picture of the rank. An admin clicks **Updated in game** when that is done.
- Role icons show only in a server with enough boosts. After the server gets there, they come at the next start of the bot.
- **Icons in the messages** — the message about several new ranks and `/rank` show the icon of a rank in front of its name. These icons are emojis of the bot itself, not of the server. The bot makes the missing ones at its start, and they need no boosts. Until they are there, the messages come without them. The bot never deletes one, because older messages use it.

**Another name, number of points, picture or color for a rank:**

1. Put a square PNG of at least 64x64 pixels and at most 256 KB in `internal/ranks/pictures`.
2. Change the name, the points, the picture or the color of its line in `internal/ranks/ranks.go`. Never change the order of the lines. Pick a light shade as the color, because names stand on a dark background.
3. Open a pull request. Its checks name a picture that does not fit. After the merge the bot changes the existing role at its next start, so nobody loses a rank. New messages get the new icon, older ones keep the old one.

### Personal bests (PB)

- Players submit proofs with `/submit-pb` (screenshot + declared time).
- Only **improving** submissions are accepted (faster than the player's current record, or no record yet).
- Submissions land in the **proof queue** (`📸・pbs-and-splits` channel) for moderator review.
- Admins approve with ✅ or reject with ❌ on the proof post, also their own. The post of an approved proof turns green and keeps its picture, with the names and the points; a rejected one is removed. The log channel gets a message about every decision, and about a ✅ or ❌ that did not count. If a post still shows ✅ and ❌ after a click, take your reaction off and put it on again, or click the other one. The bot then finishes the decision that was made, whichever of the two you click, and never pays twice.
- After a ✅ or ❌ everyone on the team who is in the server gets a **private message** with the place and their points, or that it is not approved. For a drop split that is the sender. It comes once, right after the decision. Someone who takes no private messages gets none, and nobody else notices. The bot does not send it later if it stops at that moment.
- Approved proofs are stored in **Cloudflare R2** with a durable public URL on the leaderboard. The screenshot of an older PB stays when the player gets a faster one, because its post still shows it. Only the screenshot of a rejected proof is deleted.
- Optional **teammates** (up to 4, no bots) can be tagged on group PBs. A name that is typed without a real tag is refused. The bot warns the sender and the admins about a PB for a team without teammates, because then only the sender gets points.
- Leaderboards are grouped by activity (e.g. minigames, raids) with quick-link navigation at the bottom of the channel.

### Drop splits

- Members send in a drop that they shared with clan members with `/submit-split` (total value + screenshot that shows the drop and who they shared it with). Only the sender gets the points.
- The value can be written as `45m`, `1.2b` or `45,000,000`. The bot refuses a value that can mean two things. A split starts at 10M. There is no price lookup: the admin checks the value on the screenshot.
- A split waits in `📸・pbs-and-splits` and is approved or rejected like a PB, and the sender hears the result in a private message. The screenshot of a rejected split is deleted.

### Automation

On a schedule the bot:

- **Rollover** — completes expired weeks, pays points, and starts the next BOTW/SOTW together (Sunday 00:00 UTC).
- **Quarter bonus** — pays the top 3 after the last week of a quarter is paid.
- **First week** — starts the boss and the skill where they do not run.
- **Weekly polls** — posts the polls on Friday and opens their channel, closes it and ends them on Sunday 00:00 UTC, and reads the final votes.
- **Ranks** — gives everybody in the server the role of their rank and posts rank-ups in the log channel.
- **Hourly snapshots** — refreshes hiscore data for active competitions and updates the weekly post.
- **Pending starts** — creates initial snapshots when a competition's start time arrives.
- **Admin messages** — tells the log channel about problems in red, once per problem and once when it is solved, and reminds admins once a day of proofs that wait longer than 24 hours. Before that reminder it closes the waiting proofs whose post was deleted, and tells the log channel which ones.
- **Missing accounts** — DMs players whose account is not on the hiscores, with a button to change its name. The log channel hears once whose account it is, and the message about a new week names the ones that are still missing.

When the bot joins a server it **auto-creates** its category, channels, and leaderboard messages. When removed from a server it **purges** that guild's data.

## Discord channels

The bot creates and maintains one category, `╔═══Clan Competition═══╗`, with these four channels. Members can read them but not type or start threads.

| Channel | Purpose |
|---------|---------|
| `📊・leaderboards` | The weekly post, and the winners of each quarter |
| `🗳️・weekly-vote` | The two polls. Members see it from Friday to Sunday 00:00 UTC, while they can vote |
| `📸・pbs-and-splits` | Proof queue: PBs and drop splits that wait for review, and the approved ones, with their pictures |
| `🏅・pb-leaderboard` | PB category boards and quick links |

The channel for admin messages is the one that admins choose with `/setup-logging-channel`. The bot never moves, renames or deletes it.

**Threads:** at its start and after a week change the bot denies @everyone Create Public Threads, Create Private Threads and Send Messages in Threads in these channels. A right that an admin allowed or denied there stays, and so do all other rights. Discord refuses this if the bot does not have those rights itself; then there is only a line in the program log, and an admin can deny them by hand. The bot leaves the channel for admin messages alone, also if it is one of the four.

**The channel for the vote:** the bot hides it by denying @everyone View Channel there, and opens it by giving that right the value that it has in its other channels. All other rights stay as they are. For this it needs Manage Roles. If Discord refuses it, the log channel says so once, the bot keeps trying, and members can see the channel all the time. Messages from a time when it was the channel for admin messages stay in it, so members can read them when it opens on Friday.

A channel or message that was deleted by hand is made again. If Discord gives another error, the bot leaves it and tries again later.

The bot needs these permissions: Manage Channels, Add Reactions, View Channels, Send Messages, Manage Messages (to remove the messages Discord posts about poll results), Embed Links, Attach Files, Read Message History, Manage Roles and Send Polls. Its own role must be above the ten rank roles in the server settings.

It also needs **Server Members Intent**, a switch in the [developer portal](https://discord.com/developers/applications) on the page **Bot** of the application. Without it the bot can't see who is in the server: it still works, but only people who used the bot, were tagged on a PB or got points have a rank role, and whoever leaves the server stays on the lists. The log channel says so.

**Updating from a version with BOTW and SOTW channels:** `pb-leaderboard` and `pb-proofs` move into the new category, with their new names, and keep their messages. The new category gets the place of the old BOTW category. Once the new channels and the weekly post are there, the bot deletes `botw-weekly`, `botw-overall`, `sotw-weekly` and `sotw-overall`, and then the old categories if they are empty. A channel with a poll that is still needed stays until the new week starts.

**Updating from a version with the category `Clan Events`:** at its next start the bot gives the category and its channels the names above, from `events` or `weekly-boss-and-skill`, `submissions` or `pb-and-split-proofs`, and `pb-leaderboard`. Their messages, place and rights stay. A category or channel that an admin gave another name keeps it. The channel for the vote is new and stays hidden until the next Friday. Polls that are open during the update stay where they are: they count, and the bot removes them as always.

## Commands

### Everyone

| Command | Description |
|---------|-------------|
| `/accounts` | A card with your accounts for the boss and the skill of the week, and buttons to add, rename and remove them. Only you see it. Someone without an account gets the window to add some at once. |
| `/rank` | Show your own rank, total points, kills and XP of this week, and place in the quarter. Only you see the answer. |
| `/submit-pb` `category` `attachment` `time` `teammates?` | Send in a PB with a screenshot. Time format: `MM:SS.xx` or `H:MM:SS.xx`. |
| `/submit-split` `value` `attachment` `drop?` | Send in a drop that you split with clan members. Only you, who sends it in, get the points. |

### Administrators

| Command | Description |
|---------|-------------|
| `/force-next` `boss?` `skill?` | Choose next week's boss and/or skill. Before Friday there is then no poll for it; during the vote your pick wins. |
| `/addpoints` `user` `amount` | Add points to the total and the current quarter (negative to subtract, which can lower the rank). |
| `/setup-logging-channel` `channel` | Channel for admin messages: problems, reminders, rank-ups, reviews and new weeks. The bot posts a test message first; if that fails, the old channel stays. |

Admins can also use `/accounts` `user` to see and change the accounts of another member.

In [dev mode](#configuration) there are two more admin commands: `/dev-jump` `to` moves the clock of the bot forward to the next Friday or Sunday 00:00 UTC, and `/dev-players` `action` adds or removes 12 test players. See [DEPLOY.md](DEPLOY.md#the-dev-bot).

The review of PBs and drop splits uses **message reactions** (not slash commands): ✅ to approve, ❌ to reject, only on posts in `📸・pbs-and-splits` and only by server administrators.

## Bosses, skills and their pictures

The bosses and skills are in Firebase, in the **server template** of Remote Config. A change needs no merge and no restart. Both bots read the same template.

1. Open the project in the [Firebase console](https://console.firebase.google.com/), go to **Remote Config** and choose the **Server** template, not the client one.
2. Edit the parameter `osrs_bosses` for a boss or `osrs_skills` for a skill. Each is a JSON list with one block per boss or skill. Copy a block, put a comma between the blocks, and change the fields.
3. Click **Publish changes**. The bot can pick a new boss or skill from the next vote or week on.

A boss in `osrs_bosses`:

```json
{
  "name": "Dagannoth Kings",
  "bosses_to_track": ["Dagannoth Prime", "Dagannoth Rex", "Dagannoth Supreme"],
  "threshold_kc": 50,
  "points_per_kc": 1,
  "image_url": "https://oldschool.runescape.wiki/images/Fighting_Dagannoth_Kings.png"
}
```

| Field | Example | Meaning |
|---|---|---|
| `name` | `"Dagannoth Kings"` | The short name, in the poll and on **My rank**. Do not change it for a boss that was played before: its history goes by this name. |
| `bosses_to_track` | `["Dagannoth Prime", "Dagannoth Rex"]` | The names on the hiscores, spelled exactly like there. The kills count together. |
| `threshold_kc` | `50` | The goal in kills. |
| `points_per_kc` | `1` | Only for an older version of the bot. |
| `image_url` | `"https://oldschool.runescape.wiki/images/Fighting_Dagannoth_Kings.png"` | The picture on the card. May be left out. |

A skill in `osrs_skills`:

```json
{
  "name": "Fishing",
  "xp_threshold": 300000,
  "points_per_xp": 0.001,
  "image_url": "https://oldschool.runescape.wiki/images/Fishing_icon_%28detail%29.png"
}
```

| Field | Example | Meaning |
|---|---|---|
| `name` | `"Fishing"` | The name on the hiscores. |
| `xp_threshold` | `300000` | The goal in XP, without dots or commas. |
| `points_per_xp` | `0.001` | Only for an older version of the bot. |
| `image_url` | `"https://oldschool.runescape.wiki/images/Fishing_icon_%28detail%29.png"` | The picture on the card. May be left out. |

**To change a picture**, change `image_url` and publish. The weekly post shows it within about an hour, also in the week that runs.

- The link must start with `https://` and be the picture itself, not the page of the wiki. On the wiki, click the picture, then right-click the large one and choose **Copy image address**. Open the link in a new tab: you must see only the picture.
- With a link that does not work, the weekly post simply comes without that picture. The program log has a line about a link that is not a full address or that Discord refuses.

## Configuration

Environment variables (typically via `.env` on the host — see [DEPLOY.md](DEPLOY.md)):

| Variable | Required | Description |
|----------|----------|-------------|
| `DISCORD_TOKEN` | Yes | Discord bot token |
| `GOOGLE_APPLICATION_CREDENTIALS` | Yes | Path to Firebase service account JSON (Remote Config for boss/skill/PB definitions) |
| `R2_ACCOUNT_ID` | Yes | Cloudflare account ID for proof storage |
| `R2_ACCESS_KEY_ID` | Yes | R2 access key |
| `R2_SECRET_ACCESS_KEY` | Yes | R2 secret key |
| `R2_PUBLIC_BASE_URL` | Yes | Public base URL for proof images |
| `R2_BUCKET` | No | Bucket name (default: `pb-challenge`) |
| `DATABASE_PATH` | No | SQLite path (default: `osrs_events.db`) |
| `LOG_FILE` | No | Rotating log file path (default: `logs/app.log`) |
| `POINTS_START` | No | The first week in which the boss and the skill pay points, as the date of its Sunday, such as `2027-02-07`. Not set: the boss and the skill pay no points. PBs and drop splits always pay. Another day than a Sunday stops the bot at startup |
| `DEV_MODE` | No | `true` runs the bot as the dev bot: it adds `/dev-jump` and `/dev-players`, needs no `R2_*` settings and ignores them, and proofs keep their Discord link |

Verify R2 connectivity: `go run cmd/r2-check/main.go`

## Development

```bash
# Run locally
make run

# Build binary
make build

# Run tests
go test ./...

# Optional: Firebase Remote Config integration test (needs valid credentials)
go test ./internal/firebase/...
```

CI runs `make check` (`go vet`, `staticcheck` and `go test`) on every pull request and every push to `develop` or `main`. After the checks pass, it also builds the Docker image. A push to `develop` publishes it to GHCR as `:dev`, a push to `main` as `:latest`, both also with the commit as tag. Pull requests only build it. The Firebase integration test skips automatically when credentials are not configured.

Open pull requests against `develop`.

## Deployment

Both bots run in Docker on a Linux host, and Watchtower updates them. A merge into `develop` updates the dev bot in a private server; a merge of `develop` into `main` updates the clan bot. See [DEPLOY.md](DEPLOY.md).

## Further reading

- [.cursor/rules/osrs-events.mdc](.cursor/rules/osrs-events.mdc) — Cursor agent context (always applied)
- [AGENTS.md](AGENTS.md) — agent orientation for compound-engineering skills
- [CONCEPTS.md](CONCEPTS.md) — domain terminology
- [docs/solutions/](docs/solutions/) — documented solutions to past problems
- [docs/adr/0001-durable-pb-proof-storage.md](docs/adr/0001-durable-pb-proof-storage.md) — why PB proofs use R2
