// Rules that decide what is a copy, what is the same file, and how sizes add up.
// Run from the repo root:  node --test movie-paths/test/copies.test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import vm from 'node:vm';
const html = readFileSync(new URL('../Movie Paths.html', import.meta.url), 'utf8');
const el = () => new Proxy({ classList: { add() {}, remove() {} }, addEventListener() {}, children: [] }, { get: (t, k) => t[k], set: (t, k, v) => (t[k] = v, true) });
const els = {}, store = () => ({ getItem: () => null, setItem() {}, removeItem() {} });
const ctx = { window: {}, document: { getElementById: id => (els[id] ||= el()) }, localStorage: store(), sessionStorage: store(), crypto: globalThis.crypto,
  URLSearchParams, URL, setTimeout, clearTimeout, console, location: { protocol: 'file:' }, navigator: {}, addEventListener() {} };
vm.runInNewContext(html.match(/<script>([\s\S]*)<\/script>/)[1] + ';globalThis.setLibs = l => { libsRead = l; };', ctx);
ctx.setLibs([{ server: 'A' }]);
const G = 2 ** 30;
const med = (res, file, gb, min, id) => ({ videoResolution: res, width: res === '4k' ? 3840 : 1920, height: 1080, duration: min * 60000, Part: [{ id, file, size: gb * G }] });
const movie = (title, library, server, ...Media) => ({ type: 'movie', title, year: 2000, guid: 'plex://movie/x', library, server, Media });
const ep = (s, e, ...Media) => ({ type: 'episode', grandparentTitle: 'Show', grandparentGuid: 'plex://show/1', parentIndex: s, index: e, title: 'E' + e, ratingKey: s + '_' + e, library: 'TV', server: 'A', Media });
const one = (...a) => ctx.buildMovies(a)[0];

test('one file in two libraries counts once and shows in both', () => {
  const f = med('1080', 'D:\\M\\A.mkv', 10, 100, 1), m = one(movie('A', 'Movies', 'A', f), movie('A', 'Kids', 'A', f));
  assert.equal(m.files.length, 1); assert.equal(m.copies, 1); assert.equal(m.size, 10 * G);
  assert.equal(m.files[0].libs.join(), 'A|Movies,A|Kids');
});
test('different ways to write the same part are copies', () => {
  for (const [a, b] of [['X Part 1', 'X Part I'], ['X Vol. 2', 'X Volume 2'], ['The Truman Show 1998', 'The Truman Show 1080']]) {
    const m = one(movie('X', 'M', 'A', med('4k', `D:\\${a}.mkv`, 40, 150, 1), med('1080', `E:\\${b}.mkv`, 10, 150, 2)));
    assert.equal(m.copies, 2, a + ' / ' + b); assert.ok(m.split && m.mixed);
  }
});
test('Set 1 and Set 2, or clearly different lengths, are separate videos', () => {
  assert.equal(one(movie('L', 'M', 'A', med('1080', 'D:\\L Set 1.mkv', 4, 90, 1), med('1080', 'D:\\L Set 2.mkv', 5, 92, 2))).copies, 1);
  assert.equal(one(movie('L', 'M', 'A', med('1080', 'D:\\L a.mkv', 4, 90, 1), med('1080', 'D:\\L b.mkv', 5, 110, 2))).copies, 1);
});
test('identical means same size and length; extras never count', () => {
  const m = one(movie('A', 'M', 'A', med('1080', 'D:\\A.mkv', 10, 100, 1), med('1080', 'E:\\A.mkv', 10, 100, 2), med('720', 'D:\\A - Making Of.mkv', 1, 50, 3)));
  assert.equal(m.ident, 'other'); assert.equal(m.copies, 2); assert.equal(m.extras, 1);
});
test('the same path on two servers is two files on two disks', () => {
  ctx.setLibs([{ server: 'A' }, { server: 'B' }]);
  const f = med('1080', 'D:\\M\\S.mkv', 10, 100, 1), m = one(movie('S', 'M', 'A', f), movie('S', 'M', 'B', f));
  ctx.setLibs([{ server: 'A' }]);
  assert.equal(m.copies, 2); assert.ok(m.split); assert.equal(m.ident, 'other');
});
test('versions still count when a shared server hides the paths', () => {
  assert.equal(one(movie('H', 'M', 'A', med('4k', undefined, 40, 100, 1), med('1080', undefined, 10, 100, 2))).copies, 2);
});
test('a double episode is one file, and is no extra', () => {
  const d = med('1080', 'D:\\TV\\Show\\Season 1\\S01E01-E02.mkv', 4, 90, 1);
  const s = ctx.buildShows([ep(1, 1, d), ep(1, 2, d), ep(1, 3, med('1080', 'D:\\TV\\Show\\Season 1\\S01E03.mkv', 2, 45, 3))])[0];
  assert.equal(s.size, 6 * G); assert.equal(s.fileN, 2); assert.equal(s.folders[0].n, 2); assert.equal(s.episodes.length, 3); assert.equal(s.dupEps.length, 0);
  assert.equal(ctx.buildShows([ep(1, 1, d, med('1080', 'E:\\S01E01.mkv', 2, 45, 4))])[0].extras, 0);
});
test('an extended cut is a different cut, not a mix-up', () => {
  const m = one(movie('L', 'M', 'A', med('1080', 'D:\\L [2001 Extended].mkv', 20, 228, 1), med('1080', 'D:\\L [2001].mkv', 15, 178, 2)));
  assert.equal(m.parts, 2); assert.ok(m.cuts); assert.equal(m.copies, 1);
  assert.ok(!one(movie('L', 'M', 'A', med('1080', 'D:\\L Set 1.mkv', 4, 57, 1), med('1080', 'D:\\L Set 2.mkv', 5, 94, 2))).cuts);
});
