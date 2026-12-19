// SPDX-License-Identifier: AGPL-3.0-or-later

package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/zjcochran/eyrie/internal/store"
)

// limits lowers the restore limits for a test.
func limits(t *testing.T, file, decoded int64) {
	t.Helper()
	oldFile, oldDecoded := maxFile, maxDecoded
	maxFile, maxDecoded = file, decoded
	t.Cleanup(func() { maxFile, maxDecoded = oldFile, oldDecoded })
}

// noisy is a snapshot whose data does not compress: n random bytes.
func noisy(n int) store.Snapshot {
	b := make([]byte, n/2)
	rand.Read(b) //nolint:errcheck,gosec // never fails
	return store.Snapshot{Config: map[string][]store.Row{"settings": {{"key": "x", "value": hex.EncodeToString(b)}}}}
}

// Encode refuses what Decode would not read back, and what it writes
// Decode reads.
func TestEncodeRefusesWhatDecodeWould(t *testing.T) {
	meta := Meta{AppVersion: "v1.2.3", Schema: 6, Database: "sqlite", Created: time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC), History: "all"}
	// Without the check, each of these was written and then refused by
	// Decode with the same limits.
	for name, l := range map[string][2]int64{
		"the payload": {MaxFile, 10_000},
		"the file":    {20_000, MaxDecoded},
	} {
		t.Run(name, func(t *testing.T) {
			limits(t, l[0], l[1])
			var buf bytes.Buffer
			if err := Encode(&buf, meta, noisy(40_000), pass); !errors.Is(err, ErrTooLarge) {
				t.Fatalf("encode: %v, %d bytes written", err, buf.Len())
			}
			if buf.Len() != 0 {
				t.Errorf("%d bytes of a refused backup were written", buf.Len())
			}
		})
	}
	t.Run("within", func(t *testing.T) {
		snap := noisy(40_000)
		var buf bytes.Buffer
		if err := Encode(&buf, meta, snap, pass); err != nil {
			t.Fatal(err)
		}
		// With limits it only just passes, it still reads back.
		limits(t, int64(buf.Len())+fileOverhead, 41_000)
		var again bytes.Buffer
		if err := Encode(&again, meta, snap, pass); err != nil {
			t.Fatalf("encode at the limit: %v", err)
		}
		if _, _, err := Decode(bytes.NewReader(again.Bytes()), pass); err != nil {
			t.Errorf("decode at the limit: %v", err)
		}
	})
}

// A scheduled backup too large to restore is a failure, and leaves no
// file.
func TestScheduledBackupTooLarge(t *testing.T) {
	b, _ := newBackups(t)
	ctx := context.Background()
	if _, err := b.SaveSchedule(ctx, Schedule{Enabled: true, Time: "03:00", Keep: 2, History: "none"}, pass); err != nil {
		t.Fatal(err)
	}
	limits(t, MaxFile, 100)
	last := b.RunNow(ctx)
	if last.Error != ErrTooLarge.Error() || last.File != "" || !last.Success.IsZero() {
		t.Errorf("last %+v", last)
	}
	if files, _ := b.Files(); len(files) != 0 {
		t.Errorf("files %+v", files)
	}
}
