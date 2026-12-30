package ui

import (
	"fmt"
	"io"

	binding "charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/brennop/crates/app"
	"github.com/brennop/crates/model"
)

// playlistDialog edits the set of Music's editable playlists one track is
// in, with a checkbox each. Toggling only flips a box; closing the dialog
// saves the picks in one SetPlaylists call, which also promotes an inbox
// track. The rows are a list.Model, which brings paging and / to filter by
// name.
type playlistDialog struct {
	id       model.TrackID
	name     string // "artist – title", for the box title
	promotes bool   // saving promotes the track; only labels esc

	list   list.Model
	from   []string        // playlist IDs that held the track on open
	picked map[string]bool // playlist ID → checked
	inner  int             // box width inside border and padding; see layout
}

// playlistItem is one row of the dialog's list.
type playlistItem model.Playlist

func (p playlistItem) FilterValue() string { return p.Name }

func newPlaylistDialog(t model.Track, c app.PlaylistChoices) *playlistDialog {
	d := &playlistDialog{
		id:       t.ID,
		name:     trackName(t),
		promotes: c.Promotes,
		from:     c.Member,
		picked:   map[string]bool{},
	}
	for _, pid := range c.Member {
		d.picked[pid] = true
	}
	items := make([]list.Item, len(c.Playlists))
	for i, p := range c.Playlists {
		items[i] = playlistItem(p)
	}
	l := list.New(items, playlistDelegate{d}, 0, 0)
	l.SetShowTitle(false)
	l.SetShowFilter(false) // view draws the filter line itself, under the box title
	l.SetShowStatusBar(false)
	l.SetShowHelp(false)
	l.DisableQuitKeybindings()
	l.Styles.PaginationStyle = lipgloss.NewStyle()
	l.FilterInput = newPromptInput("/", "", 0)
	for i, p := range c.Playlists {
		if p.ID == c.Suggested {
			l.Select(i) // the order stays Music's
		}
	}
	d.list = l
	return d
}

// playlistDelegate draws a row as a checkbox and the playlist name, with
// the characters a filter matched underlined. A playlist Music could not
// read shows [!] and the error after its name.
type playlistDelegate struct{ d *playlistDialog }

func (playlistDelegate) Height() int                         { return 1 }
func (playlistDelegate) Spacing() int                        { return 0 }
func (playlistDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

func (pd playlistDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	p, ok := item.(playlistItem)
	if !ok {
		return
	}
	box := "[ ]"
	switch {
	case p.Err != "":
		box = "[!]"
	case pd.d.picked[p.ID]:
		box = "[x]"
	}
	// The selected row styles every run with its background, so a run's
	// reset cannot clear it partway along the row.
	base := lipgloss.NewStyle()
	if index == m.Index() {
		base = tableStyles().Selected
	}
	name := lipgloss.StyleRunes(p.Name, m.MatchesForItem(index), base.Underline(true), base)
	if p.Err != "" {
		name += base.Faint(true).Render("  " + p.Err)
	}
	row := fitLine(base.Render(box+" ")+name, m.Width())
	fmt.Fprint(w, base.Width(m.Width()).Render(row))
}

// update handles a key. It reports whether the dialog should close. While
// a filter is being typed every key goes to it, and esc clears a filter
// before it closes the dialog.
func (d *playlistDialog) update(k tea.KeyPressMsg) (bool, tea.Cmd) {
	switch {
	case d.list.SettingFilter():
	case d.list.IsFiltered() && binding.Matches(k, d.list.KeyMap.ClearFilter):
	case binding.Matches(k, dialogKeys.Close):
		return true, nil
	case binding.Matches(k, dialogKeys.Toggle):
		d.toggle()
		return false, nil
	case binding.Matches(k, dialogKeys.HalfPageUp):
		d.move(-max(d.list.Paginator.PerPage/2, 1))
		return false, nil
	case binding.Matches(k, dialogKeys.HalfPageDown):
		d.move(max(d.list.Paginator.PerPage/2, 1))
		return false, nil
	}
	return false, d.updateList(k)
}

// updateList passes msg to the list: its keys, and its own messages such
// as filter results.
func (d *playlistDialog) updateList(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	d.list, cmd = d.list.Update(msg)
	return cmd
}

// move moves the cursor n rows, stopping at the ends of the list. The list
// has whole-page keys only, which do nothing when every row fits.
func (d *playlistDialog) move(n int) {
	last := len(d.list.VisibleItems()) - 1
	d.list.Select(max(min(d.list.Index()+n, last), 0))
}

// toggle flips the selected row's box. A playlist Music could not read
// (its row shows the error) has no box to flip.
func (d *playlistDialog) toggle() {
	if p, ok := d.list.SelectedItem().(playlistItem); ok && p.Err == "" {
		d.picked[p.ID] = !d.picked[p.ID]
	}
}

// chosen lists the checked playlists, in list order.
func (d *playlistDialog) chosen() []string {
	var pids []string
	for _, it := range d.list.Items() {
		if p, ok := it.(playlistItem); ok && d.picked[p.ID] {
			pids = append(pids, p.ID)
		}
	}
	return pids
}

// chosenNames lists the checked playlists' names, in list order.
func (d *playlistDialog) chosenNames() []string {
	var names []string
	for _, it := range d.list.Items() {
		if p, ok := it.(playlistItem); ok && d.picked[p.ID] {
			names = append(names, p.Name)
		}
	}
	return names
}

// changed reports whether the picks differ from the playlists that held
// the track on open.
func (d *playlistDialog) changed() bool {
	n := 0
	for _, picked := range d.picked {
		if picked {
			n++
		}
	}
	if n != len(d.from) {
		return true
	}
	for _, pid := range d.from {
		if !d.picked[pid] {
			return true
		}
	}
	return false
}

// layout fits the box to a width × height screen: its inner width, and the
// list sized to the rows that fit, so paging follows the screen. Call it on
// every change to the screen size, the rows or the filter.
func (d *playlistDialog) layout(width, height int) {
	items := d.list.Items()
	inner := max(lipgloss.Width(d.title()), lipgloss.Width(hints(0, d.hints()...)))
	for _, it := range items {
		w := lipgloss.Width("[x] " + it.FilterValue())
		if p, ok := it.(playlistItem); ok && p.Err != "" {
			w += lipgloss.Width("  " + p.Err)
		}
		inner = max(inner, w)
	}
	d.inner = dialogWidth(inner, width)

	rows := max(height-6, 1) // border, title, blank, blank, hints
	if d.list.FilterState() != list.Unfiltered {
		rows = max(rows-1, 1)
	}
	// Shrink to the rows when they all fit, with no page dots, since the
	// list pads itself to its height.
	fits := len(items) <= rows
	if fits {
		rows = max(len(items), 1)
	}
	d.list.SetShowPagination(!fits)
	d.list.SetSize(d.inner, rows)
}

// view renders the box laid out for a width × height screen.
func (d *playlistDialog) view(width, height int) string {
	d.layout(width, height)
	var lines []string
	switch {
	case len(d.list.Items()) == 0:
		lines = append(lines, dialogHintStyle.Render("No editable playlists in Music."))
	default:
		if d.list.FilterState() != list.Unfiltered {
			lines = append(lines, d.list.FilterInput.View())
		}
		lines = append(lines, d.list.View())
	}
	return dialogBox(d.inner, d.title(), lines, d.hints()...)
}

func (d *playlistDialog) title() string { return "Playlists · " + d.name }

// hints are the keys the dialog's hint line lists, which change while a
// filter is typed or set.
func (d *playlistDialog) hints() []binding.Binding {
	lk := d.list.KeyMap
	switch {
	case d.list.SettingFilter():
		return []binding.Binding{lk.AcceptWhileFiltering, lk.CancelWhileFiltering}
	case d.list.IsFiltered():
		// esc clears the filter, so name another close key.
		clear, close := lk.ClearFilter, dialogKeys.Close
		clear.SetHelp("esc", "clear")
		close.SetHelp("q", "close")
		return []binding.Binding{dialogKeys.Toggle, clear, close}
	}
	close := dialogKeys.Close
	switch {
	case !d.changed():
	case d.promotes:
		close.SetHelp("esc", "promote")
	default:
		close.SetHelp("esc", "save")
	}
	return []binding.Binding{dialogKeys.Toggle, lk.Filter, close}
}
