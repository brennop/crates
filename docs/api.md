# UI API

The UI talks to `app` only through package `ui`: one function per `app` method that returns a `tea.Cmd`, a result message per command, and an event pump. Nothing here renders; the Bubble Tea model is yours.

Bubble Tea is `charm.land/bubbletea/v2` (pinned at v2.0.2, the last v2 release that builds with Go 1.24).

## Conventions

- **Calling.** `ui.Promote(ctx, a, ids)` returns a `tea.Cmd`. Bubble Tea runs it off the `Update` loop; it returns `ui.PromoteResult`. Return the command from `Update` and handle the result in a later `Update`.
- **Context.** Functions take a `ctx` wherever the `app` method does. Give them one context that you cancel when quitting, so calls into kid3-cli, mpv or Music stop instead of holding up `Close`.
- **Results.** Each result echoes the arguments you need to match it to the request (`ID`, `IDs`, `PlaylistID`, `Index`, `Gen`) and carries `Err` when the method can fail. Batch operations (`Promote`, `Delete`) return a summary, not an error.
- **Errors.** Typed errors live in `model` and are values: match them with `errors.As`. Sentinels in `app` (`ErrUnknownTrack`, `ErrUnknownPlaylist`, `ErrQueueIndex`) and `music` (`ErrDisabled`, `ErrClosed`) match with `errors.Is`. `context.Canceled` can come back from any command that takes a `ctx`.

  ```go
  var c model.ErrCollision
  if errors.As(err, &c) { /* c.Name, c.Existing */ }
  ```

- **Background failures.** Work with no caller (reconciler adds, Music refresh after a tag write, the master sweep after a missed collision, auto-advance) reports through `events.Error{Op, Err}` on the bus. A sweep reports a zero-byte `.mp3` in master once as `ErrEmptyMasterFile{Path}`: it is likely a placeholder left by an interrupted move, it is not indexed (so it never reaches Music), and it is never deleted. Promote onto its name is still a collision, with `Existing` 0.

## Events

```go
func (m model) Init() tea.Cmd { return ui.WaitForEvent(m.bus) }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case events.TracksChanged:
		// ...
		return m, ui.WaitForEvent(m.bus) // re-arm
	// ... one case per event type, each re-arming
	}
}
```

`ui.WaitForEvent(bus)` blocks on `bus.Next` and returns the event value itself as the message. Keep exactly one outstanding: return it again after every event you handle.

Delivery has two classes:

| Class | Events | Delivery |
| --- | --- | --- |
| State | `PlayerState`, `ScanProgress`, `MusicStatus` | latest wins; one slot per kind, overwritten while you are behind |
| Change | `LibraryLoaded`, `TracksChanged`, `TrackRemoved`, `PlaylistsChanged`, `DeadEntry`, `ImportPending`, `PlayerDown`, `TrackEnded`, `LoadFailed`, `Error` | queued in order, never dropped |

Change events come before state events when both are waiting.

| Event | Meaning |
| --- | --- |
| `LibraryLoaded{Count}` | the cache is in the index; the list can be shown |
| `TracksChanged{Tracks}` | new or updated tracks, batched during scans; re-run your query |
| `TrackRemoved{IDs}` | these tracks left the index |
| `ScanProgress{Scanned, Total, Done}` | a library scan's progress |
| `PlaylistsChanged{}` | playlists or memberships changed; re-read `Playlists` / `Memberships` |
| `MusicStatus{State}` | Music's availability changed |
| `ImportPending{Count}` | the reconciler waits for `ConfirmImport` or `CancelImport` |
| `DeadEntry{MusicID, Path}` | a Music entry in master points at a missing file |
| `PlayerState{TrackID, Path, Paused, Idle, Position, Duration, Volume}` | playback state, throttled |
| `TrackEnded{TrackID, Path}` | the track played to its end; the app already advanced |
| `LoadFailed{TrackID, Path, Reason}` | mpv could not play it; playback stopped (or reloaded, after a tag write) |
| `PlayerDown{Err}` | mpv went away and is being restarted |
| `Error{Op, Err}` | a background failure |

## Commands

### Library

| Command | Result | Errors | Events after |
| --- | --- | --- | --- |
| `Query(ctx, a, gen, filter, sort)` | `QueryResult{Gen, IDs, Err}` | unknown sort field; `context.Canceled` | — |
| `Tracks(a, ids)` | `TracksResult{Tracks}` | — (unknown IDs are left out) | — |
| `Refresh(ctx, a)` | `RefreshResult{Err}` | sweep errors; Music errors (below) | `TracksChanged`, `TrackRemoved`, `PlaylistsChanged`, `MusicStatus`, then reconciler events |
| `FocusGained(ctx, a)` | `FocusGainedResult{Err}` | as `Refresh` | as `Refresh` |

`Filter{Text, Role}` and `Sort{Field, Desc}` are `app.Filter` / `app.Sort`. `Text` is a case-insensitive substring of any summary field; `Role` (a `*model.Role`) limits to master or inbox. `Field` is a summary field name or `path`, `size`, `mtime`, `duration`, `role`; `""` sorts by ID.

`Query` returns IDs only. Ask for `Tracks` with just the IDs of the rows on screen. Debouncing typing and dropping stale results are yours: bump `gen` on every query and ignore a `QueryResult` whose `Gen` is not the latest.

### Files

| Command | Result | Errors | Events after |
| --- | --- | --- | --- |
| `Promote(ctx, a, ids)` | `PromoteResult{Summary}` | in `Summary.Failures`: `ErrMissingTags`, `ErrNotInbox` (a master track; `.ID`), `ErrUnknownTrack`, file errors | `TracksChanged` (moved tracks keep their ID); reconciler adds them to Music |
| `Overwrite(ctx, a, inboxID)` | `OverwriteResult{Inbox, Err}` | `ErrBackupKept` (done, old file kept), `ErrMissingTags`, `ErrNotInbox`, `ErrUnknownTrack`, file errors | `TracksChanged`, `TrackRemoved` (the inbox track); `Error` if Music's refresh fails |
| `Delete(ctx, a, ids)` | `DeleteResult{Summary}` | in `Summary.Failures`: `ErrPlaylistsLost`, Music errors, file errors, `ErrUnknownTrack` | `TrackRemoved`; `PlaylistsChanged` for tracks that were in Music |

`a.CheckPromote(id)` is a plain call, not a command: it returns the error `Promote` would give for that track right now (`ErrMissingTags`, `ErrNotInbox`, `ErrUnknownTrack`, or `ErrCollision` for a name taken in master) without changing anything. Use it to refuse early; `Promote` still checks again.

`PromoteSummary` holds `Promoted`, `Collisions` (`{Inbox, Existing, Name}`) and `Failures` (`{ID, Err}`). `DeleteSummary` holds `Deleted` and `Failures`. One track failing never stops the rest.

**FLAC.** Inboxes also index `.flac` (master holds only `.mp3`, since Apple Music cannot play FLAC). `Promote` and `Overwrite` convert a FLAC to a 320 kbps MP3 with ffmpeg first (tags and cover kept), under the same base name with `.mp3`, so collisions and `CheckPromote` go by the `.mp3` name. The track keeps its ID and takes the MP3's size, tags and duration; the FLAC is then deleted per `delete_mode`, and a failure to delete it is published as `Error` (the promote stands). A failed conversion (no ffmpeg, no kid3-cli, a bad file) is a failure for that track and changes nothing. A FLAC in an inbox has no duration until it plays.

### Tags

| Command | Result | Errors | Events after |
| --- | --- | --- | --- |
| `FullTags(ctx, a, id)` | `FullTagsResult{ID, Frames, Err}` | `ErrKid3Missing`, `ErrUnknownTrack`, kid3 errors | — |
| `WriteTags(ctx, a, ids, changes)` | `WriteTagsResult{IDs, Err}` | `ErrKid3Missing`, `ErrUnknownTrack`, kid3 errors (summaries are re-read even then) | `TracksChanged`; `Error` if Music's refresh fails |

Writing the playing track is safe: if mpv then fails to read it, the app reloads it at the same position instead of stopping.

### Playlists

| Command | Result | Errors | Events after |
| --- | --- | --- | --- |
| `PlaylistChoices(a, id)` | `PlaylistChoicesResult{ID, Choices, Err}` | `ErrUnknownTrack`; for an inbox track, what `CheckPromote` gives (`ErrMissingTags`, `ErrCollision`) | — |
| `SetPlaylists(ctx, a, id, want)` | `SetPlaylistsResult{ID, Promoted, Err}` | the promote's errors (`ErrCollision`, `ErrMissingTags`, file errors), `ErrUnknownPlaylist`, `ErrNotEditable`, `ErrPlaylistUnreadable`, `ErrUnknownTrack`, `ErrVerifyFailed`, `app.ErrAddsHeld`, Music errors | `TracksChanged` if promoted; `PlaylistsChanged` per write |
| `Playlists(a)` | `PlaylistsResult{Playlists}` | — | — |
| `Memberships(a, id)` | `MembershipsResult{ID, Playlists, Err}` | `ErrUnknownTrack` | — |
| `AddToPlaylist(ctx, a, ids, playlistID)` | `AddToPlaylistResult{IDs, PlaylistID, Err}` | `ErrUnknownPlaylist`, `ErrNotEditable`, `ErrPlaylistUnreadable`, `ErrNotInMusic`, `ErrUnknownTrack`, `ErrVerifyFailed`, Music errors | `PlaylistsChanged` |
| `RemoveFromPlaylist(ctx, a, ids, playlistID)` | `RemoveFromPlaylistResult{IDs, PlaylistID, Err}` | as `AddToPlaylist` | `PlaylistsChanged` |

**A playlist editor uses the first two calls.** `PlaylistChoices` reads the snapshot (before the first Music read of the session it waits for that read, and returns its error): `Choices.Playlists` are the editable playlists in Music's order, `Choices.Member` the IDs of those that hold the track now, and `Choices.Promotes` says saving promotes the track (an inbox track). `Choices.Suggested` is the ID of the likeliest playlist that does not hold the track yet, or empty when there is no guess: start the cursor there, and keep the order. An inbox track that cannot be promoted gets the error instead, so it is refused before anything is picked. Show the boxes, let the user toggle them, then send `SetPlaylists` with the checked IDs once, when the editor closes. It makes the track a member of exactly `want` among the editable playlists: an inbox track with a non-empty `want` is promoted first (a failed promote changes nothing), the track is added to Music if it has no entry, then one add or remove is made per difference, stopping at the first error. `Promoted` is true once the promote is done, even when a later step fails; the reconciler still adds the promoted track to Music then. Keep the cursor's row as for `Promote` when `Choices.Promotes`. The editor needs no role, Music ID or `Editable` checks of its own, and `PlaylistsChanged` need not touch it. A playlist whose tracks the snapshot could not read is still listed, with the error in `Playlist.Err` and no members: show the error on its row and give it no box. Writes to it return `ErrPlaylistUnreadable` until a later snapshot reads it, so one broken playlist does not hide the others.

`a.PlaylistsLoaded()` is a plain call: false until a snapshot of Music is known, from this session or the cached last one, when every track looks like it is in no playlist. Its error is why the last try failed, or nil while the first is still running. `PlaylistsChanged` follows a successful read.

`Memberships`, `AddToPlaylist` and `RemoveFromPlaylist` act on one playlist at a time. `AddToPlaylist` adds a master track that is not in Music to Music first; `ErrNotInMusic` is left for inbox tracks (promote them instead) and for removes. `Memberships` finds a master track's entry by path when its Music ID is not attached yet.

Both read the last snapshot; nothing is shown until the first `Refresh` / `FocusGained`. Tracks already in the playlist are skipped on add. After a failed write the app re-reads the snapshot, so `PlaylistsChanged` follows the error too.

### Playback

| Command | Result | Errors | Events after |
| --- | --- | --- | --- |
| `Play(ctx, a, id)` | `PlayResult{ID, Err}` | `ErrUnknownTrack`, player errors | `PlayerState` |
| `Enqueue(a, ids...)` | `EnqueueResult{IDs}` | — | — |
| `Next(ctx, a)` | `NextResult{Err}` | player errors | `PlayerState` |
| `Previous(ctx, a)` | `PreviousResult{Err}` | player errors | `PlayerState` |
| `RemoveFromQueue(ctx, a, i)` | `RemoveFromQueueResult{Index, Err}` | `ErrQueueIndex`, player errors | `PlayerState` if it stopped |
| `ClearQueue(ctx, a)` | `ClearQueueResult{Err}` | player errors | `PlayerState` |
| `Queue(a)` | `QueueResult{Queue}` | — | — |
| `TogglePause(ctx, a)` | `TogglePauseResult{Err}` | player errors | `PlayerState` |
| `Seek(ctx, a, d, relative)` | `SeekResult{Err}` | player errors | `PlayerState` |
| `SetVolume(ctx, a, v)` | `SetVolumeResult{Err}` | player errors | `PlayerState` |
| `AddVolume(ctx, a, delta)` | `AddVolumeResult{Err}` | player errors | `PlayerState` |

`QueueState` is `{IDs, Pos, Playing}`; `Pos` is -1 and `Playing` 0 when nothing is current. The queue changes only through these commands and through the app itself (auto-advance on `TrackEnded`, deletes and overwrites dropping entries), so re-read `Queue` after those events. A track that fails to load is reported (`LoadFailed`, then `Error`) and playback stops.

### Music

| Command | Result | Errors | Events after |
| --- | --- | --- | --- |
| `MusicStatus(a)` | `MusicStatusResult{State}` | — | — |
| `LaunchMusic(ctx, a)` | `LaunchMusicResult{Err}` | `music.ErrDisabled`, `ErrAutomationDenied`, `ErrMusicUnavailable` | `MusicStatus`, `PlaylistsChanged`, reconciler events |
| `PendingImport(a)` | `PendingImportResult{Count}` | — | — |
| `ConfirmImport(a)` | `ConfirmImportResult{}` | — | `TracksChanged` as tracks gain Music IDs; `Error` per failed add |
| `CancelImport(a)` | `CancelImportResult{}` | — | — |
| `DeadEntries(a)` | `DeadEntriesResult{Entries}` | — | — |

Music errors anywhere above are `ErrMusicUnavailable` (not running, autolaunch off), `ErrAutomationDenied` (the Automation permission), `ErrCopySettingOn` (Music copied a file into its Media folder), `app.ErrAddsHeld` (a later add after that, until restart) and `music.ErrDisabled` (`[music] enabled = false`).

### Analysis

| Command | Result | Errors | Events after |
| --- | --- | --- | --- |
| `Analyze(ctx, a, id, job)` | `AnalyzeResult{ID, Result}` | in `Result.Err`: `ErrUnknownTrack`, `analysis.ErrNoUV`, `analysis.ErrNoBeatportToken`, `analysis.ErrBeatportRefused`, `analysis.ErrTooMuchMemory`, `analysis.ErrTooLong`, a script's or Beatport's error | — |
| `Spek(ctx, a, id)` | `SpekResult{Err}`, when its window closes | `ErrUnknownTrack`, `analysis.ErrNoSpek`, `analysis.ErrTooLong`, `analysis.ErrTooMuchMemory`, ctx's error when cancelled | — |
| `SaveBeatportToken(a, token)` | `SaveBeatportTokenResult{Err}` | a token that is neither a token response (JSON) nor a bare access token | — |

`job` is one of `analysis.Jobs`: `BPM` (Essentia's RhythmExtractor2013), `SKey` (Deezer's S-KEY), `EssentiaKey` (Essentia's KeyExtractor with the `edma`, `bgate` and `braw` profiles) and `Beatport` (a v4 catalog search for "artist title"; the result used credits one of the track's artists and has its title, versions in parentheses aside, and is the one closest to the track's length; with none it fails with "not found on Beatport"; with the token saved in `beatport.json` beside the config: its access token is refreshed with its refresh token when it expires or is refused, and the new pair written back; with none saved it fails with `analysis.ErrNoBeatportToken`, and when Beatport refuses it and the refresh does not help, with `analysis.ErrBeatportRefused`). A track longer than `analysis.MaxDuration` (13 minutes) gets no analysis: every job fails with `analysis.ErrTooLong` without running. `Spek` opens the track in the Spek spectrum viewer, run like the scripts below; `Close` kills any still open. Batch one command per job to run them in parallel. Nothing is written; the results are only to read. A job that succeeded is kept in memory until quit: asking again for the same track returns it at once without running, unless the file (size, mtime), its artist, title or duration changed since. A `WriteTags` through the app does not count as a file change: the audio jobs keep their results, and Beatport keeps its result while the artist and title stay the same. Failures are not kept. The audio jobs run embedded Python scripts with `uv run --script`; the first run installs their environments, which takes minutes. Each script runs at lower priority in its own process group: cancelling ctx kills the whole group, and a group over `analysis.MemoryLimit` (1.2 GB) is killed with `ErrTooMuchMemory`.

### Other

| Command | Result | Errors | Events after |
| --- | --- | --- | --- |
| `Capabilities(a)` | `CapabilitiesResult{Capabilities}` | — | — |
| `Close(a)` | `CloseResult{Err}` | errors from closing the player, Music, kid3 or the cache, joined | none; stop the pump |

`Close` is the one shutdown path: it stops the reconciler, quits mpv (removing its socket dir and pidfile), kills an osascript or kid3-cli call in flight, removes kid3's private config, then flushes and closes the cache. A second `Close` does nothing. `main` closes the app after the program returns, so the model only needs `Close(a)` if it wants the result before quitting.

`Capabilities` is `{Kid3, TrashMethod, DeleteMode, MusicEnabled}`, fixed for the run. Hide tag editing without `Kid3`. `TrashMethod` is `command` (`/usr/bin/trash`) or `finder` (Finder through osascript, which needs the Automation permission for Finder). `DeleteMode` is `trash` or `remove`. Without `MusicEnabled`, hide playlists and Music status: `MusicStatus` stays `disabled`.

## Flows

### Promote with collisions

1. Send `Promote(ctx, a, ids)`.
2. `PromoteResult.Summary.Collisions` lists inbox tracks whose name is taken in master. `Existing` is the master track's ID, or 0 if master holds the file but the index has not seen it yet (a sweep follows by itself).
3. Ask the user about each collision:
   - **Skip:** send nothing. The inbox track stays where it is.
   - **Overwrite:** send `Overwrite(ctx, a, c.Inbox)`. The master track keeps its ID, name, Music entry and playlists, and takes the inbox file's content and tags; the inbox track is removed. If the collision is gone by then, it is a plain promote.
4. An `OverwriteResult` with `ErrBackupKept` is a success: the master file is replaced, but the old one could not be trashed or removed and stays at `ErrBackupKept.Path`. Tell the user; the app never deletes it.

Promote itself never overwrites.

### Safety valve

When a reconcile pass would add more than 100 tracks to Music, it adds none and publishes `ImportPending{Count}`.

- **Confirm:** `ConfirmImport(a)`. The pass runs and adds them; `TracksChanged` follows as tracks gain Music IDs, `Error{Op: "add to Music"}` for any that fail.
- **Cancel:** `CancelImport(a)`. Nothing is added. The next pass on a fresh snapshot (focus, `Refresh`, `LaunchMusic`) asks again.

- **Redraw:** `PendingImport(a)` returns `PendingImportResult{Count}`, the count still waiting, or 0 when none is. Use it to bring the prompt back (after a resize, a view switch, a restart of the model) without waiting for another `ImportPending`.

Either answer does nothing when no import is pending, so a stale prompt is harmless.

### Music status and launch

`MusicStatus` arrives as an event whenever the state changes; `MusicStatus(a)` reads it on demand (`unavailable` before the first Music call).

| State | Meaning | What the UI offers |
| --- | --- | --- |
| `available` | Music answers | — |
| `unavailable` | Music is not running | `LaunchMusic` |
| `denied` | the Automation permission is off | point to System Settings > Privacy & Security > Automation, then `Refresh` |
| `copy setting on` | Music copied an added file | point to Music > Settings > Files; holds until restart, adds stay off |
| `disabled` | `[music] enabled = false` | hide Music features |

`LaunchMusic` starts Music, then reads a snapshot, which lets the reconciler resume held adds.

### ErrPlaylistsLost

A delete of a master track in Music removes the Music entry first, then the file. If the file then fails to delete, the track's `DeleteResult` failure is `ErrPlaylistsLost{Path, Err}`: the file is still in master, the reconciler will re-add it to Music, and its playlist memberships are gone. Tell the user which file and why the delete failed (`Err`, often `ErrAutomationDenied` from the Finder trash).

If the Music delete itself fails, nothing is lost: the failure is that Music error and the file is untouched.

### ErrBackupKept

See step 4 of the promote flow. It comes from `Overwrite` only.

### Focus

Turn on focus reporting in your view, and send `FocusGained` when the terminal regains focus:

```go
func (m model) View() tea.View {
	v := tea.NewView(m.render())
	v.ReportFocus = true
	return v
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tea.FocusMsg:
		return m, ui.FocusGained(m.ctx, m.app)
	}
	// ...
}
```

`FocusGained` sweeps master (picking up files changed outside the app) and refreshes the Music snapshot, which reruns the reconciler. Expect `TracksChanged` / `TrackRemoved`, `PlaylistsChanged`, maybe `ImportPending` and `DeadEntry`.

### Shutdown

`main` builds the model with `newUI(ctx, a, bus)` (in `ui.go` at the root). To quit, return `tea.Quit`. When the program returns, `cmd` cancels `ctx`, which ends calls in flight, and then closes the app. To show the close result before exiting, stop re-arming `WaitForEvent`, run `Close(a)`, and quit on `CloseResult`. The second `Close` that `cmd` makes does nothing.
