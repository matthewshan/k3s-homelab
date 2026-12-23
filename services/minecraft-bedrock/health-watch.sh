#!/bin/sh
# Run every 5 minutes by cronjob-health-watch.yaml. Posts to Discord when:
#   - the server has not been ready for DOWN_MINUTES, and again when it's back;
#   - the nightly restart Job failed, or it hasn't run for 26h;
#   - the broadcaster restarted, which usually means it lost its Xbox session
#     (at most once an hour);
#   - Mojang has a newer BDS release than the one running, and again once the
#     server runs it.
# Each alert is sent once. What was sent is kept as annotations on this
# CronJob (Argo CD ignores annotations it didn't set). If a post fails, the
# state isn't saved, so the next run retries.
set -u

NS=minecraft-bedrock
API=https://kubernetes.default.svc
SA=/var/run/secrets/kubernetes.io/serviceaccount
SELF=$API/apis/batch/v1/namespaces/$NS/cronjobs/minecraft-health-watch
now=$(date +%s)
failed=0

kget() {
  # Own user agent: the API server pretty-prints JSON for curl, and the parsing
  # below expects compact JSON.
  curl -fsS -m 20 -A minecraft-health-watch --cacert "$SA/ca.crt" -H "Authorization: Bearer $(cat "$SA/token")" "$API$1"
}

# Sets (or, with an empty value, removes) annotation minecraft-alerts/$1.
save() {
  if [ -n "$2" ]; then v="\"$2\""; else v=null; fi
  curl -fsS -m 20 -o /dev/null -A minecraft-health-watch --cacert "$SA/ca.crt" -H "Authorization: Bearer $(cat "$SA/token")" \
    -X PATCH -H 'Content-Type: application/merge-patch+json' \
    -d "{\"metadata\":{\"annotations\":{\"minecraft-alerts/$1\":$v}}}" "$SELF" \
    || { echo "saving state $1 failed"; failed=1; }
}

# Posts $1 to Discord. Returns non-zero if it wasn't posted.
post() {
  echo "ALERT: $1"
  if [ -z "${DISCORD_WEBHOOK_URL:-}" ]; then
    echo "no Discord webhook configured (Secret minecraft-bedrock-alerts), alert only logged"
    failed=1
    return 1
  fi
  text=$(printf '%s' "$1" | tr -d '"\\' | tr '\n' ' ')
  curl -fsS -m 20 -o /dev/null -H 'Content-Type: application/json' \
    -d "{\"content\":\"Minecraft server: ${text}\"}" "$DISCORD_WEBHOOK_URL" \
    || { echo "posting to Discord failed"; failed=1; return 1; }
  echo "posted to Discord"
}

# field NAME < one JSON object: prints the string value of "NAME".
field() {
  sed -n "s/.*\"$1\":\"\([^\"]*\)\".*/\1/p" | head -n 1
}

epoch() {
  date -u -D '%Y-%m-%dT%H:%M:%SZ' -d "$1" +%s 2>/dev/null
}

state=$(kget /apis/batch/v1/namespaces/$NS/cronjobs/minecraft-health-watch) \
  || { echo "can't read own CronJob, giving up"; exit 1; }
seen() {
  printf '%s' "$state" | grep -o "\"minecraft-alerts/$1\":\"[^\"]*\"" | sed 's/.*:"\(.*\)"/\1/'
}

# 1. Server down or back up.
if deploy=$(kget /apis/apps/v1/namespaces/$NS/deployments/minecraft-bedrock); then
  avail=$(printf '%s' "$deploy" | grep -o '{"type":"Available"[^}]*}')
  status=$(printf '%s' "$avail" | field status)
  since=$(printf '%s' "$avail" | field lastTransitionTime)
  down=$(seen down)
  if [ "$status" = "True" ]; then
    echo "server ready since ${since}"
    if [ -n "$down" ]; then
      post "back up (was down since ${down} UTC)." && save down ""
    fi
  elif [ -n "$down" ]; then
    echo "server still down, already alerted"
  elif ! t=$(epoch "$since") || [ -z "$t" ]; then
    echo "server not ready, no usable Available condition (${since:-none})"
    failed=1
  else
    mins=$(( (now - t) / 60 ))
    echo "server not ready for ${mins} min"
    if [ "$mins" -ge "$DOWN_MINUTES" ]; then
      why=$(printf '%s' "$avail" | field message)
      prog=$(printf '%s' "$deploy" | grep -o '{"type":"Progressing"[^}]*}' | field reason)
      [ "$prog" = "ProgressDeadlineExceeded" ] && why="${why} The rollout is stuck."
      post "DOWN. Not ready for ${mins} minutes. ${why} Check the minecraft-bedrock pod in Argo CD." \
        && save down "$since"
    fi
  fi
else
  echo "can't read the Deployment"
  failed=1
fi

# 2. Nightly restart failed or didn't run.
if cj=$(kget /apis/batch/v1/namespaces/$NS/cronjobs/minecraft-nightly-restart); then
  last=$(printf '%s' "$cj" | field lastScheduleTime)
  ok=$(printf '%s' "$cj" | field lastSuccessfulTime)
  if [ -z "$last" ]; then
    echo "nightly restart hasn't run yet"
  else
    t=$(epoch "$last"); age=$(( (now - ${t:-$now}) / 60 ))
    msg=""
    if [ "$age" -ge $((26 * 60)) ]; then
      msg="the nightly restart hasn't run since ${last} UTC."
    elif [ "$age" -ge 20 ] && { [ -z "$ok" ] || [ "$(epoch "$ok")" -lt "${t:-0}" ]; }; then
      msg="the nightly restart at ${last} UTC failed, so the server didn't update or take its snapshot. See the minecraft-nightly-restart job in Argo CD."
    fi
    if [ -z "$msg" ]; then
      echo "nightly restart ok (last ${last}, succeeded ${ok:-never})"
    elif [ "$(seen restart)" != "$last" ]; then
      post "$msg" && save restart "$last"
    else
      echo "nightly restart problem already alerted: ${msg}"
    fi
  fi
else
  echo "can't read the nightly restart CronJob"
  failed=1
fi

# 3. Broadcaster restarted. Its container restarts itself when the Xbox session
# is lost (run-broadcaster.sh). State: <pod>/<restart count>/<time of alert>.
if bc=$(kget "/api/v1/namespaces/$NS/pods?labelSelector=app.kubernetes.io%2Fname%3Dminecraft-broadcaster"); then
  bpod=$(printf '%s' "$bc" | grep -o '"metadata":{"name":"[^"]*"' | head -n 1 | sed 's/.*"name":"//; s/"$//')
  count=$(printf '%s' "$bc" | grep -o '"name":"broadcaster","state":.*' | grep -o '"restartCount":[0-9]*' | head -n 1 | sed 's/.*://')
  noted=$(seen broadcaster)
  if [ "${count:-0}" -eq 0 ]; then
    echo "broadcaster has not restarted"
  elif [ "${noted%/*}" = "$bpod/$count" ]; then
    echo "broadcaster restart ${count} already alerted"
  elif [ -n "$noted" ] && [ $((now - ${noted##*/})) -lt 3600 ]; then
    echo "broadcaster restarted again (${count}), alerted less than an hour ago"
  else
    post "the broadcaster restarted (${count} so far), probably because it lost its Xbox session. The server should be back in the Friends tab in a minute or two. If it isn't, check the minecraft-broadcaster log for a sign-in code." \
      && save broadcaster "$bpod/$count/$now"
  fi
else
  echo "can't read the broadcaster pod"
  failed=1
fi

# 4. New Minecraft version. Every 30 minutes is plenty.
if [ $(( $(date +%M | sed 's/^0//') % 30 )) -lt 5 ] || [ "${FORCE_VERSION_CHECK:-0}" = "1" ]; then
  latest=$(curl -fsS -m 20 https://net-secondary.web.minecraft-services.net/api/v1.0/download/links \
    | grep -o 'bin-linux/bedrock-server-[0-9.]*[0-9]\.zip' | sed 's/.*bedrock-server-//; s/\.zip$//' | head -n 1)
  pod=$(kget "/api/v1/namespaces/$NS/pods?labelSelector=app.kubernetes.io%2Fname%3Dminecraft-bedrock" \
    | grep -o '"metadata":{"name":"[^"]*"' | head -n 1 | sed 's/.*"name":"//; s/"$//')
  running=""
  if [ -n "$pod" ]; then
    running=$(kget "/api/v1/namespaces/$NS/pods/$pod/log?container=bds&limitBytes=262144" \
      | grep -o 'INFO\] Version: [0-9.]*' | head -n 1 | sed 's/.*Version: //')
  fi
  noted=$(seen version)
  if [ -z "$latest" ] || [ -z "$running" ]; then
    echo "version check skipped (latest='${latest}', running='${running}')"
  elif [ "$latest" != "$running" ]; then
    echo "new version ${latest}, running ${running}"
    if [ "$noted" != "$latest" ]; then
      post "Minecraft ${latest} is out; the server runs ${running}. It updates at the 03:00 restart. Until then, consoles that already updated can't join. To update now, restart the minecraft-bedrock deployment in Argo CD." \
        && save version "$latest"
    fi
  else
    echo "running the latest version ${running}"
    if [ "$noted" = "$running" ]; then
      post "updated to Minecraft ${running}. Updated consoles can join again." && save version "${running}-done"
    fi
  fi
fi

exit "$failed"
