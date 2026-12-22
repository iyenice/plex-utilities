"""Uses the browser tools in a real Chrome, against pretend Plex, Wikidata and TVmaze sites.
No account, network or Plex server needed.   pip install playwright, then:  python3 test/browser.py
CHROME = path of Chrome; SHOTS = folder for screenshots (optional)."""
import collections, json, os, re, sys
from pathlib import Path
from urllib.parse import urlparse, parse_qs
from playwright.sync_api import sync_playwright

ROOT = Path(os.environ.get('ROOT') or Path(__file__).resolve().parent.parent)
SHOTS = os.environ.get('SHOTS')
TOOLS = {'File Paths': 'movie-paths/Movie Paths.html', 'Missing Movies': 'missing-movies/Missing Movies.html',
         'Missing Seasons': 'missing-seasons/Missing Seasons.html', 'Movie Picks': 'movie-picks/Movie Picks.html'}
ALL = 'plex-tools/Plex Tools.html'
EVIL = '"><img src=x onerror="top.__x=1"><script>top.__x=1</script>\'`${1}'
GB = 2 ** 30


class World:
    """What the pretend sites answer."""
    def __init__(self, evil='', refuse=False):
        self.evil, self.refuse, self.log, self.unknown = evil, refuse, [], []

        def movie(title, year, imdb, *files):
            return {'title': evil + title, 'year': year, 'guid': 'plex://movie/' + imdb, 'Guid': [{'id': 'imdb://' + imdb}], 'addedAt': 1,
                    'Media': [{'videoResolution': r, 'width': w, 'height': w * 9 // 16, 'videoCodec': evil or 'h264', 'duration': 7_000_000,
                               'Part': [{'file': path + evil, 'size': size}]} for r, w, path, size in files]}
        self.movies = [
            movie('Alien', 1979, 'tt0078748', ('1080', 1920, 'D:\\Movies\\Alien.mkv', 9 * GB)),
            movie('Terminator 2', 1991, 'tt0103064', ('4k', 3840, 'E:\\4K\\T2.mkv', 70 * GB), ('1080', 1920, 'D:\\Movies\\T2.mkv', 14 * GB))]
        self.movies += [movie(f'Film {i:04}', 2000, f'tt9{i:07}', ('720', 1280, f'D:\\Movies\\Film {i:04}.mkv', GB + i)) for i in range(1200)]
        self.episodes = [{'ratingKey': f'e{s}{e}', 'grandparentRatingKey': '50', 'grandparentTitle': evil + 'Show', 'grandparentGuid': 'plex://show/abc',
                          'parentIndex': s, 'index': e, 'title': evil + f'Ep {e}', 'year': 2010, 'addedAt': 1,
                          'Media': [{'videoResolution': '1080', 'width': 1920, 'height': 1080, 'duration': 2_700_000,
                                     'Part': [{'file': f'D:\\TV\\Show\\S0{s}E0{e}.mkv', 'size': GB + e}]}]} for s, e in [(1, 1), (1, 3)]]

    def plex(self, path, q):
        def page(items):
            start, size = int(q.get('X-Plex-Container-Start', 0)), int(q.get('X-Plex-Container-Size', 10 ** 6))
            return {'MediaContainer': {'totalSize': len(items), 'Metadata': items[start:start + size]}}
        if path == '/identity':
            return {'MediaContainer': {'machineIdentifier': 'srv'}}
        if path == '/library/sections':
            return {'MediaContainer': {'Directory': [{'key': '1', 'type': 'movie', 'title': self.evil + 'Movies'}, {'key': '2', 'type': 'show', 'title': 'TV'}]}}
        if path == '/library/sections/1/all':
            return page(self.movies)
        if path == '/library/sections/2/all':
            return page({'2': [{'ratingKey': '50', 'title': self.evil + 'Show', 'year': 2010, 'guid': 'plex://show/abc'}],
                         '3': [{'ratingKey': '51', 'parentRatingKey': '50', 'index': 1}], '4': self.episodes}[q['type']])
        if path.endswith('/children'):
            return page([{'ratingKey': f's{n}', 'index': n, 'leafCount': 3, 'originallyAvailableAt': f'201{n}-01-01'} for n in (1, 2)])
        if path.endswith('/grandchildren'):
            return page([{'ratingKey': f'x{s}{e}', 'parentIndex': s, 'index': e, 'title': self.evil + 'x', 'originallyAvailableAt': f'201{s}-01-0{e}'} for s in (1, 2) for e in (1, 2, 3)])

    def wikidata(self, query):
        v = lambda **k: {n: {'value': x} for n, x in k.items()}
        films = [('Q2', 'Alien', 'tt0078748', '1979'), ('Q3', 'Aliens', 'tt0090605', '1986'), ('Q4', 'Alien 3', 'tt0103644', '1992')]
        if 'wdt:P179 ?series' in query and 'P345 ?src' in query:
            rows = [v(series='x/Q1')]
        elif query.startswith('SELECT ?series ?film WHERE'):
            rows = [v(series='x/Q1', film='x/' + f[0]) for f in films]
        elif '?sl' in query:
            rows = [v(series='x/Q1', sl=self.evil + 'Alien series', film='x/' + i, fl=self.evil + t, im=im, type='x/Q11424', d=y + '-06-01T00:00:00Z') for i, t, im, y in films]
        elif 'P444' in query:
            rows = [v(f='x/Q' + str(i), im=f'tt5{i}', score='90/100', d='2001-01-01T00:00:00Z') for i in (7, 8)]
        elif '?fl ?fm ?dir' in query:
            rows = [v(f='x/Q' + str(i), fl=self.evil + f'Pick {i}') for i in (7, 8) if f'wd:Q{i}' in query]
        else:
            rows = []
        return {'results': {'bindings': rows}}

    def answer(self, route):
        r, u = route.request, urlparse(route.request.url)
        q = {k: x[0] for k, x in parse_qs(u.query).items()}
        body, status = None, 200
        if u.netloc == 'plex.tv' and u.path == '/api/v2/pins':
            body = {'id': 1, 'code': 'ABCD'}
        elif u.netloc == 'plex.tv' and u.path == '/api/v2/pins/1':
            body = {'authToken': 'account'}
        elif u.netloc == 'app.plex.tv':
            return route.fulfill(status=200, content_type='text/html', body='sign in')
        elif u.netloc == 'query.wikidata.org':
            body = self.wikidata(parse_qs(r.post_data or '')['query'][0])
        elif u.netloc == 'api.tvmaze.com':
            body, status = {}, 404
        elif self.refuse or 'X-Plex-Token' not in q:
            body, status = {}, 401
        elif u.path == '/api/v2/user':
            body = {'title': self.evil + 'demo'}
        elif u.path == '/api/v2/resources':
            body = [{'name': self.evil + 'Home', 'provides': 'server', 'clientIdentifier': 'srv', 'owned': True, 'accessToken': 'server',
                     'connections': [{'uri': 'https://home.plex.direct:32400', 'local': False}]}]
        else:
            body = self.plex(u.path, q)
        if u.netloc == 'home.plex.direct:32400':
            self.log.append(u.path + ':' + q.get('type', '') + '@' + q.get('X-Plex-Container-Start', '0'))
        if body is None:
            self.unknown.append(r.url)
            body, status = {}, 404
        route.fulfill(status=status, headers={'Access-Control-Allow-Origin': '*', 'Content-Type': 'application/json'}, body=json.dumps(body))


failed = 0
def check(name, ok, detail=''):
    global failed
    failed += not ok
    print('PASS ' if ok else 'FAIL ', name, '' if ok else str(detail)[:600])


errors = []
def opened(browser, world, file, **size):
    c = browser.new_context(viewport={'width': size.get('width', 1100), 'height': 900}, permissions=['clipboard-read', 'clipboard-write'], locale='en-GB', timezone_id='UTC')
    c.route(re.compile('^https?://'), world.answer)
    pg = c.new_page()
    pg.on('pageerror', lambda e: errors.append(f'{file}: {e}'))
    pg.goto((ROOT / file).as_uri())
    with c.expect_page() as pop:
        pg.click('#login')
    pop.value.close()
    pg.bring_to_front()
    return c, pg


def results(view):
    view.locator('#vResults').wait_for(state='visible', timeout=60000)
    return re.sub(r'(Read|Checked) .*\d\d:\d\d', '', view.locator('#vResults').inner_text())


def tab(pg, name):
    pg.locator('#nav button', has_text=name).first.click()
    return pg.frame_locator(f'iframe[title="{name}"]')


def shot(pg, name, view=None):
    if SHOTS:
        pg.wait_for_timeout(150)
        pg.screenshot(path=f'{SHOTS}/{name}.png', full_page=True, mask=[(view or pg).locator('#when')])


with sync_playwright() as p:
    b = p.chromium.launch(executable_path=os.environ.get('CHROME') or None, channel=None if os.environ.get('CHROME') else 'chrome', args=['--no-sandbox'])
    alone, want = {}, {'File Paths': 'Alien.mkv', 'Missing Movies': 'Alien 3', 'Missing Seasons': 'Show', 'Movie Picks': 'Pick 7'}
    for name, file in TOOLS.items():
        w = World()
        c, pg = opened(b, w, file)
        alone[name] = results(pg)
        check(f'{name}: signs in and shows results', want[name] in alone[name], alone[name])
        for i in range(pg.locator('#seg button').count()):
            pg.locator('#seg button').nth(i).click()
            shot(pg, f'{name}-{i}')
        pg.locator('#seg button').first.click()
        if name == 'File Paths':
            pg.locator('#seg button', has_text='More than one').click()
            check('File Paths: only the film with two copies is listed', 'T2.mkv' in results(pg) and 'Alien.mkv' not in results(pg))
        c.close()

        c, pg = opened(b, World(), file, width=380)
        results(pg)
        over = pg.evaluate('document.documentElement.scrollWidth - innerWidth')
        check(f'{name}: fits a phone', over <= 0, f'{over}px too wide')
        shot(pg, f'{name}-phone')
        c.close()

        c, pg = opened(b, World(refuse=True), file)
        pg.locator('#loginErr').wait_for(state='visible', timeout=30000)   # not #vSignedOut: on a slow computer that is still the first screen
        check(f'{name}: a refused sign-in is explained', 'sign in again' in pg.locator('body').inner_text().lower())
        c.close()

    w = World()
    c, pg = opened(b, w, ALL)
    for name in TOOLS:
        f = tab(pg, name)
        got = results(f)
        check(f'Plex Tools: {name} shows the same as the page of its own', got == alone[name], got[:300])
        shot(pg, f'all-{name}', f)
    twice = {k: n for k, n in collections.Counter(w.log).items() if n > 1}
    check('Plex Tools: the server is read once for all tools', not twice, twice)
    f = tab(pg, 'File Paths')
    f.locator('.copy1').first.click()
    pg.wait_for_timeout(200)
    check('Plex Tools: Copy path works inside the tabs', ':\\' in pg.evaluate('navigator.clipboard.readText()'))
    w.log.clear()
    pg.click('#rescan')
    f.locator('#vScan').wait_for(state='visible')
    results(f)
    check('Plex Tools: Rescan reads again', '/library/sections/1/all:1@0' in w.log, w.log)
    pg.reload()
    check('Plex Tools: still signed in after a reload', 'Alien.mkv' in results(tab(pg, 'File Paths')))
    pg.click('#logout')
    kept = pg.evaluate('JSON.stringify({...localStorage, ...sessionStorage})')
    check('Plex Tools: Sign out forgets the sign-in', pg.locator('#login').is_visible() and '"account"' not in kept, kept)
    c.close()

    c, pg = opened(b, World(evil=EVIL), ALL)
    for name in TOOLS:
        f = tab(pg, name)
        text = results(f)
        for i in range(f.locator('#seg button').count()):
            f.locator('#seg button').nth(i).click()
        check(f'{name}: code hidden in names is shown as text, not run',
              'onerror' in text and not pg.evaluate('window.__x || 0') and f.locator('img').count() == 0)
    c.close()
    check('no script errors', not errors, errors)
    b.close()
print(f'{failed} failed')
sys.exit(bool(failed))
