package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	binding "charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/brennop/crates/app"
	"github.com/brennop/crates/config"
	"github.com/brennop/crates/events"
	"github.com/brennop/crates/fsops"
	"github.com/brennop/crates/model"
)

// playDelay is how long the cursor must rest on a row before it plays, so
// scrolling through the list does not load every track it passes.
const playDelay = 150 * time.Millisecond

// Library is the Bubble Tea model: a table of the master tracks, or of the
// inbox tracks after i. The track under the cursor is the one playing.
type Library struct {
	ctx context.Context
	app *app.App
	bus *events.Bus

	table    table.Model   // shows only the rows on screen; see refreshRows
	tracks   []model.Track // every row, in order
	cursor   int           // index into tracks of the selected row
	top      int           // index into tracks of the first row on screen
	zPending bool          // z was pressed; zz centers the cursor
	gPending bool          // g was pressed; gg goes to the top, ge edits the genre
	gen      uint64        // latest library load; older results are dropped

	playSeq   uint64        // bumped on every cursor move; only the latest tick plays
	requested model.TrackID // the track last sent to Play
	player    events.PlayerState
	status    string    // last error, shown in the status line
	holdUntil time.Time // clearStatus keeps status until then; see saves.go

	sortBy int  // index into sortOrders
	inbox  bool // the table lists the inbox tracks instead of master

	// orphans limits the master table to tracks in no editable playlist.
	// The inbox ignores it: its tracks are never in one.
	orphans bool
	// unfiltered is set when orphans is on but the rows are still the whole
	// library, because Music's playlists were not read yet. The
	// PlaylistsChanged that follows the read reloads them.
	unfiltered bool

	// views holds where each mode (keyed by inbox) was left, so i returns
	// to the same track and scroll; modeRestore is the one the pending load
	// puts back, nil when a load should keep the current selection.
	views       map[bool]viewPos
	modeRestore *viewPos

	dialog *playlistDialog // nil when closed
	saves  []playlistSave  // playlist picks still being saved; see saves.go

	analysis *analysisPanel // nil when closed; see analysis.go

	// keyGuesses holds the keys analysis found for a track, offered as
	// suggestions when its key is edited.
	keyGuesses map[model.TrackID][]string

	search     *searchPrompt // the / prompt; nil when closed
	lastSearch string        // the pattern n and N repeat

	edit     *editPrompt  // the tag edit in the status line; nil when closed
	token    *tokenPrompt // the Beatport token prompt; nil when closed; see analysis.go
	tagsPath string       // TAGS.md, shown over the table while editing a comment

	piano *pianoPanel // nil when closed; see piano.go
	synth noteSynth   // the piano's sound, made on first open

	confirm     *deleteConfirm // nil when closed
	deleteMode  fsops.Mode     // delete_mode, for the confirm text
	afterDelete deletedRow     // where the cursor goes once a deleted or promoted row is gone

	scan     events.ScanProgress // the latest scan report
	spinner  spinner.Model       // shown while busy; see busy.go
	spinning bool                // a spinner tick is pending

	volumeSeq   uint64 // the latest volume change, so an older volumeHide is ignored
	volumeShown bool   // the volume is on the status line

	selHidden bool // the table's highlight is off: the cursor is scrolled off screen

	zones *zone.Manager // where the table and the bar are on screen, for clicks

	width, height int
	cols          []table.Column // current widths, so row can fill its cells
}

// deletedRow is the last track deleted or promoted out of the table and the
// row it was on.
type deletedRow struct {
	id  model.TrackID
	row int
}

// viewPos is where the cursor and the view were in one mode.
type viewPos struct {
	id       model.TrackID
	row, top int
}

// sortOrder is one step of the s key's cycle: the field Query sorts on and
// the column whose header shows the marker.
type sortOrder struct {
	field string
	col   int
	name  string
}

// sortOrders is the cycle s steps through, in column order.
var sortOrders = []sortOrder{
	{model.FieldTitle, colTitle, "title"},
	{model.FieldArtist, colArtist, "artist"},
	{model.FieldGenre, colGenre, "genre"},
	{model.FieldKey, colKey, "key"},
	{model.FieldBPM, colBPM, "BPM"},
	{"duration", colLength, "length"},
}

// defaultSort is the sortOrders entry the table starts with: artist.
const defaultSort = 1

// libraryLoaded carries a query and the tracks it named, read together.
type libraryLoaded struct {
	gen    uint64
	tracks []model.Track
	err    error

	unfiltered bool // see Library.unfiltered
}

// playTick fires playDelay after a cursor move.
type playTick struct {
	seq uint64
	id  model.TrackID
}

// New builds the model. Its signature matches the newUI hook in the root package.
func New(ctx context.Context, a *app.App, bus *events.Bus) tea.Model {
	cols := columns(100, sortOrders[defaultSort].col)
	t := table.New(
		table.WithColumns(cols),
		table.WithFocused(true),
		table.WithStyles(tableStyles()),
	)
	// g is a prefix (gg, ge), so a lone g must not go to the top.
	t.KeyMap.GotoTop = binding.NewBinding(binding.WithKeys("home"))
	tagsPath, _ := config.TagsPath() // "" leaves the panel off
	zones := zone.New()
	context.AfterFunc(ctx, zones.Close)
	return &Library{
		ctx: ctx, app: a, bus: bus, table: t, cols: cols, sortBy: defaultSort,
		deleteMode: a.Capabilities().DeleteMode, tagsPath: tagsPath,
		spinner: newSpinner(), zones: zones,
	}
}

// volumeStep is how much 9 and 0 change the volume, in percent, as in mpv.
const volumeStep = 2

// volumeShowFor is how long the volume stays on the status line after a change.
const volumeShowFor = 1500 * time.Millisecond

// volumeHide fires volumeShowFor after a volume change.
type volumeHide struct{ seq uint64 }

// Zone IDs for clicks.
const (
	zoneTable = "table"
	zoneBar   = "bar"
)

func (m *Library) Init() tea.Cmd {
	return tea.Batch(WaitForEvent(m.bus), m.load())
}

// load queries the master (or inbox) tracks in the current sort order and
// reads them in one go. Master tracks with no artist are left out.
func (m *Library) load() tea.Cmd {
	m.gen++
	gen, ctx, a, field := m.gen, m.ctx, m.app, sortOrders[m.sortBy].field
	role, orphans := model.Master, m.orphans
	if m.inbox {
		role = model.Inbox
	}
	return func() tea.Msg {
		ids, err := a.Query(ctx, app.Filter{Role: &role}, app.Sort{Field: field})
		if err != nil {
			return libraryLoaded{gen: gen, err: err}
		}
		tracks, unfiltered := a.Tracks(ids), false
		if role == model.Master {
			tracks = withArtist(tracks)
			if orphans {
				if ok, _ := a.PlaylistsLoaded(); ok {
					tracks = inNoPlaylist(a, tracks)
				} else {
					unfiltered = true
				}
			}
		}
		return libraryLoaded{gen: gen, tracks: tracks, unfiltered: unfiltered}
	}
}

// withArtist drops the tracks with no artist, which the master view hides.
func withArtist(tracks []model.Track) []model.Track {
	kept := tracks[:0]
	for _, t := range tracks {
		if strings.TrimSpace(t.Summary.Artist) != "" {
			kept = append(kept, t)
		}
	}
	return kept
}

// inNoPlaylist keeps the tracks that are in none of the playlists the p
// dialog lists. Smart playlists and folders do not count.
func inNoPlaylist(a *app.App, tracks []model.Track) []model.Track {
	kept := tracks[:0]
	for _, t := range tracks {
		ps, err := a.Memberships(t.ID)
		if err != nil {
			continue // the track was removed since the query
		}
		if !slices.ContainsFunc(ps, func(p model.Playlist) bool { return p.Editable }) {
			kept = append(kept, t)
		}
	}
	return kept
}

func (m *Library) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.cols = columns(msg.Width, sortOrders[m.sortBy].col)
		m.table.SetColumns(m.cols)
		m.table.SetWidth(msg.Width)
		m.table.SetHeight(max(msg.Height-2, 3)) // title line and status line
		m.setCursor(m.cursor)                   // cells are padded to the column widths
		m.sizePrompts()
		if m.dialog != nil {
			m.dialog.layout(m.width, m.height)
		}
		return m, nil

	case tea.KeyPressMsg:
		k := libraryKeys
		if binding.Matches(msg, k.ForceQuit) {
			return m, tea.Quit
		}
		if m.dialog != nil {
			closed, cmd := m.dialog.update(msg)
			if closed {
				return m, tea.Batch(cmd, m.closeDialog())
			}
			return m, cmd
		}
		if m.confirm != nil {
			closed, ok := m.confirm.update(msg)
			if !closed {
				return m, nil
			}
			id := m.confirm.id
			m.confirm = nil
			if !ok {
				return m, nil
			}
			return m, m.delete(id)
		}
		if m.search != nil {
			return m, m.searchKey(msg)
		}
		if m.edit != nil {
			return m, m.editKey(msg)
		}
		if m.token != nil {
			return m, m.tokenKey(msg)
		}
		if m.piano != nil {
			return m, m.pianoKey(msg)
		}
		if m.zPending {
			m.zPending = false
			if binding.Matches(msg, k.Center) {
				m.center()
			}
			return m, nil
		}
		if m.gPending {
			m.gPending = false
			switch {
			case binding.Matches(msg, k.Top):
				m.setCursor(0)
				return m, m.selectionMoved()
			case binding.Matches(msg, k.EditGenre):
				m.openEdit(editGenre)
			}
			return m, nil
		}
		switch {
		case binding.Matches(msg, k.Center):
			m.zPending = true
			return m, nil
		case binding.Matches(msg, k.G):
			m.gPending = true
			return m, nil
		case binding.Matches(msg, k.EditTitle):
			m.openEdit(editTitle)
			return m, nil
		case binding.Matches(msg, k.EditArtist):
			m.openEdit(editArtist)
			return m, nil
		case binding.Matches(msg, k.EditComment):
			m.openEdit(editComment)
			return m, nil
		case binding.Matches(msg, k.EditKey):
			m.openEdit(editInitialKey)
			return m, nil
		case binding.Matches(msg, k.Quit):
			return m, tea.Quit
		case binding.Matches(msg, k.Playlists):
			return m, m.playlists()
		case binding.Matches(msg, k.Analyze):
			return m, m.toggleAnalysis()
		case binding.Matches(msg, k.Piano):
			return m, m.openPiano()
		case binding.Matches(msg, k.Spek):
			if id := m.selected(); id != 0 {
				return m, Spek(m.ctx, m.app, id)
			}
			return m, nil
		case binding.Matches(msg, k.Delete):
			if i := m.cursor; i >= 0 && i < len(m.tracks) {
				m.confirm = newDeleteConfirm(m.tracks[i])
			}
			return m, nil
		case binding.Matches(msg, k.DeleteNow):
			return m, m.delete(m.selected())
		case binding.Matches(msg, k.Pause):
			if m.player.TrackID == 0 || m.player.Idle {
				if id := m.selected(); id != 0 {
					m.playSeq++ // void a pending tick for the same track
					m.requested = id
					return m, tea.Sequence(ClearQueue(m.ctx, m.app), Play(m.ctx, m.app, id))
				}
			}
			return m, TogglePause(m.ctx, m.app)
		case binding.Matches(msg, k.VolumeDown):
			return m, AddVolume(m.ctx, m.app, -volumeStep)
		case binding.Matches(msg, k.VolumeUp):
			return m, AddVolume(m.ctx, m.app, volumeStep)
		case binding.Matches(msg, k.Search):
			m.openSearch()
			return m, nil
		case binding.Matches(msg, k.Next):
			return m, m.searchNext(true)
		case binding.Matches(msg, k.Prev):
			return m, m.searchNext(false)
		case binding.Matches(msg, k.Sort):
			m.sortBy = (m.sortBy + 1) % len(sortOrders)
			m.cols = columns(m.width, sortOrders[m.sortBy].col)
			m.table.SetColumns(m.cols)
			return m, m.load() // setTracks keeps the cursor on the same track
		case binding.Matches(msg, k.Inbox):
			m.switchMode()
			return m, m.load()
		case binding.Matches(msg, k.Orphans):
			if m.inbox {
				return m, nil
			}
			if !m.app.Capabilities().MusicEnabled {
				m.status = "playlists: Apple Music is off in the config"
				return m, nil
			}
			m.orphans = !m.orphans
			return m, m.load()
		case binding.Matches(msg, k.Promote):
			if !m.inbox {
				return m, nil
			}
			return m, m.promote(m.selected())
		}
		if m.moveKey(msg) {
			return m, m.selectionMoved()
		}
		return m, nil

	case tea.PasteMsg:
		if m.dialog != nil {
			return m, m.dialog.updateList(msg)
		}
		return m, m.promptUpdate(msg)

	case pianoStarted:
		m.pianoStartedMsg(msg)
		return m, nil

	case pianoLetGo:
		m.pianoLetGoMsg(msg)
		return m, nil

	case tea.KeyReleaseMsg:
		if m.piano != nil {
			m.pianoKeyUp(msg)
		}
		return m, nil

	case tea.KeyboardEnhancementsMsg:
		// The answer to the piano asking for key releases (see View).
		if m.piano != nil && msg.SupportsEventTypes() {
			m.piano.releases = true
		}
		return m, nil

	case libraryLoaded:
		if msg.gen != m.gen {
			return m, nil
		}
		if msg.err != nil {
			m.status = "library: " + msg.err.Error()
			return m, nil
		}
		m.unfiltered = msg.unfiltered
		return m, tea.Batch(m.setTracks(m.withoutLeaving(msg.tracks)), m.spin())

	case playTick:
		if msg.seq != m.playSeq || msg.id == m.requested {
			return m, nil
		}
		m.requested = msg.id
		// Clear first so the queue holds only the selected track; Play alone
		// would keep inserting every track the cursor has visited.
		return m, tea.Sequence(ClearQueue(m.ctx, m.app), Play(m.ctx, m.app, msg.id))

	case PlayResult:
		if msg.Err != nil {
			m.status = "play: " + msg.Err.Error()
			m.requested = 0 // let the next move retry
		} else {
			m.clearStatus()
		}
		return m, nil
	case ClearQueueResult:
		if msg.Err != nil {
			m.status = "stop: " + msg.Err.Error()
		}
		return m, nil
	case PlaylistChoicesResult:
		m.openDialog(msg)
		return m, nil
	case SetPlaylistsResult:
		return m, m.playlistsSaved(msg)
	case DeleteResult:
		m.deleted(msg.Summary)
		return m, nil
	case PromoteResult:
		m.promoted(msg.Summary)
		return m, nil
	case SpekResult:
		if msg.Err != nil && !errors.Is(msg.Err, context.Canceled) {
			m.status = "spek: " + msg.Err.Error()
		}
		return m, nil
	case AnalyzeResult:
		m.analyzed(msg)
		return m, nil
	case SaveBeatportTokenResult:
		return m, m.tokenSaved(msg)
	case WriteTagsResult:
		// The new value shows up through the TracksChanged reload.
		if msg.Err != nil {
			m.status = "edit: " + msg.Err.Error()
		} else {
			m.clearStatus()
		}
		return m, nil
	case TogglePauseResult:
		if msg.Err != nil {
			m.status = "pause: " + msg.Err.Error()
		}
		return m, nil
	case AddVolumeResult:
		if msg.Err != nil {
			m.status = "volume: " + msg.Err.Error()
			return m, nil
		}
		m.volumeSeq++
		m.volumeShown = true
		hide := volumeHide{m.volumeSeq}
		return m, tea.Tick(volumeShowFor, func(time.Time) tea.Msg { return hide })
	case volumeHide:
		if msg.seq == m.volumeSeq {
			m.volumeShown = false
		}
		return m, nil
	case SeekResult:
		if msg.Err != nil {
			m.status = "seek: " + msg.Err.Error()
		}
		return m, nil

	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft || m.mouseBlocked() {
			return m, nil
		}
		if cmd, ok := m.rowClick(msg); ok {
			return m, cmd
		}
		return m, m.seekClick(msg)
	case tea.MouseWheelMsg:
		// Without the WheelFilter (as in tests), one notch at a time.
		if w, ok := NewWheelFilter().Filter(m, msg).(wheelMsg); ok {
			return m.Update(w)
		}
		return m, nil
	case wheelMsg:
		if m.mouseBlocked() {
			// With the mouse on, the terminal sends the wheel here instead
			// of as arrow keys; a dialog or prompt still gets them as keys.
			k := tea.KeyPressMsg{Code: tea.KeyDown}
			if msg.Rows < 0 {
				k.Code = tea.KeyUp
			}
			var cmds []tea.Cmd
			for range abs(msg.Rows) {
				_, cmd := m.Update(k)
				cmds = append(cmds, cmd)
			}
			return m, tea.Batch(cmds...)
		}
		m.scrollBy(msg.Rows * wheelRows)
		return m, nil

	case spinner.TickMsg:
		return m, m.spinTick(msg)

	case events.Event:
		return m, tea.Batch(m.handleEvent(msg), WaitForEvent(m.bus))
	}
	// The dialog list's own messages, such as filter results, and the
	// prompt's, such as a ctrl+v paste.
	if m.dialog != nil {
		return m, m.dialog.updateList(msg)
	}
	return m, m.promptUpdate(msg)
}

func (m *Library) handleEvent(e events.Event) tea.Cmd {
	switch e := e.(type) {
	case events.TracksChanged:
		return m.load()
	case events.LibraryLoaded, events.TrackRemoved:
		return m.load()
	case events.PlaylistsChanged:
		if m.orphans && !m.inbox {
			return m.load()
		}
	case events.ScanProgress:
		m.scan = e
		return m.spin()
	case events.PlayerState:
		m.player = e
		m.refreshRows() // the playing marker moved or changed
	case events.LoadFailed:
		m.status = fmt.Sprintf("cannot play %s: %s", e.Path, e.Reason)
	case events.PlayerDown:
		m.status = "player restarting: " + e.Err.Error()
		m.requested = 0
	case events.Error:
		m.status = e.Op + ": " + e.Err.Error()
	}
	return nil
}

// playlists reads the selected track's playlist choices; the result opens
// the dialog (see openDialog).
func (m *Library) playlists() tea.Cmd {
	id := m.selected()
	if id == 0 {
		return nil
	}
	return PlaylistChoices(m.app, id)
}

// openDialog opens the playlist dialog filled with a PlaylistChoices
// result, or shows why the track's playlists cannot be edited. A result for
// a track no longer listed, or one that arrives while another dialog is
// open, is dropped.
func (m *Library) openDialog(r PlaylistChoicesResult) {
	if r.Err != nil {
		m.status = "playlists: " + r.Err.Error()
		return
	}
	if m.dialog != nil || m.confirm != nil {
		return
	}
	for _, t := range m.tracks {
		if t.ID == r.ID {
			m.dialog = newPlaylistDialog(t, r.Choices)
			m.dialog.layout(m.width, m.height)
			return
		}
	}
}

// closeDialog closes the playlist dialog and saves its picks, if they
// changed. Saving may promote the track or drop it from the orphans, so the
// cursor keeps its row as for P. An inbox track leaves the list at once; see
// saves.go.
func (m *Library) closeDialog() tea.Cmd {
	d := m.dialog
	m.dialog = nil
	if !d.changed() {
		return nil
	}
	if d.promotes || m.orphans {
		m.keepRow(d.id)
	}
	return tea.Batch(m.startSave(d), SetPlaylists(m.ctx, m.app, d.id, d.chosen()))
}

// delete deletes track id, remembering its row so the cursor stays there
// (on the following track) after the reload.
func (m *Library) delete(id model.TrackID) tea.Cmd {
	if id == 0 {
		return nil
	}
	m.keepRow(id)
	return Delete(m.ctx, m.app, []model.TrackID{id})
}

// promote moves track id into master. Like delete, it remembers the row so
// the cursor stays there once the track leaves the inbox list.
func (m *Library) promote(id model.TrackID) tea.Cmd {
	if id == 0 {
		return nil
	}
	m.keepRow(id)
	return Promote(m.ctx, m.app, []model.TrackID{id})
}

// keepRow remembers track id's row, so the cursor stays there (on the
// following track) once id leaves the list.
func (m *Library) keepRow(id model.TrackID) {
	for i, t := range m.tracks {
		if t.ID == id {
			m.afterDelete = deletedRow{id: id, row: i}
			return
		}
	}
}

// promoted reports a promote's collision or failure in the status line. The
// row itself goes away through the TracksChanged event's reload. A track
// that was not promoted goes into no playlist.
func (m *Library) promoted(sum app.PromoteSummary) {
	switch {
	case len(sum.Collisions) > 0:
		m.status = "promote: " + model.ErrCollision{Name: sum.Collisions[0].Name, Existing: sum.Collisions[0].Existing}.Error()
	case len(sum.Failures) > 0:
		m.status = "promote: " + sum.Failures[0].Err.Error()
	default:
		m.clearStatus()
	}
}

// deleted reports a delete's failures in the status line. The row itself
// goes away through the TrackRemoved event's reload.
func (m *Library) deleted(sum app.DeleteSummary) {
	switch n := len(sum.Failures); {
	case n == 0:
		m.clearStatus()
	case n == 1:
		m.status = "delete: " + sum.Failures[0].Err.Error()
	default:
		m.status = fmt.Sprintf("delete: %d tracks failed: %s", n, sum.Failures[0].Err.Error())
	}
}

// switchMode flips between master and inbox, remembering where the cursor
// was so the next load of the other mode, and a later switch back, put it
// where it was left.
func (m *Library) switchMode() {
	if m.views == nil {
		m.views = map[bool]viewPos{}
	}
	m.views[m.inbox] = viewPos{id: m.selected(), row: m.cursor, top: m.top}
	m.inbox = !m.inbox
	p := m.views[m.inbox]
	m.modeRestore = &p
}

// nearest returns the row in ts of the track closest to the cursor in the
// current rows, the following one on a tie. It is 0 when ts has none of them.
func (m *Library) nearest(ts []model.Track) int {
	rows := make(map[model.TrackID]int, len(ts))
	for i, t := range ts {
		rows[t.ID] = i
	}
	for d := range m.tracks {
		for _, i := range []int{m.cursor + d, m.cursor - d} {
			if i < 0 || i >= len(m.tracks) {
				continue
			}
			if row, ok := rows[m.tracks[i].ID]; ok {
				return row
			}
		}
	}
	return 0
}

// setTracks replaces the rows, keeping the cursor on the same track when it
// is still listed, or else on the closest one that is (as when o filters it
// out), and plays whatever ends up selected. After a mode switch
// it puts back the cursor and scroll the mode was left with, or the same
// row if that track is gone.
func (m *Library) setTracks(ts []model.Track) tea.Cmd {
	keep, fallback := m.selected(), m.afterDelete
	cursor := m.nearest(ts)
	if r := m.modeRestore; r != nil {
		m.modeRestore = nil
		keep, m.top = r.id, r.top
		fallback = deletedRow{id: r.id, row: r.row}
		cursor = 0
	}
	m.tracks = ts
	found := false
	for i, t := range ts {
		if t.ID == keep {
			cursor, found = i, true
			break
		}
	}
	if !found && keep != 0 && keep == fallback.id {
		cursor = max(min(fallback.row, len(ts)-1), 0)
	}
	m.setCursor(cursor)
	if m.requested == 0 {
		// Nothing has played yet: the app starts paused, and a reload
		// does not start playback on its own.
		m.playSeq++
		return nil
	}
	return m.selectionMoved()
}

// selectionMoved schedules playback of the selected track. Any tick still
// pending is voided first, so returning to the playing row cancels a move.
func (m *Library) selectionMoved() tea.Cmd {
	m.playSeq++
	id := m.selected()
	if id == 0 || id == m.requested {
		return nil
	}
	seq := m.playSeq
	return tea.Tick(playDelay, func(time.Time) tea.Msg { return playTick{seq: seq, id: id} })
}

func (m *Library) selected() model.TrackID {
	i := m.cursor
	if i < 0 || i >= len(m.tracks) {
		return 0
	}
	return m.tracks[i].ID
}

// row renders t. Each cell carries its own one-space padding, so the Key and
// BPM backgrounds fill the whole cell. The selected row stays untinted: a
// tint's closing reset would clear the selection background for the rest of
// the row.
func (m *Library) row(t model.Track, selected bool) table.Row {
	s := t.Summary
	title := s.Title
	if title == "" {
		title = filepath.Base(t.Path)
	}
	bpm, _ := s.Field(model.FieldBPM)
	key := s.Key
	if c, ok := model.ParseCamelot(key); ok {
		key = c.String()
	}
	row := table.Row{title, s.Artist, s.Genre, key, bpm, clock(t.Duration), oneLine(s.Comment)}
	for i := range row {
		w := 0
		if i < len(m.cols) {
			w = m.cols[i].Width
		}
		row[i] = pad(row[i], w)
	}
	if !selected && len(m.cols) > colBPM {
		if h, ok := keyHue(s.Key); ok {
			row[colKey] = fill(row[colKey], m.cols[colKey].Width, h)
		}
		if s.BPM > 0 {
			row[colBPM] = fill(row[colBPM], m.cols[colBPM].Width, bpmHue(s.BPM))
		}
	}
	return row
}

func (m *Library) View() tea.View {
	name := "Library"
	if m.inbox {
		name = "Inbox"
	} else if m.orphans && !m.unfiltered {
		name = "In no playlist"
	}
	title := titleStyle.Render(fmt.Sprintf("%s · %d tracks", name, len(m.tracks)))
	if s := m.scanView(); s != "" {
		title += s
	}
	title += m.playlistsView()
	title += m.savesView()
	title += statusStyle.Render("sorted by " + sortOrders[m.sortBy].name + " · s to change")
	title = ansi.Truncate(title, m.width, "…")
	content := lipgloss.JoinVertical(lipgloss.Left, title, m.zones.Mark(zoneTable, m.table.View()), m.statusLine())
	// Before the overlays: the compositor that draws them drops the zone
	// markers. Clicks are ignored while a box covers the screen (mouseBlocked).
	content = m.zones.Scan(content)
	if m.edit != nil && strings.TrimSpace(m.edit.vocab) != "" {
		content = overlayBottom(content, m.edit.tagsPanel(m.width), m.height)
	}
	if m.piano != nil {
		content = overlayBottom(content, m.piano.view(m.width), m.height)
	}
	if m.analysis != nil {
		content = overlayTopRight(content, m.analysis.view(m.width, m.spinner.View()), m.width)
	}
	if m.dialog != nil {
		content = overlay(content, m.dialog.view(m.width, m.height), m.width, m.height)
	}
	if m.confirm != nil {
		content = overlay(content, m.confirm.view(m.width, m.deleteMode), m.width, m.height)
	}
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion // clicks on the playing line's bar seek
	v.WindowTitle = "crates"
	if m.piano != nil {
		// Key releases, so held notes sound until let go. Letter keys
		// report them only when sent as escape codes.
		v.KeyboardEnhancements.ReportEventTypes = true
		v.KeyboardEnhancements.ReportAllKeysAsEscapeCodes = true
	}
	return v
}

func (m *Library) statusLine() string {
	if m.search != nil {
		return promptView(m.search.input, m.width)
	}
	if m.edit != nil {
		return promptView(m.edit.input, m.width)
	}
	if m.token != nil {
		return promptView(m.token.input, m.width)
	}
	if m.status != "" {
		return errorStyle.Width(m.width).MaxWidth(m.width).Render(m.status)
	}
	p := m.player
	if p.Idle || p.TrackID == 0 {
		return statusStyle.Render("stopped") + m.volumeView()
	}
	vol := m.volumeView()
	return playingLine(m.playingName(), p.Position, p.Duration, m.width-lipgloss.Width(vol), m.zones) + vol
}

// volumeView is the volume at the end of the status line just after a change,
// else "".
func (m *Library) volumeView() string {
	if !m.volumeShown || m.player == (events.PlayerState{}) {
		return ""
	}
	return lipgloss.NewStyle().Faint(true).Render(fmt.Sprintf("vol %.0f%% ", m.player.Volume))
}

// playingName is what the playing line shows before the times: the state
// and the track.
func (m *Library) playingName() string {
	p := m.player
	name := filepath.Base(p.Path)
	for _, t := range m.tracks {
		if t.ID == p.TrackID {
			name = t.Summary.Artist + " – " + t.Summary.Title
			break
		}
	}
	// The button shows what space does next, as in any player.
	state := "‖"
	if p.Paused {
		state = "▶"
	}
	return state + " " + name
}

// mouseBlocked reports whether clicks are ignored: while a prompt has the
// status line, or a dialog covers the table.
func (m *Library) mouseBlocked() bool {
	return m.search != nil || m.edit != nil || m.token != nil ||
		m.dialog != nil || m.confirm != nil || m.piano != nil
}

// rowClick selects the row a click hit, which then plays like a row reached
// with the keys. ok is false for a click outside the rows.
func (m *Library) rowClick(msg tea.MouseClickMsg) (cmd tea.Cmd, ok bool) {
	z := m.zones.Get(zoneTable)
	_, y := z.Pos(msg)
	if y < 0 {
		return nil, false
	}
	header := z.EndY - z.StartY + 1 - m.table.Height() // the header and its border
	row := m.top + y - header
	if y < header || row >= len(m.tracks) {
		return nil, true // the header, or blank space under the last row
	}
	m.setCursor(row)
	return m.selectionMoved(), true
}

// seekClick seeks to the spot on the playing line's bar that a click hit,
// and does nothing for a click anywhere else.
func (m *Library) seekClick(msg tea.MouseClickMsg) tea.Cmd {
	z := m.zones.Get(zoneBar)
	x, _ := z.Pos(msg)
	if x < 0 || m.player.Duration <= 0 {
		return nil
	}
	frac := (float64(x) + 0.5) / float64(z.EndX-z.StartX+1)
	return Seek(m.ctx, m.app, time.Duration(frac*float64(m.player.Duration)), false)
}

// playingLine renders the status line for a track playing: what plays, then
// the position, a bar and the length on the right. The bar takes all the
// room the name leaves. On a narrow screen, or before the length is known,
// the bar gives way to "position / length". The text is faint on each side
// of the bar, since the bar's colors end in a reset.
// zones, when not nil, marks the bar for clicks.
func playingLine(what string, pos, dur time.Duration, width int, zones *zone.Manager) string {
	l := layoutPlaying(what, pos, dur, width)
	if l.barW == 0 {
		line := fmt.Sprintf("%s  %s / %s", what, clock(pos), clock(dur))
		return statusStyle.Width(width).MaxWidth(width).Render(line)
	}
	what = ansi.Truncate(what, l.nameW, "…")
	gap := strings.Repeat(" ", max(l.nameW-lipgloss.Width(what), 0)+2)
	faint := lipgloss.NewStyle().Faint(true)
	b := bar(l.barW, float64(pos)/float64(dur))
	if zones != nil {
		b = zones.Mark(zoneBar, b)
	}
	line := faint.Render(what+gap+l.at+" ") + b + faint.Render(" "+l.length)
	return lipgloss.NewStyle().Padding(0, 1).Width(width).MaxWidth(width).Render(line)
}

// playLayout sizes the parts of the playing line: the name and the bar
// (0 when there is no bar).
type playLayout struct {
	nameW, barW int
	at, length  string
}

// layoutPlaying sizes the playing line. The name keeps its own width up to
// two fifths of the line; the bar fills the rest.
func layoutPlaying(what string, pos, dur time.Duration, width int) playLayout {
	avail := max(width-2, 0) // padding
	if dur <= 0 || avail < 50 {
		return playLayout{}
	}
	at, length := clock(pos), clock(dur)
	if at == "" {
		at = "0:00" // clock leaves zero blank
	}
	nameW := min(lipgloss.Width(what), avail*2/5)
	barW := avail - nameW - 2 - len(at) - 1 - 1 - len(length)
	return playLayout{
		nameW:  nameW,
		barW:   barW,
		at:     at,
		length: length,
	}
}

// Column indexes.
const (
	colTitle = iota
	colArtist
	colGenre
	colKey
	colBPM
	colLength
	colComments
)

// columns sizes the seven columns to fill width and marks the sorted one
// with "▲". Widths include one space of padding on both sides, which the
// cells carry themselves (see pad) so a tinted background covers it too.
func columns(width, sorted int) []table.Column {
	const p = 2 // padding
	const genre, key, bpm, length = 14 + p, 4 + p, 5 + p, 7 + p
	free := width - genre - key - bpm - length
	titleW := max(free*35/100, 10+p)
	artistW := max(free*25/100, 8+p)
	commentW := max(free-titleW-artistW, 8+p)
	cols := []table.Column{
		{Title: " Title", Width: titleW},
		{Title: " Artist", Width: artistW},
		{Title: " Genre", Width: genre},
		{Title: " Key", Width: key},
		{Title: " BPM", Width: bpm},
		{Title: " Length", Width: length},
		{Title: " Comments", Width: commentW},
	}
	if sorted >= 0 && sorted < len(cols) {
		cols[sorted].Title += " ▲"
	}
	return cols
}

// pad fits s into a cell w wide: a space each side, truncated with "…".
// The table pads the right side out to w.
func pad(s string, w int) string {
	return " " + ansi.Truncate(s, max(w-2, 0), "…")
}

var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Padding(0, 1)
	statusStyle = lipgloss.NewStyle().Faint(true).Padding(0, 1)
	errorStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Padding(0, 1)
)

func tableStyles() table.Styles {
	s := table.DefaultStyles()
	s.Cell = s.Cell.Padding(0) // cells pad themselves; see columns
	s.Header = s.Header.
		Padding(0).
		BorderStyle(lipgloss.NormalBorder()).
		BorderBottom(true).
		BorderForeground(lipgloss.Color("240"))
	s.Selected = s.Selected.
		Foreground(lipgloss.Color("229")).
		Background(lipgloss.Color("57")).
		Bold(false)
	return s
}

// clock formats a duration as m:ss, or h:mm:ss from an hour up; zero is
// blank (not known yet).
func clock(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	s := int(d.Round(time.Second) / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// oneLine folds a multi-line comment onto one row.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
