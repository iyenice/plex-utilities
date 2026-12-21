// Builds "Plex Tools.html" from shell.html and the four single-page tools.
// The tools stay the only source of their own code: fix a tool, then run  node plex-tools/build.mjs
import {readFileSync, writeFileSync} from 'node:fs';
const root = new URL('../', import.meta.url);
const APPS = [
  {key: 'paths', name: 'File Paths', file: 'movie-paths/Movie Paths.html', hook: '__MP'},
  {key: 'movies', name: 'Missing Movies', file: 'missing-movies/Missing Movies.html', hook: '__MM'},
  {key: 'seasons', name: 'Missing Seasons', file: 'missing-seasons/Missing Seasons.html', hook: '__MS'},
  {key: 'picks', name: 'Movie Picks', file: 'movie-picks/Movie Picks.html', hook: '__MP2'},
];
function swap(s, re, to, file) {
  const n = (s.match(new RegExp(re.source, re.flags.replace('g', '') + 'g')) || []).length;
  if (n !== 1) throw new Error(`${file}: expected 1 match for ${re}, found ${n}`);
  return s.replace(re, () => to);
}
// What the tools ask the shell for: the shared read of the Plex server, and copying
// (browsers block the clipboard inside an embedded page opened from disk).
const ASK = `const SHARED = /\\/api\\/v2\\/resources$|\\/identity$|\\/library\\/sections(\\/[^/]+\\/all)?$/, asked = new Map();
const ask = (what, data) => new Promise((ok, no) => { const id = Math.random(); asked.set(id, [ok, no]); parent.postMessage({...data, plexTools: what, id}, '*'); });
addEventListener('message', e => {
  if (e.source !== parent || !e.data) return;
  if (e.data.plexTools === 'rescan') { scanning = false; scan(); }   // drops a scan that is still running
  const a = asked.get(e.data.id);
  if (e.data.plexTools !== 'answer' || !a) return;
  asked.delete(e.data.id);
  if (e.data.err) a[1](Object.assign(new Error(e.data.err.message), {name: e.data.err.name, status: e.data.err.status})); else a[0](e.data.value);
});
`;
const apps = APPS.map(({key, name, file, hook}) => {
  let s = readFileSync(new URL(encodeURI(file), root), 'utf8');
  const sw = (re, to) => { s = swap(s, re, to, file); };
  sw(/<\/head>/, '<style>body>header{display:none}</style>\n</head>');                       // the shell has the header
  sw(new RegExp(`window\\.${hook} \\|\\| \\{\\}`), 'window.__SHELL.test');
  sw(/^let clientId = .*$/m, 'let clientId = window.__SHELL.clientId;');                      // one sign-in for all
  sw(/^let token = .*$/m, "let token = window.__SHELL.token, user = '';");
  sw(/^function signedOut\(msg\) \{[\s\S]*?^\}$/m, "function signedOut(msg) { scanRun++; scanning = false; parent.postMessage({plexTools: 'signedOut', msg: msg || ''}, '*'); }");
  sw(/^async function plex\(url, params, opt = \{\}\) \{$/m,
    "async function plex(url, params, opt = {}) {\n  if (SHARED.test(url)) return ask('read', {url, params, timeout: opt.timeout});");
  sw(/navigator\.clipboard\.writeText\(([^;]*)\);/, s.match(/navigator\.clipboard\.writeText\((.*?)\);/)[0].replace(/^navigator\.clipboard\.writeText\((.*)\);$/, "ask('copy', {text: $1});"));
  sw(/^if \(token\) start\(\); else view\('vSignedOut'\);$/m, ASK + 'start();');
  return {key, name, html: s};
});
const shell = readFileSync(new URL('shell.html', import.meta.url), 'utf8');
const out = swap(shell, /\/\*APPS\*\//, JSON.stringify(apps).replace(/</g, '\\u003c'), 'shell.html');
writeFileSync(new URL('Plex%20Tools.html', import.meta.url), out);
console.log(`Plex Tools.html: ${apps.length} tools, ${Math.round(out.length / 1024)} KB`);
