import { readFile } from 'node:fs/promises';
import { resolve } from 'node:path';

// Review the AI guidance and migrations when CLI behavior/version changes.
export const reviewedVersion = '2026.12.0-beta.15';
export const recipeFiles = [
  'examples/minimal.hcl', 'examples/minimal.pnk', 'examples/app-machine.hcl',
  'examples/arguments.hcl', 'examples/snippets/common.hcl',
  'examples/snippets/arguments.hcl', 'examples/files/example.service.tmpl',
  'examples/proxmox/README.md', 'examples/proxmox/web.hcl',
  'examples/mariadb/README.md', 'examples/mariadb/main.pnk', 'examples/mariadb/simple.pnk',
  'examples/database-server/README.md', 'examples/database-server/main.pnk',
  'examples/database-server/shared/base.pnk', 'examples/database-server/snippets/mariadb.pnk',
  'examples/ai/shell/main.pnk', 'examples/ai/shell/scripts/configure.sh',
  'examples/ai/ansible/before.yml', 'examples/ai/ansible/main.pnk',
  'examples/ai/ansible/snippets/nginx.pnk',
  'examples/ai/ansible/scripts/install-nginx.sh',
];
const guides = ['profiles', 'configuration', 'reference', 'repositories', 'execution', 'variables',
  'plugins/index', 'plugins/proxmox', 'plugins/mariadb'];
export const packInputs = [
  'cmd/version.go', 'CLI.md', 'docs/ai/index.md', 'docs/ai/migration.md',
  'docs/ai/plonkr/SKILL.md', ...guides.map(n => `docs/guide/${n}.html`),
  ...recipeFiles,
];

const decode = text => text.replace(/&(#x[\da-f]+|#\d+|amp|lt|gt|quot|apos|nbsp);/gi, (whole, entity) => {
  if (entity.startsWith('#')) {
    const n = entity[1].toLowerCase() === 'x' ? parseInt(entity.slice(2), 16) : Number(entity.slice(1));
    return String.fromCodePoint(n);
  }
  return ({ amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' })[entity.toLowerCase()] ?? whole;
});

// Convert only the article from our maintained static HTML, preserving code verbatim.
export function articleMarkdown(html, url) {
  const article = html.match(/<main\b[^>]*>([\s\S]*?)<\/main>/i)?.[1];
  if (!article) throw new Error(`Missing article: ${url}`);
  const code = [];
  return decode(article
    .replace(/<pre><code(?: class="language-([\w-]+)")?>([\s\S]*?)<\/code><\/pre>/g, (_, lang, body) => {
      code.push(`\n\n\`\`\`${lang ?? ''}\n${decode(body)}\n\`\`\`\n\n`);
      return `\u0000${code.length - 1}\u0000`;
    })
    .replace(/<a\b[^>]*href="([^"]+)"[^>]*>([\s\S]*?)<\/a>/g,
      (_, href, label) => `[${label}](${new URL(decode(href), url).href})`)
    .replace(/<h([1-6])\b[^>]*>/g, (_, level) => `\n\n${'#'.repeat(Number(level))} `)
    .replace(/<\/(?:h[1-6]|p|ul|ol|table|div)>/g, '\n\n')
    .replace(/<li\b[^>]*>/g, '\n- ')
    .replace(/<tr\b[^>]*>/g, '\n| ')
    .replace(/<\/(?:td|th)>/g, ' | ')
    .replace(/<code>/g, '`').replace(/<\/code>/g, '`')
    .replace(/<br\s*\/?>/g, '\n')
    .replace(/<[^>]+>/g, ''))
    .replace(/\n{3,}/g, '\n\n')
    .replace(/\u0000(\d+)\u0000/g, (_, n) => code[Number(n)])
    .trim();
}

export async function aiFiles(root) {
  // Explicit inputs only: never traverse workspace context, design sources or local secrets.
  const contents = new Map(await Promise.all(packInputs.map(async path =>
    [path, (await readFile(resolve(root, path), 'utf8')).replace(/\r\n/g, '\n')])));
  const version = contents.get('cmd/version.go').match(/var Version = "([^"]+)"/)?.[1];
  if (version !== reviewedVersion) throw new Error(`Review AI docs for CLI ${version}; pack covers ${reviewedVersion}`);
  const output = new Map();
  for (const path of ['ai/index.md', 'ai/migration.md', 'ai/plonkr/SKILL.md']) {
    output.set(path, contents.get(`docs/${path}`));
  }
  const sections = [
    `# Plonkr complete AI context\n\nDocumented CLI version: ${version}\n\nGenerated from explicit public sources in this checkout. Read the version with\nplonk version before applying examples. Beta interfaces may change. The website\ntracks its deployed branch; use the matching Git tag for another version.\nValidation is not proof of live behavior or Ansible equivalence.\n\nContents: usage and assistant workflow; migration mappings; CLI manual; profile\nlocations, configuration, full reference, repository access, execution, variables,\nplugin catalog and plugin pages;\ncomplete recipe files. Each section is labeled with its repository source path.`,
  ];
  for (const path of ['docs/ai/index.md', 'docs/ai/migration.md', 'CLI.md',
    ...guides.map(n => `docs/guide/${n}.html`), ...recipeFiles]) {
    let body = contents.get(path);
    if (path.endsWith('.html')) {
      body = articleMarkdown(body, `https://plonkr.dev/${path.slice(5)}`);
    } else if (path.endsWith('.md')) {
      // Links inside concatenated Markdown retain their original repository base.
      body = body.replace(/\[([^\]]+)\]\(([^\s)]+)\)/g, (whole, label, href) => {
        if (/^(?:https?:|mailto:)/.test(href)) return whole;
        const base = path.startsWith('docs/ai/')
          ? `https://plonkr.dev/${path.slice(5)}`
          : `https://github.com/vanvanni/plonkr/blob/v${version}/${path}`;
        return `[${label}](${new URL(href, base).href})`;
      });
    } else {
      const language = path.endsWith('.sh') ? 'sh' : path.endsWith('.yml') ? 'yaml'
        : /\.(hcl|pnk)$/.test(path) ? 'hcl' : '';
      body = `\`\`\`${language}\n${body.trimEnd()}\n\`\`\``;
    }
    sections.push(`## Source: ${path}\n\n${body.trim()}`);
  }
  output.set('ai/plonkr/references/plonkr-full.txt', `${sections.join('\n\n---\n\n')}\n`);
  output.set('llms.txt', `# Plonkr\n\n> Configure existing Linux machines using the plonk CLI. Beta ${version}.\n\n## AI documentation\n\n- [Start here](https://plonkr.dev/ai/index.md): context usage, skill setup and verification limits.\n- [Complete context](https://plonkr.dev/ai/plonkr/references/plonkr-full.txt): versioned reference and complete recipes in one file.\n- [Plonkr skill](https://plonkr.dev/ai/plonkr/SKILL.md): save with its bundled references/plonkr-full.txt.\n- [Migration guide](https://plonkr.dev/ai/migration.md): shell and Ansible mappings and limitations.\n\n## Human documentation\n\n- [Guide](https://plonkr.dev/guide/): setup and CLI usage.\n- [Profile reference](https://plonkr.dev/guide/reference.html): keys and functions.\n- [Variables](https://plonkr.dev/guide/variables.html): local credentials and grouped values.\n\nThis index supplies context; automatic discovery depends on the assistant.\n`);
  return output;
}
