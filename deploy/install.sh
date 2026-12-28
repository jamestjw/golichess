#!/bin/sh
set -eu

src=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
dir=/opt/golichess

if [ "$(id -u)" -eq 0 ]; then
  printf '%s\n' "Run this script as your regular user; it will use sudo where needed." >&2
  exit 1
fi

sudo install -d -m 0755 "$dir" "$dir/config" "$dir/data"
sudo install -m 0755 "$src/update.sh" "$dir/update.sh"

copy_once() {
  if ! sudo test -e "$dir/$2"; then
    sudo install -m "$3" "$src/$1" "$dir/$2"
    printf '%s\n' "Created $dir/$2."
  fi
}
copy_once compose.yaml compose.yaml 0644
copy_once config.example.yml config/config.yml 0600
copy_once .env.example .env 0600

if sudo grep -q 'replace-with-your-token' "$dir/.env"; then
  printf '%s\n' "Set your token in $dir/.env and check $dir/config/config.yml, then run this script again."
  exit 0
fi

for unit in golichess.service golichess-update.service golichess-update.timer; do
  sudo install -m 0644 "$src/$unit" "/etc/systemd/system/$unit"
done
if command -v restorecon >/dev/null 2>&1; then
  sudo restorecon "$dir/update.sh" /etc/systemd/system/golichess*
fi
sudo systemctl daemon-reload
sudo docker compose --project-directory "$dir" pull
sudo systemctl enable golichess.service
sudo systemctl restart golichess.service
sudo systemctl enable --now golichess-update.timer
printf '%s\n' "golichess is running. A timer checks for new images every 15 minutes and restarts the bots when one arrives."
