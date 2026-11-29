package storage

import (
	"context"
	"testing"
	"time"
)

// Field sizes must survive the SQLite round trip unchanged, including the
// distinction between "absent" (nil) and a computed value.
func TestFieldSizeRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	event := EventData{
		Event:         Event{ID: "event", At: at, ImportedAt: at, Title: "event", Type: "daily", RawPath: "/raw/results.json"},
		Participation: Participation{EventID: "event", Name: "Driver"},
		Results: []SessionResult{
			{EventID: "event", SessionType: "qualifying", SessionNo: "1", RaceNo: 1, Position: new(1)},
			{EventID: "event", SessionType: "race", SessionNo: "1", RaceNo: 1, Position: new(2), ClassPosition: new(1), RaceFieldSize: new(4), ClassFieldSize: new(3)},
			{EventID: "event", SessionType: "race", SessionNo: "1", RaceNo: 2, Position: new(1)},
		},
	}
	if err := s.ImportEvents(ctx, Player{SteamID: "self", Name: "Driver"}, []EventData{event}); err != nil {
		t.Fatal(err)
	}
	races, err := s.LatestRaces(ctx, "self", RaceOptions{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(races) != 1 || len(races[0].Results) != 3 {
		t.Fatalf("wrong races: %+v", races)
	}
	results := races[0].Results
	// loadResults orders practice, qualifying, warmup, race; then race number.
	qualifying, race1, race2 := results[0], results[1], results[2]
	if qualifying.SessionType != "qualifying" || qualifying.RaceFieldSize != nil || qualifying.ClassFieldSize != nil {
		t.Fatalf("non-race sizes must stay empty: %+v", qualifying)
	}
	if race1.RaceFieldSize == nil || *race1.RaceFieldSize != 4 || race1.ClassFieldSize == nil || *race1.ClassFieldSize != 3 {
		t.Fatalf("sizes did not round-trip: %+v", race1)
	}
	if race2.RaceFieldSize != nil || race2.ClassFieldSize != nil {
		t.Fatalf("missing sizes must stay empty: %+v", race2)
	}
}
