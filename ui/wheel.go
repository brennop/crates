package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// wheelInterval is the most often a wheel message reaches the model: about
// one 60 Hz frame.
const wheelInterval = 16 * time.Millisecond

// wheelMsg is the wheel notches that came in since the last one, summed.
// Down is positive.
type wheelMsg struct {
	Rows int
}

// WheelFilter coalesces mouse wheel events. Bubble Tea redraws the whole
// screen after every message, and a trackpad flick (with momentum) sends
// notches faster than the Library can redraw, so they queued up and the
// list kept scrolling long after the finger stopped. The filter sums the
// notches and lets at most one wheelMsg through per wheelInterval. It is
// the pattern Charm's Crush uses (internal/ui/model/filter.go).
//
// Pass its Filter to tea.WithFilter.
type WheelFilter struct {
	rows int
	last time.Time
	now  func() time.Time
}

func NewWheelFilter() *WheelFilter { return &WheelFilter{now: time.Now} }

func (f *WheelFilter) Filter(_ tea.Model, msg tea.Msg) tea.Msg {
	w, ok := msg.(tea.MouseWheelMsg)
	if !ok {
		return msg
	}
	var d int
	switch w.Button {
	case tea.MouseWheelUp:
		d = -1
	case tea.MouseWheelDown:
		d = 1
	default:
		return nil
	}
	if f.rows*d < 0 { // turned around: drop what was going the other way
		f.rows = 0
	}
	f.rows += d
	now := f.now()
	if now.Sub(f.last) < wheelInterval {
		return nil
	}
	f.last = now
	out := wheelMsg{Rows: f.rows}
	f.rows = 0
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
