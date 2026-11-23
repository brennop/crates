package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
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
	status    string // last error, shown in the status line

	sortBy int  // index into sortOrders
	inbox  bool // the table lists the inbox tracks instead of master

	dialog *playlistDialog // nil when closed

	// toPlaylists holds the playlists a promoted track goes into once the
	// reconciler has added it to Music and it has a Music ID.
	toPlaylists map[model.TrackID][]string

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

// Zone IDs for clicks.
const (
	zoneTable = "table"
	zoneBar   = "bar"
)

func (m *Library) Init() tea.Cmd {
	return tea.Batch(WaitForEvent(m.bus), m.load())
}

// load queries the master (or inbox) tracks in the current sort order and
// reads them in one go.
func (m *Library) load() tea.Cmd {
	m.gen++
	gen, ctx, a, field := m.gen, m.ctx, m.app, sortOrders[m.sortBy].field
	role := model.Master
	if m.inbox {
		role = model.Inbox
	}
	return func() tea.Msg {
		ids, err := a.Query(ctx, app.Filter{Role: &role}, app.Sort{Field: field})
		if err != nil {
			return libraryLoaded{gen: gen, err: err}
		}
		return libraryLoaded{gen: gen, tracks: a.Tracks(ids)}
	}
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
			closed, cmd := m.dialog.update(m.ctx, m.app, msg)
			if closed {
				d := m.dialog
				m.dialog = nil
				if pids := d.chosen(); d.promote && len(pids) > 0 {
					return m, tea.Batch(cmd, m.promoteTo(d.id, pids))
				}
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
			return m, m.openDialog()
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
			m.inbox = !m.inbox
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
		return m, m.setTracks(msg.tracks)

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
			m.status = ""
		}
		return m, nil
	case ClearQueueResult:
		if msg.Err != nil {
			m.status = "stop: " + msg.Err.Error()
		}
		return m, nil
	case playlistDialogLoaded:
		if m.dialog != nil {
			cmd := m.dialog.loaded(msg)
			m.dialog.layout(m.width, m.height)
			return m, cmd
		}
		return m, nil
	case AddToPlaylistResult:
		m.playlistWritten(msg.IDs, msg.PlaylistID, true, msg.Err)
		return m, nil
	case RemoveFromPlaylistResult:
		m.playlistWritten(msg.IDs, msg.PlaylistID, false, msg.Err)
		return m, nil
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
			m.status = ""
		}
		return m, nil
	case TogglePauseResult:
		if msg.Err != nil {
			m.status = "pause: " + msg.Err.Error()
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
		return tea.Batch(m.load(), m.addPromoted(e.Tracks))
	case events.LibraryLoaded, events.TrackRemoved:
		return m.load()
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
	case events.PlaylistsChanged:
		if m.dialog != nil {
			return m.dialog.load(m.app)
		}
	}
	return nil
}

// openDialog opens the playlist dialog on the selected track.
func (m *Library) openDialog() tea.Cmd {
	i := m.cursor
	if i < 0 || i >= len(m.tracks) {
		return nil
	}
	t := m.tracks[i]
	if t.Role == model.Inbox {
		// Refuse now rather than after the playlists are picked.
		if err := m.app.CheckPromote(t.ID); err != nil {
			m.status = "promote: " + err.Error()
			return nil
		}
	} else if err := m.app.CheckPlaylists(t.ID); err != nil {
		m.status = "playlists: " + err.Error()
		return nil
	}
	m.dialog = newPlaylistDialog(t)
	m.dialog.promote = t.Role == model.Inbox
	m.dialog.layout(m.width, m.height)
	return tea.Batch(m.dialog.load(m.app), m.spin())
}

// delete deletes track id, remembering its row so the cursor stays there
// (on the following track) after the reload.
func (m *Library) delete(id model.TrackID) tea.Cmd {
	if id == 0 {
		return nil
	}
	for i, t := range m.tracks {
		if t.ID == id {
			m.afterDelete = deletedRow{id: id, row: i}
			break
		}
	}
	return Delete(m.ctx, m.app, []model.TrackID{id})
}

// promote moves track id into master. Like delete, it remembers the row so
// the cursor stays there once the track leaves the inbox list.
func (m *Library) promote(id model.TrackID) tea.Cmd {
	if id == 0 {
		return nil
	}
	m.afterDelete = deletedRow{id: id, row: m.cursor}
	return Promote(m.ctx, m.app, []model.TrackID{id})
}

// promoteTo promotes track id and, once it is in Music, adds it to the
// playlists pids.
func (m *Library) promoteTo(id model.TrackID, pids []string) tea.Cmd {
	if m.toPlaylists == nil {
		m.toPlaylists = map[model.TrackID][]string{}
	}
	m.toPlaylists[id] = pids
	return m.promote(id)
}

// addPromoted adds the tracks in ts that promoteTo is waiting on, and that
// now have a Music ID, to their playlists.
func (m *Library) addPromoted(ts []model.Track) tea.Cmd {
	var cmds []tea.Cmd
	for _, t := range ts {
		pids, ok := m.toPlaylists[t.ID]
		if !ok || t.MusicID == "" || t.Role != model.Master {
			continue
		}
		delete(m.toPlaylists, t.ID)
		for _, pid := range pids {
			cmds = append(cmds, AddToPlaylist(m.ctx, m.app, []model.TrackID{t.ID}, pid))
		}
	}
	return tea.Batch(cmds...)
}

// promoted reports a promote's collision or failure in the status line. The
// row itself goes away through the TracksChanged event's reload. A track
// that was not promoted goes into no playlist.
func (m *Library) promoted(sum app.PromoteSummary) {
	for _, c := range sum.Collisions {
		delete(m.toPlaylists, c.Inbox)
	}
	for _, f := range sum.Failures {
		delete(m.toPlaylists, f.ID)
	}
	switch {
	case len(sum.Collisions) > 0:
		m.status = "promote: " + model.ErrCollision{Name: sum.Collisions[0].Name, Existing: sum.Collisions[0].Existing}.Error()
	case len(sum.Failures) > 0:
		m.status = "promote: " + sum.Failures[0].Err.Error()
	default:
		m.status = ""
	}
}

// deleted reports a delete's failures in the status line. The row itself
// goes away through the TrackRemoved event's reload.
func (m *Library) deleted(sum app.DeleteSummary) {
	switch n := len(sum.Failures); {
	case n == 0:
		m.status = ""
	case n == 1:
		m.status = "delete: " + sum.Failures[0].Err.Error()
	default:
		m.status = fmt.Sprintf("delete: %d tracks failed: %s", n, sum.Failures[0].Err.Error())
	}
}

// playlistWritten routes a playlist write's result to the dialog, or to
// the status line when the dialog was not waiting on it.
func (m *Library) playlistWritten(ids []model.TrackID, pid string, add bool, err error) {
	if m.dialog != nil && m.dialog.done(ids, pid, add, err) {
		return
	}
	if err != nil {
		m.status = "playlist: " + err.Error()
	}
}

// setTracks replaces the rows, keeping the cursor on the same track when it
// is still listed, and plays whatever ends up selected.
func (m *Library) setTracks(ts []model.Track) tea.Cmd {
	keep := m.selected()
	m.tracks = ts
	cursor, found := 0, false
	for i, t := range ts {
		if t.ID == keep {
			cursor, found = i, true
			break
		}
	}
	if !found && keep != 0 && keep == m.afterDelete.id {
		cursor = max(min(m.afterDelete.row, len(ts)-1), 0)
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
	mark := "  "
	if t.ID == m.player.TrackID && !m.player.Idle {
		mark = "▶ "
		if m.player.Paused {
			mark = "‖ "
		}
	}
	bpm, _ := s.Field(model.FieldBPM)
	key := s.Key
	if c, ok := model.ParseCamelot(key); ok {
		key = c.String()
	}
	row := table.Row{mark + title, s.Artist, s.Genre, key, bpm, clock(t.Duration), oneLine(s.Comment)}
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
	}
	title := titleStyle.Render(fmt.Sprintf("%s · %d tracks", name, len(m.tracks)))
	if s := m.scanView(); s != "" {
		title += s
	}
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
		content = overlay(content, m.dialog.view(m.width, m.height, m.spinner.View()), m.width, m.height)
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
		return statusStyle.Render("stopped")
	}
	return playingLine(m.playingName(), p.Position, p.Duration, m.width, m.zones)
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
	state := "▶"
	if p.Paused {
		state = "‖"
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
