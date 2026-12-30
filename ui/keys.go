package ui

import (
	"charm.land/bubbles/v2/help"
	binding "charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
)

// Each view matches keys against its bindings, and draws its hints from the
// same bindings, so a hint cannot drift from the key it names. The table's
// own KeyMap covers movement (see moveKey).

func newBinding(help, desc string, keys ...string) binding.Binding {
	return binding.NewBinding(binding.WithKeys(keys...), binding.WithHelp(help, desc))
}

// libraryKeys are the Library's keys outside the prompts and dialogs.
var libraryKeys = struct {
	ForceQuit, Quit, Pause, Search, Next, Prev, Sort binding.Binding
	EditTitle, EditArtist, EditComment, EditKey      binding.Binding
	Playlists, Delete, DeleteNow, Analyze, Inbox     binding.Binding
	Promote, Spek, Piano, Orphans                    binding.Binding
	VolumeDown, VolumeUp                             binding.Binding

	// z and g are prefixes: zz centers, gg goes to the top, ge edits the
	// genre. A lone g must not go to the top (see New).
	Center, G, Top, EditGenre binding.Binding
}{
	ForceQuit: newBinding("ctrl+c", "quit", "ctrl+c"),
	Quit:      newBinding("q", "quit", "q"),
	Pause:     newBinding("space", "pause", "space"),
	Search:    newBinding("/", "search", "/"),
	Next:      newBinding("n", "next match", "n"),
	Prev:      newBinding("N", "previous match", "N"),
	Sort:      newBinding("s", "sort", "s"),

	EditTitle:   newBinding("t", "edit title", "t"),
	EditArtist:  newBinding("a", "edit artist", "a"),
	EditComment: newBinding("c", "edit comment", "c"),
	EditKey:     newBinding("e", "edit key", "e"),

	Playlists: newBinding("p", "playlists", "p"),
	Delete:    newBinding("x", "delete", "x"),
	DeleteNow: newBinding("X", "delete without asking", "X"),
	Analyze:   newBinding("m", "analysis", "m"),
	Inbox:     newBinding("i", "inbox", "i"),
	Promote:   newBinding("P", "promote", "P"),
	Spek:      newBinding("S", "spectrogram", "S"),
	Piano:     newBinding("v", "piano", "v"),
	Orphans:   newBinding("o", "in no playlist", "o"),

	// As in mpv.
	VolumeDown: newBinding("9", "volume down", "9"),
	VolumeUp:   newBinding("0", "volume up", "0"),

	Center:    newBinding("zz", "center", "z"),
	G:         newBinding("g", "prefix", "g"),
	Top:       newBinding("gg", "top", "g"),
	EditGenre: newBinding("ge", "edit genre", "e"),
}

// promptKeys end the / search and tag edit prompts; the textinput handles
// the rest. Erase on an empty line closes the prompt, as in vim.
var promptKeys = struct{ Accept, Cancel, Erase binding.Binding }{
	Accept: newBinding("enter", "accept", "enter"),
	Cancel: newBinding("esc", "cancel", "esc"),
	Erase:  newBinding("backspace", "erase", "backspace"),
}

// confirmKeys answer the delete confirm.
var confirmKeys = struct{ Yes, No binding.Binding }{
	Yes: newBinding("y", "delete", "y", "enter"),
	No:  newBinding("n", "cancel", "n", "esc", "q", "x"),
}

// dialogKeys are the playlist dialog's own keys; the list brings the other
// movement keys and filtering.
var dialogKeys = struct{ Toggle, Close, HalfPageUp, HalfPageDown binding.Binding }{
	Toggle:       newBinding("space", "toggle", "space", "enter"),
	Close:        newBinding("esc", "close", "esc", "p", "q"),
	HalfPageUp:   newBinding("ctrl+u", "half page up", "ctrl+u"),
	HalfPageDown: newBinding("ctrl+d", "half page down", "ctrl+d"),
}

// pianoKeys are the piano panel's keys besides the notes (pianoNotes).
var pianoKeys = struct{ OctaveDown, OctaveUp, Close binding.Binding }{
	OctaveDown: newBinding("z", "octave down", "z"),
	OctaveUp:   newBinding("x", "octave up", "x"),
	Close:      newBinding("v", "close", "v", "esc"),
}

// pianoNote is one key of the piano: the binding and how many semitones
// above the octave's C it plays.
type pianoNote struct {
	key  binding.Binding
	semi int
}

// pianoNotes lay the keyboard out like a web piano: the home row from a
// is the white keys, C to the F an octave up, and the row above holds the
// black keys between them.
var pianoNotes = func() []pianoNote {
	keys := []string{"a", "w", "s", "e", "d", "f", "t", "g", "y", "h", "u", "j", "k", "o", "l", "p", ";", "'"}
	out := make([]pianoNote, len(keys))
	for i, k := range keys {
		out[i] = pianoNote{newBinding(k, noteNames[i%12], k), i}
	}
	return out
}()

// hints renders bindings as one "key desc · key desc" line, dropping the
// ones that do not fit in width (0 for no limit). It is unstyled; the
// caller styles the line.
func hints(width int, bs ...binding.Binding) string {
	h := help.New()
	h.ShortSeparator = " · "
	plain := lipgloss.NewStyle()
	h.Styles = help.Styles{ShortKey: plain, ShortDesc: plain, ShortSeparator: plain, Ellipsis: plain}
	h.SetWidth(width)
	return h.ShortHelpView(bs)
}
