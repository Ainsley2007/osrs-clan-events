# Deploying osrs-events (NUC + Watchtower)

This describes how to run the clan bot and the dev bot on your Linux NUC and have them update automatically when you merge.

## Flow

| Branch | Image | Container on the NUC | Discord server |
|---|---|---|---|
| `develop` | `:dev` | `osrs-events-dev` | the private server of the owner |
| `main` | `:latest` | `osrs-events` | the clan |

1. Open a pull request to `develop`. **GitHub Actions** checks it and test-builds the image, but publishes nothing.
2. **Merge** it. GitHub Actions publishes the image to GitHub Container Registry (GHCR) as `:dev`, and with the short commit SHA as tag.
3. **Watchtower** on the NUC sees the new `:dev` image and restarts the dev bot. The clan bot does not change. Try the change in the private server.
4. [Go live](#go-live): merge `develop` into `main`. The same happens with `:latest` and the clan bot.

Builds of one branch wait for each other, so the newest merge normally ends up as `:dev` or `:latest`. If several merges are waiting, only the newest of those is built. GitHub does not promise the order of merges that are only seconds apart, so leave some time between them or check which commit was built last. Do not use "Re-run" on an old build of `develop` or `main`: that puts the old image back.

### Go live

Open a pull request from `develop` to `main` and merge it with **Create a merge commit**, not with a squash. After a squash Git no longer knows that `main` has the changes of `develop`, and the next pull request shows them again, with conflicts.

**First copy the database.** Watchtower starts the new version by itself, and that version changes the live database at its first start. On the NUC, before you merge:

```bash
cd ~/osrs-events
docker stop osrs-events
cp data/osrs_events.db osrs_events.before.db
docker start osrs-events
```

The bot must be stopped while you copy; then this one file is everything. Also write down the short SHA (7 characters) of the newest commit on `main`: that is the tag of the image that runs now.

Everybody starts at 0 points in the new version. Points from before the launch are not kept: nobody sees them any more, and the old totals of someone who is not in the server are deleted. Only the copy still has them.

The boss and the skill of the week pay no points until `POINTS_START` is set. PBs and drop splits pay without it, from the first approval. Choose the first week that pays, add the date of its Sunday to `~/osrs-events/.env`, for example `POINTS_START=2027-02-07`, and [recreate the container](#2-create-app-directory-and-put-configsecrets-there). The boards then show the day.

At its first start the new version makes the category `╔═══Clan Competition═══╗` in the place of the old BOTW category. `pb-leaderboard` and `pb-proofs` move into it and get their new names, `🏅・pb-leaderboard` and `📸・pbs-and-splits`, with their messages and rights. `📊・leaderboards` and `🗳️・weekly-vote` are new. Members see the channel for the vote only from Friday to Sunday, while they can vote. Polls that are open at that moment stay in their old channel and still count. If no boss or skill runs, the bot starts the week by itself.

The pictures of the bosses and skills come from the field `image_url` in Firebase; [the README](README.md#bosses-skills-and-their-pictures) tells how to fill it in. Older versions ignore that field, so you can do it before the update. Without it the cards have no picture.

The new version also tries to keep threads out of its four channels. Discord may refuse that last part, because the invite has no rights for threads. Then the log of the container has a line `Members can start threads`, and an admin can deny the three rights for threads to @everyone by hand.

The bot makes ten rank roles and gives everybody in the server one of them, also people without an account. For that, turn on **Server Members Intent** in the [developer portal](https://discord.com/developers/applications), on the page **Bot**. Do this once for each application: the clan bot and the dev bot. The bot tries again about every 10 minutes, so it needs no restart. While it is off, the bot can't see who is in the server: only people who use the bot, are tagged on a PB or get points have a role, someone who leaves stays on the lists, and the log channel says so. In the server settings under **Roles**, the bot needs Manage Roles, and its own role must be above the ten. If that is not so, the log channel says it. The first time it also says how many members got a rank; there is no post per member. In a big server that first time takes some minutes, and the rest of the bot goes on meanwhile.

After an urgent fix that went straight to `main`, merge `main` back into `develop`. Otherwise the dev bot misses the fix.

### Go back to the version before

1. In `~/osrs-events/docker-compose.prod.yml`, replace `latest` in the line `image:` by the SHA that you wrote down. Watchtower then leaves the bot on that version.
2. Put the copy back and recreate the container. Everything that the bot saved after the copy is gone then; the newer database stays next to it.

   ```bash
   cd ~/osrs-events
   docker stop osrs-events
   mv data/osrs_events.db osrs_events.after.db
   cp osrs_events.before.db data/osrs_events.db
   docker compose -f docker-compose.prod.yml up -d --force-recreate
   ```

This does not change Discord back: new channels, names and rank roles stay. When the problem is solved, put `latest` back and recreate the container again.

## How secrets and data are handled

Nothing sensitive or runtime-specific goes into the image. Everything lives on the NUC and is passed in at run time:

| What | Where on NUC | How the container sees it |
|------|----------------|---------------------------|
| **`.env`** | `~/osrs-events/.env` | `env_file: - .env` — Docker injects those variables into the container. The file is never copied into the image. |
| **`firebase-credentials.json`** | `~/osrs-events/firebase-credentials.json` | Mounted read‑only into the container at `/app/firebase-credentials.json`. Set `GOOGLE_APPLICATION_CREDENTIALS=/app/firebase-credentials.json` in `.env`. |
| **R2 proof storage** | `~/osrs-events/.env` | Cloudflare R2 credentials and public bucket URL for durable PB proof images (see below). |
| **DB file** | `~/osrs-events/data/osrs_events.db` | The directory `./data` is mounted at `/app/data`. The app uses `DATABASE_PATH=/app/data/osrs_events.db`. The file is created on first run and persists across container restarts and image updates. |

Result: you keep one copy of `.env` and `firebase-credentials.json` on the NUC; the DB grows in `./data`. No secrets in the image, no manual copy‑paste into the container.

---

## One-time setup of the clan bot on the NUC

### 1. Log in to GHCR (if the image is private)

```bash
echo $GITHUB_PAT | docker login ghcr.io -u YOUR_GITHUB_USERNAME --password-stdin
```

Use a [GitHub Personal Access Token](https://github.com/settings/tokens) with `read:packages`. If the GHCR package is **public** (repo → Package → Package settings → Change visibility), you can pull without logging in; otherwise use the PAT on the NUC.

### 2. Create app directory and put config/secrets there

```bash
mkdir -p ~/osrs-events/data
cd ~/osrs-events
```

**Create `.env`** (same directory as `docker-compose.prod.yml`), with at least:

```env
DISCORD_TOKEN=your_discord_bot_token
GOOGLE_APPLICATION_CREDENTIALS=/app/firebase-credentials.json
R2_ACCOUNT_ID=your_cloudflare_account_id
R2_ACCESS_KEY_ID=your_r2_access_key_id
R2_SECRET_ACCESS_KEY=your_r2_secret_access_key
R2_BUCKET=pb-challenge
R2_PUBLIC_BASE_URL=https://pub-xxxxx.r2.dev
```

**R2 setup (one-time in Cloudflare):**

1. Create an R2 API token with Object Read & Write on the `pb-challenge` bucket.
2. Enable public access on the bucket and copy the `r2.dev` base URL for `R2_PUBLIC_BASE_URL`.
3. Find your account ID in the Cloudflare dashboard (R2 overview) for `R2_ACCOUNT_ID`.

PB approvals persist proof images to R2 at moderation time. The bot will not start until all `R2_*` variables are set.

**After changing `.env`**, recreate the container so Docker reloads env vars — `docker restart` is not enough:

```bash
docker compose -f docker-compose.prod.yml up -d --force-recreate
```

To verify R2 vars reached the running container (prints set/MISSING only, not values):

```bash
docker exec osrs-events sh -c 'for k in R2_ACCOUNT_ID R2_ACCESS_KEY_ID R2_SECRET_ACCESS_KEY R2_BUCKET R2_PUBLIC_BASE_URL; do eval "v=\$$k"; if [ -n "$v" ]; then echo "$k=set"; else echo "$k=MISSING"; fi; done'
```

**Copy your Firebase key file** into that directory as `firebase-credentials.json`:

```bash
cp /path/to/your/firebase-service-account.json ~/osrs-events/firebase-credentials.json
```

The **DB file** will appear automatically at `./data/osrs_events.db` the first time the app runs; you don’t create it by hand.

**Recommended layout on the NUC:**

```
~/osrs-events/
├── docker-compose.prod.yml   # you copy or git-clone this repo’s file
├── .env                      # you create: DISCORD_TOKEN, GOOGLE_APPLICATION_CREDENTIALS, etc.
├── firebase-credentials.json # you copy your Firebase service-account JSON here
└── data/                     # created by mkdir; DB appears here on first run
    └── osrs_events.db        # created automatically
```

### 3. Use the production compose file

Edit `docker-compose.prod.yml` and replace `OWNER/REPO` with your GitHub org/repo in **lowercase**, e.g.:

`ghcr.io/myuser/osrs-events:latest` → `image: ghcr.io/myuser/osrs-events:latest`

Then:

```bash
docker compose -f docker-compose.prod.yml up -d
```

This runs the **published** image (no local build). Watchtower will only update this container if you use that same image name and tag (e.g. `latest`).

### 4. Watchtower

Ensure Watchtower is running and can reach the registry. If you use labels, add to the osrs-events service:

```yaml
labels:
  - "com.centurylinklabs.watchtower.enable=true"
```

Otherwise Watchtower usually monitors all running containers. It will pull `ghcr.io/<owner>/<repo>:latest` and restart the osrs-events container when the digest changes.

**Give the bot time to shut down.** On SIGTERM the bot finishes any rollover already in progress before exiting (see `stop_grace_period: 2m` in the compose file). Watchtower stops containers with its own timeout, which defaults to 10s, after which the container is killed. Raise it to match, e.g. `--stop-timeout 2m` or `WATCHTOWER_TIMEOUT=2m` on the Watchtower container. An idle bot still exits immediately, so this does not slow down normal deploys.

## The dev bot

The dev bot is a second bot with its own Discord token, database and logs. `DEV_MODE=true` in `docker-compose.dev.yml` does three things:

- PB proofs keep their Discord link. The bot never uses the R2 bucket of the clan, even if R2 settings are present. Discord links stop working after a while, so old screenshots disappear.
- Admins get `/dev-jump`, see below.
- Admins get `/dev-players`, see below. Real accounts still use the real hiscores.

It reads the same bosses, skills and goals from Firebase as the clan bot. A change there shows on both bots.

### One-time setup

1. In the [Discord developer portal](https://discord.com/developers/applications), create a second application with a bot and copy its token. On the page **Bot**, also turn on **Server Members Intent**. Invite it to your private server, and only there, with this link. Fill in the application ID from the portal:

   ```
   https://discord.com/oauth2/authorize?client_id=<application id>&scope=bot%20applications.commands&permissions=562950221982800
   ```

   The number stands for only the rights the bot needs: Manage Channels, Add Reactions, View Channels, Send Messages, Manage Messages, Embed Links, Attach Files, Read Message History, Manage Roles and Send Polls. Do not give it Administrator: then a missing right shows up on the dev bot before it does on the clan server.
2. On the NUC, create a folder **next to** `~/osrs-events`. Do not reuse the folder of the clan bot: the dev bot would then use the database of the clan.

   ```bash
   mkdir -p ~/osrs-events-dev/data ~/osrs-events-dev/logs
   ```

3. Copy `docker-compose.dev.yml` into that folder. On your PC, in the folder of this repo (`nuc` is the SSH name of the NUC):

   ```bash
   scp docker-compose.dev.yml nuc:~/osrs-events-dev/
   ```

4. On the NUC, create `.env` in an editor. Do not use `echo`: the token would end up in the shell history.

   ```bash
   nano ~/osrs-events-dev/.env
   ```

   Put in one line and save:

   ```env
   DISCORD_TOKEN=token_of_the_dev_bot
   ```

   Then make the file readable only for you:

   ```bash
   chmod 600 ~/osrs-events-dev/.env
   ```

   The Firebase key is read from `~/osrs-events/firebase-credentials.json`, so there is no second copy.
5. Start it:

   ```bash
   cd ~/osrs-events-dev
   docker compose -f docker-compose.dev.yml up -d
   ```

6. In Discord, make a text channel for the log messages, because `/setup-logging-channel` needs a channel that already exists. The bot must be able to see it and send messages in it; it posts a test message and tells you if that fails. Then run `/setup-logging-channel` with that channel, and add an account with `/accounts`. The week starts by itself, also without an account.

The Watchtower that already runs updates the dev bot too. Do not add a second one.

### Jump to Friday or Sunday

`/dev-jump` moves the clock of the bot forward to the next Friday or Sunday 00:00 UTC. From there the clock runs on normally. Within a minute the bot does what is due:

- **Friday**: the polls for the next week open, and members see `🗳️・weekly-vote`.
- **Sunday**: the polls close, that channel is hidden again and the new week starts. After the last week of a quarter there is also a post with its winners.

Wait until the bot has done that before you jump again. A jump to Friday on a Friday or Saturday goes to the Friday after that: the running week ends first, then the next polls open. The clock only goes forward, and a jump survives a restart and an update.

Discord itself does not jump. The countdown in the weekly post takes that into account, but the time left on a poll that was already open looks too long after a jump. That is fine: the bot ends the poll itself.

### Test players

`/dev-players` with `add` makes 12 made-up members join the running week, with `remove` they disappear again with everything stored about them. Their kills and XP follow the clock of the bot and grow at 00:00 UTC, so a `/dev-jump` gives them gains. The weekly post follows within about a minute.

Everyone has a fixed pace per week, so a full week from Sunday to Sunday shows every rule:

- Bram and Cleo share the second place for the boss, Cleo and Dirk the third place for the skill.
- Iris ends just under the minimum, Jaap reaches it only with two accounts together.
- Kim only does skills, Luuk does nothing.

They get ranks too, in the messages about new ranks with their names, and they can win a quarter, but they have no roles and get no notifications, because they do not exist on Discord.

In a week that they join halfway they gain less, so fewer of them reach the minimum. Points of a week go to the quarter in which it started: after a jump over the start of a quarter the leaderboard is empty.

### Start over with an empty dev bot

1. Stop the bot and delete its data. This also deletes the saved jump, so the bot is back at the real time. Check the folder first: `~/osrs-events/data` is the clan.

   ```bash
   cd ~/osrs-events-dev
   docker compose -f docker-compose.dev.yml down
   sudo rm -r ~/osrs-events-dev/data
   ```

2. In your private server, delete the category `╔═══Clan Competition═══╗`, its four channels and the ten rank roles. The bot makes new ones and does not reuse the old ones.
3. Start the bot with `docker compose -f docker-compose.dev.yml up -d`, and do step 6 of the setup again. The bot starts a week by itself within a minute or so.

## Summary

| Step | Where |
|------|--------|
| PR to `develop`, then `develop` → `main` | GitHub |
| Check, build and publish the image | `.github/workflows/build-and-push.yml` |
| Run the clan bot on the NUC | `docker-compose.prod.yml` |
| Run the dev bot on the NUC | `docker-compose.dev.yml` |
| Auto-update on new image | Watchtower |
