import { mkdtemp, rm, writeFile } from 'node:fs/promises';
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
  await writeFile(variables, 'proxmox_token = "example-test-token-only"\ndatabase { password = "example-database-password-only" }\n', { mode: 0o600 });
  const cases = [
    ['examples', 'minimal.hcl', [], ['uname -a']],
    ['examples', 'minimal.pnk', [], ['uname -a']],
    ['examples', 'app-machine.hcl', [], ['application-checkout-ready']],
    ['examples', 'arguments.hcl', ['--arg', 'app_name=api', '--arg', 'port=9000'], ['api', '9000']],
    ['examples/proxmox', 'web.hcl', [], ['proxmox']],
    ['examples/mariadb', 'main.pnk', [], ['mariadb']],
    ['examples/mariadb', 'simple.pnk', [], ['mariadb']],
    ['examples/ai/shell', 'main.pnk', [], ['cd /var/lib/plonkr-demo', 'Plonkr shell migration example']],
    ['examples/ai/ansible', 'main.pnk', [], ['apt-get update', 'systemctl enable --now nginx']],
  ];
  for (const [directory, profile, args, expected] of cases) {
    const cwd = resolve(root, directory);
    const inputs = ['examples/proxmox', 'examples/mariadb'].includes(directory) ? [...args, '--plonk-file', variables] : args;
    const { stdout, stderr } = await exec(binary, ['validate', profile, ...inputs], { cwd, env });
    for (const value of expected) assert.ok((stdout + stderr).includes(value), `${directory}/${profile}: ${value}`);
    assert.doesNotMatch(stdout + stderr, /unresolved|required arguments/i, `${directory}/${profile}: incomplete validation`);
    // Provider preview may use a network: validate it offline only.
    if (directory !== 'examples/proxmox') {
      await exec(binary, ['run', 'example.invalid', profile, '--dry-run', '--no-tui', ...inputs], { cwd, env });
    }
    console.log(`Checked ${directory}/${profile}${directory === 'examples/proxmox' ? ' (offline; synthetic local token)' : ' (offline validate + dry-run)'}`);
  }
} finally {
  assert.equal(dirname(temp), resolve(tmpdir()));
  assert.ok(basename(temp).startsWith('plonkr-ai-check-'));
  await rm(temp, { recursive: true, force: true });
}
