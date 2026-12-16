// Builds the site into dist/: index.html in Chinese, en/index.html in English,
// both from src/template.html with every {{key}} filled from src/constant.ts.
// Run `npm run build` (tsc compiles src/*.ts to .out/ first).
import { readFileSync, writeFileSync, mkdirSync, rmSync, cpSync } from 'node:fs';
import { STRINGS, fill } from './.out/constant.js';

const here = (p) => new URL(p, import.meta.url);
const template = readFileSync(here('src/template.html'), 'utf8');
const pages = [
  { lang: 'zh', dir: 'dist/', base: '', other: 'en/', otherLang: 'en', otherCode: 'en' },
  { lang: 'en', dir: 'dist/en/', base: '../', other: '../', otherLang: 'zh-CN', otherCode: 'zh' },
];

rmSync(here('dist'), { recursive: true, force: true });
const used = new Set();
for (const p of pages) {
  const table = STRINGS[p.lang];
  const html = template.replace(/\{\{([@\w.-]+)(?:\|([^}]*))?\}\}/g, (_, key, args) => {
    if (key.startsWith('@')) {
      const v = p[key.slice(1)];
      if (v === undefined) throw new Error(`unknown page value ${key}`);
      return v;
    }
    if (!(key in table)) throw new Error(`no string for ${key}`);
    used.add(key);
    const vars = Object.fromEntries((args ?? '').split(',').filter(Boolean).map((kv) => kv.split('=')));
    return fill(table[key], vars);
  });
  const left = html.match(/\{\{[^}]*\}\}/);
  if (left) throw new Error(`unfilled ${left[0]}`);
  mkdirSync(here(p.dir), { recursive: true });
  writeFileSync(here(p.dir + 'index.html'), html);
}
mkdirSync(here('dist/js'), { recursive: true });
for (const f of ['main.js', 'constant.js']) cpSync(here('.out/' + f), here('dist/js/' + f));
cpSync(here('img'), here('dist/img'), { recursive: true });

// Every string should be used somewhere: in the template or in main.ts.
const main = readFileSync(here('src/main.ts'), 'utf8');
const unused = Object.keys(STRINGS.zh).filter((k) => !used.has(k) && !main.includes(`'${k}'`));
if (unused.length) console.warn('strings nobody uses:', unused.join(', '));
console.log('built dist/ (zh) and dist/en/');
