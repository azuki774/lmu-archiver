package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azuki774/lmu-archiver/internal/storage"
)

type replaySummary struct {
	Total    int `json:"total"`
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
	Failures []struct {
		Capture string `json:"capture"`
		Error   string `json:"error"`
	} `json:"failures"`
}

func writeReplayCapture(t *testing.T, rawDir, name, captureID string, events ...string) string {
	t.Helper()
	dir := filepath.Join(rawDir, name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	profile, err := os.ReadFile("../../testdata/mock-api/raceos/authenticate.json")
	if err != nil {
		t.Fatal(err)
	}
	// The online sync saves the allowlisted sanitized profile, not the raw
	// authentication response with the access token.
	var raw map[string]any
	if err := json.Unmarshal(profile, &raw); err != nil {
		t.Fatal(err)
	}
	player, _ := raw["player"].(map[string]any)
	if player == nil {
		t.Fatal("unexpected mock fixture")
	}
	sanitized := map[string]any{"id": player["id"], "name": player["name"], "platforms": player["platforms"], "driverRank": player["driverRank"], "safetyRank": player["safetyRank"]}
	var buffer bytes.Buffer
	if err := json.NewEncoder(&buffer).Encode(sanitized); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.json"), buffer.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	results := `[` + strings.Join(events, `,`) + `]`
	if err := os.WriteFile(filepath.Join(dir, "results.json"), []byte(results), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"version":1,"captureId":` + quoteJSON(captureID) + `,"steamId":"mock-steam-id","observedAt":"2026-01-01T00:00:00Z","results":"results.json","profile":"profile.json","eventTypes":["daily"]}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func quoteJSON(value string) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func replayEvent(id, position string) string {
	return `{"eventId":"` + id + `","date":"2026-01-01T00:00:00Z","title":"Replay ` + id + `","eventType":"daily","drivers":[{"steamId":"mock-steam-id","name":"Mock Driver"}],"race":{"sessionNo":"1","races":[{"results":[{"steamId":"mock-steam-id","position":"` + position + `"}]}]}}`
}

func TestReplayCLIImportsEveryCaptureIdempotently(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("LMU_INT_API", "invalid-offline-origin")
	t.Setenv("RACEOS_URL", "")
	raw := filepath.Join(dir, "raw")
	writeReplayCapture(t, raw, "20260101T000000.000000Z-aaa", "capture-a", replayEvent("cli-replay-1", "2"))
	writeReplayCapture(t, raw, "20260101T010000.000000Z-bbb", "capture-b", replayEvent("cli-replay-2", "3"))
	if err := os.Mkdir(filepath.Join(raw, "20260101T020000.000000Z-ccc"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raw, "unrelated.txt"), []byte("ignore"), 0600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "archive.sqlite3")
	configPath := filepath.Join(dir, "config.json")
	configData, _ := json.Marshal(config{DB: db, RawDir: raw})
	if err := os.WriteFile(configPath, configData, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"--config", configPath, "replay", "--json"}
	if code := run(context.Background(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("replay: %d %s", code, stderr.String())
	}
	var summary replaySummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total != 3 || summary.Imported != 2 || summary.Skipped != 1 || summary.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if summary.Failures == nil || len(summary.Failures) != 0 {
		t.Fatalf("failures must be an empty JSON array: %+v", summary.Failures)
	}
	// A second replay is idempotent and offline (invalid origins are never used).
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("repeated replay: %d %s", code, stderr.String())
	}
	summary = replaySummary{}
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Imported != 2 || summary.Failed != 0 {
		t.Fatalf("repeated replay: %+v", summary)
	}
	stdout.Reset()
	if code := run(context.Background(), []string{"races", "--db", db, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("races: %d %s", code, stderr.String())
	}
	var races []storage.Race
	if err := json.Unmarshal(stdout.Bytes(), &races); err != nil {
		t.Fatal(err)
	}
	if len(races) != 2 {
		t.Fatalf("replay duplicated events: %+v", races)
	}
	stdout.Reset()
	if code := run(context.Background(), []string{"replay", "--raw-dir", raw, "--db", db}, &stdout, &stderr); code != 0 {
		t.Fatalf("plain replay: %d %s", code, stderr.String())
	}
	if got := stdout.String(); got != "Replayed 3 captures: 2 imported, 1 skipped, 0 failed.\n" {
		t.Fatalf("unexpected summary text: %q", got)
	}
}

func TestReplayCLIReportsBrokenCaptureAndExitsOne(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("LMU_INT_API", "invalid-offline-origin")
	t.Setenv("RACEOS_URL", "")
	raw := filepath.Join(dir, "raw")
	writeReplayCapture(t, raw, "20260101T000000.000000Z-aaa", "capture-ok", replayEvent("cli-replay-ok", "2"))
	broken := writeReplayCapture(t, raw, "20260101T010000.000000Z-bbb", "capture-broken", replayEvent("cli-replay-broken", "3"))
	if err := os.WriteFile(filepath.Join(broken, "results.json"), []byte(`{"not":"an array"}`), 0600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "archive.sqlite3")
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"replay", "--raw-dir", raw, "--db", db, "--json"}, &stdout, &stderr); code != 1 {
		t.Fatalf("broken capture must exit 1, got %d %s", code, stderr.String())
	}
	var summary replaySummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total != 2 || summary.Imported != 1 || summary.Skipped != 0 || summary.Failed != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(summary.Failures) != 1 || summary.Failures[0].Capture != "20260101T010000.000000Z-bbb" || summary.Failures[0].Error == "" {
		t.Fatalf("unexpected failures: %+v", summary.Failures)
	}
	if !strings.Contains(stderr.String(), "Failed capture 20260101T010000.000000Z-bbb") {
		t.Fatalf("failure was not reported on stderr: %q", stderr.String())
	}
	stdout.Reset()
	if code := run(context.Background(), []string{"races", "--db", db, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("races: %d %s", code, stderr.String())
	}
	var races []storage.Race
	if err := json.Unmarshal(stdout.Bytes(), &races); err != nil {
		t.Fatal(err)
	}
	if len(races) != 1 || races[0].Event.ID != "cli-replay-ok" {
		t.Fatalf("healthy captures must still import: %+v", races)
	}
}

func TestReplayCLIToleratesMissingRawDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	db := filepath.Join(dir, "archive.sqlite3")
	var stdout, stderr bytes.Buffer
	args := []string{"replay", "--raw-dir", filepath.Join(dir, "absent"), "--db", db, "--json"}
	if code := run(context.Background(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("missing raw dir must not fail: %d %s", code, stderr.String())
	}
	var summary replaySummary
	if err := json.Unmarshal(stdout.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total != 0 || summary.Imported != 0 || summary.Skipped != 0 || summary.Failed != 0 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if !strings.Contains(stderr.String(), "Raw directory does not exist") {
		t.Fatalf("missing raw dir was not reported: %q", stderr.String())
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("replay created a database although there was nothing to import")
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"replay", "--raw-dir", filepath.Join(dir, "absent"), "--db", db}, &stdout, &stderr); code != 0 {
		t.Fatalf("missing raw dir must not fail: %d %s", code, stderr.String())
	}
	if got := stdout.String(); got != "Replayed 0 captures: 0 imported, 0 skipped, 0 failed.\n" {
		t.Fatalf("unexpected summary text: %q", got)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run(context.Background(), []string{"replay", "--raw-dir", "", "--db", db}, &stdout, &stderr); code != 2 {
		t.Fatalf("empty raw dir must be rejected: %d %s", code, stderr.String())
	}
}
