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
// Browsers block the clipboard inside an embedded page opened from disk: ask the shell to copy.
const COPY = `const copyWait = new Map();
const shellCopy = text => new Promise((ok, no) => { const id = Math.random(); copyWait.set(id, r => r ? ok() : no(new Error('copy failed'))); parent.postMessage({plexTools: 'copy', id, text}, '*'); });
addEventListener('message', e => { if (e.source === parent && e.data && e.data.plexTools === 'copied') { const f = copyWait.get(e.data.id); copyWait.delete(e.data.id); if (f) f(e.data.ok); } });
`;
const apps = APPS.map(({key, name, file, hook}) => {
  let s = readFileSync(new URL(encodeURI(file), root), 'utf8');
  const sw = (re, to) => { s = swap(s, re, to, file); };
  sw(/<\/head>/, '<style>body>header{display:none}</style>\n</head>');                       // the shell has the header
  sw(new RegExp(`window\\.${hook} \\|\\| \\{\\}`), 'window.__SHELL.test');
  sw(/^let clientId = .*$/m, 'let clientId = window.__SHELL.clientId;');                      // one sign-in for all
  sw(/^let token = .*$/m, "let token = window.__SHELL.token, user = '';");
  sw(/^function signedOut\(msg\) \{[\s\S]*?^\}$/m, "function signedOut(msg) { scanRun++; scanning = false; parent.postMessage({plexTools: 'signedOut', msg: msg || ''}, '*'); }");
  sw(/navigator\.clipboard\.writeText\(/, 'shellCopy(');
  sw(/^if \(token\) start\(\); else view\('vSignedOut'\);$/m,
    COPY + "addEventListener('message', e => { if (e.source === parent && e.data === 'plexTools.rescan') scan(); });\nstart();");
  return {key, name, html: s};
});
const shell = readFileSync(new URL('shell.html', import.meta.url), 'utf8');
const out = swap(shell, /\/\*APPS\*\//, JSON.stringify(apps).replace(/</g, '\\u003c'), 'shell.html');
writeFileSync(new URL('Plex%20Tools.html', import.meta.url), out);
console.log(`Plex Tools.html: ${apps.length} tools, ${Math.round(out.length / 1024)} KB`);
