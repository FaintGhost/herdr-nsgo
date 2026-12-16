import { STRINGS, DEMO, fill, type Key, type Lang } from './constant.js';

const root = document.documentElement;
const lang: Lang = root.lang.startsWith('zh') ? 'zh' : 'en';
const S = STRINGS[lang];
const t = (k: Key, vars?: Record<string, string | number>) => fill(S[k], vars);
const num = (n: number) => n.toLocaleString(lang === 'zh' ? 'zh-CN' : 'en-US');
const imgURL = (name: string) => new URL(`../img/${name}`, import.meta.url).href;

const $ = <T extends HTMLElement = HTMLElement>(s: string, r: ParentNode = document) => r.querySelector(s) as T;
const $$ = <T extends HTMLElement = HTMLElement>(s: string, r: ParentNode = document) => [...r.querySelectorAll(s)] as T[];
const calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
const store = (k: string, v: string | null) => { try { v === null ? localStorage.removeItem(k) : localStorage.setItem(k, v); } catch { /* private mode */ } };
/* tabs: only the selected one is a tab stop, and the arrow keys, Home and End move between them */
const selectTab = (tabs: HTMLElement[], n: number) => tabs.forEach((tab, i) => { tab.classList.toggle('on', i === n); tab.setAttribute('aria-selected', String(i === n)); tab.tabIndex = i === n ? 0 : -1; });
const tabKeys = (tabs: HTMLElement[]) => tabs.forEach((tab, i) => {
  tab.onkeydown = e => {
    const j = e.key === 'ArrowRight' ? i + 1 : e.key === 'ArrowLeft' ? i - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? tabs.length - 1 : NaN;
    if (Number.isNaN(j)) return;
    e.preventDefault(); const to = tabs[(j + tabs.length) % tabs.length]; to.focus(); to.click();
  };
});

/* language switch: keep the section you were on. The link carries ?lang=, and the page it opens
   saves that pick (see the script in the head), so opening it in a new tab works the same. */
const langBtn = $<HTMLAnchorElement>('#lang');
langBtn.addEventListener('click', () => { langBtn.href = langBtn.getAttribute('href')!.split('#')[0] + location.hash; });

/* theme toggle: system → light → dark */
type Mode = '' | 'light' | 'dark';
const tb = $('#theme');
const themeName: Record<Mode, string> = { '': t('theme.system'), light: t('theme.light'), dark: t('theme.dark') };
const effective = () => (root.dataset.theme || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')) as 'light' | 'dark';
const setTheme = (m: Mode) => {
  if (m) root.dataset.theme = m; else delete root.dataset.theme;
  store('hn-theme', m || null);
  tb.setAttribute('aria-label', t('nav.themeNow', { name: themeName[m] }));
  tb.title = themeName[m];
  syncMode();
};
tb.onclick = () => { const c = (root.dataset.theme || '') as Mode; setTheme(c === '' ? 'light' : c === 'light' ? 'dark' : ''); };

/* reveal, nav highlight, progress */
const io = new IntersectionObserver(es => es.forEach(e => { if (e.isIntersecting) { e.target.classList.add('in'); io.unobserve(e.target); } }), { threshold: .15, rootMargin: '0px 0px -6% 0px' });
$$('[data-reveal]').forEach(el => io.observe(el)); io.observe($('#steps'));
root.dataset.live = '1'; // the script in the head shows everything if this never happens
const strip = $('nav .links'), links = $$<HTMLAnchorElement>('a[href^="#"]', strip);
const spy = new IntersectionObserver(es => es.forEach(e => {
  if (!e.isIntersecting) return;
  links.forEach(a => {
    const on = a.getAttribute('href') === '#' + e.target.id; a.classList.toggle('on', on);
    /* on small screens the links are a row that scrolls sideways: keep the current one in view */
    if (on) strip.scrollLeft += a.getBoundingClientRect().left - strip.getBoundingClientRect().left - (strip.clientWidth - a.offsetWidth) / 2;
  });
}), { rootMargin: '-45% 0px -50% 0px' });
['features', 'speed', 'themes', 'start', 'install'].forEach(id => spy.observe(document.getElementById(id)!));
const prog = $('#prog');
const onScroll = () => prog.style.setProperty('--p', (root.scrollTop / ((root.scrollHeight - root.clientHeight) || 1)).toFixed(4));
addEventListener('scroll', onScroll, { passive: true }); onScroll();

/* rotating agent name */
const rs = $$('#rot span[aria-hidden]'); let ri = 0;
if (!calm) setInterval(() => {
  if (document.hidden) return;
  const a = rs[ri]; a.classList.remove('on'); a.classList.add('out');
  ri = (ri + 1) % rs.length;
  const b = rs[ri]; b.classList.remove('out'); void b.offsetWidth; b.classList.add('on');
  setTimeout(() => a.classList.remove('out'), 650);
}, 2600);

/* tilt + parallax */
const field = $('#field'), dev = $('#device'), desk = $('#desk');
if (!calm && matchMedia('(pointer:fine)').matches) {
  field.addEventListener('pointermove', e => {
    const r = field.getBoundingClientRect(), x = (e.clientX - r.left) / r.width - .5, y = (e.clientY - r.top) / r.height - .5;
    dev.style.setProperty('--ry', (x * 10).toFixed(2) + 'deg'); dev.style.setProperty('--rx', (-y * 8).toFixed(2) + 'deg');
    desk.style.setProperty('--dx', (x * -24).toFixed(1) + 'px'); desk.style.setProperty('--dy', (y * -16).toFixed(1) + 'px');
  });
  field.addEventListener('pointerleave', () => {
    ['--ry', '--rx'].forEach(p => dev.style.setProperty(p, '0deg'));
    ['--dx', '--dy'].forEach(p => desk.style.setProperty(p, '0px'));
  });
}

/* live phone demo: laid out at the app's real size, every name here is made up */
interface Item { id: number | string; n: string; h: string; p?: string; a: string; ask?: string; run?: string; done?: string; line?: string; kids?: boolean }
const scr = $('#screen');
const fit = () => { const w = scr.clientWidth; if (w) dev.style.setProperty('--s', (w / 390).toFixed(4)); };
fit(); if (window.ResizeObserver) new ResizeObserver(fit).observe(scr);
const question: Item = { id: 'q', ...DEMO.question };
let qi = 0, uid = 0, pending: Item[] = [], running: Item[] = [], done: Item[] = [], filter = '', touched = false;
const unread = new Set<Item['id']>();
let wi = 0;
const esc = (s: unknown) => String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]!));
const head = (x: Item, st: string, cls = '', dot = cls) => `<div class="t"><i class="dot ${dot}"></i><svg aria-hidden="true" class="ag"><use href="#i-${x.a}"/></svg><b>${esc(x.n)}</b><span class="h">${esc(x.h)}</span><span class="st ${cls}">${esc(st)}</span></div>`;
const mk = (html: string, x: Item, cls = '', anim = true) => {
  const c = document.createElement('div'); c.className = 'card ' + cls + (anim ? ' enter' : ''); c.dataset.id = String(x.id); c.dataset.h = x.h; c.innerHTML = html;
  if (anim) c.addEventListener('animationend', () => c.classList.remove('enter'), { once: true });
  return c;
};
const reqs = $('#reqs'), runEl = $('#running'), idleEl = $('#idle'), badge = $('#badge'), inboxBody = $('#inboxBody');
const reqCard = (x: Item, inbox = false) => {
  const c = mk(head(x, t('mock.stAsk')) + `<div class="msg">${esc(x.ask)}</div><div class="acts"><button type="button" class="b ok${!touched && !inbox ? ' hint' : ''}">${esc(t('mock.allow'))}</button><button type="button" class="b no">${esc(t('mock.deny'))}</button><button type="button" class="b tm" aria-label="${esc(t('mock.termAria', { n: x.n }))}">&gt;_</button></div>`, x, 'need', !inbox);
  $('.ok', c).onclick = () => answer(x, true); $('.no', c).onclick = () => answer(x, false);
  $('.tm', c).onclick = () => toast(t('toast.term', { n: x.n }));
  return c;
};
const qCard = () => {
  const c = mk(head(question, t('mock.stWait')) + `<div class="msg">${esc(DEMO.question.q)}</div><button type="button" class="b soft">${esc(t('mock.answerInChat'))}</button>`, question, 'need', false);
  $('.soft', c).onclick = () => toast(t('toast.answer', { n: question.n }));
  return c;
};
const runCard = (x: Item) => {
  const kids = x.kids ? `<button type="button" class="kids" aria-expanded="false"><svg aria-hidden="true"><use href="#l-sqterm"/></svg>${esc(t('mock.kids'))}<svg aria-hidden="true"><use href="#l-chev"/></svg></button><div class="kid"><div><p><i></i>${esc(DEMO.web.kid)}<span>${esc(t('mock.stRunning'))}</span></p></div></div>` : '';
  const c = mk(head(x, t('mock.stRunning'), 'live') + `<div class="l1">${esc(x.line || x.run)}</div><div class="l2">${esc(x.h)} · ${esc(x.p)}</div>` + kids, x);
  const k = c.querySelector<HTMLElement>('.kids');
  if (k) k.onclick = () => { const open = k.classList.toggle('open'); k.setAttribute('aria-expanded', String(open)); k.nextElementSibling!.classList.toggle('open', open); };
  return c;
};
const doneCard = (x: Item) => mk(head(x, t('mock.stDone'), 'done') + `<div class="l1">${esc(x.done)}</div><div class="l2">${esc(x.h)} · ${esc(x.p)}</div>`, x);
const inboxDone = (x: Item) => {
  const c = mk(head(x, t('mock.stDone'), 'okc') + `<div class="msg">${esc(x.done)}</div><div class="acts two"><button type="button" class="b ok">${esc(t('mock.viewResult'))}</button><button type="button" class="b rd">${esc(t('mock.markRead'))}</button></div>`, x, '', false);
  $('.ok', c).onclick = () => { unread.delete(x.id); refresh(); toast(t('toast.open', { n: x.n })); };
  $('.rd', c).onclick = () => { unread.delete(x.id); refresh(); };
  return c;
};
const put = (list: HTMLElement, c: HTMLElement, first = false) => list.insertBefore(c, first ? list.firstChild : list.querySelector('.empty'));
const live = (list: HTMLElement) => ([...list.children] as HTMLElement[]).filter(c => c.classList.contains('card') && !c.classList.contains('leave'));
let tt: number | undefined;
const toast = (m: string) => { const el = $('#toast'); $('span', el).textContent = m; el.classList.add('show'); clearTimeout(tt); tt = setTimeout(() => el.classList.remove('show'), 2400); };
function renderInbox() {
  inboxBody.innerHTML = '';
  const group = (cls: string, title: string, cards: HTMLElement[]) => {
    if (!cards.length) return;
    inboxBody.insertAdjacentHTML('beforeend', `<div class="sec ${cls}"><span>${esc(title)} · ${cards.length}</span></div>`);
    const l = document.createElement('div'); l.className = 'list'; cards.forEach(c => l.append(c)); inboxBody.append(l);
  };
  group('need', t('mock.grpPerm'), pending.map(x => reqCard(x, true)));
  group('need', t('mock.grpWait'), [qCard()]);
  group('ok', t('mock.grpDone'), done.filter(x => unread.has(x.id)).map(inboxDone));
}
function refresh() {
  const lists = [reqs, runEl, idleEl], all = lists.flatMap(live);
  all.forEach(c => c.classList.toggle('off', !!filter && c.dataset.h !== filter));
  const shown = (l: HTMLElement) => live(l).filter(c => !c.classList.contains('off')).length;
  ([['#ncnt', reqs], ['#rcnt', runEl], ['#icnt', idleEl]] as const).forEach(([s, l]) => { const n = shown(l); $(s).textContent = String(n); $<HTMLElement>('.empty', l).hidden = n > 0; });
  $$('#chips .chip').forEach(b => { $('span', b).textContent = String(all.filter(c => !b.dataset.h || c.dataset.h === b.dataset.h).length); });
  const n = pending.length + 1 + unread.size; $('#icount').textContent = String(n);
  if (badge.textContent !== String(n)) { badge.textContent = String(n); badge.classList.remove('bump'); void badge.offsetWidth; badge.classList.add('bump'); }
  renderInbox();
}
const leave = (el: HTMLElement | null) => {
  if (!el) return;
  el.style.height = el.offsetHeight + 'px'; el.classList.remove('enter'); el.classList.add('leave');
  setTimeout(() => { el.remove(); refresh(); }, calm ? 0 : 450);
};
function addReq() {
  const x: Item = { ...DEMO.queue[qi++ % DEMO.queue.length], id: uid++ };
  pending.push(x); put(reqs, reqCard(x));
  reqs.insertBefore(reqs.querySelector('.card[data-id="q"]')!, reqs.querySelector('.empty'));
  refresh();
}
function finish(x: Item) {
  running = running.filter(p => p !== x);
  leave(runEl.querySelector<HTMLElement>(`.card[data-id="${x.id}"]`));
  done.unshift(x); unread.add(x.id);
  setTimeout(() => { put(idleEl, doneCard(x), true); live(idleEl).slice(2).forEach(leave); refresh(); }, calm ? 0 : 300);
  toast(t('toast.finished', { n: x.n, d: x.done ?? '' })); refresh();
}
function answer(x: Item, ok: boolean) {
  if (!pending.includes(x)) return;
  if (!touched) { touched = true; $('#tip').classList.add('gone'); $$('.ok.hint').forEach(b => b.classList.remove('hint')); }
  pending = pending.filter(p => p !== x);
  leave(reqs.querySelector<HTMLElement>(`.card[data-id="${x.id}"]`));
  if (ok) {
    toast(t('toast.allowed', { n: x.n })); running.unshift(x);
    setTimeout(() => { put(runEl, runCard(x), true); refresh(); }, calm ? 0 : 260);
    setTimeout(() => finish(x), 5600);
  } else toast(t('toast.denied', { n: x.n }));
  refresh();
  setTimeout(() => { if (pending.length < 2) addReq(); }, calm ? 600 : 3800);
}
const web: Item = { id: uid++, ...DEMO.web, line: DEMO.webSteps[0], kids: true }; running.push(web); put(runEl, runCard(web));
const docs: Item = { id: uid++, ...DEMO.docs }; done.push(docs); unread.add(docs.id); put(idleEl, doneCard(docs));
put(reqs, qCard()); addReq();
$$('#screen .card').forEach(c => c.classList.remove('enter'));
setInterval(() => {
  if (document.hidden) return;
  wi = (wi + 1) % DEMO.webSteps.length;
  const s = runEl.querySelector<HTMLElement>(`.card[data-id="${web.id}"] .l1`); if (!s) return;
  s.style.opacity = '0'; setTimeout(() => { s.textContent = DEMO.webSteps[wi]; s.style.opacity = '1'; }, 200);
}, 2400);
$$('#chips .chip').forEach(b => b.onclick = () => { filter = b.dataset.h ?? ''; $$('#chips .chip').forEach(o => { o.classList.toggle('on', o === b); o.setAttribute('aria-pressed', String(o === b)); }); refresh(); });
const fold = $('#fold');
fold.onclick = () => { const shut = idleEl.classList.toggle('shut'); fold.innerHTML = esc(t(shut ? 'mock.unfold' : 'mock.fold')) + `<svg aria-hidden="true" style="transform:rotate(${shut ? 0 : 180}deg)"><use href="#l-chev"/></svg>`; };
$('#readall').onclick = () => { unread.clear(); refresh(); toast(t('toast.readAll')); };
$$('#screen .sw2').forEach(b => b.onclick = () => {
  const on = b.classList.toggle('on'); b.setAttribute('aria-pressed', String(on)); b.closest('.inst')!.classList.toggle('paused', !on);
  toast(t(on ? 'toast.resumed' : 'toast.paused', { h: b.dataset.host ?? '' }));
});
$$('#screen [data-re]').forEach(b => b.onclick = () => { b.classList.add('spin'); setTimeout(() => { b.classList.remove('spin'); toast(t('toast.reconnected', { h: b.dataset.re ?? '' })); }, calm ? 0 : 900); });
$$('#screen [data-say]').forEach(b => b.onclick = () => toast(b.dataset.say ?? ''));
const mtabs = $$('#mtabs button'), pill = $('#mtabs .pill');
mtabs.forEach(b => b.onclick = () => { const v = +b.dataset.v!; mtabs.forEach(o => { o.classList.toggle('on', o === b); o.setAttribute('aria-pressed', String(o === b)); }); pill.style.transform = `translateX(${v * 100}%)`; $$('#screen .view').forEach(w => w.hidden = +w.dataset.v! !== v); });
setInterval(() => { if (document.hidden) return; $('#lat1').textContent = (36 + Math.round(Math.random() * 14)) + 'ms'; $('#lat2').textContent = (9 + Math.round(Math.random() * 6)) + 'ms'; }, 1500);

/* feature tabs that move on by themselves until clicked */
const ftabs = $$('.ftab'), fpanes = $$('.fpane'), slots = $$('#fshot .slot'), fshot = $('#fshot'), ftWrap = $('#ftabs');
let fi = 0, ftimer: number | undefined, auto = !calm, seen = false;
const restartBar = () => { ftWrap.classList.remove('auto'); if (auto && seen) { void ftWrap.offsetWidth; ftWrap.classList.add('auto'); } };
const showF = (n: number) => {
  fi = n; ftWrap.style.setProperty('--n', String(n));
  selectTab(ftabs, n);
  fpanes.forEach((p, i) => p.classList.toggle('on', i === n)); slots.forEach((s, i) => s.classList.toggle('on', i === n));
  fshot.dataset.n = String(n); restartBar();
};
const loop = () => { clearTimeout(ftimer); if (!auto || !seen) return; ftimer = setTimeout(() => { showF((fi + 1) % 3); loop(); }, 7000); };
ftabs.forEach((tab, i) => tab.onclick = () => { auto = false; clearTimeout(ftimer); showF(i); });
tabKeys(ftabs); selectTab(ftabs, 0);
/* the tabs stop moving on by themselves once the keyboard is on them */
ftWrap.addEventListener('focusin', () => { if (auto) { auto = false; clearTimeout(ftimer); restartBar(); } });
new IntersectionObserver(es => { const was = seen; seen = es[0].isIntersecting; if (seen && !was) { restartBar(); loop(); } else if (!seen) { clearTimeout(ftimer); ftWrap.classList.remove('auto'); } }, { threshold: .35 }).observe($('.fbody'));

/* weak network sim: 4 round trips vs 1 */
const lat = $<HTMLInputElement>('#lat'), latv = $('#latv'), presets = $$('.presets button'), verdict = $('#verdict');
const setLat = (v: string | number) => { lat.value = String(v); latv.textContent = v + ' ms'; presets.forEach(p => { const on = +p.dataset.ms! === +v; p.classList.toggle('on', on); p.setAttribute('aria-pressed', String(on)); }); };
lat.oninput = () => setLat(lat.value);
presets.forEach(p => p.onclick = () => { setLat(p.dataset.ms!); sim(); });
const lanes: [HTMLElement, number, HTMLElement][] = [[$('#laneA'), 4, $('#tA')], [$('#laneB'), 1, $('#tB')]];
const trips = (n: number) => n === 1 ? t('speed.trip1') : t('speed.trips', { n });
const fin = (l: HTMLElement, n: number, tEl: HTMLElement, one: number) => { l.classList.add('done'); $('.pkt', l).style.opacity = '0'; tEl.innerHTML = num(n * 2 * one) + ` ms<small>${esc(trips(n))}</small>`; };
const say = (one: number) => { verdict.innerHTML = t('speed.verdict', { one: num(one), save: num(6 * one) }); };
let raf = 0;
function sim() {
  cancelAnimationFrame(raf); const one = +lat.value; verdict.textContent = ''; lanes.forEach(([l]) => l.classList.remove('done'));
  if (calm) { lanes.forEach(([l, n, e]) => fin(l, n, e, one)); say(one); return; }
  const speed = Math.max(1, 8 * one / 3200), t0 = performance.now();
  const step = (now: number) => {
    const el = (now - t0) * speed; let all = true;
    lanes.forEach(([l, n, tEl]) => {
      if (l.classList.contains('done')) return;
      const end = n * 2 * one; if (el >= end) { fin(l, n, tEl, one); return; }
      all = false;
      const pkt = $('.pkt', l), w = $('.wire', l).clientWidth - 48, leg = Math.floor(el / one), f = (el % one) / one, fwd = leg % 2 === 0;
      pkt.style.opacity = '1'; pkt.classList.toggle('back', !fwd); pkt.style.transform = `translateX(${((fwd ? f : 1 - f) * w).toFixed(1)}px)`;
      tEl.innerHTML = num(Math.round(el)) + ` ms<small>${esc(t('speed.tripNth', { n: Math.floor(leg / 2) + 1 }))}</small>`;
    });
    if (all) say(one); else raf = requestAnimationFrame(step);
  };
  raf = requestAnimationFrame(step);
}
$('#run').onclick = sim; lat.onchange = sim;
new IntersectionObserver((es, o) => { if (es[0].isIntersecting) { sim(); o.disconnect(); } }, { threshold: .5 }).observe($('.sim'));

/* theme picker */
type ThemeId = keyof typeof DEMO.themeNames;
const tslots = $('#tslots'), tframe = $('#tframe'), modes = $('#modes');
let tp: ThemeId = 'studio', tm = effective(), tpicked = false;
const tcol: Record<string, [string, string]> = {
  'home-light': ['#f5f5f7', '#f5f5f7'], 'home-dark': ['#0d0d0f', '#0d0d0f'],
  'theme-paper-light': ['#f7f4ee', '#f7f4ee'], 'theme-paper-dark': ['#141210', '#141210'],
  'theme-nordic-light': ['#eef3f8', '#eef3f8'], 'theme-nordic-dark': ['#0b1120', '#0b1120'],
  'theme-emerald-light': ['#f2f7f5', '#f2f7f5'], 'theme-emerald-dark': ['#0b1210', '#0b1210'],
};
const shotName = (p: ThemeId) => p === 'studio' ? 'home' : `theme-${p}`;
const shotURL = (p: ThemeId, m: string) => imgURL(`${shotName(p)}${S['img.sfx']}-${m}.webp`);
const showT = () => {
  const [ct, cb] = tcol[`${shotName(tp)}-${tm}`];
  const n = new Image(390, 756); n.alt = t('themes.alt', { name: DEMO.themeNames[tp], mode: t(tm === 'dark' ? 'themes.dark' : 'themes.light') });
  const s = document.createElement('div'); s.className = 'slot';
  const w = document.createElement('div'); w.className = 'scr' + (tm === 'dark' ? ' d' : ''); w.style.setProperty('--t', ct); w.style.setProperty('--b', cb);
  w.innerHTML = '<svg class="sbar" viewBox="0 0 390 54" preserveAspectRatio="none" aria-hidden="true"><use href="#sbar"/></svg>';
  w.append(n); w.insertAdjacentHTML('beforeend', '<i class="hi2"></i>'); s.append(w);
  const go = () => {
    tslots.append(s);
    requestAnimationFrame(() => requestAnimationFrame(() => { s.classList.add('on'); ([...tslots.children] as HTMLElement[]).slice(0, -1).forEach(o => { o.classList.remove('on'); setTimeout(() => o.remove(), 600); }); }));
    if (!calm) { tframe.classList.add('flip'); setTimeout(() => tframe.classList.remove('flip'), 300); }
  };
  n.onload = n.onerror = go; n.src = shotURL(tp, tm);
  modes.classList.toggle('dark', tm === 'dark'); $$('#modes button').forEach(b => { b.classList.toggle('on', b.dataset.m === tm); b.setAttribute('aria-pressed', String(b.dataset.m === tm)); });
};
$$('#swatches .sw').forEach(b => {
  b.onclick = () => { tp = b.dataset.t as ThemeId; $$('#swatches .sw').forEach(o => { o.classList.toggle('on', o === b); o.setAttribute('aria-pressed', String(o === b)); }); showT(); };
  /* fetch a theme's shot when the pointer or the keyboard reaches its swatch, so it is there by the click */
  b.onpointerenter = b.onfocus = () => { new Image().src = shotURL(b.dataset.t as ThemeId, tm); };
});
$$('#modes button').forEach(b => b.onclick = () => { tpicked = true; tm = b.dataset.m as 'light' | 'dark'; showT(); });
function syncMode() { if (!tpicked && tslots) { const m = effective(); if (m !== tm) { tm = m; showT(); } } }
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', syncMode);
showT(); setTheme((root.dataset.theme || '') as Mode);

/* build tabs + copy */
const cts = $$('.code .ct'), pres = $$('.code pre'); let ci = 0;
cts.forEach((b, i) => b.onclick = () => { ci = i; selectTab(cts, i); pres.forEach((p, j) => p.hidden = j !== i); });
tabKeys(cts); selectTab(cts, 0);
const cp = $('#copy');
cp.onclick = async () => {
  const text = (pres[ci].textContent ?? '').split('\n').filter(l => l && !l.startsWith('#')).join('\n');
  try { await navigator.clipboard.writeText(text); cp.textContent = t('install.copied'); cp.classList.add('ok'); } catch { cp.textContent = t('install.copyFail'); }
  setTimeout(() => { cp.textContent = t('install.copy'); cp.classList.remove('ok'); }, 1800);
};
