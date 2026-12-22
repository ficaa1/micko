// Builds the guide and docs pages: node site/pages.mjs <output directory>.
// Each page is a fragment in site/pages/SECTION/NAME.html whose first lines are
// "title:" and "description:" in a comment. SECTIONS sets their order in the menu.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const SECTIONS = [
  { dir: 'guide', name: 'User guide', intro: 'Install micko, connect it to a cluster and investigate failed workflows.', pages: ['install', 'connect', 'diagnose', 'logs', 'actions', 'schedules', 'notifications'] },
  { dir: 'docs', name: 'Docs', intro: 'Reference for keys, filters, settings and flags.', pages: ['keybindings', 'filters', 'configuration', 'command-line', 'troubleshooting'] },
];

const here = path.dirname(fileURLToPath(import.meta.url));
const out = path.resolve(process.argv[2] ?? here);

const load = (dir, name) => {
  const src = fs.readFileSync(path.join(here, 'pages', dir, name + '.html'), 'utf8');
  const [, head, body] = src.match(/^<!--\n([\s\S]*?)\n-->\n([\s\S]*)$/);
  const meta = Object.fromEntries(head.split('\n').map((l) => l.split(/:\s*(.*)/s).slice(0, 2)));
  // Phones stack a table's cells, so cells after the first carry their column's name.
  const labelled = body.replace(/<table>[\s\S]*?<\/table>/g, (table) => {
    const names = [...table.matchAll(/<th>(.*?)<\/th>/g)].map((m) => m[1]);
    if (names.length < 3) return table;
    return table.replace(/<tr>(<td>.*?)<\/tr>/g, (row) => { let i = 0; return row.replace(/<td>/g, () => (i++ ? `<td data-label="${names[i - 1]}">` : '<td>')); });
  });
  const heads = [...body.matchAll(/<h2 id="([^"]+)">(.*?)<\/h2>/g)].map(([, id, text]) => ({ id, text }));
  return { dir, name, url: `${dir}/${name}/`, body: labelled, heads, ...meta };
};
for (const s of SECTIONS) s.pages = s.pages.map((p) => load(s.dir, p));

const menu = (root, here) => SECTIONS.map((s) => `
      <h2><a href="${root}${s.dir}/"${here === s ? ' aria-current="page"' : ''}>${s.name}</a></h2>
      <ul>${s.pages.map((p) => `
        <li><a href="${root}${p.url}"${here === p ? ' aria-current="page"' : ''}>${p.title}</a>${here === p && p.heads.length > 1 ? `
          <ul>${p.heads.map((h) => `<li><a href="#${h.id}">${h.text}</a></li>`).join('')}</ul>` : ''}</li>`).join('')}
      </ul>`).join('');

const contents = (p) => `
<details class="contents"><summary>On this page</summary>
<ul>${p.heads.map((h) => `<li><a href="#${h.id}">${h.text}</a></li>`).join('')}</ul></details>`;

const page = ({ root, title, description, here, main }) => `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${title} – micko</title>
<meta name="description" content="${description}">
<meta name="theme-color" content="#efe4cf">
<link rel="icon" href="data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'><rect width='32' height='32' rx='6' fill='%23efe4cf'/><rect x='9' y='6' width='14' height='20' fill='%23ca1b1d'/></svg>">
<link rel="preload" href="${root}fonts/JetBrainsMono-Regular.woff2" as="font" type="font/woff2" crossorigin>
<link rel="stylesheet" href="${root}style.css">
<link rel="stylesheet" href="${root}docs.css">
</head>
<body>
<a class="skip" href="#main">Skip to content</a>
<header class="wrap bar">
  <a class="brand" href="${root}">micko<i></i></a>
  <nav aria-label="Main">
    <a href="${root}guide/"${here.dir === 'guide' ? ' aria-current="true"' : ''}>Guide</a>
    <a href="${root}docs/"${here.dir === 'docs' ? ' aria-current="true"' : ''}>Docs</a>
    <a href="https://github.com/ficaa1/micko">GitHub</a>
  </nav>
</header>
<div class="wrap manual">
  <main id="main">
${main}
  </main>
  <nav class="menu" aria-label="Guide and docs">${menu(root, here)}
  </nav>
</div>
<p class="sr" role="status"></p>
<script src="${root}screens.js" defer></script>
<script src="${root}term.js" defer></script>
<script src="${root}copy.js" defer></script>
</body>
</html>
`;

const write = (url, html) => {
  fs.mkdirSync(path.join(out, url), { recursive: true });
  fs.writeFileSync(path.join(out, url, 'index.html'), html);
};
let count = 0;
for (const s of SECTIONS) {
  write(s.dir + '/', page({ root: '../', title: s.name, description: s.intro, here: s, main: `    <h1>${s.name}</h1>
    <p class="lead">${s.intro}</p>
    <ul class="index">${s.pages.map((p) => `
      <li><a href="${p.name}/">${p.title}</a><p>${p.description}</p></li>`).join('')}
    </ul>` }));
  s.pages.forEach((p, i) => {
    const next = s.pages[i + 1];
    write(p.url, page({ root: '../../', title: p.title, description: p.description, here: p, main: `    <h1>${p.title}</h1>
${p.body.trimEnd().replace(/(<p class="lead">[\s\S]*?<\/p>)/, (lead) => lead + contents(p))}${next ? `
    <p class="next">Next: <a href="../${next.name}/">${next.title}</a></p>` : ''}` }));
  });
  count += s.pages.length + 1;
}
console.log(`wrote ${count} pages to ${out}`);
