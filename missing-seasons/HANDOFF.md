# Missing Seasons: handoff pack

Last updated 12 Dec 2026. Everything needed to pick this up in a new chat: what the app is, how it works, what was tested, and what to do next.

---

## 1. What the app is

**Missing Seasons** is Ilker's own small informational app. He signs in with his Plex account, and it lists which **seasons** and **episodes** are missing from the TV shows on his Plex server.

It is **one self-contained HTML file**, `Missing Seasons.html`, opened straight from disk in the browser. There is nothing to install and no server.

**Where the files are**
- **Current version:** `C:\Users\iyeni\Downloads\Missing Seasons.html` on Ilker's PC (ilker-p15).
- **Project copy:** `missing-seasons/Missing Seasons.html`, the same file and the source of truth for the next chat. All CSS and JS are inline.
- **Superseded:** `Missing-Seasons.exe` (and `Missing-Seasons-source.zip`, `Missing-Seasons.zip`) are also in Downloads. See §7.

**Version history**
- **v0 (exe, abandoned):** a Go app that ran a local web server on 127.0.0.1 and opened the UI in an Edge/Chrome `--app` window. Ilker couldn't download the .exe from the chat, and he then asked for "just an html app".
- **v1 (HTML):** a single-file rewrite with the same features, all calls made from the browser.
- **v1.1:** missing episodes added.
- **v1.2:** ignore list and ended/airing labels added.
- **v1.2.1** (14 Dec 2026): the Plex sign-in is kept per browser tab (sessionStorage) instead of shared localStorage, and a test file was added. **This is the current version.**

---

## 2. Current state

| Area | Status |
|---|---|
| Plex sign-in (PIN + app.plex.tv) | Done. Tested against a fake Plex. The real plex.tv PIN endpoint was confirmed to answer a local page (CORS `*`). |
| Server discovery and connection | Done. Tested against a fake server only. |
| Missing seasons | Done and tested. |
| Missing episodes | Done and tested. |
| Ignore list (seasons and shows) | Done and tested, including reload and restore. |
| Ended / airing labels (TVmaze) | Done and tested against a fake TVmaze. Real TVmaze CORS confirmed. |
| **Real-library run** | **Not confirmed.** Nothing has been tested against Ilker's real Plex server. Ask him first whether it worked. |

---

## 3. Features

- **Sign in:**
  - "Sign in with Plex" opens a plex.tv tab, and the page polls until he finishes there.
  - The page never sees the password.
  - The token is kept for the browser tab, so reloading goes straight to a scan; a new tab asks to sign in again (one click when already signed in on plex.tv).
  - "Sign out" clears it.
- **Scan:**
  - Finds all servers on the account, owned ones first.
  - Reads every TV library, then looks each show up in Plex's online database.
  - Has a progress bar, and Rescan re-runs it.
- **Results:**
  - Stat tiles: seasons missing, episodes missing, shows with gaps, shows checked.
  - Tabs: Missing / Complete / Couldn't check / All / Ignored. The empty ones are hidden.
  - Status dropdown (ended and airing / ended only / airing only) and a title search.
  - "Copy list" puts plain text on the clipboard: `Title (Year): seasons S3, S5–S7; episodes S2 E4–E6`.
- **Per show:**
  - Title and year, an Ended / Airing / Future undecided tag, and the library name when there is more than one library.
  - "Missing seasons: …" and "Missing episodes: …" lines. Episode ranges are capped at 8 parts per season, then "and more (N in all)".
  - A season chip row:
    - grey = on the server;
    - amber outline = missing;
    - grey with `−N` = N episodes missing;
    - dashed = not out yet;
    - struck-through = ignored.
- **Ignore:**
  - Click a missing or partial season chip to ignore it, and click again to count it again.
  - "Ignore show" moves a show to the Ignored tab, and "Restore show" brings it back.
  - Ignored items leave all totals and the copied list.

---

## 4. How it works

All calls are made with `fetch` from the page. Plex parameters (`X-Plex-Product`, `X-Plex-Client-Identifier`, `X-Plex-Token`, …) go **in the query string, not headers**. That keeps every request a CORS "simple request" with no preflight. The only header set is `Accept: application/json`.

**Sign-in**
1. `POST https://plex.tv/api/v2/pins` with body `strong=true`, which returns `{id, code}`.
2. It opens `https://app.plex.tv/auth#?clientID=…&code=…&context[device][product]=Missing%20Seasons`. A blank tab is opened on the click first, so pop-up blockers allow it, and the "Open the sign-in page again" link is a fallback.
3. It polls `GET /api/v2/pins/{id}?code=…` every 2 s for up to 10 min. A 404 means the code expired.
4. It reads the user name from `GET /api/v2/user`. A 401 anywhere signs him out with a message.

**Servers**
- `GET plex.tv/api/v2/resources?includeHttps=1&includeRelay=1`, keeping entries whose `provides` includes `server`.
- Every connection is probed in parallel with `GET {uri}/identity` and a 6 s timeout, using the server's own `accessToken`.
- The best address that answers wins, in this order:
  1. local plex.direct;
  2. local plain `http://IP:port` (only when the page isn't https; it covers routers whose DNS-rebind protection blocks plex.direct);
  3. remote;
  4. relay.

**Library, per TV section** (`/library/sections` → `type=show`)
- `…/all?type=2&includeGuids=1` gives the shows:
  - the `plex://show/<id>` guid becomes the online-database id;
  - `Guid[]` gives the TVDB/IMDb ids for TVmaze.
- `…/all?type=3` gives the seasons owned per show, via `parentRatingKey`.
- `…/all?type=4` gives the episodes owned:
  - paged 1000 at a time with a 120 s timeout;
  - `excludeElements=Media,Role,Director,Writer,Collection` and `excludeFields=summary,thumb,art` keep the answer small;
  - matched by `grandparentRatingKey`, `parentIndex` and `index`.

**Plex's online database** (`https://metadata.provider.plex.tv`, using the **account** token)
- `/library/metadata/{plexId}/children` lists seasons, and `/grandchildren` lists all episodes.
- Paged with `X-Plex-Container-Start` / `X-Plex-Container-Size=100`. The service returns at most 20 if unpaged.
- 6 shows are looked up in parallel. 429 and 5xx answers are retried up to 4 times with backoff.
- If the episode lookup fails, that show's seasons are still checked, and a note is shown.

**Comparison rules** (`compare()`)
- **Specials (season 0) are ignored.**
- A season Plex lists counts as **"not out yet"** if `originallyAvailableAt` is after today or `leafCount` is 0. Otherwise it counts as missing unless it is owned.
- An **episode is missing only if** all of these hold:
  - its season is owned, with at least one episode present;
  - it has a valid air date of today or earlier;
  - its episode number isn't on the server.
- Episodes of wholly missing seasons are not listed one by one.
- **Shows with no `plex://show/` guid** (old TVDB/TMDB agents) land in "Couldn't check". So do shows the online database returns 404 for.

**Ended / airing** (TVmaze)
- `GET https://api.tvmaze.com/lookup/shows?thetvdb=…` is used, or `imdb=…` when there is no TVDB id. It follows a 301 to the show.
- `Ended` maps to ended, `Running` to airing, anything else to "Future undecided", and 404 or no id to no label.
- Lookups run one at a time with a 550 ms gap (TVmaze allows 20 per 10 s). A 429 waits 6 s.
- It gives up after 8 consecutive failures and shows a note.
- It runs **after** results are shown, filling tags in as it goes.
- Results are cached:
  - `ended` forever;
  - `airing` / `unsure` for 7 days;
  - no match for 30 days.

**Browser storage keys** (localStorage, except `ms.token`; in-memory fallback)

| Key | Holds |
|---|---|
| `ms.clientId` | random `missing-seasons-<hex>` identifier sent to Plex |
| `ms.token` | Plex account token, in **sessionStorage** (this tab only). Every page opened from disk shares one localStorage in Chrome/Edge, so a token there could be read by any other local HTML file. Older copies in localStorage are deleted on load. Cost: one "Sign in with Plex" click per new tab. |
| `ms.user` | display name |
| `ms.ignore` | `{shows: {key: title}, seasons: {key: [n,…]}}` |
| `ms.status` | `{key: {s: 'ended'|'airing'|'unsure'|'none', t: ms}}` |

A show's `key` is, in order of preference:
- its `plexId`;
- otherwise `tvdb<id>`;
- otherwise `server|library|title|year`.

Ignores and status therefore survive rescans. **They are per browser**: they don't carry to another browser or PC.

**Test hook:** `window.__MS = {plextv, provider, tvmaze, tvgap}` overrides the base URLs and the TVmaze gap. In real use it is unset.

---

## 5. Decisions (from Ilker)

- **HTML app, not an exe.** He couldn't download the exe and asked for HTML. (Project preference: built exes are delivered by writing them to his Downloads folder; Windows apps must be portable, with settings beside the exe. v0 stored settings in `%APPDATA%`, which breaks that rule; this is one more reason it is dead.)
- **Plex login**, not a pasted token.
- **Show missing episodes too**, not only seasons.
- **Next features picked from the idea list: #2 ignore list and #3 ended vs airing.** Both are done.

---

## 6. Known limits and risks

1. **Must be opened as a local file (`file://`).** As a hosted claude.ai artifact, the page's content policy blocks `fetch` to Plex, so it would not work.
2. **Server CORS from a `file://` page (origin `null`) is unverified against a real Plex Media Server.** plex.tv, metadata.provider.plex.tv and TVmaze were confirmed to send `Access-Control-Allow-Origin: *`. If the scan stalls at "Connecting to <server>…" or fails with "Couldn't reach your Plex server", this is the first suspect. Check the browser console (F12) for CORS errors. Possible fallbacks:
   - serve the page from the server's network;
   - try the plain-IP connection;
   - go back to a tiny local helper.
3. **Mixed content:** plain `http://IP:32400` addresses are only tried when the page itself isn't https. That is fine for `file://`.
4. **Different episode order:** a show set to DVD or absolute numbering on the server can produce false episode gaps.
5. **Episodes without an air date** in Plex's database are never counted as missing.
6. **Large libraries:** the first scan reads every episode and every show's full episode list, so it is slow. There are no results until it finishes, and there is no saved last result.
7. **TVmaze labels** take about 1 s per show on the first run. Shows with no TVDB/IMDb id get no label and drop out when filtering by status.
8. **Two Plex servers with the same show** each get their own row. Ignores are keyed by `plexId`, so an ignore applies to both.

---

## 7. Testing

- **How it was tested:** a fake Plex in Go (`fakePlex()` in `mock_test.go`) stands in for plex.tv, the metadata service, TVmaze and one media server.
- **What the fake covers:**
  - PIN flow;
  - resources with a dead local address, a working remote address and a relay;
  - movie and TV sections;
  - paged owned episodes;
  - paged provider answers with a 20-per-page cap;
  - an announced season with no episodes;
  - a future season and a future episode;
  - a legacy-agent show;
  - a show unknown to Plex;
  - TVmaze statuses.
- **How the page was driven:** headless Chromium (Playwright) opened the HTML from `file://` with `window.__MS` pointing at the fake. The run covered:
  - sign in, scan and counts;
  - ignoring a season and a show;
  - status filters;
  - reload persistence, restore and un-ignore;
  - no page errors.
- **Expected numbers on the fake library:** 35 seasons missing and 5 episodes missing before any ignores.
- **Tests in the repo:** `missing-seasons/test/compare.test.mjs` covers the comparison rules (specials, future and announced seasons, aired-only episode gaps, parent-key fallback), the range text and the tab-only sign-in. Run `node --test missing-seasons/test/compare.test.mjs` (Node 18+, no packages).
- **Where the old fake-Plex test code is:** `mock_test.go` and the Go v0 files lived only in the old cloud workspace. They are **not** in the Project. The `Missing-Seasons-source.zip` in Downloads holds an older copy (v0 Go app plus a seasons-only mock). Rebuild a fake if needed; the list above is the spec.

---

## 8. Next steps

1. **Ask Ilker if the real scan works** on his library and Synology server. If it doesn't, start with risk 2 in §6, using the console errors.
2. **Remaining ideas** from the list he was offered (he picked 2 and 3; the rest are open):
   - posters and a link to open the show in Plex;
   - sort options: most missing, closest to complete, recently aired;
   - upcoming view (dated but not yet out);
   - movie collections (missing films in started collections);
   - quality check (low or mixed resolution per season);
   - export as CSV or text file. Downloads work from a local file, unlike a hosted artifact;
   - remember the last scan and show what changed since then;
   - toggle to include specials (season 0);
   - TVmaze fallback for "Couldn't check" shows (legacy agents).
3. **Delivery rule:** after each change, overwrite `C:\Users\iyeni\Downloads\Missing Seasons.html` through the device bridge (the Downloads folder had to be granted in the earlier chat). Also update the Project copy `missing-seasons/Missing Seasons.html` and this handoff.
