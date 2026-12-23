#!/bin/sh
# Run by both CronJobs in cronjob-backup-watch.yaml. FORCE_ALERT=1 sends a test.
set -u
# Bedrockifier backs up every 3h, so 8h means at least two missed runs.
newest=$(find /backups -maxdepth 3 -type f -name '*.mcworld' \
  -exec stat -c '%Y %n' {} + 2>/dev/null | sort -n | tail -n 1)
now=$(date +%s)
msg=""
if [ -z "$newest" ]; then
  msg="no .mcworld backups found"
else
  name=$(basename "${newest#* }")
  age_h=$(( (now - ${newest%% *}) / 3600 ))
  if [ "$age_h" -ge "$MAX_AGE_HOURS" ]; then
    msg="newest backup ${name} is ${age_h}h old (limit ${MAX_AGE_HOURS}h)"
  fi
fi
if [ "$FORCE_ALERT" = "1" ]; then
  msg="test alert. Current state: ${msg:-newest backup ${name} is ${age_h}h old, all good}"
fi
if [ -z "$msg" ]; then
  echo "backup ok: ${name} is ${age_h}h old"
  exit 0
fi
echo "ALERT: ${msg}"
if [ -z "${DISCORD_WEBHOOK_URL:-}" ]; then
  echo "no Discord webhook configured (Secret minecraft-bedrock-alerts), alert only logged"
  exit 1
fi
curl -fsS -m 20 -H 'Content-Type: application/json' \
  -d "{\"content\":\"Minecraft server backups: ${msg}\"}" "$DISCORD_WEBHOOK_URL" \
  || { echo "posting to Discord failed"; exit 1; }
echo "posted to Discord"
[ "$FORCE_ALERT" = "1" ] && exit 0
exit 1
