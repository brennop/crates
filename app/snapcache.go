package app

import (
	"context"
	"encoding/json"

	"github.com/brennop/crates/music"
)

// The Music snapshot is cached between sessions, so playlists are known at
// once on launch, and also while Music is closed. A cached snapshot is only
// shown: whatever writes to Music, or matches master against it, needs one
// read this session (see freshSnapshot).

const snapshotBlob = "music_snapshot"

// loadSnapshot fills snap from the cache. One that cannot be read is
// ignored, since the first read of Music replaces it.
func (a *App) loadSnapshot() {
	data, err := a.lib.Blob(snapshotBlob)
	if err != nil || data == nil {
		return
	}
	var s music.Snapshot
	if json.Unmarshal(data, &s) != nil {
		return
	}
	a.mmu.Lock()
	a.snap = s
	a.mmu.Unlock()
}

// saveSnapshot caches snap. Call it after a read, and after a write to
// Music patched snap.
func (a *App) saveSnapshot() {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mmu.Lock()
	data, err := json.Marshal(a.snap)
	a.mmu.Unlock()
	if err == nil {
		err = a.lib.SaveBlob(snapshotBlob, data)
	}
	if err != nil {
		a.report("cache playlists", err)
	}
}

func (a *App) isFresh() bool {
	a.mmu.Lock()
	defer a.mmu.Unlock()
	return a.fresh
}

// freshSnapshot returns once snap was read from Music this session. It
// waits for a read in progress, and starts one if none has worked yet. With
// Music disabled it does nothing.
func (a *App) freshSnapshot(ctx context.Context) error {
	if !a.musicOn || a.isFresh() {
		return nil
	}
	a.readMu.Lock()
	defer a.readMu.Unlock()
	if a.isFresh() {
		return nil
	}
	return a.readSnapshot(ctx)
}
