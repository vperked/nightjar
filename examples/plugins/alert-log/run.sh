#!/bin/sh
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
tr -d '\n' >>"$file"
echo >>"$file"
