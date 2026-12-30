package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/brennop/crates/model"
)

// Saving the playlist dialog's picks can take seconds: an inbox track may
// be encoded, moved into master and added to Music before it goes into a
// playlist. The table does not wait: the inbox track leaves the list when
// the dialog closes, and the title line shows what is being saved. A save
// that fails before the promote puts the row back.

// playlistSave is one dialog's picks on their way to Music.
type playlistSave struct {
	id       model.TrackID
	name     string // "artist – title"
	to       string // the picked playlists' names
	promotes bool   // the track is leaving the inbox
}

// errorHold is how long a failed save's message stays when something else
// succeeds. Playing the next row would otherwise clear it at once.
const errorHold = 8 * time.Second

// startSave records d's picks as being saved and takes an inbox track off
// the list. The caller sends the SetPlaylists.
func (m *Library) startSave(d *playlistDialog) tea.Cmd {
	m.saves = append(m.saves, playlistSave{
		id: d.id, name: d.name, to: strings.Join(d.chosenNames(), ", "), promotes: d.promotes,
	})
	cmd := m.spin()
	// With a mode switch pending, its load drops the row; setTracks here
	// would use up the position it restores.
	if d.promotes && m.modeRestore == nil {
		cmd = tea.Batch(cmd, m.setTracks(m.withoutLeaving(m.tracks)))
	}
	return cmd
}

// withoutLeaving returns ts without the inbox tracks a save is promoting,
// so a reload before the promote is done does not bring them back.
func (m *Library) withoutLeaving(ts []model.Track) []model.Track {
	if len(m.saves) == 0 {
		return ts
	}
	// A copy: ts may be m.tracks, which setTracks still reads.
	return slices.DeleteFunc(slices.Clone(ts), func(t model.Track) bool {
		return t.Role == model.Inbox && slices.ContainsFunc(m.saves, func(s playlistSave) bool {
			return s.promotes && s.id == t.ID
		})
	})
}

// playlistsSaved ends a save. For an inbox track it reloads: that puts the
// row back if the promote failed, and drops a load that was read before
// the promote.
func (m *Library) playlistsSaved(r SetPlaylistsResult) tea.Cmd {
	var s playlistSave
	if i := slices.IndexFunc(m.saves, func(s playlistSave) bool { return s.id == r.ID }); i >= 0 {
		s = m.saves[i]
		m.saves = slices.Delete(m.saves, i, i+1)
	}
	switch {
	case r.Err == nil:
		m.clearStatus()
	case r.Promoted:
		m.holdStatus(fmt.Sprintf("%s is in the library, but its playlists were not all saved: %s", s.name, r.Err))
	case s.promotes:
		m.holdStatus(fmt.Sprintf("%s is back in the inbox: %s", s.name, r.Err))
	default:
		m.holdStatus("playlists: " + r.Err.Error())
	}
	if s.promotes {
		return m.load()
	}
	return nil
}

// holdStatus shows an error that clearStatus keeps for errorHold.
func (m *Library) holdStatus(s string) {
	m.status, m.holdUntil = s, time.Now().Add(errorHold)
}

// clearStatus drops the last error after something succeeded, unless it is
// a failed save's that has not been up long enough to read.
func (m *Library) clearStatus() {
	if time.Now().Before(m.holdUntil) {
		return
	}
	m.status = ""
}

// savesView is the saves' part of the title line: the spinner and the track
// being saved, or how many.
func (m *Library) savesView() string {
	var what string
	switch n := len(m.saves); {
	case n == 0:
		return ""
	case n > 1:
		what = fmt.Sprintf("saving playlists of %d tracks", n)
	case m.saves[0].promotes:
		what = "moving " + m.saves[0].name + " to " + m.saves[0].to
	default:
		what = "saving playlists of " + m.saves[0].name
	}
	return statusStyle.Render(m.spinner.View() + " " + what)
}
