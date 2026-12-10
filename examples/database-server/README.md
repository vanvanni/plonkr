# Create and configure a MariaDB container

This example adapts the OGP database-server flow. Computed `vars` values and
argument-based plugin labels require the **unreleased source implementation**;
beta.14 requires a literal definition label instead. MariaDB calls themselves
are supported in beta.14.

Build the CLI from the repository root with `go build -o plonk .` (Windows:
`go build -o plonk.exe .`). Run it from this directory using its absolute path.
Choose your own node, unused VMID, downloaded template, rootfs storage, bridge,
IPv4 address/prefix and gateway before execution. The sample uses a 10.20.0.0/24
network. Changing name/env changes the managed identity; use a different VMID
for a different container. Existing containers are never silently adopted.

Supply these values in a private, Git-ignored `.plonkr` in this directory:

```hcl
proxmox {
  endpoint = "https://pve.example:8006"
  id       = "plonkr@pve!deploy"
  secret   = "REPLACE"
}
root_pass = "REPLACE"
ssh_dir   = "/home/alice/.ssh" # Windows: "C:/Users/alice/.ssh"
database {
  jdevries      = "REPLACE"
  mvanbuijtene  = "REPLACE"
}
```

On Unix, make the values file private with `chmod 600 .plonkr`. Place the
matching public/private SSH keys at `key.d/pve_lxc.pub` and `key.d/pve_lxc`
beneath `ssh_dir`. The public key is read locally; the private key is passed to
OpenSSH. The controller must be able to reach the guest. The template must
provide SSH, sudo, apt and systemd with root key login enabled. Verify/pin a
self-signed API certificate with `tls_fingerprint`, or explicitly opt into
`insecure = true`. SSH host trust follows the normal connection policy.

```sh
plonk validate main --arg name=ogp --arg env=test --arg bind_address=10.20.0.61
plonk run main --arg name=ogp --arg env=test --arg bind_address=10.20.0.61 --dry-run
plonk run main --arg name=ogp --arg env=test --arg bind_address=10.20.0.61
```

Validation binds the entire plan without contacting Proxmox or SSH. Dry runs
read the API. Execution creates/starts the container, discovers its address,
connects, sets the timezone, refreshes apt, installs/configures MariaDB, restarts
and enables it, checks root socket access, then creates the database and users.
The SSH source must match the resolved definition name. Included profiles do
not declare arguments for their parent: `name` and `env` are declared here.

The profile computes `vars.name` once as `${args.name}-${args.env}-mariadb` and
uses it in the definition label, hostname, setup call and SSH source. Likewise,
`vars.database` supplies the database name and both grants. Use `vars.name`
directly or interpolate it as `"${vars.name}"`; `$name` is not an HCL reference.
Local values are private to the declaring profile. To send one to an included
profile or snippet, pass it in an argument map.

The regex is an input hint, not complete IP validation; the provider validates
the IPv4/CIDR before any API operation. Use a reachable guest address; `0.0.0.0`
and `127.0.0.1` cannot serve as this container's network address. IPv6 networking
is currently unsupported. Adapt the hint if you use another IPv4 range.

The snippet writes a separate MariaDB override. Its lock checks the file and
the requested address, so changing `bind_address` runs configuration again.
Restart remains an explicit task and runs even when configuration is held.
Users use `%` as in the original example; restrict their host scopes and network
access for your deployment. Administration uses root socket access over SSH;
`mariadb_connect` does not test client TCP connectivity or user passwords.

This combined recipe is checked offline with synthetic values and keys. Live
creation and package behavior for this exact Ubuntu template remain unverified.
