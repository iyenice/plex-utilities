# Plex Utilities

Two free tools for running a Plex Media Server at home. No accounts besides your own Plex
one, no tracking, nothing sent to anyone but Plex and the public film databases named below.

## Plex Backup

Protects your server: settings, library database, posters and metadata. Weekly schedule,
one-click restore, and help with moving to a new PC. Windows, one portable exe.

![Plex Backup window](docs/plex-backup.png)

**Start in 30 seconds**

1. Download `PlexBackup-1.0.0.zip` from the [Releases page](https://github.com/iyenice/plex-utilities/releases) and unzip it into a folder of its own.
   The file must be dated 22 December 2026 or later: the first one had serious bugs ([AUDIT.md](AUDIT.md)).
2. Double-click `PlexBackup.exe`. Windows may warn because the exe is not signed: More info > Run anyway.
3. Press **Change** and pick a folder on another drive, then **Back up now**. Look for "Completed and verified".
4. Settings > **Schedule weekly backup**.

Full guide, limits and test status: [plex-backup/README.md](plex-backup/README.md).

## Plex Tools

Shows what you have, what's missing and what to watch next. One page in your browser,
one sign-in, read-only: it changes nothing on your server.

![Plex Tools, File Paths tab with example films](docs/plex-tools.png)

- **File Paths**: every film, series and album with its full path, and anything you have twice.
- **Missing Movies**: gaps in the film series you collect (uses Wikidata).
- **Missing Seasons**: gaps in your TV shows (uses Plex and TVmaze).
- **Movie Picks**: well-reviewed films you don't have (uses Wikidata).

**Start in 30 seconds**

1. Download `Plex.Tools.html` from the [Releases page](https://github.com/iyenice/plex-utilities/releases/tag/plex-tools-v1.0.0).
2. Open it from your disk with Chrome or Edge.
3. Press **Sign in with Plex**.

Each tab also exists as a page of its own, in [movie-paths](movie-paths/),
[missing-movies](missing-movies/), [missing-seasons](missing-seasons/) and
[movie-picks](movie-picks/). They do the same thing.

## Building Plex Backup

Go 1.24 or newer, standard library only:

```
cd plex-backup
go test ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o PlexBackup.exe .
```

See [plex-backup/README.md](plex-backup/README.md) for features, usage and release notes.

## Tests

```
cd plex-backup && go test ./...
node --test test/*.mjs */test/*.mjs     # browser tools, Node 20 or newer, no packages
python3 test/browser.py                 # the same tools in a real Chrome (pip install playwright)
```

## Notes

- Built exes are not committed to the code; they are attached to releases.
- Plex Backup and Missing Seasons have a `HANDOFF.md` with design decisions and test notes. `AUDIT.md` lists every known defect, fix and open risk.
- Nothing here contains account tokens or server addresses. Keep your own Plex Backup
  folders private: their `.reg` files hold your Plex account token.

## License

No license has been chosen yet, so all rights are reserved by the author.
