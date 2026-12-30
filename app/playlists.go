package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/brennop/crates/events"
	"github.com/brennop/crates/model"
)

// ErrUnknownPlaylist: no playlist with that ID in the snapshot.
var ErrUnknownPlaylist = errors.New("app: unknown playlist")

// Playlists returns Music's user playlists as of the last snapshot.
func (a *App) Playlists() []model.Playlist {
	a.mmu.Lock()
	defer a.mmu.Unlock()
	return slices.Clone(a.snap.Playlists)
}

// PlaylistsLoaded reports whether Music's playlists are known, from this
// session or the cached last one; until then no track looks like it is in
// one. When they are not and the last try failed, err says why; a nil err
// means the first read is still to finish.
func (a *App) PlaylistsLoaded() (ok bool, err error) {
	a.mmu.Lock()
	defer a.mmu.Unlock()
	if !a.snap.Taken.IsZero() {
		return true, nil
	}
	return false, a.snapErr
}

// Memberships returns the playlists that hold track id. A track not in
// Music is in none.
func (a *App) Memberships(id model.TrackID) ([]model.Playlist, error) {
	t, err := a.track(id)
	if err != nil {
		return nil, err
	}
	mid := a.knownMusicID(t)
	if mid == "" {
		return nil, nil
	}
	a.mmu.Lock()
	defer a.mmu.Unlock()
	return a.snap.Memberships(mid), nil
}

// PlaylistChoices is what a playlist editor shows for one track.
type PlaylistChoices struct {
	Playlists []model.Playlist // editable only, in Music's order
	Member    []string         // IDs of the playlists that hold the track now
	Promotes  bool             // saving promotes the track (an inbox track)
	Suggested string           // ID of the likeliest playlist not holding the track; "" = no guess
}

// PlaylistChoices reads the snapshot. Before the first read of the session
// it waits for that one, or makes it: the editor saves the whole set, so old
// choices could undo a change made in Music. For an inbox
// track it returns CheckPromote's error, so a track that cannot be promoted
// is refused before anything is picked.
func (a *App) PlaylistChoices(id model.TrackID) (PlaylistChoices, error) {
	t, err := a.track(id)
	if err != nil {
		return PlaylistChoices{}, err
	}
	var c PlaylistChoices
	if t.Role == model.Inbox {
		if err := a.CheckPromote(id); err != nil {
			return PlaylistChoices{}, err
		}
		c.Promotes = true
	}
	if err := a.freshSnapshot(a.ctx); err != nil {
		return PlaylistChoices{}, err
	}
	mid := a.knownMusicID(t)
	masters := a.lib.MasterTracks()
	a.mmu.Lock()
	defer a.mmu.Unlock()
	for _, p := range a.snap.Playlists {
		if !p.Editable {
			continue
		}
		c.Playlists = append(c.Playlists, p)
		if mid != "" && slices.Contains(a.snap.Members[p.ID], mid) {
			c.Member = append(c.Member, p.ID)
		}
	}
	c.Suggested = a.suggestLocked(t, masters, c)
	return c, nil
}

// suggestLocked guesses which of c's playlists track t belongs in, from the
// tags of the master tracks already in them. It leaves out the playlists
// that hold t and the ones Music could not read. Callers hold mmu.
func (a *App) suggestLocked(t model.Track, masters []model.Track, c PlaylistChoices) string {
	byMusicID := make(map[string]model.TagSummary, len(masters))
	for _, m := range masters {
		if m.ID == t.ID {
			continue
		}
		mid := m.MusicID
		if mid == "" { // not matched by a reconcile pass yet
			mid = a.snap.Tracks[m.Path]
		}
		if mid != "" {
			byMusicID[mid] = m.Summary
		}
	}
	members := make([][]model.TagSummary, len(c.Playlists))
	for i, p := range c.Playlists {
		for _, mid := range a.snap.Members[p.ID] {
			if s, ok := byMusicID[mid]; ok {
				members[i] = append(members[i], s)
			}
		}
	}
	i := suggestPlaylist(t.Summary, members, func(i int) bool {
		p := c.Playlists[i]
		return p.Err != "" || slices.Contains(c.Member, p.ID)
	})
	if i < 0 {
		return ""
	}
	return c.Playlists[i].ID
}

// SetPlaylists makes track id a member of exactly the playlists want, among
// the editable ones. An inbox track with a non-empty want is promoted first
// (Promote's steps, so the reconciler gets it too), and a failed promote
// changes nothing. Then the track is got into Music, and one add or remove
// is made per difference, stopping at the first error. promoted is true
// once the promote is done, even when a later step fails.
func (a *App) SetPlaylists(ctx context.Context, id model.TrackID, want []string) (promoted bool, err error) {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	t, err := a.track(id)
	if err != nil {
		return false, err
	}
	if t.Role == model.Inbox {
		if len(want) == 0 {
			return false, nil
		}
	}
	if err := a.freshSnapshot(ctx); err != nil {
		return false, err
	}
	if t.Role == model.Inbox {
		if err := a.promote(ctx, id); err != nil {
			return false, err
		}
		promoted = true
		if t, err = a.track(id); err != nil { // its path changed
			return promoted, err
		}
	}

	mid := a.knownMusicID(t)
	var adds, removes []string
	a.mmu.Lock()
	for _, pid := range want {
		if mid == "" || !slices.Contains(a.snap.Members[pid], mid) {
			adds = append(adds, pid)
		}
	}
	if mid != "" {
		for _, p := range a.snap.Playlists {
			if p.Editable && !slices.Contains(want, p.ID) && slices.Contains(a.snap.Members[p.ID], mid) {
				removes = append(removes, p.ID)
			}
		}
	}
	a.mmu.Unlock()
	if len(adds) > 0 {
		if _, err := a.inMusic(ctx, t); err != nil {
			return promoted, err
		}
	}
	ids := []model.TrackID{id}
	for _, pid := range adds {
		if err := a.editPlaylistLocked(ctx, ids, pid, true); err != nil {
			return promoted, err
		}
	}
	for _, pid := range removes {
		if err := a.editPlaylistLocked(ctx, ids, pid, false); err != nil {
			return promoted, err
		}
	}
	return promoted, nil
}

// AddToPlaylist adds tracks to a playlist, skipping ones already in it.
func (a *App) AddToPlaylist(ctx context.Context, ids []model.TrackID, playlistID string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	return a.editPlaylistLocked(ctx, ids, playlistID, true)
}

// RemoveFromPlaylist removes tracks from a playlist.
func (a *App) RemoveFromPlaylist(ctx context.Context, ids []model.TrackID, playlistID string) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	return a.editPlaylistLocked(ctx, ids, playlistID, false)
}

// editPlaylistLocked checks that the playlist is editable, writes, then
// patches the snapshot with the membership Music read back. A failed write
// refreshes the snapshot instead. On add, a track is got into Music first
// (inMusic); on remove, a track Music has no entry for is an error. It is
// the one playlist write. Callers hold opMu.
func (a *App) editPlaylistLocked(ctx context.Context, ids []model.TrackID, playlistID string, add bool) error {
	if err := a.freshSnapshot(ctx); err != nil {
		return err
	}
	a.mmu.Lock()
	p, ok := a.snap.Playlist(playlistID)
	members := slices.Clone(a.snap.Members[playlistID])
	a.mmu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownPlaylist, playlistID)
	}
	if !p.Editable {
		return model.ErrNotEditable{PlaylistID: playlistID}
	}
	if p.Err != "" {
		return model.ErrPlaylistUnreadable{PlaylistID: playlistID, Name: p.Name, Reason: p.Err}
	}

	var musicIDs []string
	for _, id := range ids {
		t, err := a.track(id)
		if err != nil {
			return err
		}
		var mid string
		if add {
			if mid, err = a.inMusic(ctx, t); err != nil {
				return err
			}
		} else {
			if mid = a.knownMusicID(t); mid == "" {
				return model.ErrNotInMusic{ID: id}
			}
			if t.MusicID == "" {
				a.storeMusicID(t, mid)
			}
		}
		if slices.Contains(musicIDs, mid) {
			continue
		}
		// Music adds a second copy of a track already in the playlist.
		if add && slices.Contains(members, mid) {
			continue
		}
		musicIDs = append(musicIDs, mid)
	}
	if len(musicIDs) == 0 {
		return nil
	}

	var got []string
	var err error
	if add {
		got, err = a.music.AddToPlaylist(ctx, playlistID, musicIDs)
	} else {
		got, err = a.music.RemoveFromPlaylist(ctx, playlistID, musicIDs)
	}
	if err != nil {
		a.refreshAfterFailure(ctx)
		return err
	}
	a.mmu.Lock()
	a.snap.SetMembers(playlistID, got)
	a.mmu.Unlock()
	a.saveSnapshot()
	a.bus.Publish(events.PlaylistsChanged{})
	return nil
}

// refreshSnapshot reads a new Music snapshot, publishes PlaylistsChanged
// and asks the reconciler for a pass.
func (a *App) refreshSnapshot(ctx context.Context) error {
	a.readMu.Lock()
	defer a.readMu.Unlock()
	return a.readSnapshot(ctx)
}

// readSnapshot is refreshSnapshot for callers that hold readMu.
func (a *App) readSnapshot(ctx context.Context) error {
	s, err := a.music.Snapshot(ctx)
	a.mmu.Lock()
	a.snapErr = err
	if err == nil {
		a.snap, a.fresh = s, true
	}
	a.mmu.Unlock()
	if err != nil {
		return err
	}
	a.saveSnapshot()
	a.bus.Publish(events.PlaylistsChanged{})
	a.kickReconciler()
	return nil
}

// refreshAfterFailure re-reads the snapshot after a failed Music write, so
// it shows what Music really holds. A failure here is reported, since the
// caller is already returning the write's error.
func (a *App) refreshAfterFailure(ctx context.Context) {
	if err := a.refreshSnapshot(ctx); err != nil {
		a.report("read Music library", err)
	}
}

// FocusGained sweeps the master dir and refreshes the Music snapshot. The UI
// calls it when the terminal regains focus.
func (a *App) FocusGained(ctx context.Context) error { return a.Refresh(ctx) }

// Refresh sweeps the master dir, then refreshes the Music snapshot, and
// returns when both are done. The snapshot comes second so that it is newer
// than the sweep, which the reconciler needs; the reconciler then runs in
// the background.
func (a *App) Refresh(ctx context.Context) error {
	serr := a.lib.SweepMaster(ctx)
	if !a.musicOn {
		return serr
	}
	return errors.Join(serr, a.refreshSnapshot(ctx))
}
