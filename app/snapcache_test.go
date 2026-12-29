package app

import (
	"errors"
	"testing"

	"github.com/brennop/crates/config"
	"github.com/brennop/crates/events"
	"github.com/brennop/crates/model"
	"github.com/brennop/crates/player"
)

// restart builds a second App over the same library cache and Music, as the
// next launch would find them.
func (e *env) restart() *App {
	e.t.Helper()
	settings := config.Defaults()
	settings.DeleteMode = config.DeleteRemove
	a, err := New(Config{Library: e.lib, Tags: e.tags, Music: e.music, Bus: e.bus, Settings: settings,
		NewPlayer: func(s events.Sink) (player.Player, error) { return player.NewFake(s), nil }})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { a.Close() })
	return a
}

func TestSnapshotSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	tr := e.inMusic(e.file(e.master, "a.mp3", tagged))
	e.music.AddPlaylist(model.Playlist{ID: "P1", Name: "Set", Editable: true})
	e.music.AddPlaylist(model.Playlist{ID: "P2", Name: "Peak", Editable: true})
	if ok, _ := e.app.PlaylistsLoaded(); ok {
		t.Fatal("playlists loaded with an empty cache")
	}
	e.snapshot()
	// A playlist write is cached too, not only a read.
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{tr.ID}, "P1"); err != nil {
		t.Fatal(err)
	}

	// Next launch, with Music closed: known, but not to be edited.
	e.music.SetRunning(false)
	a := e.restart()
	if ok, err := a.PlaylistsLoaded(); !ok || err != nil {
		t.Fatalf("PlaylistsLoaded = %v, %v, want the cached ones", ok, err)
	}
	if ms, err := a.Memberships(tr.ID); err != nil || len(ms) != 1 || ms[0].ID != "P1" {
		t.Fatalf("cached memberships = %v, %v", ms, err)
	}
	if _, err := a.PlaylistChoices(tr.ID); !errors.As(err, new(model.ErrMusicUnavailable)) {
		t.Errorf("PlaylistChoices from the cache: err = %v, want Music unavailable", err)
	}
	if _, ok := a.match(); ok {
		t.Error("the reconciler matched against a cached snapshot")
	}

	// Music opens, with the track moved to another playlist meanwhile: the
	// editor reads it instead of offering the cached choices.
	e.music.SetRunning(true)
	if _, err := e.music.AddToPlaylist(e.ctx, "P2", []string{tr.MusicID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.music.RemoveFromPlaylist(e.ctx, "P1", []string{tr.MusicID}); err != nil {
		t.Fatal(err)
	}
	c, err := a.PlaylistChoices(tr.ID)
	if err != nil || len(c.Member) != 1 || c.Member[0] != "P2" {
		t.Errorf("choices = %+v, %v, want the current P2", c, err)
	}
}

func TestBadCachedSnapshotIgnored(t *testing.T) {
	e := newEnv(t)
	if err := e.lib.SaveBlob(snapshotBlob, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.restart().PlaylistsLoaded(); ok || err != nil {
		t.Errorf("PlaylistsLoaded = %v, %v, want not loaded", ok, err)
	}
}
