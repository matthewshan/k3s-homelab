# Minecraft Bedrock server

A Bedrock Dedicated Server (BDS) via [`itzg/minecraft-bedrock-server`](https://github.com/itzg/docker-minecraft-bedrock-server), with live backups by [Bedrockifier](https://github.com/Kaiede/Bedrockifier).
The design, decisions and test results are in [`docs/plans/minecraft-bedrock-server-plan.md`](../../docs/plans/minecraft-bedrock-server-plan.md).

Status: server, backups, add-ons, allow-list and console joining (MCXboxBroadcast) are in place. Players connect to gameplay through a playit.gg tunnel, so no router port forward is needed. Offsite backups and the full runbook come later.

## What runs here

| Piece | What it does |
|---|---|
| `deployment.yaml` → `bds` | BDS, `VERSION=LATEST`, survival / easy, world `survival`, **keepInventory on**. Gamerules are re-applied on every start by a `postStart` hook; to add one, add another `send-command gamerule …` line there. Listens on TCP 19132 (NetherNet signaling) and UDP 19132 (gameplay). |
| `deployment.yaml` → `prestart-snapshot` | Init container. Before every start it tars the world to `prestart/` on the backups volume and keeps the last 7. The server is stopped at that point, so the copy is consistent. This is the rollback point before a BDS upgrade. |
| `deployment.yaml` → `install-addons` | Init container. Installs the pinned add-ons (Modern Furniture 14.6, Farmer's Delight 5.0.5) from the authors' own sources, checksum-verified, cached in `/data/addons`, and registers them with the world. See `install-addons.sh`. |
| `deployment.yaml` → `bedrockifier` | Live `.mcworld` backups every 3h via the SSH console (`save hold` / `save query` / `save resume`). Keeps all for 2 days, then daily for 14 days, and never fewer than 4. |
| `cronjob-nightly-restart.yaml` | 05:00 America/Detroit restart. Triggers the snapshot and picks up new BDS releases, which consoles install automatically. |
| `cronjob-backup-watch.yaml` | Every 2h. Alerts if the newest `.mcworld` is more than 8h old. Posts to Discord when Secret `minecraft-bedrock-alerts` exists; otherwise it only logs. |
| `broadcaster.yaml` | MCXboxBroadcast on a separate Microsoft account. Shows the server in console players' Friends tab and relays their join to BDS. Config in `broadcaster-config.yml`. |
| `playit.yaml` | playit.gg agent. Public UDP address `147.185.221.221:36925` (`edu-pencil.tun.ply.gg`), forwarded to `192.168.1.196:19132`. BDS tells every client to use it for gameplay. If the tunnel is recreated, update `SERVER_PUBLIC_IP` and `SERVER_UDP_PORTS` in `deployment.yaml`. |
| `external-secret-allowlist.yaml` | Allow-list gamertags from Infisical (`minecraft-allowlist-users`), kept out of this public repo. |
| `networkpolicy.yaml` | Cilium egress rules. BDS, playit and the broadcaster may reach DNS and the public internet; playit and the broadcaster may also reach BDS, and BDS may send UDP to home-network players. Other in-cluster Services and the LAN are denied. Ingress is not restricted. The namespace also enforces the Pod Security `baseline` level. |
| `service.yaml` | LoadBalancer `192.168.1.196`, TCP+UDP 19132. playit forwards to it, and home or Twingate clients use it for the TCP join request. |

## Joining

- **Consoles (Switch, Xbox, PlayStation), anywhere:** add the broadcaster's Xbox account as a friend (Switch and PlayStation: from Minecraft's friends screen, signed in with your Microsoft account). Then **Play → Friends** and join the server listed there.
- **Phone or PC at home:** **Play → Servers → Add Server**, address `192.168.1.196`, port `19132`.
- **Phone or PC away from home:** the same, with the Twingate client connected (resource `minecraft-bedrock`).

Every player must be on the allow-list: Infisical key `minecraft-allowlist-users`, gamertags separated by commas (`Name1,Name2`). After changing it, restart the server (or wait for the 05:00 restart).

Common reasons a friend can't join: Xbox privacy settings block multiplayer or cross-network play (child accounts especially), their gamertag isn't on the allow-list, or Switch Online / PlayStation Plus has lapsed.

### Broadcaster sign-in

The first start (and any expired session) prints a device code:

```sh
kubectl -n minecraft-bedrock logs deploy/minecraft-broadcaster | grep -iE "code|microsoft.com/link"
```

Open https://www.microsoft.com/link, enter the code and sign in with the **broadcaster** account, not your own.

### Add-ons

Pinned in `install-addons.sh`. To update one, change its URL, sha256 and version there. If a download fails, the installed versions stay in place. Removing an add-on from a world that uses its blocks removes those blocks, so take a backup first.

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
4. Send a test alert:

   ```sh
   kubectl -n minecraft-bedrock create job --from=cronjob/minecraft-backup-watch alert-test \
     --dry-run=client -o yaml | sed 's/value: "0"/value: "1"/' | kubectl apply -f -
   ```

## Restoring (short version; the full runbook comes in PR C)

1. `kubectl -n minecraft-bedrock scale deploy/minecraft-bedrock --replicas=0`
2. Start a temporary pod that mounts both `minecraft-bedrock-data` and `minecraft-bedrock-backups`.
3. Move `worlds/survival` aside. Then either unzip a `.mcworld` into `worlds/survival/`, or `tar -xzf prestart/prestart-<ts>.tar.gz -C /data`.
4. To roll back a bad BDS upgrade, set `VERSION` to the build named in the matching `prestart-<ts>.server-version.txt`.
5. Delete the temporary pod, then scale back to 1.
