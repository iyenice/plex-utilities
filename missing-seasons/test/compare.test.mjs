// Tests for the rules that decide what counts as missing.
// Run from the repo root:  node --test missing-seasons/test/compare.test.mjs
// Node 18+, no packages. The app's own script is loaded from the HTML file.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';

function loadApp(storage = {}) {
  const html = readFileSync(new URL('../Missing Seasons.html', import.meta.url), 'utf8');
  const script = html.match(/<script>([\s\S]*)<\/script>/)[1];
  const el = () => ({ hidden: true, textContent: '', innerHTML: '', value: '', style: {}, dataset: {},
    classList: { toggle() {}, add() {}, remove() {} }, addEventListener() {} });
  const els = {};
  const mkStore = (data) => ({ getItem: k => (k in data ? data[k] : null), setItem: (k, v) => { data[k] = String(v); }, removeItem: k => { delete data[k]; } });
  const local = { ...storage }, session = {};
  const ctx = {
    window: {}, document: { getElementById: id => (els[id] ||= el()) },
    localStorage: mkStore(local), sessionStorage: mkStore(session),
    crypto: globalThis.crypto, URLSearchParams, setTimeout, clearTimeout, console,
    location: { protocol: 'file:' }, navigator: {},
    fetch: () => Promise.reject(new Error('no network in tests')),
  };
  vm.runInNewContext(script, ctx);
  return { app: ctx, local, session };
}

const { app } = loadApp();
// values made inside the app's sandbox have their own Array type; compare as plain data
const same = (actual, expected) => assert.deepEqual(JSON.parse(JSON.stringify(actual)), expected);
const TODAY = '2026-12-14';
const show = (owned, eps) => ({ owned: new Set(owned), eps: eps && new Map(Object.entries(eps).map(([n, e]) => [+n, new Set(e)])) });
const season = (n, extra = {}) => ({ index: n, ratingKey: 's' + n, leafCount: 10, originallyAvailableAt: '2020-01-01', ...extra });
const ep = (s, e, date = '2020-01-01', extra = {}) => ({ parentIndex: s, index: e, originallyAvailableAt: date, ...extra });

test('missing, owned, future and announced seasons; specials ignored', () => {
  const s = show([1, 3]);
  app.compare(s, [season(0), season(1), season(2), season(3), season(4, { originallyAvailableAt: '2027-03-01' }), season(5, { leafCount: 0 })], null, TODAY);
  same(s.seasons.map(x => [x.n, x.state]), [[1, 'have'], [2, 'missing'], [3, 'have'], [4, 'upcoming'], [5, 'upcoming']]);
  same(s.missing, [2]);
  assert.equal(s.status, 'missing');
});

test('a season you own counts as owned even if Plex does not list it', () => {
  const s = show([1, 7]);
  app.compare(s, [season(1)], null, TODAY);
  same(s.seasons.map(x => x.n), [1, 7]);
  assert.equal(s.status, 'complete');
});

test('missing episodes: only aired, dated episodes inside seasons you own', () => {
  const s = show([1, 2, 3], { 1: [1, 2, 4], 2: [1], 3: [] });
  app.compare(s, [season(1), season(2), season(3), season(4)], [
    ep(1, 1), ep(1, 2), ep(1, 3), ep(1, 4), ep(1, 5),
    ep(1, 6, '2027-01-01'),   // not aired yet
    ep(1, 7, ''),             // no air date: never counted
    ep(2, 2), ep(2, 3),
    ep(3, 1),                 // season 3 has no episodes on the server: not listed one by one
    ep(4, 1),                 // whole season missing: not listed one by one
    ep(0, 1),                 // special
  ], TODAY);
  same(s.epMissing, [{ n: 1, eps: [3, 5] }, { n: 2, eps: [2, 3] }]);
  assert.equal(s.epCount, 4);
  same(s.missing, [4]);
  assert.equal(s.seasons.find(x => x.n === 1).gaps, 2);
});

test('episode season taken from its parent when the number is missing', () => {
  const s = show([2], { 2: [1] });
  app.compare(s, [season(2, { ratingKey: 'abc' })], [{ parentRatingKey: '/library/metadata/abc', index: 2, originallyAvailableAt: '2020-01-01' }], TODAY);
  same(s.epMissing, [{ n: 2, eps: [2] }]);
});

test('a complete show is complete', () => {
  const s = show([1], { 1: [1, 2] });
  app.compare(s, [season(1)], [ep(1, 1), ep(1, 2)], TODAY);
  assert.equal(s.status, 'complete');
  assert.equal(s.epCount, 0);
});

test('range text for seasons and episodes', () => {
  assert.equal(app.ranges([3, 5, 6, 7]), 'S3, S5–S7');
  assert.equal(app.ranges([1]), 'S1');
  const e = { epMissing: [{ n: 2, eps: [4, 5, 6, 9] }, { n: 4, eps: [10] }] };
  assert.equal(app.epText(e), 'S2 E4–E6, E9 · S4 E10');
  const many = { epMissing: [{ n: 1, eps: [1, 3, 5, 7, 9] }] };
  assert.equal(app.epText(many, 2), 'S1 E1, E3, and more (5 in all)');
});

test('the Plex sign-in is kept only in the tab, and an old shared one is removed', () => {
  const { app: fresh, local, session } = loadApp({ 'ms.token': 'old-shared-token', 'ms.user': 'ilker' });
  assert.equal(local['ms.token'], undefined, 'old token must be removed from shared storage');
  assert.equal(local['ms.user'], 'ilker');
  assert.equal(Object.keys(session).length, 0);
  assert.ok(fresh);
});
