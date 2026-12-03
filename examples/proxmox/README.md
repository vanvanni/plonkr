# Proxmox LXC

This example requires 2026.12.0-beta.2 or newer. Creation, static/DHCP discovery,
repeat runs, updates and SSH have been exercised on Proxmox VE 9.2.21 with the
Ubuntu 26.04 LXC template from a Windows controller. Other versions remain
unverified. The example explicitly enables nesting because this template's
systemd 259 triggers a Proxmox warning without it.

Copy `web.hcl` into your own setup directory. Replace the example public key,
endpoint, node, unused VMID, rootfs storage and bridge. Download an Ubuntu 26.04
LXC template through Proxmox's storage **CT Templates** view and use its exact
volume ID, for example `local:vztmpl/FILENAME.tar.zst`. Plonkr does not download
templates. Use a template providing sshd and root public-key login.

A Proxmox task ending in `WARNINGS: N` completed successfully. Plonkr prints
the warning count and available warning details, then continues. Other failure
statuses still stop execution; warning-log retrieval is best effort.

Create a Git-ignored `.plonkr` next to the copied profile, with owner-only Unix
permissions (`chmod 600 .plonkr`):

```hcl
proxmox_token = "YOUR-API-TOKEN-SECRET"
```

The API token needs permission to audit, allocate, configure and start the LXC
and allocate space on its storage. See [the provider reference](../../CLI.md#proxmox-lxc).
For a self-signed API certificate, set `tls_fingerprint` to a SHA-256 fingerprint
verified through a trusted channel. Otherwise the system's trusted CAs are used.
CLI 2026.12.0-beta.10 adds `insecure = true` in the `plugin "proxmox"` block to
disable certificate and hostname verification without a prompt. HTTPS remains
encrypted, but server identity is not verified. It defaults to false and cannot
be combined with `tls_fingerprint`.

CLI 2026.12.0-beta.9 also offers interactive
approval when system certificate verification fails: verify the displayed SHA-256
fingerprint through a trusted channel, then answer the default-no prompt. Approval
pins that certificate for this run before sending the API token; it does not edit
your profile or system trust. A configured pin mismatch still fails. Unattended
runs require a verified pin, CA trust or explicit `insecure = true`; `--auto-approve` does not approve server
identity. API dry runs can prompt too, because they read Proxmox.

From your setup directory:

```sh
plonk validate web
plonk run web --dry-run
plonk run web
```

The dry run reads Proxmox without creating or connecting to a container. A normal
run creates and starts it, discovers its IPv4 address, waits for authenticated
SSH and runs the final task. Your local OpenSSH configuration or agent must
provide the private key matching `public_keys`; the provider sends only the
public key to Proxmox. Unknown/changed SSH host keys follow Plonkr's existing
approval policy. The controller must have a route to the container's address.

With **2026.12.0-beta.7 or later**, you can read the public key from your controller
instead of pasting it into the profile. Define `ssh_dir = "/home/alice/.ssh"`
(Windows: `"C:/Users/alice/.ssh"`) in your private `.plonkr`, then use:

```hcl
public_keys = [read_file("${plonk.ssh_dir}/id_rsa.pub")]
```

Use the filename of your existing public key (for example `id_ed25519.pub`).
`ssh_dir` is user-defined; HCL uses interpolation to join strings, not `+`.
See [file-read rules](../../CLI.md#plugins-framework).

To use a static address, replace the network object:

```hcl
network = {
  bridge  = "vmbr0"
  ip      = "192.168.1.120/24"
  gateway = "192.168.1.1"
}
```

For DHCP, Plonkr reads the running container's interface addresses via the Proxmox
API. It supports both legacy `inet` and newer `ip-addresses` responses, ignores
loopback/link-local/IPv6 addresses, and refuses ambiguous multiple IPv4 addresses.
Discovery and SSH login share `ssh_connect.timeout` (default 3m). The API token
does not grant SSH access to the guest.

2026.12.0-beta.11 also accepts the private-key path directly in the existing
connection block:

```hcl
ssh_connect {
  source        = "proxmox.web"
  user          = "root"
  identity_file = "${plonk.ssh_dir}/id_ed25519"
  timeout       = "3m"
}
```

This uses the same private `.plonkr` `ssh_dir` as the public-key example above.
Use the matching private key, without `.pub` and without `read_file()`. Load
passphrase-protected keys into `ssh-agent` before running Plonkr.

With 2026.12.0-beta.5 or newer, you can name the guest interface and configure a
VLAN, an initial root password and both startup settings independently:

```hcl
# Inside proxmox "web", replacing the original network object.
network = { name = "lan0", bridge = "vmbr0", ip = "dhcp", tag = 42 }
root_password = plonk.proxmox_root_password
start = true
start_on_boot = true
```

Set `proxmox_root_password` in your private `.plonkr` file. Omit
`root_password` to keep key-only provisioning, and keep `public_keys` either
way. The password does not change on reruns. If you set `start = false` for
creation, leave out the later SSH tasks unless you start the container separately.

Rerunning reconciles supported settings. Existing unmanaged containers and IDs
used by a VM or on another node are refused. Keep the Plonkr metadata in the
container description: it records the definition label, source template and a
hash of injected public keys. It is not a secret or a controller state file.
Changing template, injected keys, rootfs storage/size or privilege mode requires
replacement, with approval. Back up data before approving replacements.
