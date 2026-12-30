package app

import (
	"testing"

	"github.com/brennop/crates/model"
)

func TestSuggestPlaylist(t *testing.T) {
	house := model.TagSummary{Artist: "Gusto", Genre: "House, Disco", Comment: "Groovy", Year: 1995, BPM: 128}
	samba := model.TagSummary{Artist: "Evinha", Genre: "Samba, MPB", Comment: "Latin", Year: 1974, BPM: 95}
	playlists := [][]model.TagSummary{{}, {house, house}, {samba, samba}}
	for _, c := range []struct {
		name string
		s    model.TagSummary
		skip int
		want int
	}{
		{"genre", model.TagSummary{Genre: "house"}, -1, 1},
		{"one genre of several", model.TagSummary{Genre: "Funk, Samba"}, -1, 2},
		{"tag", model.TagSummary{Comment: "Peak, Latin"}, -1, 2},
		{"one artist of several", model.TagSummary{Artist: "Someone/Evinha"}, -1, 2},
		{"best one skipped", house, 1, 2},
		{"no tags", model.TagSummary{}, -1, -1},
		{"nothing known", model.TagSummary{Artist: "New", Genre: "Techno"}, -1, -1},
		{"decade and BPM only", model.TagSummary{Year: 1974, BPM: 95}, -1, -1},
	} {
		if got := suggestPlaylist(c.s, playlists, func(i int) bool { return i == c.skip }); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
	if got := suggestPlaylist(house, nil, func(int) bool { return false }); got != -1 {
		t.Errorf("no playlists: got %d", got)
	}
}

func TestPlaylistChoicesSuggested(t *testing.T) {
	e := newEnv(t)
	house := model.TagSummary{Title: "T", Artist: "A", Album: "L", Genre: "House"}
	samba := model.TagSummary{Title: "T", Artist: "B", Album: "L", Genre: "Samba"}
	h := e.inMusic(e.file(e.master, "h.mp3", house))
	s := e.inMusic(e.file(e.master, "s.mp3", samba))
	e.music.AddPlaylist(model.Playlist{ID: "S1", Name: "Smart"}, s.MusicID)
	e.music.AddPlaylist(model.Playlist{ID: "X1", Name: "Broken", Editable: true, Err: "unreadable"}, s.MusicID)
	e.music.AddPlaylist(model.Playlist{ID: "P1", Name: "House", Editable: true}, h.MusicID)
	e.music.AddPlaylist(model.Playlist{ID: "P2", Name: "Samba", Editable: true}, s.MusicID)
	e.snapshot()
	check := func(what string, id model.TrackID, want string) {
		t.Helper()
		if c, err := e.app.PlaylistChoices(id); err != nil || c.Suggested != want {
			t.Errorf("%s: suggested %q, %v, want %q", what, c.Suggested, err, want)
		}
	}
	in := e.file(e.inbox, "i.mp3", samba)
	check("inbox track", in.ID, "P2")
	check("master track", e.file(e.master, "m.mp3", house).ID, "P1")
	// Its own tags are no evidence, and nothing else shares them.
	check("only track of its kind", s.ID, "")

	// A playlist change counts at once.
	if err := e.app.AddToPlaylist(e.ctx, []model.TrackID{s.ID}, "P1"); err != nil {
		t.Fatal(err)
	}
	if err := e.app.RemoveFromPlaylist(e.ctx, []model.TrackID{s.ID}, "P2"); err != nil {
		t.Fatal(err)
	}
	check("after the change", in.ID, "P1")
}
