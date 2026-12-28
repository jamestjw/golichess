#!/bin/sh
set -eu

if [ "$(id -u)" -eq 0 ]; then
  printf '%s\n' "Run this script as your regular user; it will use sudo where needed." >&2
  exit 1
fi

sudo systemctl disable --now golichess-update.timer golichess.service
sudo rm -f /etc/systemd/system/golichess.service /etc/systemd/system/golichess-update.service /etc/systemd/system/golichess-update.timer
sudo systemctl daemon-reload
printf '%s\n' "Removed the golichess systemd units. Kept the tokens, config, and history in /opt/golichess."
