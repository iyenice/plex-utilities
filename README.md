# Plex Utilities

Small tools for running a Plex Media Server at home. Each tool lives in its own folder
and stands on its own.

| Tool | What it does | Form | Status |
|---|---|---|---|
| [Plex Backup](plex-backup/) | Backs up and restores a Plex Media Server on Windows: settings, library database (versioned), posters and metadata. Weekly schedule, drive-letter check for moving to a new PC. | Portable Windows exe (Go) | 1.0.0 |
| [Missing Seasons](missing-seasons/) | Signs in with Plex and lists which seasons and episodes are missing from your TV shows, with an ignore list and ended/airing labels. | Single HTML file, opened from disk | 1.0.0 |
| [Movie Paths](movie-paths/) | Signs in with Plex and lists every movie, series and music album with the full path of each file, flags anything you have more than once (e.g. 1080p on one disk, 4K on another), and groups files by disk. | Single HTML file, opened from disk | 1.0.0 |
| [Missing Movies](missing-movies/) | Signs in with Plex and, for every film series you own part of (Alien, RoboCop, Bourne…), lists the films you don't have yet, using Wikidata. | Single HTML file, opened from disk | 1.0.0 |
| [Movie Picks](movie-picks/) | Signs in with Plex and suggests well-reviewed films from 1980 on that you don't have, weighed by the directors and genres you collect, using Wikidata (Metacritic scores, Best Picture). | Single HTML file, opened from disk | 1.0.0 |
| [Plex Tools](plex-tools/) | Movie Paths, Missing Movies, Missing Seasons and Movie Picks in one page with one sign-in. | Single HTML file, opened from disk | 1.0.0 |

## Downloads

Ready-to-use files are on the [Releases page](https://github.com/iyenice/plex-utilities/releases):
`PlexBackup-1.0.0.zip` (Plex Backup), `Plex.Tools.html` (Plex Tools, all browser tools in one)
and `Missing.Seasons.html` (Missing Seasons on its own).

## Building Plex Backup

Go 1.24 or newer, standard library only:

```
cd plex-backup
go test ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o PlexBackup.exe .
```

See [plex-backup/README.md](plex-backup/README.md) for features, usage and release notes.

## Using Missing Seasons

Download `missing-seasons/Missing Seasons.html` and open it in a browser straight from
disk. It does not work when hosted on a website (see its handoff notes).

Tests of all browser tools (Node 20 or newer, no packages): `node --test test/*.mjs */test/*.mjs`

## Using Movie Paths

Download `movie-paths/Movie Paths.html` and open it in a browser straight from disk. Read-only.

## Using Missing Movies

Download `missing-movies/Missing Movies.html` and open it in a browser straight from disk. Read-only.

## Using Movie Picks

Download `movie-picks/Movie Picks.html` and open it in a browser straight from disk. Read-only.

## Notes

- Built exes are not committed to the code; they are attached to releases.
- Plex Backup and Missing Seasons have a `HANDOFF.md` with design decisions and test notes. `AUDIT.md` lists every known defect, fix and open risk.
- Nothing here contains account tokens or server addresses. Keep your own Plex Backup
  folders private: their `.reg` files hold your Plex account token.

## License

No license has been chosen yet, so all rights are reserved by the author.
