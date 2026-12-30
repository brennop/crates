package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/brennop/crates/app"
	"github.com/brennop/crates/events"
	"github.com/brennop/crates/model"
	"github.com/brennop/crates/music"
)

func key(s string) tea.KeyPressMsg {
	switch s {
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	}
	return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
}

// libraryWith builds a Library over e and loads its tracks.
func libraryWith(t *testing.T, e *env) *Library {
	t.Helper()
	m := New(e.ctx, e.app, e.bus).(*Library)
	feed(t, m, tea.WindowSizeMsg{Width: 120, Height: 20})
	loaded, ok := find[libraryLoaded](exec(m.load()))
	if !ok || loaded.err != nil {
		t.Fatalf("load = %+v", loaded)
	}
	feed(t, m, loaded)
	return m
}

// openPlaylists presses p and feeds back the choices, as the program would.
func openPlaylists(t *testing.T, m *Library) {
	t.Helper()
	msgs := feed(t, m, key("p"))
	r, ok := find[PlaylistChoicesResult](msgs)
	if !ok {
		t.Fatalf("p read no choices: %v", msgs)
	}
	if msgs := feed(t, m, r); len(msgs) != 0 {
		t.Fatalf("opening wrote: %v", msgs)
	}
}

// closePlaylists presses esc and returns the save the dialog sent, if any.
func closePlaylists(t *testing.T, m *Library) (SetPlaylistsResult, bool) {
	t.Helper()
	msgs := feed(t, m, key("esc"))
	if m.dialog != nil {
		t.Fatal("esc did not close the dialog")
	}
	return find[SetPlaylistsResult](msgs)
}

func TestPlaylistDialog(t *testing.T) {
	e := newEnv(t)
	a := e.inMusic(e.file(e.master, "a.mp3"))
	e.music.AddPlaylist(model.Playlist{ID: "p1", Name: "Warmup", Editable: true}, a.MusicID)
	e.music.AddPlaylist(model.Playlist{ID: "p2", Name: "Peak", Editable: true})
	e.music.AddPlaylist(model.Playlist{ID: "p3", Name: "Smart", Editable: false})
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	m := libraryWith(t, e)

	openPlaylists(t, m)
	if m.dialog == nil {
		t.Fatal("p did not open the dialog")
	}
	view := m.View().Content
	for _, want := range []string{"Playlists · Artist – Title", "[x] Warmup", "[ ] Peak", "space toggle"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Smart") {
		t.Error("view lists the non-editable playlist")
	}
	var order []string
	for _, it := range m.dialog.list.Items() {
		order = append(order, it.FilterValue())
	}
	peak, warmup := slices.Index(order, "Peak"), slices.Index(order, "Warmup")

	// Toggle Peak on and Warmup off; space must not pause, and nothing is
	// written yet.
	feed(t, m, key("down"))
	if m.dialog.list.Index() != 1 {
		t.Fatal("down did not move")
	}
	for _, i := range []int{peak, warmup} {
		m.dialog.list.Select(i)
		if msgs := feed(t, m, key("space")); len(msgs) != 0 {
			t.Fatalf("toggle sent %v", msgs)
		}
	}
	view = m.View().Content
	if !strings.Contains(view, "[x] Peak") || !strings.Contains(view, "[ ] Warmup") || !strings.Contains(view, "esc save") {
		t.Errorf("toggles not shown:\n%s", view)
	}
	if n := len(e.music.CallsOf(music.OpPlAdd)) + len(e.music.CallsOf(music.OpPlRemove)); n != 0 {
		t.Fatalf("%d writes before closing", n)
	}

	// PlaylistsChanged leaves the picks alone.
	if cmd := m.handleEvent(events.PlaylistsChanged{}); cmd != nil {
		t.Fatal("PlaylistsChanged sent a command")
	}
	if !strings.Contains(m.View().Content, "[x] Peak") {
		t.Error("PlaylistsChanged reset the picks")
	}

	// esc saves the picks in one call.
	res, ok := closePlaylists(t, m)
	if !ok || res.Err != nil || res.Promoted || res.ID != a.ID {
		t.Fatalf("save = %+v, %v", res, ok)
	}
	feed(t, m, res)
	if !slices.Equal(e.music.Members("p2"), []string{a.MusicID}) || len(e.music.Members("p1")) != 0 {
		t.Fatalf("p1 %v, p2 %v", e.music.Members("p1"), e.music.Members("p2"))
	}

	// Picks that end where they started save nothing.
	openPlaylists(t, m)
	feed(t, m, key("space"))
	feed(t, m, key("space"))
	if _, ok := closePlaylists(t, m); ok {
		t.Error("an unchanged dialog saved")
	}

	// A failed save shows in the status line.
	e.music.Fail(music.OpPlAdd, errors.New("boom"))
	openPlaylists(t, m)
	m.dialog.list.Select(warmup)
	feed(t, m, key("space"))
	res, ok = closePlaylists(t, m)
	if !ok || res.Err == nil {
		t.Fatalf("failing save = %+v, %v", res, ok)
	}
	feed(t, m, res)
	if !strings.Contains(m.status, "boom") {
		t.Errorf("status = %q", m.status)
	}
}

func TestPlaylistDialogFilter(t *testing.T) {
	e := newEnv(t)
	a := e.inMusic(e.file(e.master, "a.mp3"))
	for _, n := range []string{"Warmup", "Peak", "Closing"} {
		e.music.AddPlaylist(model.Playlist{ID: n, Name: n, Editable: true})
	}
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	m := libraryWith(t, e)
	openPlaylists(t, m)

	// Typing the filter must not close the dialog on p or q.
	for _, k := range []string{"/", "p", "e", "a"} {
		// Feed the filter results back, as the program would.
		if fm, ok := find[list.FilterMatchesMsg](feed(t, m, key(k))); ok {
			feed(t, m, fm)
		}
	}
	if m.dialog == nil {
		t.Fatal("typing the filter closed the dialog")
	}
	view := m.View().Content
	if !strings.Contains(view, "/pea") || strings.Contains(view, "Warmup") {
		t.Fatalf("filter not applied:\n%s", view)
	}
	feed(t, m, tea.KeyPressMsg{Code: tea.KeyEnter}) // accept the filter
	feed(t, m, key("space"))
	if !slices.Equal(m.dialog.chosen(), []string{"Peak"}) {
		t.Fatalf("space on the filtered row picked %v", m.dialog.chosen())
	}

	// esc clears the filter first, then closes and saves.
	feed(t, m, key("esc"))
	if m.dialog == nil || !strings.Contains(m.View().Content, "Warmup") {
		t.Fatal("esc did not just clear the filter")
	}
	res, ok := closePlaylists(t, m)
	if !ok || res.Err != nil {
		t.Fatalf("save = %+v, %v", res, ok)
	}
	if !slices.Contains(e.music.Members("Peak"), a.MusicID) {
		t.Fatal("track not added to Peak")
	}
}

func TestPlaylistDialogHalfPage(t *testing.T) {
	up := tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	down := tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
	for _, n := range []int{0, 1, 8, 30} { // empty, single, one page, several pages
		var c app.PlaylistChoices
		for i := range n {
			c.Playlists = append(c.Playlists, model.Playlist{ID: fmt.Sprint(i), Name: fmt.Sprint("List ", i)})
		}
		d := newPlaylistDialog(model.Track{}, c)
		d.layout(80, 20)
		half, last := max(d.list.Paginator.PerPage/2, 1), max(n-1, 0)
		press := func(k tea.KeyPressMsg, want int) {
			t.Helper()
			d.update(k)
			if got := d.list.Index(); got != want {
				t.Fatalf("%d playlists, %s: cursor %d, want %d", n, k, got, want)
			}
		}
		press(up, 0)
		for at := 0; at < last; {
			at = min(at+half, last)
			press(down, at)
		}
		press(down, last)
		press(up, max(last-half, 0))
	}
}

func TestPlaylistDialogQClosesNotQuits(t *testing.T) {
	e := newEnv(t)
	e.inMusic(e.file(e.master, "a.mp3"))
	m := libraryWith(t, e)
	openPlaylists(t, m)
	_, cmd := m.Update(key("q"))
	if m.dialog != nil || cmd != nil {
		t.Fatalf("q: dialog %v, cmd %v; want closed and no quit", m.dialog, cmd)
	}
}

// p on a master track not in Music opens the dialog like any other; saving
// adds the track to Music and then to the playlist.
func TestPlaylistDialogTrackNotInMusic(t *testing.T) {
	e := newEnv(t)
	tr := e.file(e.master, "a.mp3")
	e.music.AddPlaylist(model.Playlist{ID: "p1", Name: "Warmup", Editable: true})
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	m := libraryWith(t, e)
	openPlaylists(t, m)
	if m.dialog == nil {
		t.Fatalf("p did not open the dialog (status %q)", m.status)
	}
	feed(t, m, key("space"))
	res, ok := closePlaylists(t, m)
	if !ok || res.Err != nil {
		t.Fatalf("save = %+v, %v", res, ok)
	}
	mid := e.lib.Get(tr.ID)[0].MusicID
	if mid == "" || !slices.Equal(e.music.Members("p1"), []string{mid}) {
		t.Fatalf("p1 = %v, MusicID %q", e.music.Members("p1"), mid)
	}
}

func TestPlaylistDialogEmpty(t *testing.T) {
	e := newEnv(t)
	e.inMusic(e.file(e.master, "a.mp3"))
	m := libraryWith(t, e)
	openPlaylists(t, m)
	if v := m.View().Content; !strings.Contains(v, "No editable playlists in Music.") {
		t.Errorf("view:\n%s", v)
	}
}

// Closing the dialog on an inbox track with playlists picked promotes it
// and adds it to them, in one call.
func TestPlaylistDialogPromotesInboxTrack(t *testing.T) {
	e := newEnv(t)
	e.music.AddPlaylist(model.Playlist{ID: "p1", Name: "Warmup", Editable: true})
	e.music.AddPlaylist(model.Playlist{ID: "p2", Name: "Peak", Editable: true})
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	c := e.file(e.inbox, "c.mp3")
	d := e.file(e.inbox, "d.mp3")
	m := libraryWith(t, e)
	feed(t, m, key("i"))
	reload(t, m)
	m.setCursor(slices.IndexFunc(m.tracks, func(t model.Track) bool { return t.ID == c.ID }))

	openPlaylists(t, m)
	if m.dialog == nil {
		t.Fatal("p did not open the dialog on an inbox track")
	}
	if strings.Contains(m.View().Content, "esc promote") {
		t.Error("esc says promote before anything is picked")
	}
	feed(t, m, key("down")) // Peak
	if msgs := feed(t, m, key("space")); len(msgs) != 0 {
		t.Fatalf("toggle on an inbox track wrote: %v", msgs)
	}
	if !strings.Contains(m.View().Content, "esc promote") {
		t.Errorf("hints do not say esc promotes:\n%s", m.View().Content)
	}

	res, ok := closePlaylists(t, m)
	if !ok || res.Err != nil || !res.Promoted || res.ID != c.ID {
		t.Fatalf("save = %+v, %v", res, ok)
	}
	feed(t, m, res)
	tr := e.app.Tracks([]model.TrackID{c.ID})[0]
	if tr.Role != model.Master || tr.MusicID == "" {
		t.Fatalf("track = %+v", tr)
	}
	if !slices.Equal(e.music.Members("p2"), []string{tr.MusicID}) || len(e.music.Members("p1")) != 0 {
		t.Errorf("members p1 %v, p2 %v", e.music.Members("p1"), e.music.Members("p2"))
	}
	// The cursor keeps its row: it lands on the track that followed.
	reload(t, m)
	if m.selected() != d.ID {
		t.Errorf("selected %d, want %d", m.selected(), d.ID)
	}
}

func find2[T any](t *testing.T, msgs []tea.Msg) T {
	t.Helper()
	v, ok := find[T](msgs)
	if !ok {
		t.Fatalf("no %T in %v", v, msgs)
	}
	return v
}

// p on an inbox track that cannot be promoted only sets the status line.
func TestPlaylistDialogRefusesUnpromotable(t *testing.T) {
	e := newEnv(t)
	e.file(e.master, "taken.mp3")
	e.file(e.inbox, "taken.mp3")
	m := libraryWith(t, e)
	feed(t, m, key("i"))
	reload(t, m)
	r, ok := find[PlaylistChoicesResult](feed(t, m, key("p")))
	if !ok {
		t.Fatal("p read no choices")
	}
	if msgs := feed(t, m, r); len(msgs) != 0 || m.dialog != nil {
		t.Fatalf("p on a collision opened the dialog: %v", msgs)
	}
	if !strings.Contains(m.status, "already exists in master") {
		t.Errorf("status = %q", m.status)
	}
}

// A playlist Music could not read shows its error in the dialog and cannot
// be ticked; the rest of the dialog still works.
func TestPlaylistDialogUnreadablePlaylist(t *testing.T) {
	e := newEnv(t)
	e.inMusic(e.file(e.master, "a.mp3"))
	e.music.AddPlaylist(model.Playlist{ID: "x1", Name: "Broken", Editable: true, Err: "Can't get object. (-1728)"})
	e.music.AddPlaylist(model.Playlist{ID: "p1", Name: "Warmup", Editable: true})
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	m := libraryWith(t, e)
	openPlaylists(t, m)
	if m.dialog == nil {
		t.Fatalf("p did not open the dialog (status %q)", m.status)
	}
	if v := m.View().Content; !strings.Contains(v, "[!] Broken") || !strings.Contains(v, "Can't get object. (-1728)") || !strings.Contains(v, "[ ] Warmup") {
		t.Errorf("view:\n%s", v)
	}
	feed(t, m, key("space")) // on Broken: nothing to tick
	feed(t, m, key("down"))
	feed(t, m, key("space"))
	res, ok := closePlaylists(t, m)
	if !ok || res.Err != nil {
		t.Fatalf("save = %+v, %v", res, ok)
	}
	if len(e.music.Members("x1")) != 0 || len(e.music.Members("p1")) != 1 {
		t.Fatalf("x1 = %v, p1 = %v", e.music.Members("x1"), e.music.Members("p1"))
	}
}

func TestOrphansFilter(t *testing.T) {
	e := newEnv(t)
	a := e.inMusic(e.file(e.master, "a.mp3"))
	b := e.inMusic(e.file(e.master, "b.mp3"))
	c := e.file(e.master, "c.mp3") // not in Music
	e.file(e.inbox, "d.mp3")
	e.music.AddPlaylist(model.Playlist{ID: "p1", Name: "Warmup", Editable: true}, a.MusicID)
	e.music.AddPlaylist(model.Playlist{ID: "p2", Name: "Smart"}, a.MusicID, b.MusicID)
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	m := libraryWith(t, e)

	press := func(k string) {
		t.Helper()
		loaded, ok := find[libraryLoaded](feed(t, m, key(k)))
		if !ok || loaded.err != nil {
			t.Fatalf("%s: load = %+v", k, loaded)
		}
		feed(t, m, loaded)
	}
	listed := func(what string, want ...model.TrackID) {
		t.Helper()
		var got []model.TrackID
		for _, tr := range m.tracks {
			got = append(got, tr.ID)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: tracks = %v, want %v", what, got, want)
		}
	}

	press("o")
	listed("o", b.ID, c.ID)
	if !strings.Contains(m.View().Content, "In no playlist · 2 tracks") {
		t.Error("view does not name the filter")
	}

	// The inbox ignores the filter, which is still on when coming back.
	press("i")
	if len(m.tracks) != 1 {
		t.Fatalf("inbox lists %d tracks, want 1", len(m.tracks))
	}
	if msgs := feed(t, m, key("o")); len(msgs) != 0 {
		t.Fatalf("o in the inbox sent %v", msgs)
	}
	press("i")
	listed("back from the inbox", b.ID, c.ID)

	// A track added to a playlist leaves the list on PlaylistsChanged.
	noErr(t, "set", run[SetPlaylistsResult](t, SetPlaylists(e.ctx, e.app, b.ID, []string{"p1"})).Err)
	loaded, ok := find[libraryLoaded](exec(m.handleEvent(events.PlaylistsChanged{})))
	if !ok {
		t.Fatal("PlaylistsChanged did not reload")
	}
	feed(t, m, loaded)
	listed("after adding b", c.ID)

	press("o")
	listed("o again", a.ID, b.ID, c.ID)
}

func TestOrphansWaitsForPlaylists(t *testing.T) {
	e := newEnv(t)
	a := e.inMusic(e.file(e.master, "a.mp3"))
	e.file(e.master, "b.mp3")
	e.music.AddPlaylist(model.Playlist{ID: "p1", Name: "Warmup", Editable: true}, a.MusicID)
	m := libraryWith(t, e)

	// Playlists not read yet: the whole list, marked as loading.
	loaded, _ := find[libraryLoaded](feed(t, m, key("o")))
	tick, ok := find[spinner.TickMsg](feed(t, m, loaded))
	if !ok {
		t.Fatal("loading did not start the spinner")
	}
	if v := m.View().Content; !strings.Contains(v, "Library · 2 tracks") || !strings.Contains(v, "loading playlists") {
		t.Fatalf("title while loading:\n%s", v)
	}

	// A failed read says why, and the spinner stops.
	e.music.SetRunning(false)
	if run[RefreshResult](t, Refresh(e.ctx, e.app)).Err == nil {
		t.Fatal("refresh worked with Music closed")
	}
	if v := m.View().Content; strings.Contains(v, "loading playlists") || !strings.Contains(v, "cannot filter by playlist") {
		t.Fatalf("title after a failed read:\n%s", v)
	}
	if _, cmd := m.Update(tick); cmd != nil || m.spinning {
		t.Error("spinner kept ticking after a failed read")
	}

	// Once they are read the list narrows by itself.
	e.music.SetRunning(true)
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	loaded, ok = find[libraryLoaded](exec(m.handleEvent(events.PlaylistsChanged{})))
	if !ok {
		t.Fatal("PlaylistsChanged did not reload")
	}
	feed(t, m, loaded)
	if v := m.View().Content; !strings.Contains(v, "In no playlist · 1 tracks") || strings.Contains(v, "loading playlists") {
		t.Fatalf("title once loaded:\n%s", v)
	}
}

func TestOrphansKeepsClosestTrack(t *testing.T) {
	e := newEnv(t)
	var trs []model.Track
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		trs = append(trs, e.inMusic(e.fileWith(n+".mp3", model.TagSummary{Title: n, Artist: n})))
	}
	// Left in no playlist: a, b and f.
	e.music.AddPlaylist(model.Playlist{ID: "p1", Name: "Warmup", Editable: true},
		trs[2].MusicID, trs[3].MusicID, trs[4].MusicID)
	noErr(t, "refresh", run[RefreshResult](t, Refresh(e.ctx, e.app)).Err)
	m := libraryWith(t, e)
	press := func() {
		t.Helper()
		loaded, ok := find[libraryLoaded](feed(t, m, key("o")))
		if !ok {
			t.Fatal("o: no load")
		}
		feed(t, m, loaded)
	}

	// From each row: the track itself, or the closest one left, the
	// following one on a tie.
	for from, want := range []int{0, 1, 1, 5, 5, 5} {
		m.setCursor(from)
		press()
		if len(m.tracks) != 3 || m.selected() != trs[want].ID {
			t.Errorf("o on row %d: cursor on row %d of %d, want track %q", from, m.cursor, len(m.tracks), trs[want].Summary.Title)
		}
		// Showing all again stays on that track.
		press()
		if len(m.tracks) != 6 || m.cursor != want {
			t.Errorf("o again: cursor on row %d of %d, want %d", m.cursor, len(m.tracks), want)
		}
	}
}

// The dialog opens with the cursor on the suggested playlist, in Music's
// order and with nothing ticked, also when that row is on a later page.
func TestPlaylistDialogOpensOnSuggested(t *testing.T) {
	var c app.PlaylistChoices
	for i := range 30 {
		c.Playlists = append(c.Playlists, model.Playlist{ID: fmt.Sprint(i), Name: fmt.Sprintf("list %02d", i), Editable: true})
	}
	for _, height := range []int{12, 60} {
		for _, want := range []int{0, 1, 17, 29} {
			c.Suggested = fmt.Sprint(want)
			d := newPlaylistDialog(model.Track{}, c)
			view := ansi.Strip(d.view(80, height))
			if got := d.list.Index(); got != want {
				t.Errorf("height %d: cursor on %d, want %d", height, got, want)
			}
			if !strings.Contains(view, fmt.Sprintf("[ ] list %02d", want)) {
				t.Errorf("height %d: row %d not shown:\n%s", height, want, view)
			}
			if d.changed() || d.list.Items()[0].FilterValue() != "list 00" {
				t.Error("the suggestion changed the picks or the order")
			}
		}
	}
	c.Suggested = ""
	if d := newPlaylistDialog(model.Track{}, c); d.list.Index() != 0 {
		t.Errorf("no suggestion: cursor on %d", d.list.Index())
	}
}
