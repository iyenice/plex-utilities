# Movie Picks

One HTML file. Open it in a browser, sign in with Plex, and it suggests well-reviewed films from 1980 on that you don't have yet, weighed by the directors and genres you collect.

- Reads every Movie library on every Plex server you can reach, and uses Plex's IMDb ID for each movie.
- From Wikidata (no account or key; only IMDb IDs are sent): the directors and genres of your films, every film since 1980 with a Metacritic score, Oscar Best Picture nominees and winners, and other films by directors you have at least two films of.
- **For you**: Metacritic score, plus how well the genres fit what you collect, plus your directors, plus Best Picture. **From your directors**, **Acclaimed** (highest Metacritic), **Best Picture** (newest first).
- Each film shows why it's there ("You have 4 David Fincher films", "Best Picture winner", "You collect thriller"), its Metacritic score, director, genres and running time.
- Filters: released from (1980, 1990, 2000, 2010, 2020), genre, minimum Metacritic (70+ and your directors' films, 70+, 80+, 90+), search by title, director or genre.
- **Copy name**, **Copy IMDb ID**, IMDb and Wikidata links on every film; **Copy list** and **Copy IMDb IDs** for what's shown.
- **Seen it** and **Not interested** take a film out of the picks; both have their own tab with **Undo**. Kept in this browser on this computer.
- Covers every film since 1980 scored 70 or more, every Best Picture nominee, and everything by your directors. The year is the film's first release, so re-released classics from before 1980 are left out, as are short films (under 40 minutes) and films not released yet.
- Sign-in uses the Plex PIN flow; "Keep me signed in on this computer" works as in the other tools. Read-only: nothing on your server changes.

Speed: about 15 to 20 seconds. The first run of the day can take up to half a minute while Wikidata prepares its list of scored films.

Version 1.0.0.
