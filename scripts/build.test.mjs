import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, mkdir, writeFile, copyFile, stat, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { resolve, dirname, basename } from 'node:path';
import { promisify } from 'node:util';
import { execFile } from 'node:child_process';

test('website build excludes local variable files and directories', async () => {
  const root = await mkdtemp(resolve(tmpdir(), 'plonkr-site-test-'));
  try {
    await Promise.all(['scripts', 'docs/guide', 'docs/assets', 'docs/guide/.plonkr.private']
      .map(p => mkdir(resolve(root, p), { recursive: true })));
    await copyFile(resolve(import.meta.dirname, 'build.mjs'), resolve(root, 'scripts/build.mjs'));
    const page = '<html lang="en"><head><title>Fixture</title><meta name="viewport" content="width=device-width"></head><body>Public</body></html>';
    for (const p of ['index.html', '404.html', 'guide/index.html']) {
      await writeFile(resolve(root, 'docs', p), page);
    }
    for (const p of ['assets/site.css', '.nojekyll', 'robots.txt', 'sitemap.xml', 'install.sh', 'install.ps1']) {
      await writeFile(resolve(root, 'docs', p), '');
    }
    await writeFile(resolve(root, 'docs/CNAME'), 'plonkr.dev');
    const privateFiles = ['guide/.plonkr', 'assets/.plonkr.prod', 'guide/.plonkr.private/credential', 'guide/.env'];
    for (const p of privateFiles) await writeFile(resolve(root, 'docs', p), 'ARTIFICIAL-PRIVATE-FIXTURE');
    await promisify(execFile)(process.execPath, [resolve(root, 'scripts/build.mjs')]);
    assert.ok((await stat(resolve(root, 'dist/guide/index.html'))).isFile());
    for (const p of privateFiles) {
      await assert.rejects(stat(resolve(root, 'dist', p)), { code: 'ENOENT' });
    }
  } finally {
    assert.equal(dirname(root), resolve(tmpdir()));
    assert.ok(basename(root).startsWith('plonkr-site-test-'));
    await rm(root, { recursive: true, force: true });
  }
});
