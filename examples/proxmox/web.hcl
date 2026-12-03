# Proxmox provider example (2026.12.0-beta.2+). Replace the endpoint, node, VMID,
# template volume ID, storage, bridge and public key for your installation.
# Ubuntu 26.04 is the intended guest; use its exact downloaded template name.
# Supply proxmox_token in a private, Git-ignored .plonkr next to this file.
name = "Create and configure web"

plugin "proxmox" {
  endpoint     = "https://pve.lan:8006"
  token_id     = "plonkr@pve!deploy"
  token_secret = plonk.proxmox_token
  # For a self-signed certificate, obtain its SHA-256 fingerprint through a
  # trusted channel and set tls_fingerprint = "AA:BB:..." here.
}

proxmox "web" {
  action   = "lxc_create"
  node     = "pve1"
  vmid     = 120
  template = "local:vztmpl/ubuntu-26.04-standard_REPLACE_amd64.tar.zst"

  cores  = 2
  memory = 2048 # MiB
  nesting = true # Ubuntu 26.04/systemd 259 warns without this feature.

  # Optional since 2026.12.0-beta.5:
  # root_password = plonk.proxmox.root_password # Set privately in .plonkr.
  # start_on_boot = true # Independent of start (true by default).

  rootfs = {
    storage = "local-lvm"
    size    = 16 # GiB
  }

  network = {
    bridge = "vmbr0"
    ip     = "dhcp"
    # Optional since 2026.12.0-beta.5:
    # name = "lan0" # Defaults to eth0.
    # tag  = 42     # Use 0 to clear a tag, or omit to leave it unmanaged.
    # For static networking, replace ip with e.g. "192.168.1.120/24"
    # and add gateway = "192.168.1.1". The connection task stays the same.
  }

  public_keys = ["ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIC+GM0WIGi0SlsxPPcAtHYNB5cypqd7bB6ieb6JgS4Q+ example-only-replace-me"]
}

tasks {
  task "Create container" {
    order = 10
    setup = [proxmox("web")]
  }

  task "Connect" {
    order = 20
    ssh_connect {
      source  = "proxmox.web"
      user    = "root"
      timeout = "3m"
    }
  }

  task "Configure" {
    order  = 30
    script = ["hostname", "id"]
  }
}
