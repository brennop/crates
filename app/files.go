package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/brennop/crates/events"
	"github.com/brennop/crates/library"
	"github.com/brennop/crates/model"
	"github.com/brennop/crates/pathnorm"
)

// Collision is an inbox track whose name is taken in master.
type Collision struct {
	Inbox    model.TrackID
	Existing model.TrackID // 0 if the master file is not indexed yet
	Name     string
}

// Failure is a track an operation could not handle.
type Failure struct {
	ID  model.TrackID
	Err error
}

// PromoteSummary is what a batch promote did with each track.
type PromoteSummary struct {
	Promoted   []model.TrackID
	Collisions []Collision
	Failures   []Failure
}

// DeleteSummary is what a batch delete did with each track.
type DeleteSummary struct {
	Deleted  []model.TrackID
	Failures []Failure
}

// Promote moves inbox tracks into master, one at a time, in order. A track
// that fails does not stop the rest. Each promoted track keeps its ID, and
// so its place in the queue. A FLAC goes in as a 320 kbps MP3 and the FLAC
// is discarded (see convert.go).
func (a *App) Promote(ctx context.Context, ids []model.TrackID) PromoteSummary {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	var sum PromoteSummary
	for _, id := range ids {
		err := ctx.Err()
		if err == nil {
			err = a.promote(ctx, id)
		}
		var c model.ErrCollision
		switch {
		case err == nil:
			sum.Promoted = append(sum.Promoted, id)
		case errors.As(err, &c):
			sum.Collisions = append(sum.Collisions, Collision{Inbox: id, Existing: c.Existing, Name: c.Name})
		default:
			sum.Failures = append(sum.Failures, Failure{ID: id, Err: err})
		}
	}
	return sum
}

// promote runs the promote steps for one track. Callers hold opMu.
func (a *App) promote(ctx context.Context, id model.TrackID) error {
	t, err := a.promotable(id)
	if err != nil {
		return err
	}
	// Checked before encoding a FLAC, so a collision costs no encode.
	name := masterName(t.Path)
	if m, ok := a.lib.FindMaster(name); ok {
		return model.ErrCollision{Name: name, Existing: m.ID}
	}
	src, cleanup, err := a.masterSource(ctx, t)
	if err != nil {
		return err
	}
	defer cleanup()
	var missed bool
	err = a.lib.Exclusive(func() error {
		var err error
		missed, err = a.promoteLocked(t, src)
		return err
	})
	if missed {
		go a.sweepMaster()
	}
	return err
}

// CheckPromote reports whether id would promote now: the error Promote
// would give for missing tags, a master track or a name taken in master
// (ErrCollision). It changes nothing, and Promote checks again, since
// master may change in between.
func (a *App) CheckPromote(id model.TrackID) error {
	t, err := a.promotable(id)
	if err != nil {
		return err
	}
	name := masterName(t.Path)
	if m, ok := a.lib.FindMaster(name); ok {
		return model.ErrCollision{Name: name, Existing: m.ID}
	}
	return nil
}

// promotable returns track id if it is an inbox track with every required
// tag.
func (a *App) promotable(id model.TrackID) (model.Track, error) {
	t, err := a.track(id)
	if err != nil {
		return t, err
	}
	if t.Role != model.Inbox {
		return t, model.ErrNotInbox{ID: id}
	}
	if missing := t.Summary.Missing(a.required); len(missing) > 0 {
		return t, model.ErrMissingTags{Missing: missing}
	}
	return t, nil
}

// promoteLocked moves src (t's file, or its MP3 encode; see masterSource)
// into master under t's master name and updates the index under the same
// ID. After an encode it discards t's FLAC. missed is true when the move
// found a master file the index does not know yet. Callers hold opMu and the
// library's Exclusive.
func (a *App) promoteLocked(t model.Track, src model.Track) (missed bool, err error) {
	name := masterName(t.Path)
	if m, ok := a.lib.FindMaster(name); ok {
		return false, model.ErrCollision{Name: name, Existing: m.ID}
	}
	dst := pathnorm.Child(a.lib.MasterDir(), name)
	if err := a.fs.Move(src.Path, dst); err != nil {
		var c model.ErrCollision
		if errors.As(err, &c) {
			return true, model.ErrCollision{Name: name}
		}
		return false, err
	}
	if src.Path == t.Path {
		err = a.lib.Move(t.ID, dst)
	} else {
		// The track takes the encode's file and the FLAC goes. Both happen
		// under Exclusive, so no sweep sees the FLAC in between.
		moved := src
		moved.ID, moved.Path = t.ID, dst
		if _, err = a.lib.Upsert(moved); err == nil {
			a.discardFLAC(t.Path)
		}
	}
	if err != nil {
		return false, fmt.Errorf("moved %s into master, but the index was not updated: %w", name, err)
	}
	a.handToReconciler(t.ID)
	return false, nil
}

// discardFLAC deletes a FLAC whose MP3 encode is now in master. A failure is
// only reported: the track is in master either way.
func (a *App) discardFLAC(path string) {
	if err := a.fs.Delete(path, a.mode); err != nil && !errors.Is(err, fs.ErrNotExist) {
		a.report("discard FLAC after converting it", err)
	}
}

// sweepMaster runs a master sweep in the background and reports failures.
func (a *App) sweepMaster() {
	if err := a.lib.SweepMaster(context.Background()); err != nil && !errors.Is(err, library.ErrNotStarted) && !errors.Is(err, library.ErrClosed) {
		a.report("sweep master", err)
	}
}

// Overwrite replaces the master file that inbox track inboxID collides
// with. The master track keeps its ID, its name and its Music entry, and
// takes the inbox file's content and tags; the inbox track is removed. If
// the collision is gone, it is a plain promote. A FLAC is converted to MP3
// first, as in Promote, and discarded after. An ErrBackupKept means the
// overwrite is done but the old file was kept.
func (a *App) Overwrite(ctx context.Context, inboxID model.TrackID) error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	t, err := a.promotable(inboxID)
	if err != nil {
		return err
	}
	src, cleanup, err := a.masterSource(ctx, t)
	if err != nil {
		return err
	}
	defer cleanup()
	var missed bool
	var refresh string
	err = a.lib.Exclusive(func() error {
		m, ok := a.lib.FindMaster(masterName(t.Path))
		if !ok {
			var err error
			missed, err = a.promoteLocked(t, src)
			return err
		}
		a.pmu.Lock()
		stopErr := a.stopIfPlaying(ctx, t.ID, m.ID)
		a.dropFromQueue(t.ID)
		a.pmu.Unlock()
		if stopErr != nil {
			return fmt.Errorf("stop playback: %w", stopErr)
		}

		err := a.fs.Replace(src.Path, m.Path, a.mode)
		var kept model.ErrBackupKept
		if err != nil && !errors.As(err, &kept) {
			return err
		}
		m.Size, m.ModTime, m.Summary, m.Duration = src.Size, src.ModTime, src.Summary, src.Duration
		if _, uerr := a.lib.Upsert(m); uerr != nil {
			return errors.Join(err, uerr)
		}
		if rerr := a.lib.Remove(t.ID); rerr != nil {
			return errors.Join(err, rerr)
		}
		if src.Path != t.Path {
			a.discardFLAC(t.Path)
		}
		refresh = m.MusicID
		return err
	})
	if missed {
		go a.sweepMaster()
	}
	if refresh != "" {
		if rerr := a.music.Refresh(ctx, refresh); rerr != nil {
			a.report("refresh in Music", rerr)
		}
	}
	return err
}

// dropFromQueue removes every queue entry for id. Callers hold pmu and
// have stopped playback of id.
func (a *App) dropFromQueue(id model.TrackID) {
	for i := len(a.queue) - 1; i >= 0; i-- {
		if a.queue[i] == id {
			a.removeAt(i)
		}
	}
}

// Delete deletes tracks one at a time, in order. A track that fails does
// not stop the rest.
//
// Per track: drop it from the queue (stopping it first if it plays); for a
// master track in Music, delete the Music entry, and on failure stop there;
// trash or remove the file; remove it from the index. If the file cannot be
// deleted after its Music entry was, the failure is ErrPlaylistsLost.
func (a *App) Delete(ctx context.Context, ids []model.TrackID) DeleteSummary {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	var sum DeleteSummary
	for _, id := range ids {
		err := ctx.Err()
		if err == nil {
			err = a.delete(ctx, id)
		}
		if err != nil {
			sum.Failures = append(sum.Failures, Failure{ID: id, Err: err})
		} else {
			sum.Deleted = append(sum.Deleted, id)
		}
	}
	return sum
}

func (a *App) delete(ctx context.Context, id model.TrackID) error {
	t, err := a.track(id)
	if err != nil {
		return err
	}
	a.pmu.Lock()
	stopErr := a.stopIfPlaying(ctx, id)
	a.dropFromQueue(id)
	a.pmu.Unlock()
	if stopErr != nil {
		return fmt.Errorf("stop playback: %w", stopErr)
	}

	inMusic := t.Role == model.Master && t.MusicID != ""
	if inMusic {
		if err := a.music.DeleteTrack(ctx, t.MusicID); err != nil {
			a.refreshAfterFailure(ctx)
			return err
		}
		a.mmu.Lock()
		a.snap.RemoveTrack(t.MusicID)
		a.mmu.Unlock()
		a.saveSnapshot()
		a.bus.Publish(events.PlaylistsChanged{})
		if err := a.lib.SetMusicID(id, ""); err != nil {
			a.report("clear Music ID", err)
		}
	}

	if err := a.fs.Delete(t.Path, a.mode); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if inMusic {
			// The file stays in master, so it goes back into Music.
			a.handToReconciler(id)
			return model.ErrPlaylistsLost{Path: t.Path, Err: err}
		}
		return err
	}
	return a.lib.Remove(id)
}
