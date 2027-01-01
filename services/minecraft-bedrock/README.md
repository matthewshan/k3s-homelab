# Minecraft Bedrock server

A Bedrock Dedicated Server (BDS) via [`itzg/minecraft-bedrock-server`](https://github.com/itzg/docker-minecraft-bedrock-server), with live backups by [Bedrockifier](https://github.com/Kaiede/Bedrockifier).
The design, decisions and test results are in [`docs/plans/minecraft-bedrock-server-plan.md`](../../docs/plans/minecraft-bedrock-server-plan.md).

Status: server, backups, add-ons, allow-list and console joining (MCXboxBroadcast) are in place. Players connect to gameplay through a playit.gg tunnel, so no router port forward is needed. Offsite backups to Google Drive run after each backup (see "Offsite backups").

## What runs here

| Piece | What it does |
|---|---|
| `deployment.yaml` → `bds` | BDS, `VERSION=LATEST`, survival / easy, world `survival`, **keepInventory on, mobGriefing on, coordinates shown**. A `postStart` hook re-applies the gamerules on every start and sets the time to morning; to add a gamerule, add another `send-command gamerule …` line there. Listens on TCP 19132 (NetherNet signaling) and UDP 19132 (gameplay). |
| `deployment.yaml` → `prestart-snapshot` | Init container. Before every start it tars the world to `prestart/` on the backups volume and keeps the last 7. The server is stopped at that point, so the copy is consistent. This is the rollback point before a BDS upgrade. |
| `deployment.yaml` → `restore-world` | Init container. Restores a backup when one was requested (see "Restoring"); otherwise does nothing. See `restore-world.sh`. |
| `deployment.yaml` → `install-addons` | Init container. Installs the pinned add-ons (Modern Furniture 14.6, Farmer's Delight 5.0.5) from the authors' own sources, checksum-verified, cached in `/data/addons`, and registers them with the world. See `install-addons.sh`. |
| `deployment.yaml` → `install-pause-pack` | Init container. Installs our own small behavior pack (`pause-when-empty.js`), which stops day/night and weather while nobody is online, and adds teleport commands for everyone (`player-teleport.js`, see "Teleporting"). The server itself keeps running, because it has to be up for anyone to join. If you remove the pack, run `gamerule dodaylightcycle true` and `gamerule doweathercycle true` once, or the clock may stay stopped. |
| `deployment.yaml` → `bedrockifier` | Live `.mcworld` backups every 6h via the SSH console (`save hold` / `save query` / `save resume`). Keeps all for 3 days, then daily up to 7 days, and never fewer than 4. |
| `cronjob-nightly-restart.yaml` | 03:00 America/Detroit restart. Also sets the 6-hour backup rhythm (Bedrockifier counts from each start). Triggers the snapshot and picks up new BDS releases, which consoles install automatically. |
| `cronjob-backup-watch.yaml` | Every 2h. Alerts if the newest `.mcworld` is 13h old or more (two missed backups). Posts to Discord when Secret `minecraft-bedrock-alerts` exists; otherwise it only logs. |
| `cronjob-health-watch.yaml` | Every 5 min (`health-watch.sh`). Posts to Discord when the server is not ready for 10 min (and when it is back), when the nightly restart failed or has not run for 26h, when the broadcaster restarted (at most once an hour), and when a new Minecraft version is out (and once the server runs it). Each alert is sent once; what was sent is kept as `minecraft-alerts/*` annotations on the CronJob. |
| `cronjob-offsite.yaml` | Copies backups to Google Drive 30 min after each backup and thins the copies there (see "Backups"). Script: `offsite-backup.sh`. |
| `cronjob-restore.yaml` | Two suspended CronJobs you start by hand: `minecraft-restore-request` (see "Restoring") and `minecraft-restore-drill` (see "Restore drill"). Script: `fetch-backup.sh`. |
| `broadcaster.yaml` | MCXboxBroadcast on a separate Microsoft account. Shows the server in console players' Friends tab and relays their join to BDS. Config in `broadcaster-config.yml`. `run-broadcaster.sh` and a liveness probe restart it when it loses its Xbox session and doesn't recover in about 90 seconds. |
| `playit.yaml` | playit.gg agent. Public UDP address `147.185.221.221:36925` (`edu-pencil.tun.ply.gg`), forwarded to `192.168.1.196:19132`. BDS tells every client to use it for gameplay. If the tunnel is recreated, update `SERVER_PUBLIC_IP` and `SERVER_UDP_PORTS` in `deployment.yaml`. |
| `external-secret-offsite.yaml` | Google Drive login for the offsite copy, from Infisical (`minecraft-offsite-drive-*`). |
| `external-secret-allowlist.yaml` | Allow-list gamertags from Infisical (`minecraft-allowlist-users`), kept out of this public repo. |
| `external-secret-ops.yaml` | Operators' XUIDs from Infisical (`minecraft-ops`). |
| `networkpolicy.yaml` | Cilium egress rules. BDS, playit and the broadcaster may reach DNS and the public internet; playit and the broadcaster may also reach BDS, and BDS may send UDP to home-network players. Other in-cluster Services and the LAN are denied. Ingress is not restricted. The namespace also enforces the Pod Security `baseline` level. |
| `service.yaml` | LoadBalancer `192.168.1.196`, TCP+UDP 19132. playit forwards to it, and home or Twingate clients use it for the TCP join request. |

## Joining

- **Any device, anywhere (the only way on Switch, Xbox and PlayStation):** add the broadcaster's Xbox account as a friend (Switch and PlayStation: from Minecraft's friends screen, signed in with your Microsoft account). Then **Play → Friends** and join the server listed there.
- **Phone or PC at home:** **Play → Servers → Add Server**, address `192.168.1.196`, port `19132`.
- **Phone or PC away from home:** use the Friends tab as above. **Add Server** also works, but only with the Twingate client connected (resource `minecraft-bedrock`).

Every player must be on the allow-list: Infisical key `minecraft-allowlist-users`, gamertags separated by commas (`Name1,Name2`). After changing it, restart the server (or wait for the 03:00 restart).

Common reasons a friend can't join: Xbox privacy settings block multiplayer or cross-network play (child accounts especially), their gamertag isn't on the allow-list, or Switch Online / PlayStation Plus has lapsed.

### Teleporting

Every player can use these in chat, no operator needed:

- `/tpto <player>`: go to another player, in any dimension. They get a message, but aren't asked first.
- `/tppos <x y z>`: go to coordinates in the current dimension.

The built-in `/tp` stays operator-only, because it can also move other players.

### Gamerules

The `postStart` hook in `deployment.yaml` sets `keepinventory`, `mobgriefing` and `showcoordinates` on every start, including the nightly restart. Changing one of these in the game lasts only until then, so change it in `deployment.yaml` too. Any other gamerule is saved in the world and stays as you set it, except `dodaylightcycle` and `doweathercycle`, which the pause pack controls.

### World spawn and always-on chunks

Both are saved in the world, not in these manifests, so restarts keep them and backups include them. Set on 2027-01-01:

- World spawn: `2514 76 -967`, the surface above the base. Players without a bed spawn within 10 blocks of it (gamerule `spawnradius`).
- Ticking area `main_base`: a circle 4 chunks around the base that stays loaded with nobody nearby or online. Mobs still need a player close by to spawn.

Run these again, as an operator in chat, after restoring a backup from before 2027-01-01 15:57 (Detroit time) or starting a new world:

```
/setworldspawn 2514 76 -967
/tickingarea add circle 2514 52 -967 4 main_base
```

Check with `/tickingarea list all-dimensions`; remove with `/tickingarea remove main_base`. Give `setworldspawn` a real height: the server doesn't look for the surface itself.

### Broadcaster sign-in

The first start (and any expired session) prints a device code:

```sh
kubectl -n minecraft-bedrock logs deploy/minecraft-broadcaster | grep -iE "code|microsoft.com/link"
```

Open https://www.microsoft.com/link, enter the code and sign in with the **broadcaster** account, not your own. The code works for 5 minutes; after that the pod restarts and prints a new one. A successful sign-in logs `Creation of Xbox LIVE session was successful!` and is saved on the `minecraft-broadcaster` volume.

### Add-ons

Pinned in `install-addons.sh`. To update one, change its URL, sha256 and version there. If a download fails, the installed versions stay in place. Removing an add-on from a world that uses its blocks removes those blocks, so take a backup first.

## Maintaining

### What restarts the server

Merging to `main` deploys by itself; Argo CD takes up to about 10 minutes to pick it up. A restart kicks everyone off for a minute or two, so check who's online first (`send-command list`, below). These cause one:

- Any change to the pod template in `deployment.yaml`, or to `bedrockifier.yml`, the install scripts, `restore-world.sh` or the pause pack (their ConfigMap names change with their content).
- The nightly restart (03:00).
- An image update in `deployment.yaml`. These are manual today. Renovate is configured (`.github/renovate.json5`) but had never opened a PR or commit here as of 2026-12-23. If it's ever turned on, its config merges minor, patch and digest updates straight to `main`, so it could restart the server at any time.

Changing only `broadcaster.yaml`, `broadcaster-config.yml`, `run-broadcaster.sh` or `playit.yaml` restarts just that piece. A playit restart still interrupts everyone's game.

To restart by hand: `kubectl -n minecraft-bedrock rollout restart deploy/minecraft-bedrock`

### Add a friend

1. Add their gamertag to Infisical key `minecraft-allowlist-users`. **No spaces after commas**: a space becomes part of the name. Copy the gamertag exactly as Minecraft shows it, including any number at the end. `Name:XUID` also works, but then every entry must use that form.
2. The Secret syncs within an hour. To sync now:

   ```sh
   kubectl -n minecraft-bedrock annotate externalsecret minecraft-bedrock-allowlist force-sync=$(date +%s) --overwrite
   ```

3. Restart the server after the sync. It reads the list only at startup.
4. They add the broadcaster's Xbox account as a friend, in the game or at `https://www.xbox.com/play/user/<broadcaster gamertag>`. It accepts by itself. Their first join downloads the add-ons and can take a few minutes.

### Change players without a restart

```sh
mc() { kubectl -n minecraft-bedrock exec deploy/minecraft-bedrock -c bds -- send-command "$*"; }
mc 'allowlist add "Name"'      # or: allowlist remove "Name"
mc 'op "Name"'                 # or: deop "Name"
mc changesetting allow-cheats true   # until the next restart; ALLOW_CHEATS in deployment.yaml makes it stick
```

**These last only until the next restart.** Every start rebuilds both lists from Infisical, so change the keys there too:

- Allow-list: `minecraft-allowlist-users`, gamertags.
- Operators: `minecraft-ops`, Xbox user IDs (XUIDs) separated by commas, no spaces. The server log shows a player's XUID when they join (`Player connected: Name, xuid: …`).

### After a Minecraft update

- **Server:** updates itself at the next restart (`VERSION=LATEST`). If players get a version mismatch before that, restart it by hand.
- **Broadcaster:** needs a release that supports the new version. Update it by hand: copy the newest `latest` digest from https://github.com/MCXboxBroadcast/Broadcaster/pkgs/container/standalone into `broadcaster.yaml` and merge. Do this first if the Friends tab stops working after a Minecraft update.
- **Add-ons:** check that both still load. `Pack Stack` in the server log should list Farmer's Delight and Modern Furniture. Update them in `install-addons.sh` if not.

### If the playit address changes

This happens if the tunnel is deleted and recreated. The tunnel must be a custom **UDP** tunnel to `192.168.1.196`, port `19132`; playit's Minecraft Bedrock tunnel types don't work with this server directly. In `deployment.yaml`, set `SERVER_PUBLIC_IP` to the new IP (a hostname isn't accepted) and `SERVER_UDP_PORTS` to `"<public port>:19132"`.

To stop using playit, set them to `192.168.1.196` and `"19132"`. Only home and Twingate players can join then.

### Troubleshooting

A join has two parts: a TCP join request, then gameplay over UDP. For Friends tab players, the broadcaster passes on the join request and playit carries only the gameplay. Check in that order:

```sh
NS=minecraft-bedrock
kubectl -n $NS logs deploy/minecraft-broadcaster -c broadcaster | grep Relayed   # did the join request arrive?
kubectl -n $NS logs deploy/minecraft-bedrock -c bds | grep Player                 # did the player connect and spawn?
kubectl -n $NS logs deploy/minecraft-playit --tail=20                             # is the tunnel up? (tunnel_count=1)
```

| Symptom | Likely cause |
|---|---|
| "Multiplayer Connection Failed"; `Relayed` in the broadcaster log but no `Player connected` | The server is giving out the wrong address, or playit is down. Compare `SERVER_PUBLIC_IP` and `SERVER_UDP_PORTS` with the tunnel, and check that the server restarted after the last change. |
| **Add Server** with the playit address stays on "Locating server" | Expected. The tunnel carries only UDP, and that screen needs TCP. Use the Friends tab. |
| The server isn't in anyone's Friends tab | The broadcaster is signed out, down, or lost its Xbox session (`Session is dead` in its log). It should restart itself within a few minutes. To do it by hand: `kubectl -n $NS rollout restart deploy/minecraft-broadcaster`, which doesn't affect players in the game. If its log shows a code, see "Broadcaster sign-in". |
| Nobody can join, including you | The allow-list is empty: check that ExternalSecret `minecraft-bedrock-allowlist` is synced. It blocks everyone when the list is missing. |
| Broadcaster logs `Failed to ping server, falling back to config values` | Harmless. Joins still work; the friends list shows the name and player count from `broadcaster-config.yml`. |
| Broadcaster fails with `Unable to access jarfile` | It isn't running as UID 1001, the image's own user. |
| An init container script works on your machine but fails here | The Alpine and curl images use BusyBox. For example, its `tar` honours only the last `-C`. Test with BusyBox. |

## Everyday commands

```sh
NS=minecraft-bedrock
kubectl -n $NS logs deploy/minecraft-bedrock -c bds -f            # server console output
kubectl -n $NS logs deploy/minecraft-bedrock -c bedrockifier       # backup runs
kubectl -n $NS exec deploy/minecraft-bedrock -c bds -- send-command list   # run a console command (output goes to the bds log)
kubectl -n $NS exec deploy/minecraft-bedrock -c bedrockifier -- ls -lt /data /data/prestart   # list backups
```

## Discord alerts

1. Create a webhook in Discord: channel → Edit Channel → Integrations → Webhooks.
2. Store the URL in Infisical as `minecraft-discord-webhook-url`.
3. `external-secret-alerts.yaml` turns it into Secret `minecraft-bedrock-alerts` (key `discord-webhook-url`).
4. Send a test message: in the Argo CD UI open CronJob `minecraft-alert-test`, then ⋮ → **Create Job**. Or:

   ```sh
   kubectl -n minecraft-bedrock create job --from=cronjob/minecraft-alert-test alert-test
   ```

## Backups

| Where | What | Kept |
|---|---|---|
| Backups volume, top level | Bedrockifier `.mcworld`, every 6h (about 03:05, 09:05, 15:05, 21:05) | all for 3 days, then 1 per day up to 7 days |
| Backups volume, `prestart/` | world tarball taken while the server is stopped, before every start (so daily at 03:00) | last 7 |
| Google Drive, folder `minecraft-bedrock-backups` | copies of both, uploaded 30 min after each backup | all for 3 days, 1 per day up to 7 days, 1 per week up to 4 weeks |

The backups volume is on the same disk as the world, so only the Google Drive copy survives a disk loss. The offsite job uses `rclone copy` (never `sync`) and never overwrites a file, so a wiped or griefed world can't wipe the offsite copies. It stops thinning if no recent backups reach Drive, so the last good copies are never aged out. It posts to Discord if it fails.

Backup files are named after when they were taken: `survival.20261223-030500.mcworld` (Detroit time) and `prestart/prestart-20261223-080000.tar.gz` (UTC).

## Offsite backups (Google Drive)

`cronjob-offsite.yaml` runs `offsite-backup.sh` in the rclone image. One-time setup, already done; repeat it only to use another Google account or project:

1. **Google Cloud** (console.cloud.google.com): create project `minecraft-backups`, enable the **Google Drive API**. In **Google Auth Platform**: Get started (External), then **Audience → Publish app**. It must say **In production**: in Testing mode Google expires the login after 7 days. Then **Clients → Create client**, type **Web application**, redirect URI `https://developers.google.com/oauthplayground`.
2. **Login token** (developers.google.com/oauthplayground): gear icon → **Use your own OAuth credentials** → client ID and secret. Scope `https://www.googleapis.com/auth/drive.file` → **Authorize APIs** → sign in (Advanced → Go to minecraft-backups) → **Exchange authorization code for tokens** → copy the **refresh token**.
3. **Infisical:** `minecraft-offsite-drive-client-id`, `minecraft-offsite-drive-client-secret`, `minecraft-offsite-drive-refresh-token`.
4. **Repo:** `external-secret-offsite.yaml` turns them into Secret `minecraft-offsite` (`rclone.conf` and `destination`). To pause the copies, set `suspend: true` in `cronjob-offsite.yaml` and merge. Argo CD self-heals, so suspending by hand with kubectl doesn't stick.
5. **Test run:**

   ```sh
   kubectl -n minecraft-bedrock create job --from=cronjob/minecraft-offsite-backup offsite-test
   kubectl -n minecraft-bedrock logs -f job/offsite-test
   ```

The `drive.file` scope only lets rclone see files it created, not the rest of the Drive. Thinned files go to the Drive trash for 30 days. If the job starts failing with `invalid_grant` (password change, revoked access, or the app was left in Testing), repeat step 2 and update the refresh token in Infisical.

## Restoring

A restore happens inside the server pod while BDS is stopped: the `restore-world` init container (`restore-world.sh`) runs after `prestart-snapshot` and before `install-addons`. **Don't scale the Deployment to 0**: Argo CD's self-heal scales it straight back up, in the middle of your restore.

`SOURCE` picks the backup:

| `SOURCE` | Backup |
|---|---|
| `list` | lists the backups on the volume and on Google Drive, restores nothing |
| `latest` | newest `.mcworld` on the backups volume |
| `survival.20261223-080500.mcworld` | that file on the backups volume |
| `prestart/prestart-20261223-030000.tar.gz` | a pre-start snapshot |
| `offsite` | newest `.mcworld` on Google Drive |
| `offsite:survival.20261223-080500.mcworld` | that file on Google Drive (also works with `prestart/…`) |

1. See what's there:

   ```sh
   NS=minecraft-bedrock
   kubectl -n $NS create job --from=cronjob/minecraft-restore-request restore-list --dry-run=client -o yaml \
     | sed 's|value: latest|value: list|' | kubectl apply -f -
   kubectl -n $NS logs -f job/restore-list
   ```

2. Request the restore (replace `latest` in the `sed` with your `SOURCE`). The job checks that the file is a valid world and puts a copy in `restore/` on the backups volume, so pruning can't delete it before the restart:

   ```sh
   kubectl -n $NS create job --from=cronjob/minecraft-restore-request restore-1 --dry-run=client -o yaml \
     | sed 's|value: latest|value: survival.20261223-080500.mcworld|' | kubectl apply -f -
   kubectl -n $NS logs -f job/restore-1        # expect "restore requested: …"
   ```

3. Restart the server. This kicks everyone off for about a minute:

   ```sh
   kubectl -n $NS rollout restart deploy/minecraft-bedrock
   kubectl -n $NS logs deploy/minecraft-bedrock -c restore-world   # expect "restored …"
   ```

   If it says `RESTORE FAILED`, the server started with the world it had, and the request is kept as `restore-request.failed-<time>` on the backups volume.

4. If the backup is from before 2027-01-01 15:57, set the spawn and always-on chunks again (see "World spawn and always-on chunks").

5. Undo: the replaced world is kept in `worlds/.before-restore` until the next restore, and the pre-start snapshot taken just before the restore has it too. Restore that snapshot the same way.

Finished jobs delete themselves after a day (`kubectl -n $NS delete job restore-1` to do it sooner).

**After a disk loss:** Argo CD recreates the volumes empty, and the server starts a brand-new world. Its backups go to Drive too, so `offsite` may pick the new, empty world. Use `list`, then `offsite:<file>` with the last backup from before the loss. Secret `minecraft-offsite` comes back from Infisical by itself.

**Rolling back a bad BDS upgrade:** each snapshot has a `prestart-<time>.server-version.txt` naming the BDS build it ran (e.g. `bedrock_server-1.26.71.1`). Set `VERSION` in `deployment.yaml` to that number (e.g. `1.26.71.1`) and merge. If the new version already opened the world, also restore the snapshot from before the upgrade. Consoles auto-update and can't join an older server, so treat this as temporary.

## Restore drill

`minecraft-restore-drill` restores a backup into a throwaway volume, installs the add-ons the same way the server does, starts a second BDS on it and checks that world `survival`, both add-ons and the pause pack load. Nobody can join it, and the live server isn't touched. It needs about 500 MB of RAM for a few minutes, so run it when nobody is playing.

```sh
NS=minecraft-bedrock
kubectl -n $NS create job --from=cronjob/minecraft-restore-drill drill-1       # newest local backup
# or from Google Drive:
kubectl -n $NS create job --from=cronjob/minecraft-restore-drill drill-1 --dry-run=client -o yaml \
  | sed 's|value: latest|value: offsite|' | kubectl apply -f -
kubectl -n $NS logs -f job/drill-1 -c bds     # expect "DRILL PASSED" (the first run downloads BDS, about 2 min)
```

If it fails at an earlier step, check `-c fetch`, `-c restore-world`, `-c install-addons` or `-c install-pause-pack`.

| Date | Where | Source | Result |
|---|---|---|---|
| 2026-12-23 | agent workspace, BusyBox + BDS 1.26.71.1, test world | local `.mcworld` and `prestart` tarball | passed: restore, add-on registration, BDS started with both add-ons; drill check passed, and failed when an add-on was missing |
| 2026-12-23 | agent workspace, BusyBox scripts only (no BDS) | snapshots from before and after the add-ons | passed: empty volume, rerun and restore all register both add-ons and the pause pack. Loading the pause pack in BDS is still to be checked by the drill |
| | cluster | latest local | not run yet |
| | cluster | offsite | not run yet |
