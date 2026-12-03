import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, mkdir, writeFile, copyFile, stat, rm, readFile } from 'node:fs/promises';
import { packInputs, articleMarkdown } from './ai-docs.mjs';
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
    await copyFile(resolve(import.meta.dirname, 'ai-docs.mjs'), resolve(root, 'scripts/ai-docs.mjs'));
    for (const path of packInputs) {
      await mkdir(dirname(resolve(root, path)), {recursive: true});
      await copyFile(resolve(import.meta.dirname, '..', path), resolve(root, path));
    }
    const page = '<html lang="en"><head><title>Fixture</title><meta name="viewport" content="width=device-width"></head><body><main>Public</main></body></html>';
    for (const p of ['index.html', '404.html', 'guide/index.html', ...packInputs.filter(p => p.startsWith('docs/guide/')).map(p => p.slice(5))]) {
      await writeFile(resolve(root, 'docs', p), page);
    }
    for (const p of ['assets/site.css', '.nojekyll', 'robots.txt', 'sitemap.xml', 'install.sh', 'install.ps1']) {
      await writeFile(resolve(root, 'docs', p), '');
    }
    await writeFile(resolve(root, 'docs/CNAME'), 'plonkr.dev');
    await mkdir(resolve(root, 'docs/design'), {recursive: true});
    await writeFile(resolve(root, 'docs/design/private-note.md'), 'DESIGN-CANARY');
    await writeFile(resolve(root, 'AGENTS.md'), 'WORKSPACE-CANARY');
    const privateFiles = ['guide/.plonkr', 'assets/.plonkr.prod', 'guide/.plonkr.private/credential', 'guide/.env'];
    for (const p of privateFiles) await writeFile(resolve(root, 'docs', p), 'ARTIFICIAL-PRIVATE-FIXTURE');
    await promisify(execFile)(process.execPath, [resolve(root, 'scripts/build.mjs')]);
    assert.ok((await stat(resolve(root, 'dist/guide/index.html'))).isFile());
    for (const p of privateFiles) {
      await assert.rejects(stat(resolve(root, 'dist', p)), { code: 'ENOENT' });
    }
    const context = await readFile(resolve(root, 'dist/ai/plonkr/references/plonkr-full.txt'), 'utf8');
    assert.ok(context.includes('## Source: CLI.md'));
    for (const path of packInputs.filter(p => p.startsWith('examples/'))) {
      assert.ok(context.includes(`## Source: ${path}`), path);
    }
    assert.ok(!/DESIGN-CANARY|WORKSPACE-CANARY|ARTIFICIAL-PRIVATE-FIXTURE/.test(context));
    await assert.rejects(stat(resolve(root, 'dist/design')), { code: 'ENOENT' });
    const skill = await readFile(resolve(root, 'dist/ai/plonkr/SKILL.md'), 'utf8');
    for (const [, href] of skill.matchAll(/\]\(([^)]+)\)/g)) {
      assert.ok((await stat(resolve(root, 'dist/ai/plonkr', href))).isFile());
    }
    await writeFile(resolve(root, 'cmd/version.go'), 'var Version = "2099.01.0"\n');
    await assert.rejects(promisify(execFile)(process.execPath, [resolve(root, 'scripts/build.mjs'), '--check']),
      error => error.stderr.includes('Review AI docs for CLI 2099.01.0'));
  } finally {
    assert.equal(dirname(root), resolve(tmpdir()));
    assert.ok(basename(root).startsWith('plonkr-site-test-'));
    await rm(root, { recursive: true, force: true });
  }
});

test('AI article extraction preserves shell/HCL code and reference table rows', () => {
  const code = 'x = "${shellquote(args.name)}"\nif [ "$x" -lt 3 ]; then echo "&amp;"; fi';
  const escaped = code.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;');
  const html = `<nav>PRIVATE NAV</nav><main><h1>Reference</h1><p>A <a href="variables.html#groups">link</a>.</p><pre><code class="language-hcl">${escaped}</code></pre><table><tr><th>Key</th><th>Type</th></tr><tr><td><code>name</code></td><td>string</td></tr></table></main>`;
  const result = articleMarkdown(html, 'https://plonkr.dev/guide/reference.html');
  assert.ok(result.includes(code));
  assert.ok(result.includes('[link](https://plonkr.dev/guide/variables.html#groups)'));
  assert.ok(result.includes('| `name` | string |'));
  assert.ok(!result.includes('PRIVATE NAV'));
});
