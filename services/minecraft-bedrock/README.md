# Minecraft Bedrock server

A Bedrock Dedicated Server (BDS) via [`itzg/minecraft-bedrock-server`](https://github.com/itzg/docker-minecraft-bedrock-server), with live backups by [Bedrockifier](https://github.com/Kaiede/Bedrockifier).
The design, decisions and test results are in [`docs/plans/minecraft-bedrock-server-plan.md`](../../docs/plans/minecraft-bedrock-server-plan.md).

Status: server, backups, add-ons, allow-list and console joining (MCXboxBroadcast) are in place. Players connect to gameplay through a playit.gg tunnel, so no router port forward is needed. Offsite backups and the full runbook come later.

## What runs here

| Piece | What it does |
|---|---|
| `deployment.yaml` → `bds` | BDS, `VERSION=LATEST`, survival / easy, world `survival`, **keepInventory on, mobGriefing off, coordinates shown**. A `postStart` hook re-applies the gamerules on every start and sets the time to morning; to add a gamerule, add another `send-command gamerule …` line there. Listens on TCP 19132 (NetherNet signaling) and UDP 19132 (gameplay). |
| `deployment.yaml` → `prestart-snapshot` | Init container. Before every start it tars the world to `prestart/` on the backups volume and keeps the last 7. The server is stopped at that point, so the copy is consistent. This is the rollback point before a BDS upgrade. |
| `deployment.yaml` → `install-addons` | Init container. Installs the pinned add-ons (Modern Furniture 14.6, Farmer's Delight 5.0.5) from the authors' own sources, checksum-verified, cached in `/data/addons`, and registers them with the world. See `install-addons.sh`. |
| `deployment.yaml` → `install-pause-pack` | Init container. Installs our own small behavior pack (`pause-when-empty.js`), which stops day/night and weather while nobody is online. The server itself keeps running, because it has to be up for anyone to join. If you remove the pack, run `gamerule dodaylightcycle true` and `gamerule doweathercycle true` once, or the clock may stay stopped. |
| `deployment.yaml` → `bedrockifier` | Live `.mcworld` backups every 3h via the SSH console (`save hold` / `save query` / `save resume`). Keeps all for 2 days, then daily for 14 days, and never fewer than 4. |
| `cronjob-nightly-restart.yaml` | 05:00 America/Detroit restart. Triggers the snapshot and picks up new BDS releases, which consoles install automatically. |
| `cronjob-backup-watch.yaml` | Every 2h. Alerts if the newest `.mcworld` is more than 8h old. Posts to Discord when Secret `minecraft-bedrock-alerts` exists; otherwise it only logs. |
| `cronjob-health-watch.yaml` | Every 5 min (`health-watch.sh`). Posts to Discord when the server is not ready for 10 min (and when it is back), when the nightly restart failed or has not run for 26h, and when a new Minecraft version is out (and once the server runs it). Each alert is sent once; what was sent is kept as `minecraft-alerts/*` annotations on the CronJob. |
| `broadcaster.yaml` | MCXboxBroadcast on a separate Microsoft account. Shows the server in console players' Friends tab and relays their join to BDS. Config in `broadcaster-config.yml`. |
| `playit.yaml` | playit.gg agent. Public UDP address `147.185.221.221:36925` (`edu-pencil.tun.ply.gg`), forwarded to `192.168.1.196:19132`. BDS tells every client to use it for gameplay. If the tunnel is recreated, update `SERVER_PUBLIC_IP` and `SERVER_UDP_PORTS` in `deployment.yaml`. |
| `external-secret-allowlist.yaml` | Allow-list gamertags from Infisical (`minecraft-allowlist-users`), kept out of this public repo. |
| `external-secret-ops.yaml` | Operators' XUIDs from Infisical (`minecraft-ops`). |
| `networkpolicy.yaml` | Cilium egress rules. BDS, playit and the broadcaster may reach DNS and the public internet; playit and the broadcaster may also reach BDS, and BDS may send UDP to home-network players. Other in-cluster Services and the LAN are denied. Ingress is not restricted. The namespace also enforces the Pod Security `baseline` level. |
| `service.yaml` | LoadBalancer `192.168.1.196`, TCP+UDP 19132. playit forwards to it, and home or Twingate clients use it for the TCP join request. |

## Joining

- **Any device, anywhere (the only way on Switch, Xbox and PlayStation):** add the broadcaster's Xbox account as a friend (Switch and PlayStation: from Minecraft's friends screen, signed in with your Microsoft account). Then **Play → Friends** and join the server listed there.
- **Phone or PC at home:** **Play → Servers → Add Server**, address `192.168.1.196`, port `19132`.
- **Phone or PC away from home:** use the Friends tab as above. **Add Server** also works, but only with the Twingate client connected (resource `minecraft-bedrock`).

Every player must be on the allow-list: Infisical key `minecraft-allowlist-users`, gamertags separated by commas (`Name1,Name2`). After changing it, restart the server (or wait for the 05:00 restart).

Common reasons a friend can't join: Xbox privacy settings block multiplayer or cross-network play (child accounts especially), their gamertag isn't on the allow-list, or Switch Online / PlayStation Plus has lapsed.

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

- Any change to the pod template in `deployment.yaml`, or to `bedrockifier.yml`, the install scripts or the pause pack (their ConfigMap names change with their content).
- The nightly restart.
- An image update in `deployment.yaml`. These are manual today. Renovate is configured (`.github/renovate.json5`) but had never opened a PR or commit here as of 2026-12-23. If it's ever turned on, its config merges minor, patch and digest updates straight to `main`, so it could restart the server at any time.

Changing only `broadcaster.yaml`, `broadcaster-config.yml` or `playit.yaml` restarts just that piece. A playit restart still interrupts everyone's game.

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
| The server isn't in anyone's Friends tab | The broadcaster is signed out or down. See "Broadcaster sign-in". |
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

## Restoring (short version; the full runbook comes in PR C)

1. `kubectl -n minecraft-bedrock scale deploy/minecraft-bedrock --replicas=0`
2. Start a temporary pod that mounts both `minecraft-bedrock-data` and `minecraft-bedrock-backups`.
3. Move `worlds/survival` aside. Then either unzip a `.mcworld` into `worlds/survival/`, or `tar -xzf prestart/prestart-<ts>.tar.gz -C /data`.
4. To roll back a bad BDS upgrade, set `VERSION` to the build named in the matching `prestart-<ts>.server-version.txt`.
5. Delete the temporary pod, then scale back to 1.
