# crates

A terminal music library manager for macOS. Downloads land in one or more inbox folders. You check their tags, play them, and promote the keepers into one flat master folder. Every master track is kept in the Apple Music library, where you edit playlists from the terminal.

The design is in [DESIGN.md](DESIGN.md), and the API the UI is written against is in [docs/api.md](docs/api.md).

## Requirements

- **macOS.** The Music integration runs through `osascript`. Deleting to the Trash uses `/usr/bin/trash` (macOS 15 and later) and falls back to Finder on older systems.
- **Go 1.24** to build.
- **mpv** for playback (required): `brew install mpv`.
- **kid3-cli** for the tag editor (optional): `brew install kid3`. Without it, everything except tag editing works. The track list reads tags natively either way.

Build and check the setup:

```sh
go build -o crates .
./crates -check
```

`-check` reads the config, looks for mpv and kid3-cli, and reports how deleting to the Trash will work, then exits. Without it, crates starts the app. `-headless` runs it without the UI and logs every event to stderr.

## Using it

The Library view is a table of the master tracks: title, artist, genre, key, BPM, length and comments. It starts sorted by artist; `s` cycles the sort in column order (title, artist, genre, key, BPM, length, then around again), and a `▲` marks the sorted column. Keys are shown in Camelot notation (`8A`, read from Camelot, Open Key or musical notation tags; anything else is shown as tagged) and sort around the Camelot wheel, `1A 1B 2A …`, with unreadable keys last. The selected track plays: move with `↑`/`↓` (or `j`/`k`, `pgup`/`pgdown`, `gg`/`G`), and the row under the cursor starts once you stop on it. The view keeps 5 rows of context above and below the cursor (vim's `scrolloff`) and `zz` scrolls the cursor row to the middle of the screen. Key and BPM cells get a background color by value: keys by their place on the Camelot wheel (a key and its relative major/minor share a color), BPM around the color wheel once every 90 BPM. `space` pauses, `9` and `0` turn the volume down and up (as in mpv; the status line shows it when it is below 100%), `q` quits.

`/` searches the table like vim, without filtering it. Type a pattern and the cursor jumps to the first matching row as you type; `enter` keeps it there and plays it, `esc` goes back to where you started. A match far off screen is scrolled to the middle; a near one just into view, past the scrolloff margin. `n` and `N` move to the next and previous match, wrapping around the ends. The pattern matches anywhere in the title (or file name), artist, genre, key (as shown, in Camelot) or comments, and ignores case unless it has an uppercase letter.

`t`, `a`, `ge`, `e` and `c` edit the selected track's title, artist, genre, key and comments in the status line, the same way. The prompt opens with the current value (a multi-line comment shown on one line); `enter` writes it to the file and `esc` drops it. The line takes the readline keys (`ctrl+a`/`ctrl+e`, `ctrl+b`/`ctrl+f`, `ctrl+d`, `ctrl+w`, `ctrl+k`, `ctrl+u`, `alt+b`/`alt+f`/`alt+d`), and writing an empty value removes the tag. `enter` on an unchanged value writes nothing, so a multi-line comment stays as it was. Because `g` starts `ge`, the top of the table is `gg` (or `home`), as in vim.

`p` opens the playlists of the selected track: Music's editable playlists, each with a checkbox. The cursor starts on the one the track most likely belongs in, guessed from the genre, comment tags, artist, year and BPM of the tracks already in each playlist, or on the first one when there is nothing to go on. Move with `↑`/`↓` (or `j`/`k`, `g`/`G`, and `ctrl+u`/`ctrl+d` for half a page), and `space` or `enter` adds the track to the playlist under the cursor, or removes it. `esc`, `p` or `q` closes the dialog. Smart playlists and folders are not listed, and a track that is not in Music yet has no playlists to edit.

`o` (orphans) limits the Library to the tracks in none of those playlists; `o` again shows them all. If the selected track is filtered out, the cursor goes to the closest one left. A track leaves the filtered list as soon as you add it to a playlist. Smart playlists do not count. The playlists of the last session are used until Music is read, just after launch, or while Music is closed. On the very first launch there are none, so the title shows "loading playlists" and the list stays whole.

`x` deletes the selected track after asking: `y` (or `enter`) confirms, `n` or `esc` cancels. `X` deletes it without asking. Deleting removes the track from Music, then moves the file to the Trash or removes it for good, per `delete_mode`. The cursor moves on to the next row.

## Apple Music settings

The master folder must live in the Music library as plain file references, never as copies. Before the first run:

1. In **Music > Settings > Files**, turn **off** "Copy files to Media folder when adding to library".
2. Keep `master_dir` **outside** Music's Media folder (by default under `~/Music/Music`).

If the copy setting is on, Music adds its own copy, and the app notices on the first add. It reports `ErrCopySettingOn`, stops adding to Music until restart, and leaves the copy for you to remove from Music and from disk.

On the first run against a master folder that is not in Music yet, the app asks before adding more than 100 tracks at once, so a path-matching problem can never cause a mass import. Confirm it once.

iCloud Music Library (Sync Library) is assumed off.

## Automation permission

macOS asks once whether your terminal app (Terminal, iTerm, Ghostty, …) may control **Music**, and on systems without `/usr/bin/trash` also **Finder**. Allow it. If you denied it, every Music call fails with error -1743, and the app reports `ErrAutomationDenied`. Turn it back on in **System Settings > Privacy & Security > Automation**, under your terminal app.

The permission belongs to the terminal app, not to the crates binary, so a new terminal app asks again.

## Config

The config file is `$CRATES_CONFIG` if set, else `$XDG_CONFIG_HOME/crates/config.toml`, else `~/.config/crates/config.toml`.

A `TAGS.md` beside the config file is your tag vocabulary: while you edit a comment (`c`), it shows above the status line, rendered as markdown. It is read each time the prompt opens, so edits show without a restart. Without the file, crates shows the default vocabulary from the repo's `TAGS.md`, built into the binary.

```toml
inbox_dirs    = ["~/Downloads/music", "~/Soulseek/complete"]
master_dir    = "~/Music/Master"
required_tags = ["title", "artist"]
delete_mode   = "trash"

[music]
enabled    = true
autolaunch = false
```

| Key | Default | Meaning |
| --- | --- | --- |
| `master_dir` | (required) | The flat master folder. Files sit directly in it, and subfolders are ignored. It must exist. |
| `inbox_dirs` | `[]` | Folders scanned recursively for new downloads. They need not exist yet. They may not overlap each other or the master. |
| `required_tags` | `["title", "artist"]` | Tags a track needs before promote. Names: `title`, `artist`, `album`, `album_artist`, `track`, `year`, `genre`, `comment`, `bpm`, `key`. |
| `delete_mode` | `"trash"` | `"trash"` moves deleted files to the Trash; `"remove"` deletes them for good. |
| `music.enabled` | `true` | Keep master in sync with Apple Music and offer playlist editing. Off, crates never talks to Music. |
| `music.autolaunch` | `false` | Start Music when a call finds it not running. Off, crates waits and offers to launch it. |

`~` expands to your home directory. Unknown keys are errors.

## Good to know

- **No Put Back.** Files trashed by `/usr/bin/trash` (macOS 15 and later) land in the Trash without Put Back. To restore one, drag it out by hand.
- **Promote never overwrites.** When a name is already taken in master, you choose skip or overwrite. Overwrite keeps the master track's Music entry and playlists.
- **Deleting a master track** removes its Music entry first. If the file then cannot be deleted, the reconciler adds it back to Music, but its playlist memberships are gone, and the error says so.
- **Partial downloads** (`.part`, `.crdownload`, or a file still growing) stay hidden until their size holds across two inbox sweeps, about 3 to 6 seconds.
- **Empty files in master.** An interrupted move can leave a zero-byte file under the real name. crates does not index it and reports it once. Delete it by hand if it is not yours.
- **State.** The library cache and mpv's pidfile live in `~/Library/Caches/crates/`. The cache can be deleted at any time; the next start rescans.

## Tests

```sh
go test -race ./...
```

Integration tests run by hand and are described at the top of each file:

- `go test -tags cratesint -run Integration -v .` runs the app with real mpv and kid3-cli. The Music parts need `CRATES_MUSIC_MASTER` and `CRATES_MUSIC_PLAYLIST`, and some need `CRATES_INT_EXPECT`.
- `go test -tags musicint -run Integration -v ./music/` runs the Music client alone.
- `CRATES_INT_FINDER=1 go test -tags cratesint -run Integration -v ./fsops/` runs the Finder trash fallback.
