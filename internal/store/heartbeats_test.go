// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A record the database refuses is left out; the others of its batch are
// saved.
func TestSaveSkipsRefusedRecord(t *testing.T) {
	eachDB(t, func(t *testing.T, s *Store) {
		ctx := context.Background()
		a, b := seed(t, s)
		at := t0.Add(200 * time.Minute)
		rec := func(monitor, state int64, msg string) Record {
			return Record{Beat: Beat{MonitorID: monitor, At: at, Status: "up", Latency: -1, Message: msg},
				State: MonitorState{MonitorID: state, Status: "up", Since: at, LastCheck: at, Latency: -1, Message: msg}}
		}
		// The second record's state names a monitor that does not exist,
		// which the foreign key refuses once its heartbeat is written.
		err := s.Save(ctx, []Record{rec(a.ID, a.ID, "first"), rec(b.ID, 999999, "refused"), rec(b.ID, b.ID, "third")})
		var skipped *SkippedError
		if !errors.As(err, &skipped) || skipped.Count != 1 || skipped.Err == nil || !errors.Is(err, skipped.Err) || err.Error() == "" {
			t.Fatalf("save: %v", err)
		}
		for id, want := range map[int64]string{a.ID: "first", b.ID: "third"} {
			beats, err := s.Heartbeats(ctx, id, at, 10)
			if err != nil || len(beats) != 1 || beats[0].Message != want {
				t.Errorf("monitor %d: %+v %v, want only %q", id, beats, err, want)
			}
		}
		// A deleted monitor's record is still skipped without an error.
		if err := s.Save(ctx, []Record{rec(999999, 999999, "gone")}); err != nil {
			t.Errorf("deleted monitor: %v", err)
		}
		// A lost transaction saves nothing and is an error of its own.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if err := s.Save(cctx, []Record{rec(a.ID, a.ID, "late")}); err == nil || errors.As(err, &skipped) {
			t.Errorf("cancelled: %v", err)
		}
	})
}
