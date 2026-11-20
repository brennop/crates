package ui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestWheelFilterCoalesces(t *testing.T) {
	clock := time.Unix(0, 0)
	f := &WheelFilter{now: func() time.Time { return clock }}
	send := func(b tea.MouseButton) tea.Msg { return f.Filter(nil, tea.MouseWheelMsg{Button: b}) }

	if got := send(tea.MouseWheelDown); got != (wheelMsg{Rows: 1}) {
		t.Fatalf("first notch: %v, want 1 row", got)
	}
	// A burst within one frame is held back...
	for range 5 {
		clock = clock.Add(2 * time.Millisecond)
		if got := send(tea.MouseWheelDown); got != nil {
			t.Fatalf("notch inside the interval got through: %v", got)
		}
	}
	// ...and arrives summed with the next one after the interval.
	clock = clock.Add(wheelInterval)
	if got := send(tea.MouseWheelDown); got != (wheelMsg{Rows: 6}) {
		t.Fatalf("after the interval: %v, want 6 rows", got)
	}
	// Turning around drops what was held going the other way.
	clock = clock.Add(time.Millisecond)
	send(tea.MouseWheelDown)
	clock = clock.Add(wheelInterval)
	if got := send(tea.MouseWheelUp); got != (wheelMsg{Rows: -1}) {
		t.Fatalf("turned around: %v, want -1", got)
	}
	// Everything else passes untouched.
	if got := f.Filter(nil, tea.KeyPressMsg{Code: tea.KeyDown}); got != (tea.KeyPressMsg{Code: tea.KeyDown}) {
		t.Fatalf("key changed to %v", got)
	}
}

// A coalesced message scrolls all its rows in one redraw.
func TestWheelMsgScrollsRows(t *testing.T) {
	m := scrollLibrary(t)
	cursor := m.cursor
	feed(t, m, wheelMsg{Rows: 7})
	if m.top != 7*wheelRows || m.cursor != cursor {
		t.Fatalf("top %d cursor %d, want top %d and cursor %d", m.top, m.cursor, 7*wheelRows, cursor)
	}
	feed(t, m, wheelMsg{Rows: -100})
	if m.top != 0 {
		t.Fatalf("top %d, want 0", m.top)
	}
}
