package tags

import (
	"fmt"
	"strings"

	"github.com/brennop/crates/model"
)

// FieldFrames maps kid3's frame names to the TagSummary fields the native
// reader fills from those frames.
var FieldFrames = map[string]string{
	"Title": model.FieldTitle, "Artist": model.FieldArtist, "Album": model.FieldAlbum,
	"Album Artist": model.FieldAlbumArtist, "Track Number": model.FieldTrackNumber,
	"Date": model.FieldYear, "Genre": model.FieldGenre, "Comment": model.FieldComment,
	"BPM": model.FieldBPM, "Initial Key": model.FieldKey,
}

// fieldOfFrame returns the summary field kid3's frame name feeds, matched
// without regard to case as kid3 does, or "".
func fieldOfFrame(name string) string {
	for n, f := range FieldFrames {
		if strings.EqualFold(n, name) {
			return f
		}
	}
	return ""
}

// WriteMismatchError: kid3 reported a write as done, but the summary read
// back from the file does not show the value written. The native reader and
// kid3 disagree on which frame holds the field (as with the iTunes COMM
// frames), or kid3 saved nothing.
type WriteMismatchError struct {
	Path  string
	Field string // a model.Field* name
	Wrote string
	Got   string
}

func (e *WriteMismatchError) Error() string {
	return fmt.Sprintf("%s: wrote %s %q, but the file reads back %q", e.Path, e.Field, e.Wrote, e.Got)
}

// CheckWritten compares the summary read back from path after a write with
// the changes written to it. It returns a *WriteMismatchError for the first
// summary field whose read-back value is not the one written, so a write that
// did not take shows as an error instead of silently doing nothing. Changes
// to repeated frames (Index > 0) and to frames outside the summary are not
// checked; for a field changed twice, the last change counts.
func CheckWritten(path string, got model.TagSummary, changes []model.FrameChange) error {
	last := map[string]string{} // field -> value written
	var order []string
	for _, c := range changes {
		f := fieldOfFrame(c.Name)
		if f == "" || c.Index != 0 {
			continue
		}
		if _, ok := last[f]; !ok {
			order = append(order, f)
		}
		last[f] = c.Value
	}
	for _, f := range order {
		want := got
		setField(&want, f, clean(last[f]))
		w, _ := want.Field(f)
		g, _ := got.Field(f)
		if w != g {
			return &WriteMismatchError{Path: path, Field: f, Wrote: last[f], Got: g}
		}
	}
	return nil
}
