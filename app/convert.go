package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/brennop/crates/analysis"
	"github.com/brennop/crates/model"
	"github.com/brennop/crates/tags"
)

// Apple Music cannot play FLAC, so a FLAC inbox track goes into master as a
// 320 kbps MP3 under the same base name, and the FLAC is discarded once the
// MP3 is in place. The encode runs before the library lock is taken, into a
// private temp dir, so a sweep never sees a half-written file and a crash
// leaves nothing in master.

// isFLAC reports whether path names a FLAC file.
func isFLAC(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".flac")
}

// masterName is the file name an inbox file takes in master.
func masterName(path string) string {
	name := filepath.Base(path)
	if isFLAC(path) {
		return strings.TrimSuffix(name, filepath.Ext(name)) + ".mp3"
	}
	return name
}

// masterSource returns the file to move into master for t, with the size,
// time, tags and duration the master track takes from it: t itself, or for
// a FLAC a fresh MP3 encode of it. cleanup removes the encode's temp dir
// (and the MP3, if it was not moved out); call it when done.
func (a *App) masterSource(ctx context.Context, t model.Track) (src model.Track, cleanup func(), err error) {
	if !isFLAC(t.Path) {
		return t, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "crates-encode-")
	if err != nil {
		return src, nil, err
	}
	cleanup = func() { os.RemoveAll(dir) }
	// kid3-cli skips dotfiles, so the temp keeps the plain name.
	dst := filepath.Join(dir, masterName(t.Path))
	fail := func(err error) (model.Track, func(), error) {
		cleanup()
		return model.Track{}, nil, fmt.Errorf("convert to MP3: %w", err)
	}
	if err := a.encode(ctx, t.Path, dst); err != nil {
		return fail(err)
	}
	frames := flacFrames(t.Summary)
	if err := a.tags.Write(ctx, []string{dst}, frames); err != nil {
		return fail(fmt.Errorf("copy tags: %w", err))
	}
	fi, err := os.Stat(dst)
	if err != nil {
		return fail(err)
	}
	s, d, err := a.tags.Summary(dst)
	if err != nil {
		return fail(err)
	}
	if err := tags.CheckWritten(dst, s, frames); err != nil {
		return fail(fmt.Errorf("copy tags: %w", err))
	}
	return model.Track{Path: dst, Size: fi.Size(), ModTime: fi.ModTime(), Summary: s, Duration: d}, cleanup, nil
}

// flacFrames are the tags ffmpeg would write as TXXX frames (the comment,
// BPM and key), written instead through kid3 as the ID3 frames the rest of
// crates reads.
func flacFrames(s model.TagSummary) []model.FrameChange {
	var ch []model.FrameChange
	if s.Comment != "" {
		ch = append(ch, model.FrameChange{Name: "Comment", Value: s.Comment})
	}
	if s.BPM > 0 {
		ch = append(ch, model.FrameChange{Name: "BPM", Value: strconv.FormatFloat(s.BPM, 'f', -1, 64)})
	}
	if s.Key != "" {
		ch = append(ch, model.FrameChange{Name: "Initial Key", Value: s.Key})
	}
	return ch
}

// errNoFFmpeg: a FLAC cannot be promoted without ffmpeg.
var errNoFFmpeg = errors.New("ffmpeg not found; it is needed to convert FLAC to MP3")

// encodeMP3 encodes src as a 320 kbps CBR MP3 at dst with an ID3v2.3 tag,
// keeping the tags and the cover art. The comment, BPM and key are dropped
// here (ffmpeg would write them as TXXX) and written by masterSource. It
// runs like the analysis jobs: its own process group, killed as a group on
// cancel, under the memory cap, at lower priority and on one thread.
func encodeMP3(ctx context.Context, src, dst string) error {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return errNoFFmpeg
	}
	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error", "-threads", "1",
		"-i", src,
		"-map", "0:a:0", "-map", "0:v?",
		"-c:a", "libmp3lame", "-b:a", "320k", "-c:v", "copy",
		"-map_metadata", "0",
	}
	for _, k := range []string{"comment", "description", "bpm", "tempo", "initialkey", "key"} {
		args = append(args, "-metadata", k+"=")
	}
	args = append(args, "-id3v2_version", "3", "-f", "mp3", "-y", dst)
	_, stderr, err := analysis.RunGroup(ctx, ffmpeg, args...)
	if err != nil {
		if msg := strings.TrimSpace(string(stderr)); msg != "" {
			return fmt.Errorf("ffmpeg: %w: %s", err, msg)
		}
		return fmt.Errorf("ffmpeg: %w", err)
	}
	return nil
}
