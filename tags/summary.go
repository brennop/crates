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
// an empty summary. A tag that cannot be parsed is. Duration comes from the
// Xing header when there is one; without one it is counted frame by frame,
// since the first frame's bitrate says nothing about a VBR file's length. It
// is 0 when no MPEG Layer III frame is found, and mpv fills it in on first
// play.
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
// trailing ID3v1 tag. A file with a Xing header takes its frame count from
// there. Without one, ComputeAudioDuration assumes constant bitrate from the
// first frame, which for a VBR file can be off by a factor of ten, so the
// frames are counted instead. It returns 0 when it cannot tell.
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
	d, vbr, err := mpeg.ComputeAudioDuration(f, fi, header, footer)
	if err != nil || d < 0 {
		return 0
	}
	if vbr == nil { // no Xing header: d is a constant-bitrate guess
		return countFrames(f, header, fi.Size()-footer)
	}
	return d
}

// maxSyncSearch is how far countFrames looks for the next frame header when
// one does not parse, as far as ComputeAudioDuration looks for the first.
const maxSyncSearch = 8192

// countFrames adds up the play time of the frames between start and end,
// stepping from header to header. Where a header does not parse it searches
// forward byte by byte for the next one; when none is near, it stops and
// returns what it has counted.
func countFrames(f *os.File, start, end int64) time.Duration {
	var total time.Duration
	pos := start
	for pos < end {
		fi, at := nextFrame(f, pos, end)
		if fi == nil {
			break
		}
		size := fi.Size()
		if size <= 0 || at+size > end {
			break
		}
		total += time.Duration(fi.SamplesPerFrame) * time.Second / time.Duration(fi.SampleRate)
		pos = at + size
	}
	return total
}

// nextFrame returns the first frame header at or after pos, within
// maxSyncSearch bytes and before end, and its offset.
func nextFrame(f *os.File, pos, end int64) (*mpeg.FrameInfo, int64) {
	for at := pos; at < pos+maxSyncSearch && at+4 <= end; at++ {
		if fi, err := mpeg.ReadFrameInfo(f, at); err == nil {
			return fi, at
		}
	}
	return nil, 0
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
