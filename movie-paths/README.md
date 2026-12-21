# Movie Paths

One HTML file. Open it in a browser, sign in with Plex, and it lists every movie and every series with the full path of each file. The top bar has **one tab per Plex library** (for example Anime Movies, Anime Series, Movies, TV Shows, Music Shows, Music), in your server's order. A title in a library tab still shows every copy it has, including copies in other libraries, so a movie in both "Movies" and "4K Movies" is shown as one movie with both files. Every Movie, TV and Music library on every server you can reach is read (anime, documentaries, home videos and so on are Movie or TV libraries in Plex). Photo libraries and playlists are not read. Under the date of the last scan, "Read N libraries" opens a list of every library with the number of items read and the number Plex says it holds, so you can check nothing was missed; paging continues to the end even if Plex sends no total.

## Movies

- Every copy of a movie is shown with its resolution (4K, 1080p, 720p, SD), size, codecs, container, frame size, length and bitrate.
- Movies you have more than once (for example Terminator 2 in 1080p on `D:\` and in 4K on `E:\`) get a "2 copies" badge and their own tab. The same film in two libraries or on two servers counts as one movie.
- **By disk** view groups every file under its drive or share (`D:\`, `E:\`, `\\NAS\share`) with file count and total size.
## Series

- Every series shows its folders (for example `D:\TV\Breaking Bad` for seasons 1–2 and `E:\UHD TV\Breaking Bad` for a 4K season 1), each with resolution, episode-file count, seasons and size.
- "All N episode files" opens the full path of every episode (S01E01 · title), with the same file details as movies.
- **More than one copy** lists only the episodes you have twice or more, with every path. The same episode in two libraries or two folders counts once.
- **By disk** shows which series folders live on each disk.

## Music

- Every album shows its folders, with format (FLAC, MP3 320k...), track-file count and size; "All N track files" lists every track with its full path.
- The same track twice (for example a FLAC and an MP3 copy) shows under More than one copy, Different quality and, if on two drives, On different disks.

## All sections

One row of choices, pick one (each shows a count and a one-line explanation):

- **All**: everything.
- **More than one copy**: any title you have twice or more.
- **Identical**: the same file twice: exactly the same size in bytes and the same length. Files tagged with the same letter (identical A, identical B) match each other. Plex gives no file hash, so this is a very strong match but not a byte-by-byte comparison.
- **Different quality**: the same title in different resolutions, e.g. 1080p and 4K.
- **On different disks**: the copies are spread over more than one disk.
- **Mixed-up titles**: Plex has put different videos under one title (for example a concert's Set 1 and Set 2). Files only count as copies when their lengths match (within 5 minutes or 7%) and their names don't name a different set, part, volume, night or show; the others are tagged "separate video". A longer or shorter cut whose name says so (extended, director's cut, unrated...) is tagged "different cut" instead: not a copy, and not mixed up. Fix these in Plex with the title's ··· menu › Split.
- **With extras**: titles that have bonus material Plex keeps with them (see Extras below).
- **By disk**: every file grouped under its disk, with totals.

For series and music these are checked per episode or track, and only the matching episodes are listed.

**Extras.** When a making-of, trailer, featurette, deleted scene, interview, sample and so on sits next to a movie, Plex often files it as a second version of that movie. Movie Paths marks such files "Extra" (by file name, or when the file is less than 60% as long as the main file) and lists them last. They are not counted as copies, so they never show up under More than one copy, Identical, Different quality or On different disks. A name word that is also in the movie's title (e.g. "The Interview") does not count.

- Filter by disk, sort by title, year, size, best quality, disk or recently added, and search title or path.
- "Copy path" button on every file, or "Copy list" for the whole shown list (title, episode, resolution, size, path; tab-separated, pastes into Excel).

Sign-in uses the Plex PIN flow on plex.tv; the page never sees your password and only talks to plex.tv and your own Plex servers. "Keep me signed in on this computer" (ticked by default) keeps the sign-in in the browser's local storage, so it is not asked again after closing the browser; Sign out removes it. Untick it to keep the sign-in only for the current tab. Note: browsers share one local storage between all pages opened from disk, so other local HTML files opened in the same browser could read the saved Plex sign-in. Read-only: it changes nothing on your server.

Version 1.0.0.
