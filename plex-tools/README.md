# Plex Tools

All the browser tools in one page, with one Plex sign-in: **File Paths** (Movie Paths), **Missing Movies**, **Missing Seasons** and **Movie Picks**, plus a **Backup** tab that links to the Plex Backup download. Plex Backup reads Plex's files and registry directly, so it stays a separate Windows program.

Download `Plex Tools.html` and open it in a browser straight from disk. Read-only: nothing on your server changes.

- Your libraries are read from Plex once and shared by all the tools, even if you open another tab while the first is still reading. Movies are read when a tool first needs them; TV when File Paths or Missing Seasons does.
- **Rescan** reads your libraries again and refreshes every tool: the open one now, the others when you open their tab.
- "Keep me signed in on this computer" keeps the Plex sign-in in the browser's local storage; Sign out removes it. Browsers share that storage between all pages opened from disk, so don't open HTML files from unknown sources in the same browser.
- Films, series and shows you ignored in the separate pages, in the same browser, stay ignored here.

## Changing it

Don't edit `Plex Tools.html`. It is built from `shell.html` and the four separate pages:

    node plex-tools/build.mjs

Run that after changing any of the tools. It stops with an error if a tool changed in a way it can't combine.

Version 1.0.0.
