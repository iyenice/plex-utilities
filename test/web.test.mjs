// Tests for the browser tools' matching and connection rules, run on the real page scripts.
// From the repo root:  node --test test/web.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { execFileSync } from 'node:child_process';
import vm from 'node:vm';
const file = f => new URL('../' + encodeURI(f), import.meta.url);
function load(f, fetch) {
  const el = () => new Proxy({ classList: { add() {}, remove() {}, toggle() {} }, addEventListener() {}, children: [], style: {}, dataset: {} }, { set: (t, k, v) => (t[k] = v, true) });
  const els = {}, store = () => ({ getItem: () => null, setItem() {}, removeItem() {} });
  const ctx = { window: {}, document: { getElementById: id => (els[id] ||= el()) }, localStorage: store(), sessionStorage: store(), crypto: globalThis.crypto,
    URLSearchParams, URL, AbortController, setTimeout, clearTimeout, console, location: { protocol: 'file:' }, navigator: {}, addEventListener() {}, fetch };
  const js = readFileSync(file(f), 'utf8').match(/<script>([\s\S]*)<\/script>/)[1];
  vm.runInNewContext(js + ';globalThis.X = {norm: typeof norm === "function" ? norm : null, setSparql: f => { sparql = f; }};'.replace('norm: typeof norm === "function" ? norm : null', js.includes('const norm') ? 'norm' : 'norm: null')
    .replace('setSparql: f => { sparql = f; }', js.includes('function sparql') ? 'setSparql: f => { sparql = f; }' : ''), ctx);
  return ctx;
}
const TOOLS = ['movie-paths/Movie Paths.html', 'missing-movies/Missing Movies.html', 'movie-picks/Movie Picks.html', 'missing-seasons/Missing Seasons.html'];

for (const f of TOOLS) test(f + ': a shared server is not confused with a machine on this network', async () => {
  const leaked = [];
  const app = load(f, async u => {
    const x = new URL(u), here = x.host.startsWith('192.');
    if (here && x.searchParams.get('X-Plex-Token')) leaked.push(u);
    return { ok: true, status: 200, json: async () => ({ MediaContainer: { machineIdentifier: here ? 'MINE' : 'FRIEND' } }) };
  });
  const got = await app.pickConnection({ clientIdentifier: 'FRIEND', accessToken: 'T', connections: [
    { uri: 'https://a.plex.direct:32400', local: false }, { uri: 'http://192.168.1.10:32400', address: '192.168.1.10', port: 32400, local: true }] });
  assert.equal(got, 'https://a.plex.direct:32400'); assert.equal(leaked.length, 0, 'token sent to a stranger');
});

for (const f of TOOLS) test(f + ': servers that are offline are waited for together, not one after another', async () => {
  let open = 0, most = 0;
  const servers = [1, 2, 3, 4].map(n => ({name: 'S' + n, provides: 'server', clientIdentifier: 'S' + n, accessToken: 'T', connections: [{ uri: `https://s${n}.plex.direct`, local: false }]}));
  const app = load(f, async u => {
    if (u.includes('/api/v2/resources')) return { ok: true, status: 200, json: async () => servers };
    if (u.includes('/identity')) { most = Math.max(most, ++open); await new Promise(r => setTimeout(r, 40)); open--; }
    throw new TypeError('offline');
  });
  await assert.rejects(app.scanAll(() => true), /reach your Plex server/);
  assert.equal(most, 4);
});

const mm = load(TOOLS[1]);
function series(films, have) {
  const rows = films.flatMap(([q, t, ims, y]) => (ims.length ? ims : [null]).map(im => ({ series: { value: 'x/Q1' }, sl: { value: 'S' }, film: { value: 'x/' + q }, fl: { value: t },
    type: { value: 'x/Q11424' }, d: { value: y + '-06-01T00:00:00Z' }, ...(im && { im: { value: im } }) })));
  return mm.buildSeries(rows, have.map(([title, year, imdb]) => ({ title, year, imdb, library: 'M' })))[0].films.map(f => f.title + ':' + f.state).join();
}
test('a film you own is never "missing" because of its IMDb IDs', () => {
  assert.equal(series([['Q2', 'One', ['tt1'], 2000], ['Q3', 'Two', ['tt2', 'tt22'], 2002]], [['One', 2000, 'tt1'], ['Two', 2002, 'tt22']]), 'One:have,Two:have');
  assert.equal(series([['Q2', 'One', ['tt1'], 2000], ['Q3', 'Two', [], 2002]], [['One', 2000, 'tt1'], ['Two', 2002, 'tt2']]), 'One:have,Two:have');
});
test('a different film with the same title is still missing', () =>
  assert.equal(series([['Q2', 'One', ['tt1'], 2000], ['Q3', 'Saw', ['tt3'], 2003]], [['One', 2000, 'tt1'], ['Saw', 2004, 'tt4']]), 'One:have,Saw:miss'));
test('non-Latin titles are compared, not blanked', () => {
  assert.equal(series([['Q2', 'One', ['tt1'], 2000], ['Q3', '千と千尋', ['tt3'], 2001]], [['One', 2000, 'tt1'], ['Сталкер', 2001, '']]), 'One:have,千と千尋:miss');
  assert.ok(mm.X.norm('Сталкер')); assert.equal(mm.X.norm('The Şaban & Co.'), 'saban and co');
});
test('films dated only with this year are not missing yet', () => {
  const y = new Date().getFullYear(), row = (q, d) => ({ series: { value: 'x/Q1' }, film: { value: 'x/' + q }, fl: { value: q }, im: { value: 'tt' + q.slice(1) }, d: { value: d } });
  assert.equal(mm.buildSeries([row('Q1', '2000-05-05T00:00:00Z'), row('Q2', y + '-01-01T00:00:00Z')], [{ title: 'Q1', year: 2000, imdb: 'tt1' }])[0].films[1].state, 'soon');
});
test('Movie Picks: owned, old and unreleased films are not suggested', async () => {
  const pk = load(TOOLS[2]), v = x => ({ value: x }), m = (q, im, d) => ({ f: v('x/' + q), im: v(im), score: v('90/100'), d: v(d + 'T00:00:00Z') });
  pk.X.setSparql(async q => q.includes('?im ?dir ?g') ? [] : q.includes('P444') ? [m('Q3', 'tt2', '2002-01-02'), m('Q3', 'tt22', '2002-01-02'), m('Q4', 'tt4', '1982-01-02'), m('Q5', 'tt5', '2999-01-02'), m('Q6', 'tt6', '2010-02-02')]
    : q.includes('?fl ?fm ?dir') ? [['Q3', 'Two'], ['Q4', 'Yojimbo', '1961-04-25'], ['Q5', 'Future'], ['Q6', 'Good']].filter(([i]) => q.includes('wd:' + i + ' ') || q.includes('wd:' + i + '}') || q.includes('wd:' + i + '\n')).map(([i, t, d]) => ({ f: v('x/' + i), fl: v(t), ...(d && { d: v(d + 'T00:00:00Z') }) })) : []);
  assert.equal((await pk.recommend([{ imdb: 'tt22', title: 'Two', year: 2002 }], () => true)).picks.map(p => p.title).join(), 'Good');
});
test('Movie Picks: a film you own without an IMDb ID is not suggested, and very long films are', async () => {
  const pk = load(TOOLS[2]), v = x => ({ value: x }), m = (q, im, d) => ({ f: v('x/' + q), im: v(im), score: v('90/100'), d: v(d + 'T00:00:00Z') });
  const films = [['Q3', 'Heat', '1995', 170], ['Q4', 'Heat', '2013', 117], ['Q5', 'Long Tango', '1994', 439], ['Q6', 'In Seconds', '2001', 5400], ['Q7', 'Short', '2002', 12]];
  pk.X.setSparql(async q => q.includes('?im ?dir ?g') ? [] : q.includes('P444') ? films.map(([i, , y]) => m(i, 'tt' + i.slice(1), y + '-05-05'))
    : q.includes('?fl ?fm ?dir') ? films.filter(([i]) => q.includes('wd:' + i)).map(([i, t, , dur]) => ({ f: v('x/' + i), fl: v(t), dur: v(String(dur)) })) : []);
  const got = (await pk.recommend([{ imdb: '', title: 'Heat', year: 1996 }], () => true)).picks;
  assert.equal(got.map(p => p.title + ' ' + p.year + ' ' + p.dur).sort().join(), 'Heat 2013 117,In Seconds 2001 90,Long Tango 1994 439');
});
test('Missing Movies: an unknown date or a length in seconds on Wikidata does not mislead', () => {
  const row = (q, d, dur) => ({ series: { value: 'x/Q1' }, film: { value: 'x/' + q }, fl: { value: 'F' + q.slice(1) }, im: { value: 'tt' + q.slice(1) }, d: { value: d }, ...(dur && { dur: { value: dur } }) });
  const s = mm.buildSeries([row('Q1', '2000-05-05T00:00:00Z'), row('Q2', 'http://www.wikidata.org/.well-known/genid/abc'), row('Q3', '2004-05-05T00:00:00Z', '1200')], [{ title: 'F1', year: 2000, imdb: 'tt1' }])[0];
  assert.equal(s.newest, 2004);
  assert.equal(s.films.map(f => [f.title, f.year, f.state, f.short].join()).join(' '), 'F1,2000,have,false F3,2004,miss,true F2,0,soon,false');
});
test('Missing Seasons: a season without a date is not missing while none of its episodes is out', () => {
  const ms = load(TOOLS[3]), show = { owned: new Set([1]), eps: new Map([[1, new Set([1])]]) };
  const s = n => ({ ratingKey: 'k' + n, index: n }), e = (n, i, d) => ({ parentIndex: n, index: i, originallyAvailableAt: d });
  // 2: out without your copy, 3: all still to come, 4: no dates at all, so it stays listed
  ms.compare(show, [s(1), s(2), s(3), s(4)], [e(1, 1, '2020-01-01'), e(2, 1, '2021-01-01'), e(2, 2, '2031-01-01'), e(3, 1, '2030-01-01'), e(4, 1)], '2026-12-22');
  assert.equal(show.seasons.map(x => x.n + x.state).join(), '1have,2missing,3upcoming,4missing');
});
test('Wikidata lookups for a big library run two at a time, complete and never more', async () => {
  for (const [f, run] of [[TOOLS[1], a => a.lookupSeries(Array.from({ length: 1500 }, (_, i) => 'tt' + i), () => true)], [TOOLS[2], a => a.recommend(Array.from({ length: 1500 }, (_, i) => ({ imdb: 'tt' + i, title: 'T' + i, year: 2000 })), () => true)]]) {
    const app = load(f), seen = new Set(); let open = 0, most = 0;
    app.X.setSparql(async q => { most = Math.max(most, ++open); for (const m of q.matchAll(/"(tt\d+)"/g)) seen.add(m[1]); await new Promise(r => setTimeout(r, 5)); open--; return []; });
    await run(app);
    assert.equal(seen.size, 1500, f); assert.equal(most, 2, f);
  }
});
test('search ignores capitals and accents, the Turkish ones too', () => {
  for (const f of [TOOLS[0], TOOLS[3]]) {
    const plain = vm.runInContext('plain', load(f));
    for (const [title, typed] of [['İstanbul Kırmızısı', 'istanbul kirmizisi'], ['Kış Uykusu', 'kis'], ['Şahsiyet', 'sahsiyet'], ['ISPARTA', 'isparta'], ['Amélie', 'amelie'], ['千と千尋', '千尋']])
      assert.ok(plain(title).includes(plain(typed)), f + ': ' + title);
    assert.ok(!plain('Alien').includes(plain('aliens')));
  }
  assert.equal(mm.X.norm('Kış Uykusu'), 'kis uykusu');
});
test('Plex Tools reads long lists several pages at a time, complete and in order', async () => {
  const src = readFileSync(file('plex-tools/shell.html'), 'utf8'), code = src.slice(src.indexOf('const PAGE ='), src.indexOf('async function read({'));
  const run = async (n, { cap = 500, total = true, fail = -1 } = {}) => {
    let open = 0, most = 0, calls = 0;
    const get = async (u, p) => {
      const at = p['X-Plex-Container-Start'];
      calls++; most = Math.max(most, ++open); await new Promise(r => setTimeout(r, Math.random() * 8)); open--;
      if (at === fail) throw new Error('boom');
      return { MediaContainer: { ...(total && { totalSize: n }), Metadata: Array.from({ length: Math.max(0, Math.min(cap, p['X-Plex-Container-Size'], n - at)) }, (_, i) => at + i) } };
    };
    const l = new Function('get', code + ';return readList')(get)('u', {}, 1), err = await l.end.then(() => '', e => e.message);
    assert.ok(l.items.every((x, i) => x === i), 'out of order');
    return { n: l.items.length, most, calls, err };
  };
  assert.deepEqual(await run(10250), { n: 10250, most: 4, calls: 21, err: '' });
  assert.deepEqual(await run(0), { n: 0, most: 1, calls: 1, err: '' });
  assert.equal((await run(1700, { cap: 200 })).n, 1700);      // Plex sends smaller pages than asked for
  assert.equal((await run(1800, { total: false })).n, 1800);  // Plex doesn't say how many there are
  assert.deepEqual(await run(5000, { fail: 1000 }).then(r => [r.n, r.err]), [1000, 'boom']);
});
test('Plex Tools.html is up to date with the separate tools', () => {
  const before = readFileSync(file('plex-tools/Plex Tools.html'), 'utf8');
  execFileSync(process.execPath, [new URL('../plex-tools/build.mjs', import.meta.url).pathname]);
  assert.equal(readFileSync(file('plex-tools/Plex Tools.html'), 'utf8'), before, 'run: node plex-tools/build.mjs');
});
