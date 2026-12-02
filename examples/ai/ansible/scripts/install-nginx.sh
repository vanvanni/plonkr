#!/bin/sh
set -eu

as_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo -n "$@"
  fi
}

as_root apt-get update
as_root env DEBIAN_FRONTEND=noninteractive apt-get install -y nginx
as_root systemctl enable --now nginx
