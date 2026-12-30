package app

import (
	"math"
	"strconv"
	"strings"

	"github.com/brennop/crates/model"
)

// The playlist editor opens on the playlist a track most likely belongs in.
// The guess is a multinomial naive Bayes over tag summaries: it counts how
// often each genre, comment tag, artist, decade and BPM range occurs in each
// playlist. The counts are made again for every guess. That takes about a
// millisecond on 1300 tracks, and there is nothing to keep in step with tag
// edits and playlist changes.

// suggestSmoothing is added to every count, so one feature a playlist lacks
// does not rule it out.
const suggestSmoothing = 0.3

// feature is one trait of a track. Weak ones (decade, BPM) shape a guess
// but are too common to make one on their own.
type feature struct {
	name string
	weak bool
}

func trackFeatures(s model.TagSummary) []feature {
	var fs []feature
	split := func(prefix, text, seps string) {
		for _, v := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(seps, r) }) {
			if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
				fs = append(fs, feature{name: prefix + v})
			}
		}
	}
	split("genre:", s.Genre, ",;")
	if g := strings.ToLower(strings.TrimSpace(s.Genre)); g != "" {
		fs = append(fs, feature{name: "genres:" + g}) // the exact combination
	}
	split("tag:", s.Comment, ",;")
	split("artist:", s.Artist, "/")
	if s.Year > 0 {
		fs = append(fs, feature{"decade:" + strconv.Itoa(s.Year/10), true})
	}
	if s.BPM > 0 {
		fs = append(fs, feature{"bpm:" + strconv.Itoa(int(s.BPM)/10), true})
	}
	return fs
}

// suggestPlaylist returns the index in playlists of the most probable one
// for a track with summary s, or -1 when nothing says which. Each playlist
// is given as the summaries of its tracks. Those skip reports true for
// still count as evidence but are not returned.
func suggestPlaylist(s model.TagSummary, playlists [][]model.TagSummary, skip func(i int) bool) int {
	counts := make([]map[string]int, len(playlists))
	totals := make([]int, len(playlists))
	vocab := map[string]bool{}
	for i, members := range playlists {
		counts[i] = map[string]int{}
		for _, m := range members {
			for _, f := range trackFeatures(m) {
				counts[i][f.name]++
				totals[i]++
				vocab[f.name] = true
			}
		}
	}

	// A feature no playlist has says nothing about which one fits.
	var known []string
	evidence := false
	for _, f := range trackFeatures(s) {
		if vocab[f.name] {
			known = append(known, f.name)
			evidence = evidence || !f.weak
		}
	}
	if !evidence {
		return -1
	}

	best, bestScore := -1, math.Inf(-1)
	for i, members := range playlists {
		if len(members) == 0 || skip(i) {
			continue
		}
		score := math.Log(float64(len(members)))
		total := float64(totals[i]) + suggestSmoothing*float64(len(vocab))
		for _, f := range known {
			score += math.Log((float64(counts[i][f]) + suggestSmoothing) / total)
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	return best
}
