import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { resolve, dirname, basename } from 'node:path';
import { promisify } from 'node:util';
import { execFile } from 'node:child_process';
import assert from 'node:assert/strict';
import { aiFiles } from './ai-docs.mjs';

const root = resolve(import.meta.dirname, '..');
await aiFiles(root); // Also enforce the reviewed CLI version and complete inputs.
const exec = promisify(execFile);
const temp = await mkdtemp(resolve(tmpdir(), 'plonkr-ai-check-'));
try {
  const binary = resolve(temp, process.platform === 'win32' ? 'plonk.exe' : 'plonk');
  await exec('go', ['build', '-o', binary, '.'], { cwd: root });
  const env = { ...process.env, PLONK_FILE_DISCOVERY: 'off' };
  delete env.PLONK_FILE;
  delete env.PLONK_PROFILES_DIR;
  const variables = resolve(temp, 'example-variables.hcl');
  await mkdir(resolve(temp, 'key.d'));
  await writeFile(resolve(temp, 'key.d/pve_lxc.pub'), 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIC+GM0WIGi0SlsxPPcAtHYNB5cypqd7bB6ieb6JgS4Q+ example-only\n');
  await writeFile(variables, `proxmox_token = "example-test-token-only"
proxmox {
  endpoint = "https://example.invalid:8006"
  id = "plonkr@pve!deploy"
  secret = "example-test-token-only"
}
root_pass = "example-root-password-only"
ssh_dir = ${JSON.stringify(temp.replaceAll('\\', '/'))}
database {
  password = "example-database-password-only"
  jdevries = "example-user-one-password-only"
  mvanbuijtene = "example-user-two-password-only"
}
`, { mode: 0o600 });
  const cases = [
    ['examples', 'minimal.hcl', [], ['uname -a']],
    ['examples', 'minimal.pnk', [], ['uname -a']],
    ['examples', 'app-machine.hcl', [], ['application-checkout-ready']],
    ['examples', 'arguments.hcl', ['--arg', 'app_name=api', '--arg', 'port=9000'], ['api', '9000']],
    ['examples/proxmox', 'web.hcl', [], ['proxmox']],
    ['examples/mariadb', 'main.pnk', [], ['mariadb']],
    ['examples/mariadb', 'simple.pnk', [], ['mariadb']],
    ['examples/database-server', 'main.pnk', ['--arg', 'bind_address=10.20.0.61'], ['Create container', 'Create Users']],
    ['examples/ai/shell', 'main.pnk', [], ['cd /var/lib/plonkr-demo', 'Plonkr shell migration example']],
    ['examples/ai/ansible', 'main.pnk', [], ['apt-get update', 'systemctl enable --now nginx']],
  ];
  for (const [directory, profile, args, expected] of cases) {
    const cwd = resolve(root, directory);
    const apiProfile = ['examples/proxmox', 'examples/database-server'].includes(directory);
    const inputs = (apiProfile || directory === 'examples/mariadb') ? [...args, '--plonk-file', variables] : args;
    const { stdout, stderr } = await exec(binary, ['validate', profile, ...inputs], { cwd, env });
    for (const value of expected) assert.ok((stdout + stderr).includes(value), `${directory}/${profile}: ${value}\n${stdout}\n${stderr}`);
    assert.doesNotMatch(stdout + stderr, /unresolved|required arguments/i, `${directory}/${profile}: incomplete validation`);
    // Provider preview may use a network: validate it offline only.
    if (!apiProfile) {
      await exec(binary, ['run', 'example.invalid', profile, '--dry-run', '--no-tui', ...inputs], { cwd, env });
    }
    console.log(`Checked ${directory}/${profile}${apiProfile ? ' (offline; synthetic local values)' : ' (offline validate + dry-run)'}`);
  }
} finally {
  assert.equal(dirname(temp), resolve(tmpdir()));
  assert.ok(basename(temp).startsWith('plonkr-ai-check-'));
  await rm(temp, { recursive: true, force: true });
}
