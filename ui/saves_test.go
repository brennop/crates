package ui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/brennop/crates/model"
	"github.com/brennop/crates/music"
)

// inboxSave opens the playlist dialog on inbox track c, with d after it,
// and ticks Warmup. Closing the dialog is left to the test.
func inboxSave(t *testing.T) (e *env, m *Library, c, d model.Track) {
	t.Helper()
	e = newEnv(t)
	e.music.AddPlaylist(model.Playlist{ID: "p1", Name: "Warmup", Editable: true})
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	c, d = e.file(e.inbox, "c.mp3"), e.file(e.inbox, "d.mp3")
	m = libraryWith(t, e)
	feed(t, m, key("i"))
	reload(t, m)
	m.setCursor(slices.IndexFunc(m.tracks, func(t model.Track) bool { return t.ID == c.ID }))
	openPlaylists(t, m)
	feed(t, m, key("space"))
	return e, m, c, d
}

func lists(m *Library, id model.TrackID) bool {
	return slices.ContainsFunc(m.tracks, func(t model.Track) bool { return t.ID == id })
}

// finish runs the save's command, then feeds back its result and the reload.
func finish(t *testing.T, m *Library, cmd tea.Cmd) SetPlaylistsResult {
	t.Helper()
	res := find2[SetPlaylistsResult](t, exec(cmd))
	feed(t, m, find2[libraryLoaded](t, feed(t, m, res)))
	if len(m.saves) != 0 || strings.Contains(m.View().Content, "moving ") {
		t.Error("the save still shows after its result")
	}
	return res
}

func TestInboxSaveIsOptimistic(t *testing.T) {
	_, m, c, d := inboxSave(t)
	_, cmd := m.Update(key("esc")) // the save has not run yet
	if lists(m, c.ID) || m.selected() != d.ID {
		t.Fatalf("while saving: listed %v, selected %d, want %d", lists(m, c.ID), m.selected(), d.ID)
	}
	if v := m.View().Content; !strings.Contains(v, "moving Artist – Title to Warmup") || !m.spinning {
		t.Errorf("no feedback while saving (spinning %v):\n%s", m.spinning, v)
	}
	// A reload before the promote does not bring the row back.
	reload(t, m)
	if lists(m, c.ID) {
		t.Fatal("a reload mid-save brought the row back")
	}
	if res := finish(t, m, cmd); res.Err != nil || !res.Promoted {
		t.Fatalf("save = %+v", res)
	}
	if lists(m, c.ID) || m.status != "" {
		t.Errorf("after saving: listed %v, status %q", lists(m, c.ID), m.status)
	}
}

func TestInboxSaveRollsBack(t *testing.T) {
	e, m, c, d := inboxSave(t)
	e.file(e.master, "c.mp3") // taken after the dialog checked
	_, cmd := m.Update(key("esc"))
	if lists(m, c.ID) {
		t.Fatal("row still listed while saving")
	}
	if res := finish(t, m, cmd); res.Err == nil || res.Promoted {
		t.Fatalf("save = %+v, want a collision", res)
	}
	if !lists(m, c.ID) || m.selected() != d.ID {
		t.Errorf("after a failed save: listed %v, selected %d, want %d", lists(m, c.ID), m.selected(), d.ID)
	}
	if !strings.Contains(m.status, "back in the inbox") || !strings.Contains(m.status, "already exists in master") {
		t.Errorf("status = %q", m.status)
	}
	// The next row starting to play does not wipe the error at once.
	feed(t, m, PlayResult{ID: d.ID})
	if m.status == "" {
		t.Error("playing cleared the error")
	}
	m.holdUntil = time.Time{}
	feed(t, m, PlayResult{ID: d.ID})
	if m.status != "" {
		t.Errorf("the error never clears: %q", m.status)
	}
}

// A save that fails after the promote does not roll back: the file is in
// master.
func TestInboxSaveFailsAfterPromote(t *testing.T) {
	e, m, c, _ := inboxSave(t)
	e.music.Fail(music.OpPlAdd, errors.New("boom"))
	_, cmd := m.Update(key("esc"))
	if res := finish(t, m, cmd); res.Err == nil || !res.Promoted {
		t.Fatalf("save = %+v, want a failure after the promote", res)
	}
	if lists(m, c.ID) || !strings.Contains(m.status, "is in the library") || !strings.Contains(m.status, "boom") {
		t.Errorf("listed %v, status %q", lists(m, c.ID), m.status)
	}
}
