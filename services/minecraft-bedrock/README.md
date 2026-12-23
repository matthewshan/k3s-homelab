# Minecraft Bedrock server

A Bedrock Dedicated Server (BDS) via [`itzg/minecraft-bedrock-server`](https://github.com/itzg/docker-minecraft-bedrock-server), with live backups by [Bedrockifier](https://github.com/Kaiede/Bedrockifier).
The design, decisions and test results are in [`docs/plans/minecraft-bedrock-server-plan.md`](../../docs/plans/minecraft-bedrock-server-plan.md).

Status: **PR A (server + backups, LAN only).** Add-ons and console joining (MCXboxBroadcast) come in PR B. Remote access, offsite backups and the full runbook come in PR C.

## What runs here

| Piece | What it does |
|---|---|
| `deployment.yaml` → `bds` | BDS, `VERSION=LATEST`, survival / easy, world `survival`, **keepInventory on**. Gamerules are re-applied on every start by a `postStart` hook; to add one, add another `send-command gamerule …` line there. Listens on TCP 19132 (NetherNet signaling) and UDP 19132 (gameplay). |
| `deployment.yaml` → `prestart-snapshot` | Init container. Before every start it tars the world to `prestart/` on the backups volume and keeps the last 7. The server is stopped at that point, so the copy is consistent. This is the rollback point before a BDS upgrade. |
| `deployment.yaml` → `bedrockifier` | Live `.mcworld` backups every 3h via the SSH console (`save hold` / `save query` / `save resume`). Keeps all for 2 days, then daily for 14 days, and never fewer than 4. |
| `cronjob-nightly-restart.yaml` | 05:00 America/Detroit restart. Triggers the snapshot and picks up new BDS releases, which consoles install automatically. |
| `cronjob-backup-watch.yaml` | Every 2h. Alerts if the newest `.mcworld` is more than 8h old. Posts to Discord when Secret `minecraft-bedrock-alerts` exists; otherwise it only logs. |
| `service.yaml` | LoadBalancer `192.168.1.196`, TCP+UDP 19132. BDS advertises this IP (`SERVER_PUBLIC_IP`) for WebRTC gameplay. |

## Joining (LAN)

Phone or PC: **Play → Servers → Add Server**, address `192.168.1.196`, port `19132`.
Consoles can't add servers by IP. They join through MCXboxBroadcast (PR B).

**Away from home:** with the Twingate client connected (resource `minecraft-bedrock`), a phone or PC can join `192.168.1.196:19132` the same way. Consoles can't run Twingate.

The allow-list is **off** while the server is reachable only from the LAN. Turn it on (`ALLOW_LIST=true`, `ALLOW_LIST_USERS=gamertag:xuid,...`) before anything exposes the server outside the house.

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
3. Add an `external-secret.yaml` that creates Secret `minecraft-bedrock-alerts` with key `discord-webhook-url`, following `services/paseo/external-secret.yaml`.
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
