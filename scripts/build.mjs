import { readdir, readFile, writeFile, stat, mkdir, cp } from 'node:fs/promises';
import { resolve, dirname, relative, sep } from 'node:path';
import { aiFiles } from './ai-docs.mjs';
const root = resolve(import.meta.dirname, '..');
const source = resolve(root, 'docs');
const ai = await aiFiles(root);
function privateInput(name) {
  name = name.toLowerCase();
  return name === '.plonkr' || name.startsWith('.plonkr.') ||
    name === '.env' || name.startsWith('.env.') ||
    name.startsWith('.stfolder') || name.startsWith('.stignore') ||
    name.startsWith('.stversions') || name.startsWith('.syncthing') ||
    name.startsWith('~syncthing~') || name.includes('.sync-conflict-');
}
async function walk(dir) {
  const entries = await readdir(dir, {withFileTypes: true});
  return (await Promise.all(entries.filter(e => !privateInput(e.name))
    .map(e => e.isDirectory() ? walk(resolve(dir,e.name)) : resolve(dir,e.name)))).flat();
}
// Publish only website inputs; docs/design contains editable sources and private build tooling.
const publicEntries = ['index.html', '404.html', 'guide', 'assets', 'CNAME', '.nojekyll', 'robots.txt', 'sitemap.xml', 'install.sh', 'install.ps1'];
const files = (await Promise.all(publicEntries.map(async name => {
  const file = resolve(source, name);
  return (await stat(file)).isDirectory() ? walk(file) : [file];
}))).flat().filter(f=>!f.endsWith('.md'));
const html = new Map(await Promise.all(files.filter(f=>f.endsWith('.html')).map(async f=>[f,await readFile(f,'utf8')])));

// Docs sidebar: the single list of guide pages. Pages carry an empty
// <aside class="sidebar" aria-label="Documentation"></aside>; the build fills it and adds previous/next links.
// Adding a plugin page means adding it here and to the catalog in guide/plugins/index.html.
const docsNav = [
  ['Get started', [['index.html', 'Overview'], ['install.html', 'Install'], ['examples.html', 'Your first profile']]],
  ['Write profiles', [['profiles.html', 'Profiles and locations'], ['configuration.html', 'Accounts and tasks'],
    ['variables.html', 'Variables and secrets'], ['repositories.html', 'Repository SSH keys']]],
  ['Run', [['execution.html', 'Running and results']]],
  ['Plugins', [['plugins/index.html', 'All plugins'], ['plugins/proxmox.html', 'Proxmox LXC'], ['plugins/mariadb.html', 'MariaDB']]],
  ['Reference', [['reference.html', 'Profile reference'], ['cli.html', 'Commands'], ['ai.html', 'AI assistants']]],
];
const cliVersion = (await readFile(resolve(root, 'cmd/version.go'), 'utf8')).match(/var Version = "([^"]+)"/)?.[1] ?? 'beta';
const sidebarSlot = '<aside class="sidebar" aria-label="Documentation"></aside>';
const guideDir = resolve(source, 'guide');
const pageOrder = docsNav.flatMap(([, items]) => items).filter(([path]) => !/^https?:/.test(path));
for (const [file, body] of html) {
  if (!body.includes(sidebarSlot)) continue;
  const page = relative(guideDir, file).split(sep).join('/');
  const at = pageOrder.findIndex(([path]) => path === page);
  if (at < 0) throw new Error(`Guide page missing from docsNav in scripts/build.mjs: ${page}`);
  const href = path => /^https?:/.test(path) ? path : relative(dirname(file), resolve(guideDir, path)).split(sep).join('/');
  const link = ([path, label]) => /^https?:/.test(path)
    ? `<li><a href="${path}">${label}<span class="ext" aria-hidden="true">↗</span></a></li>`
    : `<li><a href="${href(path)}"${path === page ? ' aria-current="page"' : ''}>${label}</a></li>`;
  const groups = docsNav.map(([title, items]) => `<div class="nav-group"><h4>${title}</h4><ul>${items.map(link).join('')}</ul></div>`).join('\n');
  const sidebar = `<aside class="sidebar" aria-label="Documentation"><button class="docs-menu-btn" type="button" aria-expanded="false" aria-controls="docs-nav"><span>Docs: <b>${pageOrder[at][1]}</b></span><span aria-hidden="true">▾</span></button>\n<nav class="docs-nav" id="docs-nav">\n<p class="docs-version"><span class="badge badge-purple">${cliVersion}</span> <span>beta, no stable release</span></p>\n${groups}\n</nav></aside>`;
  const [prev, next] = [pageOrder[at - 1], pageOrder[at + 1]];
  const pager = `<nav class="pager" aria-label="Previous and next page">${prev ? `<a class="prev" href="${href(prev[0])}"><span>← Previous</span>${prev[1]}</a>` : ''}${next ? `<a class="next" href="${href(next[0])}"><span>Next →</span>${next[1]}</a>` : ''}</nav>`;
  html.set(file, body.replace(sidebarSlot, sidebar).replace('</main>', `${pager}</main>`));
}

let links=0;
for (const [file,body] of html) {
  if (!/<html lang="en"/.test(body) || !/<title>/.test(body) || !/name="viewport"/.test(body)) throw new Error(`Missing page metadata: ${file}`);
  for (const [,url] of body.matchAll(/(?:href|src)="([^"]+)"/g)) {
    if (/^(?:https?:|mailto:|data:)/.test(url)) continue;
    const [pathname,fragment] = url.split('#');
    let target = pathname ? resolve(pathname.startsWith('/')?source:dirname(file),'.'+(pathname.startsWith('/')?'':sep)+pathname) : file;
    if (relative(source,target).startsWith('..')) throw new Error(`Link escapes site: ${url}`);
    if (!ai.has(relative(source, target).split(sep).join('/'))) {
      if ((await stat(target)).isDirectory()) target=resolve(target,'index.html');
      await stat(target);
    }
    if (fragment && html.has(target) && !html.get(target).includes(`id="${fragment}"`)) throw new Error(`Missing anchor ${url} in ${file}`);
    links++;
  }
}

// Spacing grid: layout lengths in the stylesheet sit on a 4 px grid (1-2 px hairlines and 999px pills excepted).
// Mark a deliberate optical exception by following the declaration with a comment that starts "og:" (off-grid) and gives the reason.
{
  const css = (await readFile(resolve(source, 'assets/site.css'), 'utf8')).replace(/[^;{}]*;\s*\/\*\s*og:[^*]*\*\//g, '');
  const props = /(?:^|[;{\s])(padding(?:-[a-z]+)?|margin(?:-[a-z]+)?|gap|row-gap|column-gap|top|right|bottom|left|inset|width|height|min-height|border-radius|grid-template-columns):([^;}]*)/g;
  const bad = [];
  for (const [, prop, value] of css.matchAll(props)) {
    for (const [, num] of value.matchAll(/(-?\d+(?:\.\d+)?)px/g)) {
      const n = Math.abs(parseFloat(num));
      if (n > 2 && n !== 999 && n % 4 !== 0) bad.push(`${prop}: ${value.trim().slice(0, 50)} (${num}px)`);
    }
  }
  if (bad.length) throw new Error(`Off-grid spacing in site.css (use multiples of 4 px, or mark an "og:" exception):\n  ${[...new Set(bad)].join('\n  ')}`);
}
if ((await readFile(resolve(source,'CNAME'),'utf8')).trim()!=='plonkr.dev') throw new Error('Unexpected domain');

// HCL highlighting: <pre><code class="language-hcl"> blocks get token spans at build time, so the site needs no JS for it.
const hclTokens = [
  ['c', /#[^\n]*|\/\/[^\n]*/y],                           // comment
  ['s', /"(?:[^"\\\n]|\\.)*"/y],                           // string
  ['n', /\b(?:\d+(?:\.\d+)?|true|false|null)\b/y],         // number, bool, null
  ['f', /[A-Za-z_][\w-]*(?=\()/y],                         // function call
  ['k', /[A-Za-z_][\w-]*(?=\s*=(?!=))/y],                  // attribute key
  ['b', /(?<=^|\n)\s*[A-Za-z_][\w-]*(?=\s+(?:"|\{))/y],    // block type
];
const unescapeHtml = s => s.replace(/&lt;/g,'<').replace(/&gt;/g,'>').replace(/&quot;/g,'"').replace(/&#39;/g,"'").replace(/&amp;/g,'&');
const escapeHtml = s => s.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;');
function highlightHcl(code) {
  let out = '', plain = '', i = 0;
  const flush = () => { out += escapeHtml(plain); plain = ''; };
  scan: while (i < code.length) {
    for (const [cls, re] of hclTokens) {
      re.lastIndex = i;
      const m = re.exec(code);
      if (!m || !m[0]) continue;
      flush();
      const lead = m[0].match(/^\s*/)[0];
      out += escapeHtml(lead) + `<span class="hcl-${cls}">${escapeHtml(m[0].slice(lead.length))}</span>`;
      i += m[0].length;
      continue scan;
    }
    plain += code[i++];
  }
  flush();
  return out;
}
const highlightPage = body => body.replace(/(<pre><code class="language-hcl">)([\s\S]*?)(<\/code><\/pre>)/g, (_, open, code, close) => open + highlightHcl(unescapeHtml(code)) + close);

if (!process.argv.includes('--check')) {
  const output=resolve(root,'dist'); await mkdir(output,{recursive:true});
  for (const file of files) {
    const target=resolve(output,relative(source,file));
    await mkdir(dirname(target),{recursive:true});
    if (html.has(file)) await writeFile(target, highlightPage(html.get(file)));
    else await cp(file,target);
  }
  for (const [path, body] of ai) {
    const target = resolve(output, path);
    await mkdir(dirname(target), {recursive: true});
    await writeFile(target, body);
  }
}
console.log(`Validated ${html.size} HTML pages and ${links} local links/assets${process.argv.includes('--check')?'':'; built dist/'}.`);
