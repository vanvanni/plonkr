#!/bin/sh
set -eu

if [ "$(id -u)" -eq 0 ]; then
  install -d -m 0755 /var/lib/plonkr-demo
else
  sudo -n install -d -m 0755 /var/lib/plonkr-demo
fi
message='Plonkr shell migration example'
cd /var/lib/plonkr-demo
printf '%s: %s\n' "$message" "$PWD"
