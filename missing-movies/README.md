# Missing Movies

One HTML file. Open it in a browser, sign in with Plex, and for every film series you own part of (Alien, RoboCop, Bourne…) it lists the films you don't have yet. It's like Missing Seasons, but for movies.

- Reads every Movie library on every Plex server you can reach. Plex's IMDb ID for each movie is used to match; movies without one are matched by title and year.
- Series come from Wikidata ("part of the series"). No account or key needed, and only IMDb IDs are sent there.
- **Missing films**: series with gaps, most missing first. **Complete**: series you have every released film of. **All series**.
- Each film shows ✓ (in which library) or ✗ missing, with its year and links to IMDb and Wikidata. Films with no release date yet are hidden unless "Show films not released yet" is ticked, and never counted as missing.
- **Hide short films** (on by default): Wikidata's short films and animated shorts, plus anything under 40 minutes. **Hide TV films** (off by default). **Hide studio lists** (on by default): catalogues Wikidata files as a series, like "list of Pixar films" or "DreamWorks Animation feature films".
- **Ignore** on any missing film, or **Ignore series** on a whole series. Ignored items stop counting and move to the **Ignored** tab, where **Restore** brings them back. These choices are kept in this browser on this computer.
- Only Wikidata items with an IMDb ID or a film type count (no games, books or TV series). Movies are matched by IMDb ID (Wikidata sometimes lists several for one film; any of them counts). Title and year are used only when Plex or Wikidata has no IMDb ID. Owned films show the year from Plex.
- Every film has **Copy name** (title and year, e.g. "Prometheus (2012)") and **Copy IMDb ID** (just the code, e.g. tt1446714). **Copy IMDb IDs** copies the codes of all missing films shown, one per line.
- "Copy missing list" copies title (year), series and IMDb link, tab-separated, so it pastes into Excel.
- Series of more than 40 films (cartoon shorts, TV-film anthologies) are skipped. A film that isn't linked to its series on Wikidata won't show up; anyone can fix that on wikidata.org.
- Sign-in uses the Plex PIN flow; "Keep me signed in on this computer" works as in Movie Paths. Read-only: nothing on your server changes.

Speed: a 3,000-movie library takes about 10 seconds.

Version 1.0.0.
