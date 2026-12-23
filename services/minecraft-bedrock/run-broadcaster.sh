#!/bin/sh
# Starts MCXboxBroadcast and watches its log for a lost Xbox session.
#
# When its connection to Xbox drops, the app reconnects by itself. If that
# reconnect fails, it logs "Session is dead" once and keeps running with an old
# connection ID: the server disappears from the Friends tab and never comes
# back (seen 2026-12-23, build 167). This script marks that state with a file,
# and the liveness probe in broadcaster.yaml restarts the container.
DEAD=${DEAD:-/tmp/session-dead}
PIPE=${PIPE:-/tmp/broadcaster-log}
rm -f "$DEAD" "$PIPE"
mkfifo "$PIPE" || exit 1

while IFS= read -r line; do
  printf '%s\n' "$line"
  case "$line" in
    *"Session is dead"* | *"Failed to restart session"*) : > "$DEAD" ;;
    *"WebSocket session reconnected"* | *"session was successful"*) rm -f "$DEAD" ;;
  esac
done < "$PIPE" &

# exec, so the app gets the stop signal and its exit ends the container.
exec java -jar /opt/app/MCXboxBroadcastStandalone.jar > "$PIPE" 2>&1
