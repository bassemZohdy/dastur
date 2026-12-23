// Builds the Dastur website into dist/: a hand-written landing page plus the
// repository's own markdown rendered as documentation. Run: npm run build
import { Marked } from 'marked';
import { readFileSync, writeFileSync, mkdirSync, cpSync, rmSync, existsSync } from 'node:fs';
import { dirname, join, posix } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const root = join(here, '..');
const dist = join(here, 'dist');
const SITE = 'https://dastur.dev';
const VERSION = readFileSync(join(root, 'VERSION'), 'utf8').trim();
const GH = 'https://github.com/bassemZohdy/dastur';

// [source path in repo, route slug, nav title, group]
const DOCS = [
  ['deploy/README.md', 'quickstart', 'Quickstart', 'Start'],
  ['README.md', 'overview', 'Product guide', 'Start'],
  ['docs/configuration.md', 'configuration', 'Configuration', 'Use'],
  ['docs/import-export.md', 'import-export', 'Import and export', 'Use'],
  ['examples/README.md', 'examples', 'Examples', 'Use'],
  ['docs/models.md', 'models', 'Models', 'Use'],
  ['docs/adapter-behavior.md', 'adapter-behavior', 'Adapter behavior', 'Use'],
  ['docs/opa-compatibility.md', 'opa-compatibility', 'OPA compatibility', 'Use'],
  ['cli/README.md', 'cli', 'Command line', 'Use'],
  ['docs/agents.md', 'agents', 'AI assistants', 'Use'],
  ['sdk/README.md', 'sdk', 'Client SDKs', 'Use'],
  ['docs/embedding.md', 'embedding', 'Embedding in Go', 'Use'],
  ['docs/gitops.md', 'gitops', 'GitOps', 'Operate'],
  ['docs/kubernetes.md', 'kubernetes', 'Kubernetes', 'Operate'],
  ['docs/mirror.md', 'mirror', 'Bundle mirror', 'Operate'],
  ['docs/ecosystem.md', 'ecosystem', 'Ecosystem', 'Operate'],
  ['docs/analytics.md', 'analytics', 'Analytics', 'Operate'],
  ['docs/tracing.md', 'tracing', 'Tracing', 'Operate'],
  ['docs/releasing.md', 'releasing', 'Releasing', 'Operate'],
  ['spec/README.md', 'spec', 'Specification', 'Reference'],
  ['docs/security-review.md', 'security-review', 'Security review', 'Reference'],
  ['docs/development.md', 'development', 'Development', 'Reference'],
  ['CHANGELOG.md', 'changelog', 'Changelog', 'Reference'],
].filter(([src]) => existsSync(join(root, src)));

const route = new Map(DOCS.map(([src, slug]) => [src, `/docs/${slug}/`]));
const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const slugify = (s) => s.toLowerCase().replace(/<[^>]+>/g, '').replace(/[^\p{L}\p{N}\s-]/gu, '').trim().replace(/\s+/g, '-');

function mapLink(href, from) {
  if (/^([a-z][a-z0-9+.-]*:|#|\/\/)/i.test(href)) return href;
  const [path, hash = ''] = href.split('#');
  if (!path) return href;
  const target = posix.normalize(posix.join(posix.dirname(from), path));
  if (route.has(target)) return route.get(target) + (hash ? '#' + hash : '');
  return `${GH}/blob/main/${target}${hash ? '#' + hash : ''}`;
}
function mapImage(src, from) {
  if (/^([a-z][a-z0-9+.-]*:|\/)/i.test(src)) return src;
  const target = posix.normalize(posix.join(posix.dirname(from), src));
  if (target.startsWith('docs/diagrams/') && target.endsWith('.svg')) return '/diagrams/' + posix.basename(target);
  if (target === 'docs/assets/logo.svg') return '/logo.svg';
  return `${GH}/raw/main/${target}`;
}

function render(md, from) {
  const used = new Map();
  const renderer = {
    heading({ tokens, depth, text }) {
      let id = slugify(text);
      const n = used.get(id) ?? 0; used.set(id, n + 1);
      if (n) id += '-' + n;
      const inner = this.parser.parseInline(tokens);
      return `<h${depth} id="${id}">${inner}</h${depth}>\n`;
    },
    link({ href, title, tokens }) {
      const h = mapLink(href, from);
      const ext = /^https?:/.test(h) && !h.startsWith(SITE);
      return `<a href="${esc(h)}"${title ? ` title="${esc(title)}"` : ''}${ext ? ' rel="noopener"' : ''}>${this.parser.parseInline(tokens)}</a>`;
    },
    image({ href, title, text }) {
      return `<img src="${esc(mapImage(href, from))}" alt="${esc(text)}"${title ? ` title="${esc(title)}"` : ''} loading="lazy">`;
    },
    html({ text }) {
      // Raw HTML in repo docs (logo banners, picture tags) is dropped; the site has its own.
      return /<(picture|source|p align)/i.test(text) ? '' : text;
    },
  };
  return new Marked({ renderer, gfm: true }).parse(md, { async: false });
}

const head = (title, desc, path, extra = '') => `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>${esc(title)}</title><meta name="description" content="${esc(desc)}">
<link rel="canonical" href="${SITE}${path}"><link rel="icon" href="/logo.svg" type="image/svg+xml">
<meta property="og:title" content="${esc(title)}"><meta property="og:description" content="${esc(desc)}"><meta property="og:type" content="website"><meta property="og:url" content="${SITE}${path}"><meta name="twitter:card" content="summary">
<link rel="stylesheet" href="/site.css">${extra}</head><body>
<div class="notice" role="note"><div class="wrap"><span class="dot" aria-hidden="true"></span><span><strong>Under development</strong><span class="sep"> · </span><span class="ver">v${VERSION}, pre-1.0</span><span class="hide-sm"> · interfaces may change</span></span><a href="/#status">Project status <span aria-hidden="true">→</span></a></div></div>
<header class="top"><div class="wrap"><a href="/" aria-label="Dastur home"><picture><source media="(prefers-color-scheme: dark)" srcset="/logo-horizontal-light.svg"><img src="/logo-horizontal.svg" alt="Dastur" height="30"></picture></a>
<nav><a href="/docs/quickstart/">Quickstart</a><a href="/docs/">Docs</a><a href="/docs/spec/">Spec</a><a href="/docs/changelog/">Changelog</a><a href="${GH}">GitHub</a></nav></div></header>`;
const foot = `<footer><div class="wrap"><span>Dastur is open source under the MIT license.</span><span><a href="${GH}">GitHub</a> · <a href="${GH}/issues">Issues</a> · <a href="/docs/">Docs</a></span></div></footer></body></html>`;

function sidebar(cur) {
  const groups = [...new Set(DOCS.map((d) => d[3]))];
  return '<aside class="side"><a href="/docs/"' + (cur === '' ? ' class="cur"' : '') + '>Overview</a>' +
    groups.map((g) => `<h4>${g}</h4>` + DOCS.filter((d) => d[3] === g)
      .map(([, slug, title]) => `<a href="/docs/${slug}/"${slug === cur ? ' class="cur"' : ''}>${esc(title)}</a>`).join('')).join('') + '</aside>';
}
const write = (rel, body) => { const f = join(dist, rel); mkdirSync(dirname(f), { recursive: true }); writeFileSync(f, body); };

rmSync(dist, { recursive: true, force: true });
mkdirSync(dist, { recursive: true });
cpSync(join(here, 'public'), dist, { recursive: true });
const urls = ['/', '/docs/'];

// Documentation pages
for (const [src, slug, title] of DOCS) {
  let md = readFileSync(join(root, src), 'utf8');
  md = md.replace(/^<p align="center">.*<\/p>\n/m, '');
  const h1 = md.match(/^#\s+(.+)$/m);
  const pageTitle = (slug === 'overview' ? 'Product guide' : h1 ? h1[1].replace(/[`*_]/g, '') : title);
  const desc = (md.replace(/^#.*$/m, '').split(/\n\n/).map((s) => s.trim()).find((s) => s && !/^[<|!#`-]/.test(s)) || 'Dastur documentation')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1').replace(/[`*_]/g, '').replace(/\s+/g, ' ').slice(0, 200);
  const body = render(md, src);
  write(`docs/${slug}/index.html`, `${head(`${pageTitle} · Dastur docs`, desc, `/docs/${slug}/`)}
<div class="wrap docs">${sidebar(slug)}<article>${body}<p class="edit"><a href="${GH}/edit/main/${src}">Edit this page on GitHub</a></p></article></div>${foot}`);
  urls.push(`/docs/${slug}/`);
}

// Docs index
const cards = DOCS.map(([src, slug, title, g]) => `<a class="card" href="/docs/${slug}/"><h3>${esc(title)}</h3><p>${g}</p></a>`).join('');
write('docs/index.html', `${head('Documentation · Dastur', 'Guides, reference and specification for the Dastur policy platform.', '/docs/')}
<div class="wrap docs">${sidebar('')}<article><h1>Documentation</h1>
<p>New here? Start with the <a href="/docs/quickstart/">quickstart</a>: one command, three demo policies, a first decision in under ten minutes. Then read the <a href="/docs/overview/">product guide</a> for the concepts and architecture.</p>
<div class="grid">${cards}</div></article></div>${foot}`);

// Landing page
const landing = readFileSync(join(here, 'src', 'landing.html'), 'utf8');
write('index.html', `${head('Dastur: one policy platform for guardrails, authorization and business rules', 'Author policies in a web control panel, compile them into immutable bundles, and decide with a low-latency runtime. Input in, decision out.', '/')}${landing}${foot}`);

write('sitemap.xml', `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${urls.map((u) => `<url><loc>${SITE}${u}</loc></url>`).join('\n')}\n</urlset>\n`);
console.log(`built ${urls.length} pages into dist/`);
