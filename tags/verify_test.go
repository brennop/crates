package tags

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/brennop/crates/internal/fixture"
	"github.com/brennop/crates/model"
)

// iTunes puts iTunPGAP, iTunNORM and iTunSMPB comment frames ahead of the
// comment. The summary must show the comment, not "iTunPGAP".
func TestSummaryITunesComments(t *testing.T) {
	for _, kind := range []fixture.TagKind{fixture.ID3v23, fixture.ID3v24} {
		for _, comment := range []string{"Groovy, Bright", ""} {
			p := filepath.Join(t.TempDir(), "a.mp3")
			o := fixture.Options{Tag: kind, ITunes: true, Summary: model.TagSummary{Title: "T", Comment: comment}}
			if err := os.WriteFile(p, fixture.MP3(o), 0o644); err != nil {
				t.Fatal(err)
			}
			s, _, err := Summary(p)
			if err != nil {
				t.Fatal(err)
			}
			if s.Comment != comment {
				t.Errorf("%v: comment %q, want %q", kind, s.Comment, comment)
			}
		}
	}
}

// Editing and deleting the comment of an iTunes-tagged file through kid3
// shows in the native summary.
func TestWriteITunesComment(t *testing.T) {
	k := realKid3(t)
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "a.mp3")
	o := fixture.Options{Tag: fixture.ID3v23, ITunes: true, Summary: model.TagSummary{Title: "T", Comment: "Old"}}
	if err := os.WriteFile(p, fixture.MP3(o), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"New", ""} {
		ch := []model.FrameChange{{Name: "Comment", Value: v}}
		if err := k.Write(ctx, []string{p}, ch); err != nil {
			t.Fatal(err)
		}
		s, _, err := Summary(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := CheckWritten(p, s, ch); err != nil {
			t.Error(err)
		}
	}
}

func TestCheckWritten(t *testing.T) {
	got := model.TagSummary{Title: "T", Comment: "iTunPGAP", BPM: 124, Year: 2001, TrackNumber: 3}
	ok := [][]model.FrameChange{
		{{Name: "Title", Value: " T "}},
		{{Name: "title", Value: "T"}},
		{{Name: "BPM", Value: "124,0"}},
		{{Name: "Date", Value: "2001-05-02"}},
		{{Name: "Track Number", Value: "3/12"}},
		{{Name: "Comment", Value: "x"}, {Name: "Comment", Value: "iTunPGAP"}},
		{{Name: "Comment", Index: 1, Value: "x"}}, // repeated frames are not checked
		{{Name: "My Custom", Value: "x"}},          // nor frames outside the summary
	}
	for _, ch := range ok {
		if err := CheckWritten("a.mp3", got, ch); err != nil {
			t.Errorf("%v: %v", ch, err)
		}
	}
	bad := [][]model.FrameChange{
		{{Name: "Comment", Value: ""}},
		{{Name: "Comment", Value: "Groovy"}},
		{{Name: "BPM", Value: "125"}},
	}
	for _, ch := range bad {
		var m *WriteMismatchError
		if err := CheckWritten("a.mp3", got, ch); !errors.As(err, &m) {
			t.Errorf("%v: err %v, want a WriteMismatchError", ch, err)
		}
	}
}
