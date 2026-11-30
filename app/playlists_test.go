package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/brennop/crates/events"
	"github.com/brennop/crates/model"
	"github.com/brennop/crates/music"
)

func playlistSetup(t *testing.T) (*env, model.Track, model.Track) {
	e := newEnv(t)
	a := e.inMusic(e.file(e.master, "a.mp3", tagged))
	b := e.inMusic(e.file(e.master, "b.mp3", tagged))
	e.music.AddPlaylist(model.Playlist{ID: "P1", Name: "Set", Editable: true}, a.MusicID)
	e.music.AddPlaylist(model.Playlist{ID: "S1", Name: "Smart", Editable: false})
	e.snapshot()
	return e, a, b
}

func TestPlaylistsAndMemberships(t *testing.T) {
	e, a, b := playlistSetup(t)
	if ps := e.app.Playlists(); len(ps) != 2 || ps[0].ID != "P1" {
		t.Fatalf("playlists = %+v", ps)
	}
	if ms, err := e.app.Memberships(a.ID); err != nil || len(ms) != 1 || ms[0].ID != "P1" {
		t.Fatalf("memberships = %+v, %v", ms, err)
	}
	if ms, err := e.app.Memberships(b.ID); err != nil || len(ms) != 0 {
		t.Fatalf("memberships = %+v, %v", ms, err)
	}
}

func TestAddToPlaylist(t *testing.T) {
	e, a, b := playlistSetup(t)
	from := e.bus.mark()
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{a.ID, b.ID, b.ID}, "P1"); err != nil {
		t.Fatal(err)
	}
	// a is already a member, and b is sent once.
	calls := e.music.CallsOf(music.OpPlAdd)
	if len(calls) != 1 || !slices.Equal(calls[0].MusicIDs, []string{b.MusicID}) {
		t.Fatalf("calls = %+v", calls)
	}
	if got := e.music.Members("P1"); !slices.Equal(got, []string{a.MusicID, b.MusicID}) {
		t.Fatalf("members = %v", got)
	}
	e.bus.waitFor(t, from, is[events.PlaylistsChanged])
	// The snapshot is patched, not re-read.
	if ms, _ := e.app.Memberships(b.ID); len(ms) != 1 {
		t.Fatalf("memberships = %+v", ms)
	}
	if n := len(e.music.CallsOf(music.OpSnapshot)); n != 1 {
		t.Fatalf("%d snapshots", n)
	}
	// Adding members only is a no-op.
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{a.ID}, "P1"); err != nil {
		t.Fatal(err)
	}
	if n := len(e.music.CallsOf(music.OpPlAdd)); n != 1 {
		t.Fatalf("%d add calls", n)
	}
}

func TestRemoveFromPlaylist(t *testing.T) {
	e, a, _ := playlistSetup(t)
	if err := e.app.RemoveFromPlaylist(e.ctx, []model.TrackID{a.ID}, "P1"); err != nil {
		t.Fatal(err)
	}
	if got := e.music.Members("P1"); len(got) != 0 {
		t.Fatalf("members = %v", got)
	}
	if ms, _ := e.app.Memberships(a.ID); len(ms) != 0 {
		t.Fatalf("memberships = %+v", ms)
	}
}

func TestPlaylistChecks(t *testing.T) {
	e, a, _ := playlistSetup(t)
	in := e.file(e.inbox, "i.mp3", tagged)
	var nim model.ErrNotInMusic
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{a.ID, in.ID}, "P1"); !errors.As(err, &nim) || nim.ID != in.ID {
		t.Fatalf("err = %v", err)
	}
	var ne model.ErrNotEditable
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{a.ID}, "S1"); !errors.As(err, &ne) {
		t.Fatalf("err = %v", err)
	}
	if err := e.app.RemoveFromPlaylist(e.ctx, []model.TrackID{a.ID}, "nope"); !errors.Is(err, ErrUnknownPlaylist) {
		t.Fatalf("err = %v", err)
	}
	if n := len(e.music.CallsOf(music.OpPlAdd)) + len(e.music.CallsOf(music.OpPlRemove)); n != 0 {
		t.Fatalf("%d writes reached Music", n)
	}
}

func TestPlaylistVerifyFailureRefreshesSnapshot(t *testing.T) {
	e, a, b := playlistSetup(t)
	e.music.TruncateNext("P1")
	err := e.app.AddToPlaylist(e.ctx, []model.TrackID{b.ID}, "P1")
	var vf model.ErrVerifyFailed
	if !errors.As(err, &vf) {
		t.Fatalf("err = %v", err)
	}
	if n := len(e.music.CallsOf(music.OpSnapshot)); n != 2 {
		t.Fatalf("%d snapshots, want a refresh", n)
	}
	// The snapshot shows what Music really holds: a was cut.
	if ms, _ := e.app.Memberships(a.ID); len(ms) != 0 {
		t.Fatalf("memberships of a = %+v", ms)
	}
	if ms, _ := e.app.Memberships(b.ID); len(ms) != 1 {
		t.Fatalf("memberships of b = %+v", ms)
	}
}

func TestPlaylistMusicUnavailable(t *testing.T) {
	e, _, b := playlistSetup(t)
	e.music.SetRunning(false)
	var u model.ErrMusicUnavailable
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{b.ID}, "P1"); !errors.As(err, &u) {
		t.Fatalf("err = %v", err)
	}
	// The old snapshot is kept when the refresh cannot run.
	if ps := e.app.Playlists(); len(ps) != 2 {
		t.Fatalf("playlists = %+v", ps)
	}
}

func TestFocusGained(t *testing.T) {
	e := newEnv(t)
	e.music.AddPlaylist(model.Playlist{ID: "P1", Name: "Set", Editable: true})
	if err := e.app.FocusGained(e.ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.app.Playlists()) != 1 {
		t.Fatal("snapshot not refreshed")
	}
	e.music.SetDenied(true)
	if err := e.app.Refresh(e.ctx); !errors.As(err, new(model.ErrAutomationDenied)) {
		t.Fatalf("err = %v", err)
	}
}

// A master track in Music whose ID is not attached yet (the window after
// launch, before the first reconcile pass) shows its playlists, and an
// add uses its existing entry.
func TestPlaylistsBeforeMatch(t *testing.T) {
	e := newEnv(t)
	tr := e.file(e.master, "a.mp3", tagged)
	mid, err := e.music.Add(e.ctx, tr.Path)
	if err != nil {
		t.Fatal(err)
	}
	e.music.AddPlaylist(model.Playlist{ID: "P1", Name: "Set", Editable: true}, mid)
	e.music.AddPlaylist(model.Playlist{ID: "P2", Name: "Peak", Editable: true})
	e.snapshot()
	if e.get(tr.ID).MusicID != "" {
		t.Fatal("ID attached before any pass")
	}
	if ms, err := e.app.Memberships(tr.ID); err != nil || len(ms) != 1 || ms[0].ID != "P1" {
		t.Fatalf("memberships = %+v, %v", ms, err)
	}
	adds := len(e.music.CallsOf(music.OpAdd))
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{tr.ID}, "P2"); err != nil {
		t.Fatal(err)
	}
	if n := len(e.music.CallsOf(music.OpAdd)); n != adds {
		t.Errorf("%d adds to Music for a track already there", n-adds)
	}
	if got := e.music.Members("P2"); !slices.Equal(got, []string{mid}) {
		t.Fatalf("P2 = %v", got)
	}
	if got := e.get(tr.ID).MusicID; got != mid {
		t.Errorf("MusicID = %q, want %q", got, mid)
	}
}

// A master track not in Music is added to it, then to the playlist.
func TestAddToPlaylistAddsToMusic(t *testing.T) {
	e := newEnv(t)
	tr := e.file(e.master, "a.mp3", tagged)
	e.music.AddPlaylist(model.Playlist{ID: "P1", Name: "Set", Editable: true})
	e.snapshot()
	if ms, err := e.app.Memberships(tr.ID); err != nil || len(ms) != 0 {
		t.Fatalf("memberships = %+v, %v", ms, err)
	}
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{tr.ID}, "P1"); err != nil {
		t.Fatal(err)
	}
	mid := e.get(tr.ID).MusicID
	if mid == "" {
		t.Fatal("no Music ID stored")
	}
	if got := e.music.Members("P1"); !slices.Equal(got, []string{mid}) {
		t.Fatalf("P1 = %v, want [%s]", got, mid)
	}
}

func TestPlaylistChoices(t *testing.T) {
	e, a, b := playlistSetup(t)
	c, err := e.app.PlaylistChoices(a.ID)
	if err != nil || c.Promotes || len(c.Playlists) != 1 || c.Playlists[0].ID != "P1" || !slices.Equal(c.Member, []string{"P1"}) {
		t.Fatalf("choices of a = %+v, %v", c, err)
	}
	if c, err := e.app.PlaylistChoices(b.ID); err != nil || len(c.Member) != 0 {
		t.Fatalf("choices of b = %+v, %v", c, err)
	}

	// A master track in Music whose ID is not attached yet: found by path.
	tr := e.file(e.master, "c.mp3", tagged)
	mid, err := e.music.Add(e.ctx, tr.Path)
	if err != nil {
		t.Fatal(err)
	}
	e.music.AddPlaylist(model.Playlist{ID: "P2", Name: "Peak", Editable: true}, mid)
	e.snapshot()
	if c, err := e.app.PlaylistChoices(tr.ID); err != nil || !slices.Equal(c.Member, []string{"P2"}) {
		t.Fatalf("choices of c = %+v, %v", c, err)
	}

	in := e.file(e.inbox, "i.mp3", tagged)
	if c, err := e.app.PlaylistChoices(in.ID); err != nil || !c.Promotes || len(c.Member) != 0 || len(c.Playlists) != 2 {
		t.Fatalf("choices of inbox = %+v, %v", c, err)
	}
	clash := e.file(e.inbox, "a.mp3", tagged)
	var col model.ErrCollision
	if _, err := e.app.PlaylistChoices(clash.ID); !errors.As(err, &col) || col.Existing != a.ID {
		t.Fatalf("err = %v, want ErrCollision", err)
	}
	if n := len(e.music.Calls()); n != 5 { // the adds and snapshots of setup and this test
		t.Errorf("%d Music calls", n)
	}
}

func TestSetPlaylists(t *testing.T) {
	e, a, _ := playlistSetup(t)
	e.music.AddPlaylist(model.Playlist{ID: "P2", Name: "Peak", Editable: true})
	e.snapshot()
	promoted, err := e.app.SetPlaylists(e.ctx, a.ID, []string{"P2"})
	if err != nil || promoted {
		t.Fatalf("set = %v, %v", promoted, err)
	}
	adds, removes := e.music.CallsOf(music.OpPlAdd), e.music.CallsOf(music.OpPlRemove)
	if len(adds) != 1 || adds[0].PlaylistID != "P2" || len(removes) != 1 || removes[0].PlaylistID != "P1" {
		t.Fatalf("adds = %+v, removes = %+v", adds, removes)
	}
	if got := e.music.Members("P2"); !slices.Equal(got, []string{a.MusicID}) {
		t.Fatalf("P2 = %v", got)
	}
	if got := e.music.Members("P1"); len(got) != 0 {
		t.Fatalf("P1 = %v", got)
	}

	// The same set again is a no-op.
	n := len(e.music.Calls())
	if _, err := e.app.SetPlaylists(e.ctx, a.ID, []string{"P2"}); err != nil {
		t.Fatal(err)
	}
	if got := len(e.music.Calls()); got != n {
		t.Errorf("%d Music calls for a no-op", got-n)
	}
}

// A master track not in Music is added to it, then to the playlists.
func TestSetPlaylistsAddsToMusic(t *testing.T) {
	e, _, _ := playlistSetup(t)
	tr := e.file(e.master, "c.mp3", tagged)
	if _, err := e.app.SetPlaylists(e.ctx, tr.ID, []string{"P1"}); err != nil {
		t.Fatal(err)
	}
	mid := e.get(tr.ID).MusicID
	if mid == "" || !slices.Contains(e.music.Members("P1"), mid) {
		t.Fatalf("MusicID %q, P1 = %v", mid, e.music.Members("P1"))
	}
}

// An inbox track is promoted, in Music and in its playlists by the time
// the call returns.
func TestSetPlaylistsPromotes(t *testing.T) {
	e, _, _ := playlistSetup(t)
	in := e.file(e.inbox, "i.mp3", tagged)
	promoted, err := e.app.SetPlaylists(e.ctx, in.ID, []string{"P1"})
	if err != nil || !promoted {
		t.Fatalf("set = %v, %v", promoted, err)
	}
	tr := e.get(in.ID)
	if tr.Role != model.Master || tr.MusicID == "" {
		t.Fatalf("track = %+v", tr)
	}
	if !slices.Contains(e.music.Members("P1"), tr.MusicID) {
		t.Fatalf("P1 = %v", e.music.Members("P1"))
	}
}

func TestSetPlaylistsCollisionChangesNothing(t *testing.T) {
	e, a, _ := playlistSetup(t)
	clash := e.file(e.inbox, "a.mp3", tagged)
	n := len(e.music.Calls())
	promoted, err := e.app.SetPlaylists(e.ctx, clash.ID, []string{"P1"})
	var col model.ErrCollision
	if !errors.As(err, &col) || col.Existing != a.ID || promoted {
		t.Fatalf("set = %v, %v", promoted, err)
	}
	if e.get(clash.ID).Role != model.Inbox || !exists(clash.Path) {
		t.Error("the inbox track moved")
	}
	if got := len(e.music.Calls()); got != n {
		t.Errorf("%d Music calls", got-n)
	}
}

// With Music down after the promote, the call says it promoted and why the
// rest failed, and a later reconcile pass still adds the track to Music.
func TestSetPlaylistsMusicDownAfterPromote(t *testing.T) {
	e, _, _ := playlistSetup(t)
	in := e.file(e.inbox, "i.mp3", tagged)
	e.music.SetRunning(false)
	promoted, err := e.app.SetPlaylists(e.ctx, in.ID, []string{"P1"})
	if !promoted || !errors.As(err, new(model.ErrMusicUnavailable)) {
		t.Fatalf("set = %v, %v", promoted, err)
	}
	if e.get(in.ID).Role != model.Master {
		t.Fatal("not promoted")
	}
	e.music.SetRunning(true)
	e.app.reconcile(e.ctx)
	if e.get(in.ID).MusicID == "" {
		t.Fatal("reconcile did not add the promoted track")
	}
}

// addOne uses the snapshot's entry for a track Music already holds.
func TestAddOneUsesSnapshot(t *testing.T) {
	e := newEnv(t)
	tr := e.file(e.master, "a.mp3", tagged)
	mid, err := e.music.Add(e.ctx, tr.Path)
	if err != nil {
		t.Fatal(err)
	}
	e.snapshot()
	if hold := e.app.addOne(e.ctx, tr.ID); hold {
		t.Fatal("hold")
	}
	if n := len(e.music.CallsOf(music.OpAdd)); n != 1 {
		t.Errorf("%d adds, want only the test's", n)
	}
	if got := e.get(tr.ID).MusicID; got != mid {
		t.Errorf("MusicID = %q, want %q", got, mid)
	}
}

// After an add finds the copy setting on, a playlist add adds nothing more
// to Music.
func TestPlaylistAddHonorsLatch(t *testing.T) {
	e, _, _ := playlistSetup(t)
	x := e.file(e.master, "x.mp3", tagged)
	y := e.file(e.master, "y.mp3", tagged)
	e.music.SetCopySetting(true)
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{x.ID}, "P1"); !errors.As(err, new(model.ErrCopySettingOn)) {
		t.Fatalf("err = %v", err)
	}
	e.music.SetCopySetting(false)
	n := len(e.music.CallsOf(music.OpAdd))
	if _, err := e.app.SetPlaylists(e.ctx, y.ID, []string{"P1"}); !errors.Is(err, ErrAddsHeld) {
		t.Fatalf("err = %v", err)
	}
	if got := len(e.music.CallsOf(music.OpAdd)); got != n {
		t.Errorf("%d adds after the latch", got-n)
	}
}

// A playlist the snapshot could not read is listed with its error and is
// never written to; the other playlists still work.
func TestUnreadablePlaylist(t *testing.T) {
	e, a, _ := playlistSetup(t)
	e.music.AddPlaylist(model.Playlist{ID: "X1", Name: "Broken", Editable: true, Err: "Can't get object. (-1728)"})
	e.snapshot()
	c, err := e.app.PlaylistChoices(a.ID)
	if err != nil || len(c.Playlists) != 2 || c.Playlists[1].Err == "" {
		t.Fatalf("choices = %+v, %v", c, err)
	}
	var ue model.ErrPlaylistUnreadable
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{a.ID}, "X1"); !errors.As(err, &ue) || ue.Name != "Broken" {
		t.Fatalf("add = %v", err)
	}
	if calls := e.music.CallsOf(music.OpPlAdd); len(calls) != 0 {
		t.Fatalf("wrote: %+v", calls)
	}
	if _, err := e.app.SetPlaylists(e.ctx, a.ID, nil); err != nil {
		t.Fatalf("set = %v", err)
	}
	if got := e.music.Members("P1"); len(got) != 0 {
		t.Fatalf("P1 = %v", got)
	}
}
