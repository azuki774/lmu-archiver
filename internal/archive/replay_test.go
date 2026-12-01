package archive

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/azuki774/lmu-archiver/internal/storage"
)

// writeReplayCapture writes one complete capture directory with a manifest,
// a saved profile, and a results array containing the given event rows.
func writeReplayCapture(t *testing.T, rawDir, name, captureID string, observedAt time.Time, events ...string) string {
	t.Helper()
	dir := filepath.Join(rawDir, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	profile := []byte(`{"id":"mock-player","name":"Mock Driver","platforms":[{"id":"mock-steam-id","platform":"steam"}],"driverRank":{"rank":"Silver","tier":1,"progress":25.5,"elo":1500.25},"safetyRank":{"rank":"Gold","tier":2,"progress":80.125,"rating":4.25}}`)
	if err := os.WriteFile(filepath.Join(dir, "profile.json"), profile, 0600); err != nil {
		t.Fatal(err)
	}
	results := "[" + strings.Join(events, ",") + "]"
	if err := os.WriteFile(filepath.Join(dir, "results.json"), []byte(results), 0600); err != nil {
		t.Fatal(err)
	}
	m := manifest{Version: 1, CaptureID: captureID, SteamID: "mock-steam-id", ObservedAt: observedAt, Results: "results.json", Profile: "profile.json", EventTypes: []string{"daily"}}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func replayEvent(id, position string) string {
	return fmt.Sprintf(`{"eventId":%q,"date":"2026-01-01T00:00:00Z","title":"Replay %s","eventType":"daily","drivers":[{"steamId":"mock-steam-id","name":"Mock Driver"}],"race":{"sessionNo":"1","races":[{"results":[{"steamId":"mock-steam-id","position":%q}]}]}}`, id, id, position)
}

func readRaces(t *testing.T, path string) []storage.Race {
	t.Helper()
	store, err := storage.OpenReadOnly(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	races, err := store.LatestRaces(context.Background(), "mock-steam-id", storage.RaceOptions{Limit: 30})
	if err != nil {
		t.Fatal(err)
	}
	return races
}

func TestReplayImportsCapturesInNameOrderAndSkipsPartials(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw := filepath.Join(dir, "raw")
	writeReplayCapture(t, raw, "20260102T150405.000000Z-aaa", "capture-first", time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC), replayEvent("replay-event", "2"))
	writeReplayCapture(t, raw, "20260102T160000.000000Z-bbb", "capture-second", time.Date(2026, 1, 2, 16, 0, 0, 0, time.UTC), replayEvent("replay-event", "1"))
	// A failed online download leaves a partial capture without a manifest.
	if err := os.Mkdir(filepath.Join(raw, "20260103T000000.000000Z-ccc"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raw, "unrelated.txt"), []byte("ignore"), 0600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "archive.sqlite3")
	result, err := Replay(ctx, ReplayOptions{DBPath: db, RawDir: raw})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 3 || result.Imported != 2 || result.Skipped != 1 || result.Failed != 0 || len(result.Failures) != 0 {
		t.Fatalf("unexpected replay summary: %+v", result)
	}
	// Name order means the later capture's correction of the same event wins.
	races := readRaces(t, db)
	if len(races) != 1 || races[0].Event.ID != "replay-event" || *races[0].Results[0].Position != 1 {
		t.Fatalf("captures were not imported in name order: %+v", races)
	}
	ratings := readRatings(t, db)
	if len(ratings) != 1 || ratings[0].DRElo != 1500.25 || ratings[0].SRRating != 4.25 {
		t.Fatalf("unexpected ratings after replay: %+v", ratings)
	}
	repeated, err := Replay(ctx, ReplayOptions{DBPath: db, RawDir: raw})
	if err != nil {
		t.Fatal(err)
	}
	if repeated.Total != 3 || repeated.Imported != 2 || repeated.Skipped != 1 || repeated.Failed != 0 {
		t.Fatalf("replay is not repeatable: %+v", repeated)
	}
	if races := readRaces(t, db); len(races) != 1 {
		t.Fatalf("repeated replay duplicated races: %+v", races)
	}
	if ratings := readRatings(t, db); len(ratings) != 1 {
		t.Fatalf("repeated replay duplicated ratings: %+v", ratings)
	}
}

func TestReplayContinuesAfterBrokenCapture(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw := filepath.Join(dir, "raw")
	writeReplayCapture(t, raw, "20260101T000000.000000Z-aaa", "capture-ok-1", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), replayEvent("replay-event-1", "3"))
	broken := writeReplayCapture(t, raw, "20260101T010000.000000Z-bbb", "capture-broken", time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC), replayEvent("replay-event-2", "3"))
	if err := os.WriteFile(filepath.Join(broken, "results.json"), []byte(`{"not":"an array"}`), 0600); err != nil {
		t.Fatal(err)
	}
	writeReplayCapture(t, raw, "20260101T020000.000000Z-ccc", "capture-ok-2", time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC), replayEvent("replay-event-3", "3"))
	db := filepath.Join(dir, "archive.sqlite3")
	result, err := Replay(ctx, ReplayOptions{DBPath: db, RawDir: raw})
	if err != nil {
		t.Fatalf("one broken capture must not fail the run: %v", err)
	}
	if result.Total != 3 || result.Imported != 2 || result.Skipped != 0 || result.Failed != 1 {
		t.Fatalf("unexpected summary: %+v", result)
	}
	if len(result.Failures) != 1 || result.Failures[0].Capture != "20260101T010000.000000Z-bbb" || result.Failures[0].Error == "" {
		t.Fatalf("unexpected failures: %+v", result.Failures)
	}
	if races := readRaces(t, db); len(races) != 2 {
		t.Fatalf("captures after the broken one were not imported: %+v", races)
	}
}

func TestReplayToleratesMissingOrEmptyRawDir(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := filepath.Join(dir, "archive.sqlite3")
	result, err := Replay(ctx, ReplayOptions{DBPath: db, RawDir: filepath.Join(dir, "absent")})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 0 || result.Imported != 0 || result.Skipped != 0 || result.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", result)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("replay created a database although there was nothing to import")
	}
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	result, err = Replay(ctx, ReplayOptions{DBPath: filepath.Join(dir, "empty.sqlite3"), RawDir: filepath.Join(dir, "empty")})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 0 || result.Imported != 0 || result.Skipped != 0 || result.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", result)
	}
	// A raw-dir path that is a regular file cannot hold captures.
	file := filepath.Join(dir, "regular")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Replay(ctx, ReplayOptions{DBPath: filepath.Join(dir, "file.sqlite3"), RawDir: file}); err == nil {
		t.Fatal("a non-directory raw path was accepted")
	}
}
