#!/usr/bin/env python3
"""Real-SSH acceptance scenarios, run only inside the disposable suite VM.

The Multipass harness owns VM disposal. This script deliberately creates Linux
accounts and installs a unit inside that VM. All credentials are generated test
fixtures; reports contain outcomes and diagnostics, never private key contents.
"""

import errno
import base64
import fcntl
import hashlib
import json
import os
from pathlib import Path
import pty
import re
import select
import shlex
import shutil
import signal
import socket
import stat
import struct
import subprocess
import sys
import tempfile
import termios
import time

from proxmox_fixture import API as ProxmoxAPI


ROOT = Path(__file__).resolve().parents[1]
BINARY = ROOT / "plonk"
RESULTS = []


def check(condition, message):
    if not condition:
        raise AssertionError(message)


def run(*args, expected=0, timeout=90, env=None, cwd=None, input=None):
    process = subprocess.run(
        [str(arg) for arg in args], input=input, text=True,
        stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
        timeout=timeout, env=env, cwd=cwd,
    )
    if expected is not None and process.returncode != expected:
        raise AssertionError(
            f"{args[0]} returned {process.returncode}, expected {expected}:\n"
            + process.stdout[-12000:]
        )
    return process


def case(name, function):
    started = time.monotonic()
    result = {"name": name}
    try:
        function()
        result["status"] = "passed"
        print("PASS " + name, flush=True)
    except Exception as error:
        result.update(status="failed", error=str(error))
        print("FAIL " + name + ": " + str(error), flush=True)
    result["seconds"] = round(time.monotonic() - started, 3)
    RESULTS.append(result)
    (ROOT / "acceptance-results.json").write_text(json.dumps(RESULTS, indent=2) + "\n")


def quote(value):
    # JSON string syntax is also valid for the fixture's HCL string values.
    return json.dumps(str(value)).replace("${", "$${").replace("%{", "%%{")


def task(name, commands, order=0, extra=""):
    return ('  task ' + quote(name) + ' {\n    order = ' + str(order)
            + '\n' + extra + '    script = ['
            + ', '.join(quote(c) for c in commands) + ']\n  }\n')


class Suite:
    def __init__(self, scratch):
        self.scratch = scratch
        self.profiles = scratch / "profiles"
        self.profiles.mkdir()
        self.logs = scratch / "logs"
        self.env = dict(os.environ, PLONK_PROFILES_DIR=str(self.profiles),
                        PLONK_LOG_DIR=str(self.logs), TERM="xterm-256color")
        self.env.pop("NO_COLOR", None)
        self.control = scratch / "control"
        self.deploy = scratch / "deploy"
        self.host = "plonkr-acceptance-target"
        self.repo_url = "ssh://fixturegit@127.0.0.1/srv/plonkr-git/repo.git"

    def write(self, name, text):
        target = self.profiles / (name + ".hcl")
        target.write_text(text)
        return target

    def cli(self, *args, expected=0, env=None):
        return run(BINARY, *args, expected=expected, env=env or self.env)

    def apply(self, name, *flags, expected=0):
        return self.cli("run", self.host, name, "--no-tui", *flags, expected=expected)

    def shell(self, script, expected=0):
        return run("sudo", "-n", "sh", "-ec", script, expected=expected)

    def bootstrap(self):
        run("sudo", "-n", "true")
        for key in (self.control, self.deploy):
            run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
        self.source_digest = hashlib.sha256(self.deploy.read_bytes()).hexdigest()
        ssh_dir = Path.home() / ".ssh"
        ssh_dir.mkdir(mode=0o700, exist_ok=True)
        auth = ssh_dir / "authorized_keys"
        with auth.open("a") as stream:
            stream.write(self.control.with_suffix(".pub").read_text())
        auth.chmod(0o600)
        host_key = run("sudo", "-n", "cat", "/etc/ssh/ssh_host_ed25519_key.pub").stdout.strip()
        self.known_host = "127.0.0.1 " + host_key
        self.known = self.scratch / "known_hosts"
        self.known.write_text(self.known_host + "\n")
        # Only the disposable VM's ubuntu account is modified. The host account
        # and Multipass's authorized login key remain untouched.
        with (ssh_dir / "config").open("a") as stream:
            stream.write(f"\nHost {self.host}\n  HostName 127.0.0.1\n  User ubuntu\n"
                         f"  IdentityFile {self.control}\n  IdentitiesOnly yes\n"
                         f"  UserKnownHostsFile {self.known}\n"
                         "  StrictHostKeyChecking yes\n  BatchMode yes\n  ConnectTimeout 10\n")
        (ssh_dir / "config").chmod(0o600)
        run("ssh", self.host, "true")
        self.shell("useradd -u 29001 -m -d /srv/plonkr-git -s /bin/sh fixturegit\n"
                   "install -d -m 700 -o fixturegit -g fixturegit /srv/plonkr-git/.ssh")
        public_key = self.deploy.with_suffix(".pub").read_text()
        self.shell("printf '%s\\n' " + shlex.quote(public_key.strip())
                   + " > /srv/plonkr-git/.ssh/authorized_keys\n"
                   "chown fixturegit:fixturegit /srv/plonkr-git/.ssh/authorized_keys\n"
                   "chmod 600 /srv/plonkr-git/.ssh/authorized_keys")
        seed = self.scratch / "seed"
        run("git", "init", "-b", "main", seed)
        run("git", "-C", seed, "config", "user.email", "fixture@example.invalid")
        run("git", "-C", seed, "config", "user.name", "Plonkr acceptance fixture")
        (seed / "README").write_text("Private repository fixture\n")
        run("git", "-C", seed, "add", "README")
        run("git", "-C", seed, "commit", "-m", "Fixture")
        run("git", "-C", seed, "tag", "fixture-v1")
        self.commit = run("git", "-C", seed, "rev-parse", "HEAD").stdout.strip()
        self.shell("git clone --bare " + shlex.quote(str(seed))
                   + " /srv/plonkr-git/repo.git\n"
                   "chown -R fixturegit:fixturegit /srv/plonkr-git/repo.git")

    def examples_validate(self):
        examples = sorted((ROOT / "examples").rglob("*.hcl"))
        examples = [example for example in examples if "snippets" not in example.parts]
        check(bool(examples), "No example profiles found")
        executed_examples = {"minimal.hcl", "app-machine.hcl", "arguments.hcl", "proxmox/web.hcl"}
        check({example.relative_to(ROOT / "examples").as_posix() for example in examples} == executed_examples,
              "Example list changed: add/remove its execution scenario and update executed_examples")
        for example in examples:
            self.cli("validate", example, "--profiles-dir", ROOT / "examples")
            if example.parent.name == "proxmox":
                continue  # Its API preview and execution run in the Proxmox scenario.
            preview = self.cli("run", self.host, example, "--profiles-dir", ROOT / "examples", "--dry-run")
            check("planned" in preview.stdout, f"No planned steps in {example.name}")
        check(re.fullmatch(r"plonk [1-9][0-9]{3}\.(?:0[1-9]|1[0-2])\.(?:0|[1-9][0-9]*)(?:-(?:dev|(?:alpha|beta|rc)\.(?:0|[1-9][0-9]*)))?\s*",
                           self.cli("version").stdout) is not None,
              "Version output must use YYYY.MM.PATCH CalVer")
        self.cli("--help")
        self.cli("validate", "--help")

    def proxmox(self):
        # The provider talks to a local simulated HTTPS API; its discovered target
        # uses actual OpenSSH against this disposable Ubuntu VM.
        with (Path.home() / ".ssh/config").open("a") as stream:
            stream.write(f"\nHost 192.0.2.120\n  HostName 127.0.0.1\n"
                         f"  IdentityFile {self.control}\n  IdentitiesOnly yes\n"
                         f"  UserKnownHostsFile {self.known}\n  StrictHostKeyChecking yes\n")
        source = (ROOT / "examples/proxmox/web.hcl").read_text()
        source = source.replace('user    = "root"', 'user    = "ubuntu"')
        source = source.replace("local:vztmpl/ubuntu-26.04-standard_REPLACE_amd64.tar.zst",
                                "local:vztmpl/ubuntu-fixture.tar.zst")
        source = re.sub(r'public_keys = \[.*\]',
                        'public_keys = [read_file("${plonk.ssh_dir}/'
                        + self.control.with_suffix(".pub").name + '")]', source)
        source = source.replace('script = ["hostname", "id"]',
                                'script = ["echo PROXMOX_SSH_READY; id"]')
        variables = self.scratch / "proxmox.plonkr"
        # Exercise grouped names and a forward alias through the real CLI and
        # provider, retaining the existing flat example's compatibility.
        source = source.replace('plonk.proxmox_token', 'plonk.proxmox.secret')
        variables.write_text('proxmox { secret = plonk.proxmox_token }\n'
                             'proxmox_token = "fixture-token-secret"\n'
                             'ssh_dir = ' + quote(str(self.control.parent)) + '\n')
        variables.chmod(0o600)
        with ProxmoxAPI(self.scratch / "proxmox-api") as api:
            source = source.replace('endpoint     = "https://pve.lan:8006"',
                                    'endpoint = ' + quote(api.endpoint)
                                    + '\n  tls_fingerprint = ' + quote(api.fingerprint))
            path = self.write("proxmox-web", source)
            flags = ("--no-tui", "--plonk-file", variables)
            unpinned = source.replace('\n  tls_fingerprint = ' + quote(api.fingerprint), '')
            trust_path = self.write("proxmox-trust", unpinned)
            refused = self.cli("run", trust_path, "--dry-run", "--auto-approve", *flags, expected=1).stdout
            check("interactive approval" in refused and not api.mutations, "Unattended TLS was approved")
            for answer, expected in (("no\n", False), ("yes\n", True)):
                code, trust_output = self.terminal(str(trust_path), ("--dry-run", "--auto-approve", *flags),
                    answers=[("Trust this certificate for this run and continue?", answer)])
                check((code == 0) == expected and not api.mutations, "TLS trust approval/refusal failed: " + trust_output)
                check(api.fingerprint.lower().replace(":", "") in trust_output.lower(), "Certificate fingerprint missing")
                check("fixture-token-secret" not in trust_output, "TLS approval leaked token")
            check(trust_path.read_text() == unpinned, "Approval changed profile settings")
            insecure_source = unpinned.replace('plugin "proxmox" {', 'plugin "proxmox" {\n  insecure = true')
            insecure_path = self.write("proxmox-insecure", insecure_source)
            insecure_preview = self.cli("run", insecure_path, "--dry-run", *flags).stdout
            check("+ create" in insecure_preview and not api.mutations, "Insecure preview failed or mutated API")
            preview = self.cli("run", path, "--dry-run", *flags).stdout
            check("+ create" in preview and not api.mutations, "API dry run mutated the container")
            output = self.cli("run", insecure_path, *flags).stdout
            check("WARNINGS: 1" in output and "fixture warning from completed creation" in output,
                  "Successful task warning was hidden or treated as failure")
            check("PROXMOX_SSH_READY" in output and "ubuntu@192.0.2.120" in output,
                  "DHCP discovery did not reach actual authenticated SSH")
            check(api.discovery_calls >= 2, "DHCP discovery did not retry an empty lease")
            check(len(api.mutations) == 2, "Creation/start were not exactly once")
            # Plugin and runtime SSH profiles keep the live view. A TLS trust
            # prompt temporarily releases the terminal, then resumes the TUI.
            for answer, expected in (("no\n", 1), ("yes\n", 0), ("\x03", 130)):
                code, tui_output = self.terminal(str(trust_path), ("--plonk-file", variables),
                    answers=[("Trust this certificate for this run and continue?", answer)])
                check(code == expected, "TUI TLS approval/refusal/cancellation failed: " + tui_output)
                check(tui_output.count("\x1b[?1049h") >= 2, "TUI did not resume after TLS prompt")
                check("fixture-token-secret" not in tui_output, "TUI TLS prompt leaked token")
            code, tui_output = self.terminal(str(insecure_path), ("--plonk-file", variables))
            check(code == 0 and "\x1b[?1049h" in tui_output and "PROXMOX_SSH_READY" in tui_output,
                  "Insecure plugin/runtime SSH lost its TUI: " + tui_output)
            delete_source = insecure_source.split('\ntasks {', 1)[0].replace(
                'action   = "lxc_create"', 'action   = "lxc_create"\n  ensure = "absent"')
            delete_path = self.write("proxmox-delete-refusal", delete_source
                + '\ntasks {\n task "Delete" {\n order = 0\n setup = [proxmox("web")]\n }\n}\n')
            before_refusal = len(api.mutations)
            code, tui_output = self.terminal(str(delete_path), ("--plonk-file", variables),
                answers=[("delete proxmox web?", "no\n")])
            check(code == 1 and len(api.mutations) == before_refusal, "Declined TUI deletion mutated API")
            check(tui_output.count("\x1b[?1049h") >= 2, "TUI did not resume after destructive approval")
            self.cli("run", path, *flags)
            check(len(api.mutations) == 2, "Repeat run changed a matching container")
            static = source.replace('ip     = "dhcp"',
                                    'ip = "192.0.2.120/24"\n    gateway = "192.0.2.1"')
            path.write_text(static)
            discovery_before = api.discovery_calls
            output = self.cli("run", path, *flags).stdout
            check("PROXMOX_SSH_READY" in output and api.discovery_calls == discovery_before,
                  "Static connection used DHCP discovery or failed SSH")
            check(api.mutations[-1][0] == "PUT", "Network change was not updated in place")
            # Resolve a definition label, setup call and SSH source from the
            # same inputs, preserving the existing container's managed identity.
            dynamic = ('arguments {\n argument "machine" { type = string }\n}\n'
                       + 'vars { name = "${args.machine}" }\n'
                       + static.replace('proxmox "web"', 'proxmox "${vars.name}"')
                       .replace('proxmox("web")', 'proxmox(vars.name)')
                       .replace('source  = "proxmox.web"', 'source  = "proxmox.${vars.name}"'))
            dynamic_path = self.write("proxmox-dynamic-label", dynamic)
            mutations_before = len(api.mutations)
            output = self.cli("run", dynamic_path, *flags, "--arg", "machine=web").stdout
            check("PROXMOX_SSH_READY" in output and len(api.mutations) == mutations_before,
                  "Dynamic label did not preserve identity or discover the real SSH target")
            refused = self.cli("run", dynamic_path, *flags, "--arg", "machine=other", expected=1).stdout
            check("refusing to adopt" in refused and len(api.mutations) == mutations_before,
                  "Changed dynamic label adopted an existing VMID")
            journal = max(self.logs.glob("*.log"), key=lambda path: path.stat().st_mtime_ns).read_text()
            check("fixture-token-secret" not in journal + output + preview, "API token leaked")

    def mariadb(self):
        run("sudo", "-n", "systemctl", "start", "mariadb")

        def admin(sql):
            return run("sudo", "-n", "mariadb", "--no-defaults", "--batch", "--skip-column-names",
                       input=sql).stdout.strip()

        def login(password, database, sql="SELECT 1", expected=0):
            return run("mariadb", "--no-defaults", "--protocol=socket", "--user=application",
                       "--batch", "--skip-column-names", database, input=sql, expected=expected,
                       env=dict(os.environ, MYSQL_PWD=password))

        password = "MariaDB-sentinel-'\\quote;$()/*secret*/"
        variables = self.scratch / "mariadb.plonkr"
        variables.write_text('database { password = ' + quote(password) + ' }\n')
        variables.chmod(0o600)
        source = (ROOT / "examples/mariadb/main.pnk").read_text()
        path = self.write("mariadb", source)
        flags = ("--plonk-file", variables)
        output = self.cli("validate", path, *flags).stdout
        output += self.apply("mariadb", "--dry-run", *flags).stdout
        check(admin("SHOW DATABASES LIKE 'application'") == "", "Preview mutated MariaDB")
        for _ in range(2):
            output += self.apply("mariadb", *flags).stdout
        check(login(password, "application").stdout.strip() == "1", "Account cannot authenticate")
        login(password, "application", "CREATE TABLE preserved (id INT); INSERT INTO preserved VALUES (17)")
        # Existing tables and charset survive subsequent database provisioning.
        path.write_text(source.replace('charset   = "utf8mb4"', 'charset = "latin1"')
                       .replace('collation = "utf8mb4_unicode_ci"', 'collation = "latin1_swedish_ci"'))
        output += self.apply("mariadb", *flags).stdout
        check(login(password, "application", "SELECT id FROM preserved").stdout.strip() == "17",
              "Repeat provisioning lost existing data")
        check(admin("SELECT DEFAULT_CHARACTER_SET_NAME FROM information_schema.SCHEMATA "
                    "WHERE SCHEMA_NAME='application'") == "utf8mb4", "Existing charset changed")
        check(admin("SHOW DATABASES LIKE 'application_archive'") == "", "Grant created future database")
        admin("CREATE DATABASE application_archive; CREATE TABLE application_archive.records (id INT); "
              "CREATE DATABASE applicationXarchive; CREATE TABLE applicationXarchive.records (id INT)")
        login(password, "application_archive", "INSERT INTO records VALUES (23); SELECT * FROM records")
        check(login(password, "applicationXarchive", expected=None).returncode != 0,
              "Database underscore grant widened access")
        check(login(password, "application_archive", "DROP TABLE records", expected=None).returncode != 0,
              "Grant exceeded declared privileges")
        # Grant an already-existing account without supplying or rotating its password.
        grant_only = source.split('tasks {', 1)[0] + '''tasks {
 task "Existing account" {
  order = 10
  setup = [mariadb("future-access")]
 }
}
'''
        path.write_text(grant_only)
        output += self.apply("mariadb", *flags).stdout
        login(password, "application_archive")
        # Missing accounts fail rather than being silently created passwordless.
        path.write_text(grant_only.replace('user       = "application"', 'user = "missing_account"'))
        failed = self.apply("mariadb", *flags, expected=1).stdout
        check("MariaDB provisioning failed" in failed, "Missing-account grant did not fail")
        check(admin("SELECT COUNT(*) FROM mysql.user WHERE User='missing_account'") == "0",
              "Grant created a passwordless account")
        # Password reconciliation updates the exact existing account.
        path.write_text(source)
        rotated = password + "-rotated"
        variables.write_text('database { password = ' + quote(rotated) + ' }\n')
        output += self.apply("mariadb", *flags).stdout
        login(rotated, "application")
        check(login(password, "application", expected=None).returncode != 0, "Old password still works")
        journal = "".join(p.read_text() for p in self.logs.glob("*.log"))
        check(password not in output + failed + journal and rotated not in journal,
              "MariaDB password leaked to output or journal")

    def mariadb_simple(self):
        def admin(sql):
            return run("sudo", "-n", "mariadb", "--no-defaults", "--batch", "--skip-column-names",
                       input=sql).stdout.strip()

        def login(password, database="simple_app", sql="SELECT 1", expected=0, user="simple_app"):
            return run("mariadb", "--no-defaults", "--protocol=socket", "--user=" + user,
                       "--batch", "--skip-column-names", database, input=sql, expected=expected,
                       env=dict(os.environ, MYSQL_PWD=password))

        password = "Simple-MariaDB-'\\;$()/*secret*/"
        variables = self.scratch / "mariadb-simple.plonkr"
        variables.write_text('database { password = ' + quote(password) + ' }\n')
        variables.chmod(0o600)
        source = (ROOT / "examples/mariadb/simple.pnk").read_text().replace("application", "simple_app")
        # Exercise the shipped profile with a second account and a distinct grant scope.
        source = source.replace('  users = [', '''  users = [
    { name = "simple_reader", password = plonk.database.password,
      grants = [{ database = "simple_app", privileges = ["SELECT"] }] },''', 1)
        path = self.write("mariadb-simple", source)
        flags = ("--plonk-file", variables)
        output = self.cli("validate", path, *flags).stdout
        output += self.apply("mariadb-simple", "--dry-run", *flags).stdout
        check(admin("SHOW DATABASES LIKE 'simple_app'") == "", "Simple preview mutated MariaDB")
        for _ in range(2):
            output += self.apply("mariadb-simple", *flags).stdout
        login(password, sql="CREATE TABLE retained (id INT); INSERT INTO retained VALUES (41)")
        check(login(password, sql="SELECT id FROM retained", user="simple_reader").stdout.strip() == "41",
              "Declared reader did not receive SELECT")
        check(login(password, sql="INSERT INTO retained VALUES (99)", user="simple_reader", expected=None).returncode != 0,
              "Reader received undeclared INSERT")
        check(admin("SHOW DATABASES LIKE 'simple_app_archive'") == "", "Simple grant created a future database")
        admin("CREATE DATABASE simple_app_archive; CREATE TABLE simple_app_archive.records (id INT); "
              "CREATE DATABASE simpleXappXarchive")
        login(password, "simple_app_archive", "INSERT INTO records VALUES (7); SELECT * FROM records")
        check(login(password, "simpleXappXarchive", expected=None).returncode != 0,
              "Simple underscore grant widened access")

        # Repeated provisioning and creation-only options preserve existing tables/charset.
        path.write_text(source.replace('charset   = "utf8mb4"', 'charset = "latin1"')
                        .replace('collation = "utf8mb4_unicode_ci"', 'collation = "latin1_swedish_ci"'))
        output += self.apply("mariadb-simple", "--bypass", "Connect MariaDB", *flags).stdout
        check(login(password, sql="SELECT id FROM retained").stdout.strip() == "41", "Simple rerun lost data")
        check(admin("SELECT DEFAULT_CHARACTER_SET_NAME FROM information_schema.SCHEMATA "
                    "WHERE SCHEMA_NAME='simple_app'") == "utf8mb4", "Simple rerun changed charset")

        # Explicit selection rotates one account, leaving the other account's password intact.
        selected = source.replace("mariadb_create_users()", 'mariadb_create_user("simple_app", "localhost")')
        rotated = password + "-rotated"
        variables.write_text('database { password = ' + quote(rotated) + ' }\n')
        path.write_text(selected)
        output += self.apply("mariadb-simple", *flags).stdout
        login(rotated)
        login(password, user="simple_reader")
        check(login(password, expected=None).returncode != 0, "Selected password was not rotated")

        # A late invalid catalog entry fails before any earlier SQL task can mutate state.
        invalid = selected.replace('name      = "simple_app"', 'name = "must_not_exist"')
        invalid = invalid.replace('privileges = ["SELECT"]', 'privileges = ["SUPER"]')
        path.write_text(invalid)
        failed = self.apply("mariadb-simple", *flags, expected=1).stdout
        check(admin("SHOW DATABASES LIKE 'must_not_exist'") == "", "Invalid catalog allowed earlier mutation")

        # Flags and a target lock use the normal task runner for typed script calls.
        marker = self.scratch / "mariadb-users-lock"
        locked = source.replace('script = [mariadb_create_users()]',
                                'script = [flag("accounts", mariadb_create_users()), ' + quote("touch " + str(marker)) + ']\n'
                                '    lock { exists = [' + quote(str(marker)) + '] }')
        path.write_text(locked)
        output += self.apply("mariadb-simple", *flags).stdout
        login(password, user="simple_reader")
        output += self.apply("mariadb-simple", "--accounts", *flags).stdout
        login(password, user="simple_reader")
        output += self.apply("mariadb-simple", "--accounts", "--force", *flags).stdout
        login(rotated, user="simple_reader")

        # A failed optional connection check stops all later mutations.
        admin("DROP DATABASE IF EXISTS must_not_exist")
        run("sudo", "-n", "systemctl", "stop", "mariadb")
        try:
            path.write_text(source.replace('name      = "simple_app"', 'name = "must_not_exist"'))
            failed += self.apply("mariadb-simple", *flags, expected=1).stdout
        finally:
            run("sudo", "-n", "systemctl", "start", "mariadb")
        check(admin("SHOW DATABASES LIKE 'must_not_exist'") == "", "Failed connect did not stop subsequent work")
        journal = "".join(p.read_text() for p in self.logs.glob("*.log"))
        check(password not in output + failed + journal and rotated not in output + failed + journal,
              "Simple MariaDB password leaked to output or journal")

    def minimal_example(self):
        result = self.cli("run", self.host, ROOT / "examples/minimal.hcl", "--no-tui")
        check("Complete." in result.stdout, "Minimal example did not complete")
        check("UTC" in run("timedatectl", "show", "-p", "Timezone", "--value").stdout, "Timezone was not applied")

    def profile_discovery(self):
        name = "acceptance-discovery"
        baseline = 'tasks {\n' + task("Discovery", ["echo DEFAULT_LOCATION"]) + '}\n'
        default_env = dict(self.env)
        default_env.pop("PLONK_PROFILES_DIR", None)
        for label in ("FIRST_WORKSPACE", "SECOND_WORKSPACE"):
            workspace = self.scratch / label
            (workspace / "snippets").mkdir(parents=True)
            (workspace / "shared").mkdir()
            (workspace / (name + ".hcl")).write_text('include = ["shared/base"]\n')
            (workspace / "shared/base.hcl").write_text(
                'tasks {\n  task "Discovery" {\n    order = 0\n    script = [run("local")]\n  }\n}\n')
            (workspace / "snippets/local.hcl").write_text(
                'snippet "local" { commands = ["echo ' + label + '"] }\n')
            check(label in run(BINARY, "validate", name, env=default_env, cwd=workspace).stdout,
                  "Working directory did not resolve its own dependencies")
            result = run(BINARY, "run", self.host, name, "--no-tui",
                         env=default_env, cwd=workspace)
            check(label in result.stdout and "Complete." in result.stdout,
                  "Working directory setup did not run over SSH")
        empty = self.scratch / "empty-workspace"
        empty.mkdir()
        run(BINARY, "validate", name, env=default_env, cwd=empty, expected=1)
        check(not list(empty.iterdir()), "Lookup created an implicit setup")
        self.write(name, baseline.replace("DEFAULT_LOCATION", "ENV_LOCATION"))
        check("ENV_LOCATION" in self.cli("validate", name).stdout,
              "PLONK_PROFILES_DIR did not override default profile lookup")
        explicit = self.scratch / "explicit-profiles"
        explicit.mkdir()
        (explicit / (name + ".hcl")).write_text(baseline.replace("DEFAULT_LOCATION", "EXPLICIT_LOCATION"))
        result = self.cli("validate", name, "--profiles-dir", explicit)
        check("EXPLICIT_LOCATION" in result.stdout and "ENV_LOCATION" not in result.stdout,
              "Explicit --profiles-dir did not override PLONK_PROFILES_DIR")
        result = self.cli("run", self.host, name, "--profiles-dir", explicit, "--no-tui")
        check("EXPLICIT_LOCATION" in result.stdout and "Complete." in result.stdout,
              "Run command did not honor the explicit profile directory")

    def init_setup(self):
        workspace = self.scratch / "init-workspace"
        default_env = dict(self.env)
        default_env.pop("PLONK_PROFILES_DIR", None)
        run(BINARY, "init", workspace, env=default_env)
        check((workspace / "main.hcl").is_file(), "Init did not create root profile")
        check((workspace / ".plonkr").stat().st_mode & 0o777 == 0o600,
              "Init variables file is not private")
        run(BINARY, "validate", "main", env=default_env, cwd=workspace)
        result = run(BINARY, "run", self.host, "main", "--no-tui", env=default_env, cwd=workspace)
        check("Complete." in result.stdout and "Host:" in result.stdout,
              "Init starter did not run its local script over SSH")
        before = (workspace / "main.hcl").read_bytes()
        run(BINARY, "init", env=default_env, cwd=workspace, expected=1)
        check((workspace / "main.hcl").read_bytes() == before, "Repeat init changed the profile")
        for old, new in (("snippets", "steps"), ("scripts", "shell"), ("files", "templates")):
            (workspace / old).rename(workspace / new)
            text = (workspace / "main.hcl").read_text().replace('"' + old + '"', '"' + new + '"')
            (workspace / "main.hcl").write_text(text)
        # Add a target-side marker to prove relocated controller script bytes execute.
        marker = self.scratch / "init-script-marker"
        with (workspace / "shell/inspect.sh").open("a") as stream:
            stream.write("printf init-script > " + shlex.quote(str(marker)) + "\n")
        result = run(BINARY, "run", self.host, "main", "--no-tui", env=default_env, cwd=workspace)
        check("Complete." in result.stdout and marker.read_text() == "init-script",
              "Relocated assets did not run over SSH")
        (workspace / "shell/inspect.sh").unlink()
        run(BINARY, "validate", "main", env=default_env, cwd=workspace, expected=1)

    def subfolder_profiles(self):
        (self.profiles / "nested").mkdir()
        (self.profiles / "shared").mkdir()
        marker = self.scratch / "nested-runs"
        leaf = 'tasks {\n' + task("Shared nested", ["echo nested >> " + shlex.quote(str(marker))]) + '}\n'
        self.write("shared/leaf", leaf)
        self.write("nested/other", 'include "shared/leaf" {}\n')
        path = self.write("nested/lab", 'include = ["shared/leaf", "nested/other"]\n')
        result = self.cli("validate", "nested/lab")
        check("Profile: nested/lab" in result.stdout, "Nested default name was lost")
        self.apply("nested/lab")
        check(marker.read_text().splitlines() == ["nested"], "Shared include did not run exactly once")
        self.cli("validate", path, expected=1)
        self.cli("run", self.host, path, "--profiles-dir", self.profiles, "--no-tui")
        check(len(marker.read_text().splitlines()) == 2, "Explicit root/path execution failed")
        self.write("nested/other", 'include = ["nested/lab"]\n')
        result = self.cli("validate", "nested/lab", expected=1)
        check("cycle" in result.stdout, "Cross-folder cycle accepted")
        (self.profiles / "escape").symlink_to(self.scratch, target_is_directory=True)
        (self.scratch / "outside.hcl").write_text(leaf)
        self.cli("validate", "escape/outside", expected=1)

    def deferred_accounts(self):
        self.write("deferred", '''configuration {
  groups = [{ name = "deferredgrp", create = false }]
  users = [{ name = "deferreduser", groups = ["deferredgrp"], create = false }]
}
tasks {
  task "Leave deferred" {
    order = 0
    script = ["true"]
  }
}
''')
        self.apply("deferred")
        run("getent", "group", "deferredgrp", expected=2)
        run("getent", "passwd", "deferreduser", expected=2)
        text = (self.profiles / "deferred.hcl").read_text().replace('script = ["true"]', 'setup = [group("deferredgrp"), user("deferreduser")]')
        self.write("explicit", text)
        self.apply("explicit")
        check("deferredgrp" in run("id", "-nG", "deferreduser").stdout, "Explicit user group missing")

    def app_example(self):
        shutil.copytree(ROOT / "examples/files", self.profiles / "files")
        shutil.copytree(ROOT / "examples/snippets", self.profiles / "snippets")
        text = (ROOT / "examples/app-machine.hcl").read_text()
        text = text.replace("git@example.com:team/your-repo.git", self.repo_url)
        text = text.replace("/home/operator/.ssh/your-repo", str(self.deploy))
        text = re.sub(r'known_hosts\s*=\s*\[[^\]]*\]', "known_hosts = [" + quote(self.known_host) + "]", text)
        self.write("app-example", text)
        # /srv is root-owned and the app account is created by Plonkr itself, so the
        # checkout directory must be prepared for it.
        check(self.shell("stat -c %U /srv").stdout.strip() == "root", "Fixture expects a root-owned /srv")
        result = self.apply("app-example", "--vm", "--verbose")
        check("guest-agent-ready" in result.stdout and "Application setup complete" in result.stdout,
              "Enabled snippets or log message did not execute")
        check(run("getent", "group", "app").stdout.split(":")[2] == "1001", "Explicit GID not honored")
        check("app" in run("id", "-nG", "app").stdout, "App group membership missing")
        check("reports" in run("id", "-nG", "reporter").stdout, "Explicit reporter setup missing")
        check("/var/lib/app:/usr/sbin/nologin" in run("getent", "passwd", "app").stdout, "Service account defaults differ")
        check("America/Chicago" in run("timedatectl", "show", "-p", "Timezone", "--value").stdout, "Example timezone missing")
        installed = "/var/lib/app/.ssh/plonkr-your-repo.key"
        check(self.shell("sha256sum " + installed).stdout.split()[0] == self.source_digest, "Installed key bytes changed")
        check(hashlib.sha256(self.deploy.read_bytes()).hexdigest() == self.source_digest, "Source key changed")
        check(self.shell("stat -c '%a:%U' " + installed).stdout.strip() == "600:app", "Target key mode/owner differ")
        ssh_config = self.shell("cat /var/lib/app/.ssh/config").stdout
        check("Host your-repo.127.0.0.1" in ssh_config and
              "HostName 127.0.0.1" in ssh_config and
              "IdentityFile ~/.ssh/plonkr-your-repo.key" in ssh_config,
              "Repository-specific SSH alias missing")
        check(self.shell("stat -c '%a:%U' /var/lib/app/.ssh/config").stdout.strip() == "600:app", "SSH config mode/owner differ")
        origin = self.shell("sudo -n -H -u app git -C /srv/your-repo remote get-url origin").stdout
        check("your-repo.127.0.0.1" in origin, "Git does not use repository SSH alias")
        self.shell("test ! -e /var/lib/app/.ssh/viac; test ! -e /var/lib/app/.ssh/plonkr")
        check(self.shell("sudo -n -H -u app git -C /srv/your-repo rev-parse HEAD").stdout.strip() == self.commit, "Clone HEAD mismatch")
        unit = Path("/etc/systemd/system/example.service").read_text()
        check("User=app" in unit and "WorkingDirectory=/srv/your-repo" in unit and "${" not in unit,
              "Unit template was not rendered")
        check(self.shell("stat -c '%a:%U' /etc/systemd/system/example.service").stdout.strip() == "644:root", "Unit permissions differ")
        self.shell("grep -q example-only-replace-me /home/reporter/.ssh/authorized_keys")

    def rerun_and_pull(self):
        result = self.apply("app-example")
        check("already present and verified" in result.stdout, "Existing checkout was not verified")
        config = self.shell("cat /var/lib/app/.ssh/config").stdout
        check(config.count("Host your-repo.127.0.0.1\n") == 1, "Repeated run duplicated SSH alias")
        check("skipped" in result.stdout, "Disabled optional example flags not skipped")
        self.shell("sudo -n -H -u app git -C /srv/your-repo pull --ff-only")
        self.shell("test $(grep -c example-only-replace-me /home/reporter/.ssh/authorized_keys) = 1")

    def repository_profile(self, name, *, key=None, ref="main", path=None, known=None, setup_extra="", script_before=""):
        return self.write(name, f'''repository "{name}" {{
  url = {quote(self.repo_url)}
  path = {quote(path or '/srv/' + name)}
  user = "app"
  key = {quote(key or self.deploy)}
  ref = {quote(ref)}
  known_hosts = [{quote(self.known_host if known is None else known)}]
}}
tasks {{
{script_before}  task "Clone" {{
    order = 10
    {setup_extra}
    setup = [repo("{name}")]
  }}
}}
''')

    def repository_refs(self):
        for name, ref in [("commit-fixture", self.commit), ("tag-fixture", "fixture-v1")]:
            self.repository_profile(name, ref=ref)
            self.apply(name)
            self.apply(name)
            check(self.shell(f"sudo -n -H -u app git -C /srv/{name} rev-parse HEAD").stdout.strip() == self.commit,
                  f"{name} resolved to wrong commit")

    def preflight_keys(self):
        encrypted = self.scratch / "encrypted"
        run("ssh-keygen", "-q", "-t", "ed25519", "-N", "fixture-passphrase", "-f", encrypted)
        crlf = self.scratch / "crlf-key"
        crlf.write_bytes(self.deploy.read_bytes().replace(b"\n", b"\r\n"))
        crlf.chmod(0o600)
        for name, key, diagnostic in [("missing-key", self.scratch / "absent", "inspect key source"),
                                      ("encrypted-key", encrypted, "passphrase-protected"),
                                      ("crlf-key", crlf, "CRLF")]:
            marker = self.scratch / (name + "-executed")
            self.repository_profile(name, key=key, script_before=task("Before clone", ["touch " + str(marker)]))
            self.apply(name, "--dry-run")
            result = self.apply(name, expected=1)
            check(diagnostic in result.stdout, f"Wrong {name} error: {result.stdout}")
            check(not marker.exists(), "Key preflight happened after remote execution")
            self.apply(name, "--bypass", "Clone")
            check(marker.exists(), "Bypassing clone did not avoid unnecessary key read")

    def key_conflict_and_trust(self):
        name = "conflict-fixture"
        self.repository_profile(name)
        installed = "/var/lib/app/.ssh/plonkr-" + name + ".key"
        self.shell("printf existing-fixture > " + installed + "; chown app:app " + installed)
        before = self.shell("sha256sum " + installed).stdout.split()[0]
        result = self.apply(name, expected=1)
        check("Warning:" in result.stdout and "not approved" in result.stdout, "Key conflict was not reported")
        check(self.shell("sha256sum " + installed).stdout.split()[0] == before, "Conflicting key was overwritten")
        self.shell("test -z \"$(ls -A /srv/conflict-fixture 2>/dev/null)\"")  # nothing was cloned
        code, output = self.terminal(name, answer="no\n")
        check(code == 1 and "declined" in output, "Declining replacement was not reported")
        check(output.count("\x1b[?1049h") >= 2, "TUI did not resume after replacement refusal")
        check(self.shell("sha256sum " + installed).stdout.split()[0] == before, "Declining changed the key")
        code, output = self.terminal(name, answer="yes\n")
        check(code == 0 and "Replaced deploy key" in output, "Approved replacement was not performed: " + output[-2000:])
        check(output.count("\x1b[?1049h") >= 2, "TUI did not resume after key replacement")
        check(self.shell("sha256sum " + installed).stdout.split()[0] == self.source_digest, "Approved key bytes differ")
        self.shell("printf another-fixture > " + installed)
        result = self.apply(name, "--auto-approve")
        check("Warning:" in result.stdout and "approved by --auto-approve" in result.stdout, "Automatic approval missed warning")
        check(self.shell("sha256sum " + installed).stdout.split()[0] == self.source_digest, "Automatic replacement bytes differ")
        # Use an independent user/home so the known host from the successful
        # repository cannot satisfy this intentionally incorrect trust case.
        self.shell("useradd -m -s /bin/sh trustfixture; install -d -o trustfixture -g trustfixture /srv/trust-fixture")
        wrong = self.control.with_suffix(".pub").read_text().strip()
        path = self.repository_profile("trust-fixture", path="/srv/trust-fixture/repo", known="127.0.0.1 " + wrong)
        path.write_text(path.read_text().replace('user = "app"', 'user = "trustfixture"'))
        self.apply("trust-fixture")
        self.shell("test -f /srv/trust-fixture/repo/README")
        # No configured known_hosts entry must also work.
        path = self.repository_profile("unknown-host-fixture", path="/srv/trust-fixture/unknown")
        text = path.read_text().replace('user = "app"', 'user = "trustfixture"')
        text = re.sub(r'known_hosts\s*=\s*\[[^\]]*\]', '', text)
        path.write_text(text)
        self.apply("unknown-host-fixture")

    def flags_bypass_and_logs(self):
        enabled = self.scratch / "enabled"
        bypassed = self.scratch / "bypassed"
        source = 'tasks {\n' + '''  task "Conditions" {
    order = 0
    script = [flag("outer", flag("inner", COMMAND)), log("Local message", "green"), PRINT]
  }
'''.replace("COMMAND", quote("touch " + str(enabled))).replace("PRINT", quote(r"printf '\033[31mRED\033[0m\rNEXT\n'"))
        source += task("Configured bypass", ["touch " + str(bypassed)], 1, "    bypass = true\n")
        source += task("CLI bypass", ["touch " + str(bypassed)], 2) + "}\n"
        self.write("conditions", source)
        help_text = self.cli("run", self.host, "conditions", "--help").stdout
        check("--outer" in help_text and "--inner" in help_text, "Dynamic flags missing from help")
        result = self.apply("conditions", "--bypass", "CLI bypass", "--outer")
        check("1 skipped" in result.stdout and "2 bypassed" in result.stdout, "Status counts differ")
        check(not enabled.exists() and not bypassed.exists(), "Skipped or bypassed action executed")
        result = self.apply("conditions", "--bypass", "CLI bypass", "--outer", "--inner")
        check(enabled.exists() and not bypassed.exists(), "Nested flag conjunction failed")
        self.apply("conditions", "--bypass", "unknown-task", expected=1)
        self.apply("conditions", "--not-a-profile-flag", expected=1)
        check("\x1b" not in result.stdout, "Plain output retained terminal escapes")
        logs = sorted(self.logs.glob("*.log"), key=lambda p: p.stat().st_mtime_ns)
        check(bool(logs), "No run logs created")
        latest = logs[-1]
        log = latest.read_text()
        check("\x1b" not in log and "RED\nNEXT" in log and "Local message" in log, "Log sanitation/message output failed")
        check(stat.S_IMODE(latest.stat().st_mode) == 0o600, "Log file is not private")
        for logfile in logs:
            check("BEGIN OPENSSH PRIVATE KEY" not in logfile.read_text(), "Private key leaked into log")

    def chaining_and_failure(self):
        order_file = self.scratch / "order"
        self.write("child", 'tasks {\n' + task("Child", [f"printf child >> {order_file}"]) + '}\n')
        (self.profiles / "snippets/nested.hcl").write_text('''snippet "inner" {
  commands = [COMMAND]
}
snippet "outer" {
  commands = [run("inner")]
}
'''.replace("COMMAND", quote(f"printf snippet >> {order_file}")))
        self.write("parent", 'include = ["child"]\ntasks {\n  task "Parent" {\n    order = 0\n'
                   '    script = [run("outer"), ' + quote(f"printf parent >> {order_file}") + ']\n  }\n}\n')
        self.apply("parent")
        check(order_file.read_text() == "childsnippetparent", "Profile/snippet execution order differs")
        marker = self.scratch / "after-failure"
        self.write("failure", 'tasks {\n' + task("Fails", ["exit 7", "touch " + str(marker)])
                   + task("Pending", ["touch " + str(marker)], 1) + '}\n')
        result = self.apply("failure", expected=7)
        check("1 failed" in result.stdout and "2 pending" in result.stdout, "Failure/pending result counts differ")
        check(not marker.exists(), "Execution continued after failure")

    def task_locks(self):
        state_dir = "/etc/plonkr/.states"

        def lines(path):
            return len(path.read_text().splitlines()) if path.exists() else 0

        def state_file(profile):
            return state_dir + "/" + hashlib.sha256(profile.encode()).hexdigest()[:16] + ".json"

        tool = self.scratch / "lock-tool"
        version = self.scratch / "lock-version"
        runs = self.scratch / "lock-runs"
        after = self.scratch / "lock-after"
        version.write_text("v1\n")
        lock = ('    lock {\n      exists = [' + quote(tool) + ']\n      eval = [' + quote("cat " + str(version))
                + ']\n    }\n')
        self.write("locks", 'tasks {\n' + task("Locked", ["echo run >> " + str(runs)], 0, lock)
                   + task("After", ["echo after >> " + str(after)], 1) + '}\n')
        held = "bypassed by lock: exists and eval unchanged"

        # With no recorded state the task runs, and the state it leaves is recorded.
        result = self.apply("locks")
        check(lines(runs) == 1 and held not in result.stdout, "Locked task did not run on the first run")
        # Once the path exists and eval matches that state, the task is bypassed
        # and the next task still runs.
        tool.write_text("x")
        result = self.apply("locks")
        check(lines(runs) == 1 and held in result.stdout, "Held lock did not bypass the task")
        check("1 bypassed" in result.stdout and "1 completed" in result.stdout, "Bypassed lock counts differ")
        check(lines(after) == 2, "Following task did not run after a bypassed lock")

        # A changed eval result runs the task again and is then recorded.
        version.write_text("v2\n")
        self.apply("locks")
        check(lines(runs) == 2, "Changed eval result did not run the task")
        self.apply("locks")
        check(lines(runs) == 2, "Recorded eval result did not hold")

        # --force runs a held task; --dry-run never connects or probes.
        self.apply("locks", "--force")
        check(lines(runs) == 3, "--force did not run a held task")
        result = self.apply("locks", "--dry-run")
        check("lock is evaluated when the task runs" in result.stdout and lines(runs) == 3, "Dry run lock note differs")
        self.apply("locks")
        check(lines(runs) == 3, "State recorded by --force did not hold")

        # --bypass wins over --force.
        self.apply("locks", "--bypass", "Locked", "--force")
        check(lines(runs) == 3, "Explicit bypass did not win over --force")

        # State is private, root-owned and written through sudo by the non-root login.
        mode = self.shell("stat -c '%a %U' " + state_dir + " " + shlex.quote(state_file("locks"))).stdout.split()
        check(mode == ["700", "root", "600", "root"], f"State ownership or mode differs: {mode}")
        check("tmp." not in self.shell("ls -A " + state_dir).stdout, "Temporary state file left behind")

        # exists alone keeps no state.
        self.write("lock-exists", 'tasks {\n' + task("Exists only", ["echo run >> " + str(runs)], 0,
                   '    lock {\n      exists = [' + quote(tool) + ']\n    }\n') + '}\n')
        self.apply("lock-exists")
        check(lines(runs) == 3, "exists-only lock did not bypass")
        self.shell("test ! -e " + shlex.quote(state_file("lock-exists")))
        tool.unlink()
        self.apply("lock-exists")
        check(lines(runs) == 4, "exists-only lock held without the path")

        # A failed task records nothing, so it is never wrongly bypassed.
        self.write("lock-fail", 'tasks {\n' + task("Fails", ["exit 3"], 0,
                   '    lock {\n      eval = [' + quote("cat " + str(version)) + ']\n    }\n') + '}\n')
        self.apply("lock-fail", expected=3)
        self.shell("test ! -e " + shlex.quote(state_file("lock-fail")))

    def edge_cases(self):
        def lines(path):
            return len(path.read_text().splitlines()) if path.exists() else 0

        # A profile reached through more than one include path runs once.
        order_file = self.scratch / "edge-order"
        self.write("edge-shared", 'tasks {\n' + task("Shared", [f"printf shared >> {order_file}"]) + '}\n')
        self.write("edge-left", 'include = ["edge-shared"]\ntasks {\n' + task("Left", [f"printf left >> {order_file}"]) + '}\n')
        self.write("edge-right", 'include = ["edge-shared"]\ntasks {\n' + task("Right", [f"printf right >> {order_file}"]) + '}\n')
        self.write("edge-diamond", 'include = ["edge-left", "edge-right"]\ntasks {\n' + task("Top", [f"printf top >> {order_file}"]) + '}\n')
        self.apply("edge-diamond")
        check(order_file.read_text() == "sharedleftrighttop", f"Shared include did not run once: {order_file.read_text()!r}")
        self.write("edge-duplicate", 'include = ["edge-shared", "edge-shared"]\n')
        check("more than once" in self.cli("validate", "edge-duplicate", expected=1).stdout, "Duplicate include accepted")

        # A locked task in a shared profile is valid, and its lock works through the diamond.
        marker, locked_runs = self.scratch / "edge-lock-marker", self.scratch / "edge-lock-runs"
        locked = 'tasks {\n' + task("Shared locked", [f"touch {marker}", f"echo run >> {locked_runs}"], 0,
                                    '    lock {\n      exists = [' + quote(marker) + ']\n    }\n') + '}\n'
        self.write("edge-locked", locked)
        self.write("edge-lock-left", 'include = ["edge-locked"]\n')
        self.write("edge-lock-right", 'include = ["edge-locked"]\n')
        self.write("edge-lock-top", 'include = ["edge-lock-left", "edge-lock-right"]\n')
        self.apply("edge-lock-top")
        self.apply("edge-lock-top")
        check(lines(locked_runs) == 1, "Locked task in a shared profile did not run exactly once across two runs")

        # Built-in flag names cannot be redefined by a profile, and never crash the CLI.
        self.write("edge-force", 'tasks {\n' + task("Forced", ["true"]).replace('"true"', 'flag("force", "true")') + '}\n')
        result = self.apply("edge-force", expected=1)
        check("reserved flag name" in result.stdout and "panic" not in result.stdout.lower(), f"Reserved flag name not rejected cleanly: {result.stdout}")

        # A deploy key never applies to an https:// repository.
        self.write("edge-https-key", f'''repository "web" {{
  url = "https://example.invalid/team/web.git"
  path = "/srv/edge-web"
  user = "app"
  key = {quote(self.deploy)}
}}
tasks {{
  task "Clone" {{
    order = 0
    setup = [repo("web")]
  }}
}}
''')
        check("key applies only to SSH" in self.cli("validate", "edge-https-key", expected=1).stdout, "https URL with a key accepted")

        # Lock paths and task names are data: quotes, substitutions and unicode stay inert.
        evidence = self.scratch / "EDGE-EVIDENCE"
        hostile = self.scratch / "it's $(touch EDGE-EVIDENCE) `touch EDGE-EVIDENCE` a b"
        hostile.write_text("x")
        hostile_runs = self.scratch / "edge-hostile-runs"
        self.write("edge-hostile", 'tasks {\n' + task("Hostile path", [f"echo run >> {hostile_runs}"], 0,
                   '    lock {\n      exists = [' + quote(hostile) + ']\n    }\n') + '}\n')
        result = self.apply("edge-hostile")
        check("bypassed by lock: exists" in result.stdout and lines(hostile_runs) == 0, "Hostile lock path was not held")
        check(not evidence.exists(), "A lock path was executed as shell code")
        hostile.unlink()
        self.apply("edge-hostile")
        check(lines(hostile_runs) == 1, "Missing hostile lock path did not run the task")

        version, named_runs = self.scratch / "edge-name-version", self.scratch / "edge-name-runs"
        version.write_text("v1\n")
        weird_name = 'Zażółć "quoted" \'single\' $x ✓'
        self.write("edge-name", 'name = "Name with \'quotes\' and \\"double\\" ✓"\ntasks {\n'
                   + task(weird_name, [f"echo run >> {named_runs}"], 0, '    lock {\n      eval = [' + quote("cat " + str(version)) + ']\n    }\n') + '}\n')
        self.apply("edge-name")
        self.apply("edge-name")
        check(lines(named_runs) == 1, "Lock state for a task with quotes and unicode in its name was lost")
        version.write_text("v2\n")
        self.apply("edge-name")
        check(lines(named_runs) == 2, "Changed eval result did not rerun a task with an unusual name")

        # A profile edited on Windows (CRLF) never leaks carriage returns into remote commands.
        crlf_file = self.scratch / "edge-crlf-output"
        text = ('tasks {\n  task "CRLF" {\n    order = 0\n    script = [<<-EOT\n      printf \'one\\n\' > ' + str(crlf_file)
                + '\n      printf \'two\\n\' >> ' + str(crlf_file) + '\n    EOT\n    ]\n  }\n}\n')
        (self.profiles / "edge-crlf.hcl").write_bytes(text.replace("\n", "\r\n").encode())
        self.apply("edge-crlf")
        check(crlf_file.read_bytes() == b"one\ntwo\n", f"CRLF leaked into a remote command: {crlf_file.read_bytes()!r}")

        # A command's own output can be large without stalling the run or the log.
        self.write("edge-large", 'tasks {\n' + task("Large output", ["head -c 3000000 /dev/zero | tr '\\0' x; echo; seq 1 50000"]) + '}\n')
        result = self.apply("edge-large")
        check("Complete." in result.stdout and "\n50000\n" in result.stdout, "Large output run did not complete")
        largest = max(self.logs.glob("*.log"), key=lambda p: p.stat().st_mtime_ns)
        check(largest.stat().st_size > 3_000_000 and stat.S_IMODE(largest.stat().st_mode) == 0o600, "Large output log is missing or not private")

        # An unreachable host is a connection failure (255), reported as failed and logged.
        result = self.cli("run", "plonkr-no-such-host.invalid", "edge-shared", "--no-tui", expected=255)
        check("Failed." in result.stdout, "Unreachable host was not reported as failed")

        # An interrupted SSH config update leaves a lock that must be diagnosed, not ignored.
        self.repository_profile("stale-lock-fixture")
        lock = "/var/lib/app/.ssh/.plonkr-config.lock"
        self.shell("install -d -m 700 -o app -g app " + lock)
        result = self.apply("stale-lock-fixture", expected=1)
        check("Another SSH config update is active" in result.stdout and "remove " + lock in result.stdout,
              f"Stale SSH config lock was not explained: {result.stdout[-1500:]}")
        self.shell("test -d " + lock)
        self.shell("rmdir " + lock)
        self.apply("stale-lock-fixture")
        self.shell("test -f /srv/stale-lock-fixture/README; test ! -e " + lock)

    def invalid_plan_prevents_changes(self):
        marker = self.scratch / "invalid-plan-executed"
        self.write("invalid", 'tasks {\n' + task("First", ["touch " + str(marker)])
                   + '  task "Wrong phase" {\n    order = 1\n    script = [user("absent")]\n  }\n}\n')
        result = self.apply("invalid", expected=1)
        check("only allowed in setup" in result.stdout, "Phase validation error missing")
        check(not marker.exists(), "Invalid plan executed an earlier action")
        self.write("cycle-a", 'include = ["cycle-b"]\n')
        self.write("cycle-b", 'include = ["cycle-a"]\n')
        check("cycle" in self.cli("validate", "cycle-a", expected=1).stdout, "Include cycle accepted")

    def arguments(self):
        example = ROOT / "examples/arguments.hcl"
        result = self.cli("run", self.host, example, "--no-tui",
                          "--arg", "app_name=api", "--arg", "port=9000")
        check("Application: api, port: 9000" in result.stdout, "Arguments example did not execute with supplied values")
        snippets = self.profiles / "snippets"
        snippets.mkdir(exist_ok=True)
        shutil.copyfile(ROOT / "examples/snippets/arguments.hcl", snippets / "arguments.hcl")
        source = example.read_text().replace('    default = "demo"', '')
        self.write("inputs", source)
        missing = self.apply("inputs", expected=1)
        check("missing profile arguments: app_name" in missing.stdout, "Unattended missing input accepted")
        invalid = self.apply("inputs", "--arg", "app_name=api", "--arg", "port=80", expected=1)
        check("range" in invalid.stdout, "Invalid port accepted")
        contract = source.replace('port = args.port', 'typo = args.port')
        self.write("inputs-broken", contract)
        check('requires argument "port"' in self.apply("inputs-broken", expected=1).stdout,
              "Missing forwarding must fail before requesting the profile's missing answer")
        code, output = self.terminal("inputs", ["--no-tui"], answers=[
            ("Application name:", "Bad!\n"),
            ("Application name:", "terminalapp\n"),
            ("Application port [8080]:", "\n"),
        ])
        check(code == 0 and "Application: terminalapp, port: 8080" in output,
              "Interactive validation/defaults failed: " + output[-2500:])
        code, output = self.terminal("inputs", answers=[
            ("Application name:", "tuiapp\n"),
            ("Application port [8080]:", "\n"),
        ])
        check(code == 0 and "\x1b[?1049h" in output,
              "TUI did not start after input collection: " + output[-2500:])
        code, output = self.terminal("inputs", ["--no-tui"], answers=[("Application name:", "\x03")])
        check(code == 130, "Argument cancellation must exit 130: " + output[-2500:])
        injected = self.scratch / "argument-injection"
        destination = self.scratch / "quoted-value"
        payload = "a'b; $(touch " + str(injected) + ") \"c\""
        self.write("quoted-input", '''arguments {
  argument "text" { type = string }
  argument "output" { type = string }
}
tasks {
  task "Quote input" {
    order = 0
    script = ["printf '%s' ${shellquote(args.text)} > ${shellquote(args.output)}"]
  }
}
''')
        self.apply("quoted-input", "--arg", "text=" + payload, "--arg", "output=" + str(destination))
        check(destination.read_text() == payload and not injected.exists(), "shellquote did not preserve input as literal data")

    def argument_edges(self):
        marker = self.scratch / "argument-preflight-marker"
        early = 'tasks {\n' + task("First must never run", ["touch " + str(marker)])
        for label, extra, flags in [
            ("flag-disabled", 'script = [flag("optional", run("show-app-inputs", {name = "app"}))]', []),
            ("profile-bypassed", 'bypass = true\nscript = [run("show-app-inputs", {name = "app"})]', []),
            ("CLI-bypassed", 'script = [run("show-app-inputs", {name = "app"})]', ["--bypass", "Broken"]),
            ("late-invalid-value", 'script = [run("show-app-inputs", {name = "app", port = 80})]', []),
        ]:
            self.write("argument-edge-" + label,
                       early + 'task "Broken" {\norder = 1\n' + extra + '\n}\n}\n')
            self.apply("argument-edge-" + label, *flags, expected=1)
            check(not marker.exists(), label + " allowed an earlier task to execute")

        counter = self.scratch / "argument-shared-count"
        self.write("argument-shared", '''arguments {
  argument "n" {
    type = integer
    default = 0
  }
  argument "enabled" {
    type = bool
    default = true
  }
}
tasks {
  task "Shared arguments" {
    order = 0
    script = ["printf '%s:%s\\n' ${args.n} ${args.enabled} >> ''' + str(counter) + '''"]
  }
}
''')
        self.write("argument-left", 'include "argument-shared" { arguments = {enabled = false} }\n')
        self.write("argument-right", 'include "argument-shared" { arguments = {n = 0, enabled = false} }\n')
        self.write("argument-diamond", 'include = ["argument-left", "argument-right"]\n')
        self.apply("argument-diamond", "--dry-run")
        check(not counter.exists(), "Dry run wrote argument-dependent target state")
        self.apply("argument-diamond")
        check(counter.read_text() == "0:false\n", "Shared inputs did not merge once or lost zero/false")
        self.write("argument-right", 'include "argument-shared" { arguments = {n = 1, enabled = false} }\n')
        result = self.apply("argument-diamond", expected=1)
        check("different arguments" in result.stdout and counter.read_text() == "0:false\n",
              "Conflicting include inputs changed the target")

        for number in (-(2**63), 2**63 - 1):
            self.apply("argument-shared", "--arg", "n=" + str(number), "--arg", "enabled=false")
        check(counter.read_text().splitlines()[-2:] == [str(-(2**63)) + ":false", str(2**63 - 1) + ":false"],
              "Signed integer boundaries were not preserved through SSH")

        files = self.profiles / "files"
        files.mkdir(exist_ok=True)
        (files / "argument-edge.service.tmpl").write_text(
            "[Unit]\nDescription=Argument edge fixture\n[Service]\nUser=${user}\nExecStart=${exec_start}\n")
        self.write("argument-resources", '''arguments {
  argument "account" { type = string }
  argument "gid" { type = integer }
  argument "zone" { type = string }
  argument "url" { type = string }
  argument "key" { type = string }
  argument "checkout" { type = string }
  argument "port" { type = integer }
}
configuration {
  groups = [{name = args.account, gid = args.gid}]
  users = [{name = args.account, groups = [args.account], service = true}]
  timezone = args.zone
}
repository "argument-repo" {
  url = args.url
  key = args.key
  path = args.checkout
  user = args.account
}
unit "plonkr-arguments.service" {
  source = "argument-edge.service.tmpl"
  vars = {user = args.account, exec_start = "/usr/bin/printf port-${args.port}"}
}
tasks {
  task "Argument resources" {
    order = 0
    setup = [repo("argument-repo"), unit("plonkr-arguments.service")]
  }
}
''')
        resource_args = ["--arg", "account=argedge", "--arg", "gid=29123", "--arg", "zone=UTC",
                         "--arg", "url=" + self.repo_url, "--arg", "key=" + str(self.deploy),
                         "--arg", "checkout=/srv/plonkr-argument-checkout", "--arg", "port=9001"]
        self.apply("argument-resources", *resource_args)
        check(run("id", "-gn", "argedge").stdout.strip() == "argedge", "Argument account/group creation failed")
        check(run("getent", "group", "argedge").stdout.split(":")[2] == "29123", "Argument GID was not applied")
        unit = Path("/etc/systemd/system/plonkr-arguments.service").read_text()
        check("User=argedge" in unit and "port-9001" in unit, "Argument unit vars were not rendered")
        check(self.shell("stat -c '%U' /srv/plonkr-argument-checkout/.git").stdout.strip() == "argedge",
              "Argument repository owner/path did not apply")
        self.apply("argument-resources", *resource_args)

    def terminal(self, name, flags=(), cancel=False, answer=None, answers=None):
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 35, 110, 0, 0))
        process = subprocess.Popen([str(BINARY), "run", self.host, name, *flags],
                                   stdin=slave, stdout=slave, stderr=slave,
                                   env=self.env, start_new_session=True,
                                   preexec_fn=lambda: fcntl.ioctl(0, termios.TIOCSCTTY, 0))
        os.close(slave)
        data = bytearray()
        sent = False
        answer_index = 0
        answer_offset = 0
        deadline = time.monotonic() + 30
        try:
            while time.monotonic() < deadline:
                ready, _, _ = select.select([master], [], [], 0.1)
                if ready:
                    try:
                        chunk = os.read(master, 65536)
                    except OSError as error:
                        if error.errno == errno.EIO:
                            break
                        raise
                    if not chunk:
                        break
                    data.extend(chunk)
                    if answers and answer_index < len(answers):
                        needle, response = answers[answer_index]
                        position = data.find(needle.encode(), answer_offset)
                        if position >= 0:
                            os.write(master, response.encode())
                            answer_index += 1
                            answer_offset = position + len(needle.encode())
                    if answer is not None and not sent and b"Replace this key?" in data:
                        os.write(master, answer.encode())
                        sent = True
                elif process.poll() is not None:
                    break
                # A displayed command can contain CANCEL_READY before SSH starts.
                # Require a file created by the real remote command instead.
                if cancel and not sent and (self.scratch / "cancel-ready").exists():
                    os.write(master, b"q")
                    sent = True
            try:
                code = process.wait(timeout=5)
            except subprocess.TimeoutExpired as error:
                raise AssertionError("PTY run did not finish within 35 seconds") from error
            if cancel:
                check(sent, "Cancellation readiness marker was not observed")
            return code, data.decode(errors="replace")
        finally:
            if process.poll() is None:
                os.killpg(process.pid, signal.SIGKILL)
                process.wait(timeout=5)
            os.close(master)

    def waiting(self):
        identity_root = self.scratch / "ssh-identity"
        identity_root.mkdir()
        key = identity_root / "key with spaces"
        shutil.copyfile(self.control, key)
        key.chmod(0o600)
        before = hashlib.sha256(key.read_bytes()).hexdigest()
        alias = "plonkr-explicit-identity"
        with (Path.home() / ".ssh" / "config").open("a") as stream:
            stream.write(f"\nHost {alias}\n  HostName 127.0.0.1\n  User ubuntu\n"
                         f"  IdentityFile {self.deploy}\n  IdentitiesOnly yes\n"
                         f"  UserKnownHostsFile {self.known}\n  StrictHostKeyChecking yes\n"
                         "  BatchMode yes\n  ConnectTimeout 5\n")
        run("ssh", alias, "true", expected=255)
        identity_env = dict(self.env, PLONK_PROFILES_DIR=str(identity_root))
        (identity_root / ".plonkr").write_text("ssh_dir = " + quote(identity_root) + "\n")
        (identity_root / ".plonkr").chmod(0o600)
        profile = ('tasks {\n task "Connect" {\n order = 0\n ssh_connect {\n'
                   ' host = ' + quote(alias) + '\n timeout = "1s"\n'
                   ' identity_file = "${plonk.ssh_dir}/key with spaces"\n }\n }\n'
                   ' task "Work" {\n order = 1\n script = ["id -un"]\n }\n}\n')
        (identity_root / "main.hcl").write_text(profile)
        self.cli("validate", "main", env=identity_env)
        preview = self.cli("run", "main", "--dry-run", env=identity_env)
        check("planned" in preview.stdout, "Explicit identity dry run was not planned")
        output = self.cli("run", "main", "--no-tui", env=identity_env).stdout
        check("SSH target:" in output and "ubuntu" in output,
              "Explicit identity did not authenticate and execute subsequent work")
        check(hashlib.sha256(key.read_bytes()).hexdigest() == before,
              "Controller identity file changed")
        check("PRIVATE KEY" not in output, "Private key contents leaked to output")
        key.unlink()
        self.cli("validate", "main", env=identity_env)
        self.cli("run", "main", "--dry-run", env=identity_env)
        failed = self.cli("run", "main", "--no-tui", env=identity_env, expected=1)
        check("identity_file" in failed.stdout and "SSH target:" not in failed.stdout,
              "Missing explicit identity fell back to configured authentication")
        self.write("wait-ssh", 'tasks {\n task "SSH" {\n order = 0\n ssh_connect {\n host = '
                   + quote(self.host) + '\n timeout = "15s"\n }\n }\n}\n')
        preview = self.cli("run", "wait-ssh", "--dry-run")
        check("planned" in preview.stdout, "Connection dry run was not planned")
        self.shell("systemd-run --unit=plonkr-wait-restart --on-active=4s --timer-property=AccuracySec=100ms /bin/systemctl start ssh.socket ssh.service\n"
                   "systemctl stop ssh.socket ssh.service")
        try:
            output = self.cli("run", "wait-ssh", "--no-tui", "--tty").stdout
            check("reachable after" in output and "Connection refused" in output, "SSH did not retry until restart")
        finally:
            self.shell("systemctl start ssh.socket ssh.service")
        self.write("runtime-base", 'tasks {\n task "Included work" {\n order = 0\n'
                   ' script = ["id runtimeapp && touch /tmp/plonkr-runtime-included && echo INCLUDED_READY"]\n }\n}\n')
        self.write("runtime-ssh", 'include = ["runtime-base"]\nconfiguration { users = [{name = "runtimeapp"}] }\n'
                   'tasks {\n task "Prepare" {\n order = 0\n setup = [log("CONTROLLER_READY"), wait("1s")]\n }\n'
                   ' task "Connect" {\n order = 1\n ssh_connect {\n host = ' + quote(self.host)
                   + '\n timeout = "15s"\n }\n }\n task "Work" {\n order = 2\n'
                   ' lock { exists = ["/tmp/plonkr-runtime-done"] }\n'
                   ' script = ["test -f /tmp/plonkr-runtime-included && id runtimeapp && touch /tmp/plonkr-runtime-done && echo RUNTIME_READY"]\n }\n}\n')
        self.cli("run", "runtime-ssh", "--bypass", "Connect", expected=1)
        self.shell("! id runtimeapp >/dev/null 2>&1")
        output = self.cli("run", "runtime-ssh", "--no-tui").stdout
        check("RUNTIME_READY" in output and "SSH target:" in output, "Runtime connection did not reach configuration/work")
        check(output.index("CONTROLLER_READY") < output.index("SSH target:") < output.index("INCLUDED_READY") < output.index("RUNTIME_READY"), "Runtime/include ordering failed")
        journal = max(self.logs.glob("*.log"), key=lambda path: path.stat().st_mtime_ns).read_text()
        check("SSH target:" in journal and "reachable after" in journal, "Connection output missing from journal")
        self.cli("run", "runtime-ssh", "--no-tui")  # lock probes use the runtime target too
        # Use a guaranteed closed local port via a temporary SSH alias.
        with open(Path.home() / ".ssh/config", "a") as config:
            config.write("\nHost plonkr-unreachable\n HostName 127.0.0.1\n Port 1\n")
        self.write("wait-timeout", 'tasks {\n task "Timeout" {\n order = 0\n ssh_connect {\n host = "plonkr-unreachable"\n timeout = "2s"\n }\n }\n}\n')
        output = self.cli("run", "wait-timeout", "--no-tui", expected=1).stdout
        check("timed out after 2s" in output and "Connection refused" in output, "Timeout lost its last reason")
        self.cli("run", "wait-timeout", "--bypass", "Timeout")
        for function in ['wait_ssh("2m")', 'wait_until("true", "2m")']:
            self.write("removed-wait", 'tasks {\n task "Old" {\n order = 0\n setup = [' + function + ']\n }\n}\n')
            self.cli("validate", "removed-wait", expected=1)

    def host_key_approval(self):
        marker = self.scratch / "host-key-approved"
        self.write("host-key-approval", 'tasks {\n task "Runtime connection" {\n order = 0\n'
                   ' ssh_connect {\n host = ' + quote(self.host) + '\n timeout = "15s"\n }\n }\n'
                   + task("Host trust", [f"touch {marker}"], 1) + '}\n')
        original = self.known.read_bytes()
        try:
            for changed in (False, True):
                # The controller key is valid, but belongs to a different host identity.
                stale = "127.0.0.1 " + self.control.with_suffix(".pub").read_text()
                self.known.write_text(stale if changed else "")
                before = self.known.read_bytes()
                marker.unlink(missing_ok=True)
                code, output = self.terminal("host-key-approval", ["--no-tui", "--force", "--auto-approve"],
                    answers=[("Trust this key for this run and continue?", "no\n")])
                check(code != 0 and not marker.exists(), "Unapproved host executed a task")
                check("SHA256:" in output, "Host fingerprint missing")
                code, output = self.terminal("host-key-approval",
                    answers=[("Trust this key for this run and continue?", "yes\n")])
                check(code == 0 and marker.exists(), "Approved host did not continue: " + output)
                check(output.count("\x1b[?1049h") >= 2, "TUI did not resume after runtime SSH trust")
                check(self.known.read_bytes() == before, "Approval overwrote existing host trust")
                check("Duration:" in output, "Final screen omitted run duration")
        finally:
            self.known.write_bytes(original)

    def terminal_paths(self):
        self.write("terminal", 'tasks {\n' + task("Terminal", ["echo TERMINAL_READY; sleep 1"]) + '}\n')
        code, output = self.terminal("terminal")
        check(code == 0 and "TERMINAL_READY" in output and "Complete." in output, "Live TUI run failed")
        check("\x1b[?1049h" in output, "TUI did not use alternate screen")
        self.write("tty", 'tasks {\n' + task("TTY", ["test -t 0; echo REMOTE_TTY_READY"]) + '}\n')
        code, output = self.terminal("tty", ["--tty"])
        check(code == 0 and "REMOTE_TTY_READY" in output, "Remote PTY was not allocated")
        self.write("cancel", 'tasks {\n' + task("Cancellation", ["touch " + str(self.scratch / "cancel-ready") + "; echo CANCEL_READY; sleep 20"])
                   + task("Unreached", ["echo SHOULD_NOT_RUN"], 1) + '}\n')
        code, output = self.terminal("cancel", cancel=True)
        check(code == 130 and "Cancelled." in output, f"Cancellation result differs: code={code}, output={output[-2000:]}")

    def profile_values(self):
        """Values in graph discovery, accounts, snippets and protected commands."""
        value = "PROFILE-VALUE-" + os.urandom(24).hex() + "-'\"$`"
        variables = self.profiles / ".plonkr"
        variables.write_text('account = "plonkrvalues"\ngid = 28642\n'
                             'timezone = "Europe/Amsterdam"\norder = 10\nbypass = false\n'
                             'include_name = "value-base"\nsnippet = "value-greet"\n'
                             'flag = "value-extra"\nport = 8080\nsecret = ' + quote(value) + '\n')
        variables.chmod(0o600)
        self.write("value-base", 'tasks {\n' + task("Included value task", ["echo INCLUDED_VALUES"], 30) + '}\n')
        snippets = self.profiles / "snippets"
        snippets.mkdir(exist_ok=True)
        snippet = snippets / "profile-values.hcl"
        snippet.write_text('snippet "value-greet" {\n commands = ["printf %s ${shellquote(plonk.secret)}"]\n}\n')
        ready = self.scratch / "profile-values-ready"
        release = self.scratch / "profile-values-release"
        child = ('echo $$ > ' + shlex.quote(str(ready))
                 + '; while [ ! -e ' + shlex.quote(str(release)) + ' ]; do sleep 0.1; done')
        command = 'printf %s ${shellquote(plonk.secret)}; sh -c ' + shlex.quote(child)
        source = '''include = [plonk.include_name]
arguments {
 argument "port" {
  type = integer
  default = plonk.port
 }
}
configuration {
 timezone = plonk.timezone
 groups = [{name = plonk.account, gid = plonk.gid}]
 users = [{name = plonk.account, groups = [plonk.account]}]
}
tasks {
 task "Profile values" {
  order = plonk.order
  bypass = plonk.bypass
  script = [run(plonk.snippet), flag(plonk.flag, "echo VALUE_FLAG_${args.port}"), ''' + quote(command).replace('$${', '${') + ''']
  lock { eval = ["printf %s ${shellquote(plonk.secret)}"] }
 }
}
'''
        self.write("profile-values", source)
        process = None
        try:
            preview = self.apply("profile-values", "--dry-run", "--value-extra").stdout
            check(value not in preview, "Profile values leaked in preview")
            process = subprocess.Popen([str(BINARY), "run", self.host, "profile-values", "--no-tui", "--value-extra"],
                                       env=self.env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline and not ready.exists() and process.poll() is None:
                time.sleep(0.05)
            check(ready.exists(), "Interpolated command never reached its live positive control")
            argv = run("ps", "ax", "-o", "args=").stdout
            encoded = base64.b64encode(value.encode()).decode()
            check(value not in argv and encoded not in argv, "Interpolated secret entered process arguments")
            release.touch()
            output, _ = process.communicate(timeout=20)
            check(process.returncode == 0 and "INCLUDED_VALUES" in output,
                  "Values in the include, account, snippet, lock or command failed")
            check("VALUE_FLAG_8080" not in output and "[sensitive]" in output,
                  "Dynamic flag/default values were not masked")
            check(value not in output and encoded not in output, "Interpolated output leaked")
            check(self.shell("getent group plonkrvalues | cut -d: -f3").stdout.strip() == "28642",
                  "Variable-backed GID was not applied")
            check(self.shell("id -gn plonkrvalues").stdout.strip() == "plonkrvalues",
                  "Variable-backed account was not created")
            for log in self.logs.glob("*"):
                if log.is_file():
                    contents = log.read_text(errors="replace")
                    check(value not in contents and encoded not in contents, "Profile value leaked in journal")
        finally:
            release.touch()
            if process is not None and process.poll() is None:
                process.kill()
                process.communicate(timeout=10)
            variables.unlink(missing_ok=True)
            snippet.unlink(missing_ok=True)
            self.shell("userdel -r plonkrvalues 2>/dev/null || :; groupdel plonkrvalues 2>/dev/null || :")

    def plonk_variables(self):
        """Controller files, real non-root SSH environments and output masking."""
        value = "SENTINEL-" + os.urandom(24).hex() + "-'\"$`=\ntrailing\n\n"
        source = self.profiles / ".plonkr"
        source.write_text("secret = " + quote(value) + "\nunused = \"controller-only-value\"\n")
        source.chmod(0o600)
        def live_session(before):
            created = set(Path("/tmp").glob(".plonkr-step.*")) - before
            check(len(created) == 1, "Expected one private variable session directory")
            directory = created.pop()
            check(stat.S_IMODE(directory.stat().st_mode) == 0o700, "Session directory is not private")
            check({p.name for p in directory.iterdir()} == {"input"}, "Session wrote an unexpected file")
            fifo = directory / "input"
            info = fifo.stat()
            check(stat.S_ISFIFO(info.st_mode) and stat.S_IMODE(info.st_mode) == 0o600,
                  "Step input must be a private FIFO, never a regular data file")
            return directory

        def removed_session(directory):
            deadline = time.monotonic() + 5
            while directory.exists() and time.monotonic() < deadline:
                time.sleep(0.05)
            check(not directory.exists(), "Session left its FIFO/directory behind")

        encoded = base64.b64encode(value.encode()).decode()
        marker = value.split("\n", 1)[0]
        ready, release = self.scratch / "variable-ready", self.scratch / "variable-release"
        child = "echo $$ > " + shlex.quote(str(ready)) + "; while [ ! -e " + shlex.quote(str(release)) + " ]; do sleep 0.1; done"
        command = ('printf %s "$PLONK_SECRET"; printf %s "$PLONK_SECRET" | base64 -w0; '
                   + "sh -c " + shlex.quote(child))
        self.write("variable-live", 'tasks {\n' + task("Sensitive step", [command])
                   + task("Isolated next step", ["if env | grep '^PLONK_SECRET='; then exit 9; fi; echo VARIABLE_ISOLATED"], 1) + '}\n')
        sessions_before = set(Path("/tmp").glob(".plonkr-step.*"))
        process = subprocess.Popen([str(BINARY), "run", self.host, "variable-live", "--no-tui"],
                                   env=self.env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        remote_pid = None
        try:
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline and not ready.exists() and process.poll() is None:
                time.sleep(0.05)
            check(ready.exists(), "Sensitive step never reached environment positive control")
            session_directory = live_session(sessions_before)
            remote_pid = int(ready.read_text())
            environment = Path(f"/proc/{remote_pid}/environ").read_bytes()
            check(("PLONK_SECRET=" + value).encode() in environment,
                  "Positive control: child did not inherit the exact value including trailing newlines")
            check(b"PLONK_UNUSED=" not in environment, "Unused controller value leaked to the target")
            args = run("ps", "ax", "-o", "args=").stdout
            check(marker not in args and encoded not in args, "Value entered controller/target process arguments")
            release.touch()
            output, _ = process.communicate(timeout=20)
            check(process.returncode == 0 and "VARIABLE_ISOLATED" in output,
                  "Sensitive step or subsequent environment isolation failed")
            check(marker not in output and encoded not in output and "[sensitive]" in output,
                  "Raw/encoded remote output was not masked")
            for log in self.logs.glob("*"):
                if log.is_file():
                    contents = log.read_text(errors="replace")
                    check(marker not in contents and encoded not in contents, "Value leaked into a journal/summary")
            removed_session(session_directory)
            check(not Path(f"/proc/{remote_pid}").exists(), "Completed step left its environment process alive")
        finally:
            release.touch()
            if process.poll() is None:
                process.kill()
                process.communicate(timeout=10)

        for interruption in ("ssh", "controller"):
            # Abrupt controller-side SSH death must close the sensitive process tree
            # too. This is deliberately tested without a PTY or a script-level trap.
            # Markers contain PIDs only; the value remains exclusively in memory.
            killed_ready = self.scratch / ("variable-killed-ready-" + interruption)
            child = "echo $$ > " + shlex.quote(str(killed_ready)) + "; sleep 60"
            self.write("variable-killed-" + interruption, 'tasks {\n' + task("Interrupted sensitive step", [
                "sh -c " + shlex.quote(child) + " # needs $PLONK_SECRET"]) + '}\n')
            sessions_before = set(Path("/tmp").glob(".plonkr-step.*"))
            process = subprocess.Popen([str(BINARY), "run", self.host, "variable-killed-" + interruption, "--no-tui"],
                                       env=self.env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)

            def descendants(pid):
                result = set()
                pending = [pid]
                while pending:
                    current = pending.pop()
                    for children in Path(f"/proc/{current}/task").glob("*/children"):
                        try:
                            for number in children.read_text().split():
                                child_pid = int(number)
                                if child_pid not in result:
                                    result.add(child_pid)
                                    pending.append(child_pid)
                        except (OSError, ValueError):
                            pass
                return result

            def sensitive_processes():
                found = []
                for environ in Path("/proc").glob("[0-9]*/environ"):
                    try:
                        if ("PLONK_SECRET=" + value).encode() in environ.read_bytes():
                            found.append(int(environ.parent.name))
                    except OSError:
                        pass
                return found

            try:
                deadline = time.monotonic() + 15
                while time.monotonic() < deadline and not killed_ready.exists() and process.poll() is None:
                    time.sleep(0.05)
                check(killed_ready.exists(), "Interrupted step never reached environment positive control")
                session_directory = live_session(sessions_before)
                check(bool(sensitive_processes()), "Interrupted-step positive control has no sensitive environment")
                ssh_pids = []
                for pid in descendants(process.pid):
                    try:
                        if Path(f"/proc/{pid}/comm").read_text().strip() == "ssh":
                            ssh_pids.append(pid)
                    except OSError:
                        pass
                check(len(ssh_pids) == 1, "Could not identify the controller's sole SSH subprocess")
                os.kill(ssh_pids[0] if interruption == "ssh" else process.pid, signal.SIGKILL)
                output, _ = process.communicate(timeout=15)
                check(process.returncode != 0, "Killed SSH was reported as successful")
                check(marker not in output and encoded not in output, "Interrupted run leaked sensitive output")
                deadline = time.monotonic() + 5
                while time.monotonic() < deadline and sensitive_processes():
                    time.sleep(0.05)
                check(not sensitive_processes(), "Interrupted " + interruption + " left a running process with the sensitive environment")
                removed_session(session_directory)
            finally:
                if process.poll() is None:
                    process.kill()
                    process.communicate(timeout=10)
                # If cleanup is broken, leave no fixture carrying the value behind.
                # The failed assertion above still records the lifecycle regression.
                for pid in sensitive_processes():
                    try:
                        os.kill(pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass

        # File checks happen before a command can create this marker.
        changed = self.scratch / "variable-preflight-changed"
        self.write("variable-preflight", 'tasks {\n' + task("Preflight", [
            'printf %s "$PLONK_SECRET"; touch ' + shlex.quote(str(changed))]) + '}\n')
        self.apply("variable-preflight", "--tty", expected=1)
        source.chmod(0o640)
        self.apply("variable-preflight", expected=1)
        source.chmod(0o600)
        source.rename(self.profiles / ".plonkr.saved")
        self.apply("variable-preflight", expected=1)
        self.cli("validate", "variable-preflight")
        self.apply("variable-preflight", "--dry-run")
        (self.profiles / ".plonkr.saved").rename(source)
        check(not changed.exists(), "A variable preflight rejection made remote changes")

        # Locks get their own variables; a repeated completed lock holds.
        counter = self.scratch / "variable-lock-runs"
        lock = '    lock {\n      eval = [' + quote('printf %s "$PLONK_SECRET"') + ']\n    }\n'
        self.write("variable-lock", 'tasks {\n' + task("Variable lock", [
            "echo run >> " + shlex.quote(str(counter))], extra=lock) + '}\n')
        self.apply("variable-lock")
        self.apply("variable-lock")
        check(counter.read_text().splitlines() == ["run"], "Variable-backed lock did not hold on the second run")

        # Unit templates are the explicitly allowed disk-persistence exception.
        files = self.profiles / "files"
        files.mkdir(exist_ok=True)
        (files / "variable-unit.tmpl").write_text("[Unit]\nDescription=${token}\n[Service]\nExecStart=/bin/true\n")
        self.write("variable-unit", 'unit "plonkr-variable.service" {\n source = "variable-unit.tmpl"\n'
                   ' vars = {token = plonk.secret}\n}\ntasks {\n task "Private unit" {\n order = 0\n'
                   ' setup = [unit("plonkr-variable.service")]\n }\n}\n')
        unit = "/etc/systemd/system/plonkr-variable.service"
        try:
            output = self.apply("variable-unit").stdout
            check(value not in output and encoded not in output, "Unit value leaked into output")
            check(self.shell("stat -c '%a %U' " + unit).stdout.strip() == "600 root",
                  "Sensitive unit mode/owner differs")
            check(value in self.shell("cat " + unit).stdout, "Sensitive unit content differs")
        finally:
            self.shell("rm -f -- " + unit)
        source.unlink()

        # The source was controller-owned under scratch; after removing it and
        # the exceptional unit, no target file should hold our unique sentinel.
        # Avoid reporting a matching file's contents if this assertion fails.
        prefix = value.split("\n")[0].encode()
        scan = subprocess.run(["sudo", "-n", "python3", "-c", '''
import os, stat, sys
needle = sys.stdin.buffer.read()
for root in ("/tmp", "/etc", "/var", "/home"):
    for directory, dirs, files in os.walk(root):
        for name in files:
            path = os.path.join(directory, name)
            try:
                if not stat.S_ISREG(os.lstat(path).st_mode):
                    continue
                with open(path, "rb") as stream:
                    tail = b""
                    while chunk := stream.read(65536):
                        data = tail + chunk
                        if needle in data:
                            sys.exit(1)
                        tail = data[-len(needle):]
            except (OSError, PermissionError):
                pass
'''], input=prefix, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=90)
        check(scan.returncode == 0, "Sensitive step left target file residue")


def main():
    if os.environ.get("PLONKR_ACCEPTANCE_VM") != "1" or os.getuid() == 0:
        sys.exit("Run only as ubuntu inside the disposable Multipass suite VM, with PLONKR_ACCEPTANCE_VM=1.")
    if not Path("/run/cloud-init").exists():
        sys.exit("Expected a cloud-init disposable VM.")
    if not socket.gethostname().startswith("plonkr-suite-"):
        sys.exit("Expected a disposable VM named plonkr-suite-*. Refusing target changes.")
    with tempfile.TemporaryDirectory(prefix="plonkr-acceptance-") as temp:
        suite = Suite(Path(temp))
        try:
            suite.bootstrap()
        except Exception as error:
            case("fixture bootstrap", lambda: (_ for _ in ()).throw(error))
            return 1
        for name, function in [
            ("all shipped examples validate and preview", suite.examples_validate),
            ("Proxmox simulated API: LXC create, repeat, DHCP/static discovery and real SSH", suite.proxmox),
            ("MariaDB: create, repeat, existing accounts/data, password rotation and future database grants", suite.mariadb),
            ("MariaDB simple syntax: catalogs, selection, grants, flags, locks, failure and secrets", suite.mariadb_simple),
            ("minimal example over real SSH", suite.minimal_example),
            ("default, environment and explicit profile directory discovery", suite.profile_discovery),
            ("init starter, private variables, conflicts, relocated assets and local scripts over SSH", suite.init_setup),
            ("subfolder names, root includes, merge once, paths, cycles and confinement", suite.subfolder_profiles),
            ("application example provisions accounts, private clone, key and unit", suite.app_example),
            ("deferred and explicit user/group creation", suite.deferred_accounts),
            ("repeat application and independent git pull", suite.rerun_and_pull),
            ("commit and tag repository references", suite.repository_refs),
            ("missing/encrypted key preflight, preview and bypass", suite.preflight_keys),
            ("key replacement approval and automatic repository host acceptance", suite.key_conflict_and_trust),
            ("dynamic nested flags, both bypass forms, plain output and logs", suite.flags_bypass_and_logs),
            ("profile/snippet chaining and fail-fast result propagation", suite.chaining_and_failure),
            ("arguments: explicit forwarding, validation, defaults and real terminal prompts", suite.arguments),
            ("argument edges: disabled calls, shared includes, numeric bounds and managed resources", suite.argument_edges),
            ("task locks: exists, eval state, force, dry run and private state", suite.task_locks),
            ("edge cases: include once, reserved flags, hostile names, CRLF, large output, failures", suite.edge_cases),
            ("whole-plan validation before remote changes", suite.invalid_plan_prevents_changes),
            ("real PTY TUI, remote tty and cancellation", suite.terminal_paths),
            ("unknown and changed target host keys: refuse, approve and preserve existing trust", suite.host_key_approval),
            ("waiting: SSH restart, readiness, timeout, preview, bypass and journal", suite.waiting),
            ("variables: private sources, non-root SSH environment, process arguments, isolation, redaction, locks and units", suite.plonk_variables),
            ("profile values: discovery, typed accounts, includes, snippets, flags, locks and protected SSH commands", suite.profile_values),
        ]:
            case(name, function)
    return int(any(result["status"] != "passed" for result in RESULTS))


if __name__ == "__main__":
    sys.exit(main())
