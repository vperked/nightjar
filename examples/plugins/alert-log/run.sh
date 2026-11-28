#!/bin/sh
# An alert channel: appends each alert to a file as one JSON line. Nightjar sends {"mode": "notify",
# "settings": {…}, "alert": {"title", "description", "severity", "fields", "host", "category",
# "dashboard_url", "time"}} on stdin; exit 0 means delivered, otherwise the last output line is the
# failure reason.
set -eu

rank() {
  case $1 in
  critical) echo 3 ;;
  warning) echo 2 ;;
  *) echo 1 ;;
  esac
}
severity=${NIGHTJAR_ALERT_SEVERITY:-info}
if [ "$(rank "$severity")" -lt "$(rank "${NIGHTJAR_SETTING_MIN_SEVERITY:-info}")" ]; then
  cat >/dev/null
  exit 0
fi

file=${NIGHTJAR_SETTING_FILE:-alerts.jsonl}
# One alert per line.
tr -d '\n' >>"$file"
echo >>"$file"
