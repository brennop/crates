package tags

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"codeberg.org/derat/mpeg"
	"github.com/dhowden/tag"

	"github.com/brennop/crates/model"
)

// Summary reads the tag summary and the audio duration of one MP3 (or the
// tags of a FLAC, whose duration is 0) natively,
// with no process per file. A file with no tags is not an error: it returns
// an empty summary. A tag that cannot be parsed is. Duration is best effort:
// from the Xing header when there is one, otherwise assuming constant
// bitrate; it is 0 when no MPEG-1 Layer III frame is found, and mpv corrects
// it on first play.
func Summary(path string) (model.TagSummary, time.Duration, error) {
	f, err := os.Open(path)
	if err != nil {
		return model.TagSummary{}, 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return model.TagSummary{}, 0, err
	}

	var s model.TagSummary
	m, err := tag.ReadFrom(f)
	switch {
	case errors.Is(err, tag.ErrNoTagsFound):
	case err != nil:
		return model.TagSummary{}, 0, fmt.Errorf("read tags: %w", err)
	default:
		s = summaryOf(m)
		if m.FileType() == tag.FLAC {
			return s, 0, nil // mpv fills it in on first play
		}
	}
	return s, duration(f, fi), nil
}

func summaryOf(m tag.Metadata) model.TagSummary {
	track, _ := m.Track()
	s := model.TagSummary{
		Title:       clean(m.Title()),
		Artist:      clean(m.Artist()),
		Album:       clean(m.Album()),
		AlbumArtist: clean(m.AlbumArtist()),
		TrackNumber: track,
		Year:        m.Year(),
		Genre:       clean(m.Genre()),
		Comment:     clean(m.Comment()),
	}
	raw := m.Raw()
	if isID3v2(m.Format()) {
		s.Comment = id3Comment(raw)
	}
	// ID3v2.3 and 2.4 use four-letter frame IDs, ID3v2.2 three-letter ones;
	// FLAC's Vorbis comments come lowercased.
	s.BPM = parseBPM(rawText(raw, "TBPM", "TBP", "bpm"))
	s.Key = rawText(raw, "TKEY", "TKE", "initialkey", "key")
	return s
}

func isID3v2(f tag.Format) bool {
	return f == tag.ID3v2_2 || f == tag.ID3v2_3 || f == tag.ID3v2_4
}

// id3Comment returns the text of the first comment frame with no
// description: the one kid3 calls "Comment" and writes. dhowden/tag's
// Comment() takes the first COMM frame whatever its description, and returns
// the description when there is one, so a file iTunes tagged reads as
// "iTunPGAP" (or "iTunNORM", "iTunSMPB") and edits to the real comment never
// show. Repeated frames come keyed COMM, COMM_0, COMM_1, ... in tag order.
func id3Comment(raw map[string]any) string {
	for _, id := range []string{"COMM", "COM"} {
		for i := -1; ; i++ {
			key := id
			if i >= 0 {
				key = id + "_" + strconv.Itoa(i)
			}
			v, ok := raw[key]
			if !ok {
				break
			}
			if c, ok := v.(*tag.Comm); ok && c.Description == "" {
				return clean(c.Text)
			}
		}
	}
	return ""
}

// rawText returns the first of the named frames that holds text.
func rawText(raw map[string]any, ids ...string) string {
	for _, id := range ids {
		if v, ok := raw[id].(string); ok {
			if v = clean(v); v != "" {
				return v
			}
		}
	}
	return ""
}

// clean trims spaces and the NUL padding and separators some taggers leave.
func clean(s string) string {
	return strings.TrimSpace(strings.Trim(s, "\x00"))
}

// parseBPM reads a TBPM value. The spec says an integer, but taggers write
// decimals, sometimes with a comma. Anything else is unset.
func parseBPM(v string) float64 {
	if v == "" {
		return 0
	}
	n, err := strconv.ParseFloat(strings.Replace(v, ",", ".", 1), 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// duration computes the audio length, skipping a leading ID3v2 tag and a
// trailing ID3v1 tag. It returns 0 when it cannot tell.
func duration(f *os.File, fi os.FileInfo) time.Duration {
	header, err := id3v2Length(f)
	if err != nil {
		return 0
	}
	var footer int64
	if fi.Size() >= mpeg.ID3v1Length {
		buf := make([]byte, 3)
		if _, err := f.ReadAt(buf, fi.Size()-mpeg.ID3v1Length); err == nil && string(buf) == "TAG" {
			footer = mpeg.ID3v1Length
		}
	}
	d, _, err := mpeg.ComputeAudioDuration(f, fi, header, footer)
	if err != nil || d < 0 {
		return 0
	}
	return d
}

// id3v2Length returns the size of the ID3v2 tag at the start of f, header
// and footer included, or 0 if there is none.
func id3v2Length(f *os.File) (int64, error) {
	var h [10]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, nil
		}
		return 0, err
	}
	if !bytes.Equal(h[:3], []byte("ID3")) {
		return 0, nil
	}
	n := int64(h[6]&0x7f)<<21 | int64(h[7]&0x7f)<<14 | int64(h[8]&0x7f)<<7 | int64(h[9]&0x7f)
	n += 10
	if h[5]&0x10 != 0 { // footer present (v2.4)
		n += 10
	}
	return n, nil
}
