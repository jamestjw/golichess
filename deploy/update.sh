#!/bin/sh
set -eu

cd "$(dirname -- "$0")"

image_ids() {
  for image in $(docker compose config --images | sort); do
    printf '%s %s\n' "$image" "$(docker image inspect --format '{{.Id}}' "$image" 2>/dev/null || true)"
  done
}

before=$(image_ids)
docker compose pull --quiet
after=$(image_ids)

if [ "$before" != "$after" ]; then
  printf 'New images found. Restarting golichess.\n%s\n' "$after"
  systemctl try-restart golichess.service
fi
