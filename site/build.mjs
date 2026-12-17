// Builds the site into dist/: index.html in Chinese, en/index.html in English,
// both from src/template.html with every {{key}} filled from src/constant.ts,
// plus 404.html (both languages on one page), robots.txt and sitemap.xml.
// Run `npm run build` (tsc compiles src/*.ts to .out/ first).
import { readFileSync, writeFileSync, mkdirSync, rmSync, cpSync } from 'node:fs';
import { STRINGS, fill } from './.out/constant.js';

// Where GitHub Pages serves dist/. Canonical links, social cards and the sitemap need the full address.
const SITE = 'https://faintghost.github.io/herdr-nsgo/';

const here = (p) => new URL(p, import.meta.url);
const read = (p) => readFileSync(here(p), 'utf8');
const pages = [
  { lang: 'zh', dir: 'dist/', base: '', other: 'en/', otherLang: 'en', otherCode: 'en', hreflang: 'zh-CN', ogLocale: 'zh_CN', ogOtherLocale: 'en_US' },
  { lang: 'en', dir: 'dist/en/', base: '../', other: '../', otherLang: 'zh-CN', otherCode: 'zh', hreflang: 'en', ogLocale: 'en_US', ogOtherLocale: 'zh_CN' },
].map((p) => ({ ...p, site: SITE, url: SITE + p.dir.slice('dist/'.length) }));

// {{key}} is a string in the page's language, {{zh:key}} or {{en:key}} one in that
// language, {{@name}} a value of the page itself. `|a=b,c=d` fills {a} and {c}.
const used = new Set();
const render = (template, page) => {
  const html = template.replace(/\{\{([@\w.:-]+)(?:\|([^}]*))?\}\}/g, (_, key, args) => {
    if (key.startsWith('@')) {
      const v = page[key.slice(1)];
      if (v === undefined) throw new Error(`unknown page value ${key}`);
      return v;
    }
    const [lang, name] = key.includes(':') ? key.split(':') : [page.lang, key];
    const table = STRINGS[lang];
    if (!table || !(name in table)) throw new Error(`no string for ${key}`);
    used.add(name);
    const vars = Object.fromEntries((args ?? '').split(',').filter(Boolean).map((kv) => kv.split('=')));
    return fill(table[name], vars);
  });
  const left = html.match(/\{\{[^}]*\}\}/);
  if (left) throw new Error(`unfilled ${left[0]}`);
  return html;
};

rmSync(here('dist'), { recursive: true, force: true });
const template = read('src/template.html');
for (const p of pages) {
  mkdirSync(here(p.dir), { recursive: true });
  writeFileSync(here(p.dir + 'index.html'), render(template, p));
}
mkdirSync(here('dist/js'), { recursive: true });
for (const f of ['main.js', 'constant.js']) cpSync(here('.out/' + f), here('dist/js/' + f));
cpSync(here('img'), here('dist/img'), { recursive: true });

// GitHub Pages answers any missing address under the site with 404.html, so its links start from the site's root path.
writeFileSync(here('dist/404.html'), render(read('src/404.html'), { root: new URL(SITE).pathname }));
writeFileSync(here('dist/robots.txt'), `User-agent: *\nAllow: /\n\nSitemap: ${SITE}sitemap.xml\n`);
const alternates = [...pages.map((p) => [p.hreflang, p.url]), ['x-default', SITE + 'en/']]
  .map(([lang, url]) => `    <xhtml:link rel="alternate" hreflang="${lang}" href="${url}"/>\n`).join('');
writeFileSync(here('dist/sitemap.xml'), `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">
${pages.map((p) => `  <url>\n    <loc>${p.url}</loc>\n${alternates}  </url>\n`).join('')}</urlset>
`);

// Every string should be used somewhere: in a template or in main.ts.
const main = read('src/main.ts');
const unused = Object.keys(STRINGS.zh).filter((k) => !used.has(k) && !main.includes(`'${k}'`));
if (unused.length) console.warn('strings nobody uses:', unused.join(', '));
console.log('built dist/ (zh) and dist/en/');
