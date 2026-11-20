package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brennop/crates/events"
	"github.com/brennop/crates/model"
	"github.com/brennop/crates/pathnorm"
	"github.com/brennop/crates/tags"
)

// flacTags is a FLAC's summary: the comment, BPM and key are the fields
// ffmpeg would write as TXXX, so the fake encode drops them and promote
// must write them itself.
var flacTags = model.TagSummary{Title: "Title", Artist: "Artist", Album: "Album", Comment: "Groovy, Bright", BPM: 124, Key: "8A"}

// fakeEncode stands in for ffmpeg: it writes "mp3 of <src content>" to dst
// and gives it src's tags without the comment, BPM and key. It records the
// sources it encoded.
func (e *env) fakeEncode() *[]string {
	var calls []string
	e.app.encode = func(_ context.Context, src, dst string) error {
		calls = append(calls, src)
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dst, append([]byte("mp3 of "), b...), 0o644); err != nil {
			return err
		}
		s, _, err := e.tags.Summary(src)
		if err != nil {
			return err
		}
		s.Comment, s.BPM, s.Key = "", 0, ""
		e.tags.PutSummary(dst, 2*time.Second, s)
		return nil
	}
	return &calls
}

func TestMasterName(t *testing.T) {
	for in, want := range map[string]string{
		"/in/a.mp3":       "a.mp3",
		"/in/a.flac":      "a.mp3",
		"/in/A.B.FLAC":    "A.B.mp3",
		"/in/flac.mp3":    "flac.mp3",
		"/in/x.flac.flac": "x.flac.mp3",
	} {
		if got := masterName(in); got != want {
			t.Errorf("masterName(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestPromoteFLACConvertsAndDiscards(t *testing.T) {
	e := newEnv(t)
	calls := e.fakeEncode()
	a := e.file(e.inbox, "a.mp3", tagged)
	f := e.file(e.inbox, "Song.flac", flacTags)
	e.app.Enqueue(a.ID, f.ID)

	sum := e.app.Promote(e.ctx, []model.TrackID{f.ID})
	if !slices.Equal(sum.Promoted, []model.TrackID{f.ID}) || len(sum.Collisions)+len(sum.Failures) > 0 {
		t.Fatalf("summary = %+v", sum)
	}
	if !slices.Equal(*calls, []string{f.Path}) {
		t.Fatalf("encoded %v", *calls)
	}
	want := pathnorm.Child(e.master, "Song.mp3")
	got := e.get(f.ID)
	if got.Path != want || got.Role != model.Master {
		t.Fatalf("track = %s %v, want %s master", got.Path, got.Role, want)
	}
	if exists(f.Path) {
		t.Fatal("FLAC not discarded")
	}
	if c := readFile(t, want); c != "mp3 of audio of Song.flac" {
		t.Fatalf("master file = %q", c)
	}
	if got.Summary != flacTags {
		t.Fatalf("summary = %+v, want %+v", got.Summary, flacTags)
	}
	fi, _ := os.Stat(want)
	if got.Size != fi.Size() || got.Duration != 2*time.Second {
		t.Fatalf("size %d duration %v", got.Size, got.Duration)
	}
	if q := e.app.Queue(); !slices.Equal(q.IDs, []model.TrackID{a.ID, f.ID}) {
		t.Fatalf("queue = %v", q.IDs)
	}
	// Nothing left in master but the MP3.
	ents, _ := os.ReadDir(e.master)
	if len(ents) != 1 {
		t.Fatalf("master holds %d entries", len(ents))
	}
}

func TestPromoteFLACCollidesOnMP3Name(t *testing.T) {
	e := newEnv(t)
	calls := e.fakeEncode()
	m := e.file(e.master, "song.mp3", tagged)
	f := e.file(e.inbox, "Song.flac", flacTags)

	if err := e.app.CheckPromote(f.ID); !errors.As(err, new(model.ErrCollision)) {
		t.Fatalf("CheckPromote = %v", err)
	}
	sum := e.app.Promote(e.ctx, []model.TrackID{f.ID})
	want := []Collision{{Inbox: f.ID, Existing: m.ID, Name: "Song.mp3"}}
	if !slices.Equal(sum.Collisions, want) {
		t.Fatalf("collisions = %+v", sum.Collisions)
	}
	if len(*calls) != 0 {
		t.Fatal("encoded despite the collision")
	}
	if !exists(f.Path) || readFile(t, m.Path) != "audio of song.mp3" {
		t.Fatal("files changed")
	}
}

func TestPromoteFLACEncodeFailureChangesNothing(t *testing.T) {
	e := newEnv(t)
	e.app.encode = func(context.Context, string, string) error { return errors.New("bad flac") }
	f := e.file(e.inbox, "Song.flac", flacTags)

	sum := e.app.Promote(e.ctx, []model.TrackID{f.ID})
	if len(sum.Failures) != 1 || !strings.Contains(sum.Failures[0].Err.Error(), "bad flac") {
		t.Fatalf("summary = %+v", sum)
	}
	if !exists(f.Path) || e.get(f.ID).Path != f.Path {
		t.Fatal("FLAC moved or index changed")
	}
	if ents, _ := os.ReadDir(e.master); len(ents) != 0 {
		t.Fatal("master not empty")
	}
}

func TestPromoteFLACMoveFailureKeepsFLAC(t *testing.T) {
	e := newEnv(t)
	e.fakeEncode()
	e.fs.move = errors.New("disk full")
	f := e.file(e.inbox, "Song.flac", flacTags)

	sum := e.app.Promote(e.ctx, []model.TrackID{f.ID})
	if len(sum.Failures) != 1 || !exists(f.Path) || e.get(f.ID).Path != f.Path {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestPromoteFLACDiscardFailureIsReported(t *testing.T) {
	e := newEnv(t)
	e.fakeEncode()
	e.fs.del = errors.New("locked")
	f := e.file(e.inbox, "Song.flac", flacTags)
	from := e.bus.mark()

	sum := e.app.Promote(e.ctx, []model.TrackID{f.ID})
	if !slices.Equal(sum.Promoted, []model.TrackID{f.ID}) {
		t.Fatalf("summary = %+v", sum)
	}
	e.bus.waitFor(t, from, is[events.Error])
	if !exists(f.Path) || e.get(f.ID).Role != model.Master {
		t.Fatal("unexpected state")
	}
}

func TestOverwriteWithFLAC(t *testing.T) {
	e := newEnv(t)
	e.fakeEncode()
	m := e.inMusic(e.file(e.master, "Tune.mp3", tagged))
	e.snapshot()
	f := e.file(e.inbox, "tune.flac", flacTags)

	if err := e.app.Overwrite(e.ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if c := readFile(t, m.Path); c != "mp3 of audio of tune.flac" {
		t.Fatalf("master file = %q", c)
	}
	if exists(f.Path) || e.indexed(f.ID) {
		t.Fatal("FLAC left behind")
	}
	got := e.get(m.ID)
	if got.Path != m.Path || got.MusicID != m.MusicID || got.Summary != flacTags || got.Duration != 2*time.Second {
		t.Fatalf("master track = %+v", got)
	}
	if ents, _ := os.ReadDir(e.master); len(ents) != 1 || filepath.Base(m.Path) != ents[0].Name() {
		t.Fatalf("master holds %v", ents)
	}
}

// TestEncodeReal runs the real encode (ffmpeg, then kid3-cli) on a FLAC:
//
//	CRATES_FLAC=/path/to/full-length.flac go test -count=1 -run TestEncodeReal -v ./app
//
// The MP3 must be 320 kbps with the FLAC's tags and cover, and a cancel
// mid-encode must leave no ffmpeg running.
func TestEncodeReal(t *testing.T) {
	src := os.Getenv("CRATES_FLAC")
	if src == "" {
		t.Skip("CRATES_FLAC not set")
	}
	k, err := tags.New()
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	in, d, err := tags.Summary(src)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{tags: k, encode: encodeMP3}

	start := time.Now()
	got, cleanup, err := a.masterSource(context.Background(), model.Track{Path: src, Summary: in, Duration: d})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	t.Logf("encoded in %v: %s, %d bytes, %v", time.Since(start), got.Path, got.Size, got.Duration)
	if got.Summary != in {
		t.Errorf("summary = %+v\nwant      %+v", got.Summary, in)
	}
	probe, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,bit_rate", "-of", "csv=p=0", got.Path).Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("streams: %s", strings.TrimSpace(string(probe)))
	if !strings.Contains(string(probe), "mp3,320000") {
		t.Errorf("not a 320 kbps MP3: %s", probe)
	}

	// Cancel mid-encode: no ffmpeg writing the temp may survive.
	ctx, cancel := context.WithCancel(context.Background())
	dst := filepath.Join(t.TempDir(), "cancel.mp3")
	done := make(chan error, 1)
	go func() { done <- encodeMP3(ctx, src, dst) }()
	time.Sleep(time.Second)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled encode returned %v", err)
	}
	if out, _ := exec.Command("pgrep", "-f", dst).Output(); len(out) > 0 {
		t.Fatalf("processes left after cancel: %s", out)
	}
}
