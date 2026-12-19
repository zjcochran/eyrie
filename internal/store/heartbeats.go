// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

// Beat is one check of a monitor: a heartbeat.
type Beat struct {
	MonitorID int64
	At        time.Time
	Status    string
	Latency   time.Duration // negative: none
	Message   string
	Important bool     // the status changed
	Usage     *Usage   // a host's CPU and memory use; nil: none
	Value     *float64 // the number the check measured; nil: none
}

// Usage is how busy a host is, in percent.
type Usage struct {
	CPU, Memory float64
}

// usageBP is a use in hundredths of a percent, as saved; -1 for none.
func usageBP(u *Usage) (cpu, memory int64) {
	if u == nil {
		return -1, -1
	}
	return int64(math.Round(u.CPU * 100)), int64(math.Round(u.Memory * 100))
}

func fromUsageBP(cpu, memory int64) *Usage {
	if cpu < 0 || memory < 0 {
		return nil
	}
	return &Usage{CPU: float64(cpu) / 100, Memory: float64(memory) / 100}
}

// MonitorState is a monitor's current status, as package state keeps it.
type MonitorState struct {
	MonitorID   int64
	Status      string
	Since       time.Time
	Message     string
	LastCheck   time.Time
	Latency     time.Duration // of the last check; negative: none
	CertExpires time.Time     // zero: no certificate seen
	Usage       *Usage        // of the last check; nil: none
	Failures    int
	DownChecks  int
	// CertNotified is the certificate expiry warning last sent for
	// CertExpires, as its threshold in days; 0 for none.
	CertNotified int
	// BeforeStatus and BeforeSince are, during maintenance, the status the
	// monitor had before it began; "" outside maintenance.
	BeforeStatus string
	BeforeSince  time.Time
	// Details are what the last check found, as a JSON array of
	// {"name", "value"}; nil: none.
	Details json.RawMessage
}

// Record is a heartbeat with the state it left the monitor in.
type Record struct {
	Beat  Beat
	State MonitorState
	// Storage is what an SNMP storage check read of its device, as JSON;
	// nil: none.
	Storage json.RawMessage
}

// Bucket sizes of the stats tables, and of storage samples.
const (
	storageBucket = int64(5 * time.Minute / time.Millisecond)
	hour          = int64(time.Hour / time.Millisecond)
	day           = int64(24 * time.Hour / time.Millisecond)
)

// millisOrZero is t in milliseconds, or 0 for the zero time.
func millisOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func latencyMS(d time.Duration) int64 {
	if d < 0 {
		return -1
	}
	return d.Milliseconds()
}

func latencyUS(d time.Duration) int64 {
	if d < 0 {
		return -1
	}
	return d.Microseconds()
}

func fromLatency(us int64) time.Duration {
	if us < 0 {
		return -1
	}
	return time.Duration(us) * time.Microsecond
}

// SkippedError is returned by Save when it saved the records but for
// some, which the database refused: saving them again would not help.
type SkippedError struct {
	Count int   // how many records were left out
	Err   error // why the first of them was
}

func (e *SkippedError) Error() string {
	return fmt.Sprintf("%d heartbeats were not saved: %v", e.Count, e.Err)
}

func (e *SkippedError) Unwrap() error { return e.Err }

// Save writes heartbeats and states in one transaction, and adds each beat
// to the hourly and daily stats. Pending checks count as up in the stats:
// a monitor is not down until its retries run out. Checks during
// maintenance are left out of the stats. Beats of monitors that were
// deleted meanwhile are skipped.
//
// Each record is written inside a savepoint: one the database refuses
// (text it cannot keep, a monitor deleted at that moment) is left out and
// the others are saved; Save then returns a *SkippedError. Any other error
// means nothing was saved.
func (s *Store) Save(ctx context.Context, recs []Record) error {
	if len(recs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	var skipped *SkippedError
	for _, r := range recs {
		if _, err := tx.ExecContext(ctx, `SAVEPOINT eyrie_record`); err != nil {
			return err
		}
		err := s.saveIfThere(ctx, tx, r)
		if err != nil {
			// When the savepoint cannot be gone back to, the transaction
			// or the connection is lost: nothing is saved.
			if _, rerr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT eyrie_record`); rerr != nil {
				return err
			}
			if skipped == nil {
				skipped = &SkippedError{Err: err}
			}
			skipped.Count++
		}
		if _, err := tx.ExecContext(ctx, `RELEASE SAVEPOINT eyrie_record`); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	oldest := recs[0].Beat.At
	for _, r := range recs {
		if r.Beat.At.Before(oldest) {
			oldest = r.Beat.At
		}
	}
	s.cache.saved(oldest)
	if skipped != nil {
		return skipped
	}
	return nil
}

// saveIfThere saves a record, unless its monitor was deleted.
func (s *Store) saveIfThere(ctx context.Context, tx *sql.Tx, r Record) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, s.q(`SELECT EXISTS (SELECT 1 FROM monitors WHERE id = ?)`), r.Beat.MonitorID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return nil
	}
	return s.saveOne(ctx, tx, r)
}

func (s *Store) saveOne(ctx context.Context, tx *sql.Tx, r Record) error {
	b, st := r.Beat, r.State
	at := b.At.UnixMilli()
	cpu, memory := usageBP(b.Usage)
	// Parameterized: every value is a bound argument, not SQL text.
	// nosemgrep
	if _, err := tx.ExecContext(ctx, s.q(`
		INSERT INTO heartbeats (monitor_id, at, status, latency_ms, latency_us, message, important, cpu_bp, memory_bp, value)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		b.MonitorID, at, b.Status, latencyMS(b.Latency), latencyUS(b.Latency), b.Message, b.Important, cpu, memory, b.Value); err != nil {
		return err
	}
	stCPU, stMemory := usageBP(st.Usage)
	var cert int64
	if !st.CertExpires.IsZero() {
		cert = st.CertExpires.UnixMilli()
	}
	// Parameterized: every value is a bound argument, not SQL text.
	// nosemgrep
	if _, err := tx.ExecContext(ctx, s.q(`
		INSERT INTO monitor_state (monitor_id, status, since, message, last_check, latency_ms, latency_us, cert_expires, failures,
			down_checks, cert_notified, before_status, before_since, cpu_bp, memory_bp, details)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (monitor_id) DO UPDATE SET status = excluded.status, since = excluded.since, message = excluded.message,
			last_check = excluded.last_check, latency_ms = excluded.latency_ms, latency_us = excluded.latency_us, cert_expires = excluded.cert_expires,
			failures = excluded.failures, down_checks = excluded.down_checks, cert_notified = excluded.cert_notified,
			before_status = excluded.before_status, before_since = excluded.before_since, cpu_bp = excluded.cpu_bp,
			memory_bp = excluded.memory_bp, details = excluded.details`),
		st.MonitorID, st.Status, st.Since.UnixMilli(), st.Message, st.LastCheck.UnixMilli(), latencyMS(st.Latency), latencyUS(st.Latency), cert,
		st.Failures, st.DownChecks, st.CertNotified, st.BeforeStatus, millisOrZero(st.BeforeSince), stCPU, stMemory, string(st.Details)); err != nil {
		return err
	}
	if len(r.Storage) > 0 {
		// Parameterized: every value is a bound argument, not SQL text.
		// nosemgrep
		if _, err := tx.ExecContext(ctx, s.q(`
			INSERT INTO storage_samples (monitor_id, bucket, at, data) VALUES (?, ?, ?, ?)
			ON CONFLICT (monitor_id, bucket) DO UPDATE SET at = excluded.at, data = excluded.data`),
			b.MonitorID, at-at%storageBucket, at, string(r.Storage)); err != nil {
			return err
		}
	}
	if b.Status == "maintenance" {
		return nil
	}
	up, down := 1, 0
	if b.Status == "down" {
		up, down = 0, 1
	}
	var sum, us, count int64
	if b.Latency >= 0 {
		sum, us, count = b.Latency.Milliseconds(), b.Latency.Microseconds(), 1
	}
	var cpuSum, memorySum, usages, values int64
	if b.Usage != nil {
		cpuSum, memorySum, usages = cpu, memory, 1
	}
	var valueSum float64
	if b.Value != nil {
		valueSum, values = *b.Value, 1
	}
	for _, t := range []struct {
		table string
		size  int64
	}{{"stats_hourly", hour}, {"stats_daily", day}} {
		// The table name is one of the two constants above; the values are
		// bound arguments.
		// nosemgrep
		if _, err := tx.ExecContext(ctx, s.q(`
			INSERT INTO `+t.table+` (monitor_id, bucket, up, down, latency_sum, latency_us_sum, latency_count,
				cpu_bp_sum, memory_bp_sum, usage_count, value_sum, value_count)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (monitor_id, bucket) DO UPDATE SET up = `+t.table+`.up + excluded.up,
				down = `+t.table+`.down + excluded.down, latency_sum = `+t.table+`.latency_sum + excluded.latency_sum,
				latency_us_sum = `+t.table+`.latency_us_sum + excluded.latency_us_sum,
				latency_count = `+t.table+`.latency_count + excluded.latency_count,
				cpu_bp_sum = `+t.table+`.cpu_bp_sum + excluded.cpu_bp_sum,
				memory_bp_sum = `+t.table+`.memory_bp_sum + excluded.memory_bp_sum,
				usage_count = `+t.table+`.usage_count + excluded.usage_count,
				value_sum = `+t.table+`.value_sum + excluded.value_sum,
				value_count = `+t.table+`.value_count + excluded.value_count`),
			b.MonitorID, at-at%t.size, up, down, sum, us, count, cpuSum, memorySum, usages, valueSum, values); err != nil {
			return err
		}
	}
	return nil
}

// States returns every monitor's saved state, by monitor ID.
func (s *Store) States(ctx context.Context) (map[int64]MonitorState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT monitor_id, status, since, message, last_check, latency_us, cert_expires,
		failures, down_checks, cert_notified, before_status, before_since, cpu_bp, memory_bp, details FROM monitor_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]MonitorState{}
	for rows.Next() {
		var st MonitorState
		var since, last, latency, cert, before, cpu, memory int64
		var details string
		if err := rows.Scan(&st.MonitorID, &st.Status, &since, &st.Message, &last, &latency, &cert, &st.Failures, &st.DownChecks,
			&st.CertNotified, &st.BeforeStatus, &before, &cpu, &memory, &details); err != nil {
			return nil, err
		}
		if details != "" {
			st.Details = json.RawMessage(details)
		}
		st.Usage = fromUsageBP(cpu, memory)
		st.Since, st.LastCheck, st.Latency, st.CertExpires = fromMillis(since), fromMillis(last), fromLatency(latency), fromMillis(cert)
		st.BeforeSince = fromMillis(before)
		out[st.MonitorID] = st
	}
	return out, rows.Err()
}

func scanBeats(rows *sql.Rows) ([]Beat, error) {
	defer rows.Close()
	var out []Beat
	for rows.Next() {
		var b Beat
		var at, latency, cpu, memory int64
		var value sql.NullFloat64
		if err := rows.Scan(&b.MonitorID, &at, &b.Status, &latency, &b.Message, &b.Important, &cpu, &memory, &value); err != nil {
			return nil, err
		}
		b.At, b.Latency, b.Usage = fromMillis(at), fromLatency(latency), fromUsageBP(cpu, memory)
		if value.Valid {
			b.Value = &value.Float64
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// Heartbeats returns a monitor's heartbeats from since on, newest first, at
// most limit of them.
func (s *Store) Heartbeats(ctx context.Context, id int64, since time.Time, limit int) ([]Beat, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT monitor_id, at, status, latency_us, message, important, cpu_bp, memory_bp, value FROM heartbeats
		WHERE monitor_id = ? AND at >= ? ORDER BY at DESC, id DESC LIMIT ?`), id, since.UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	return scanBeats(rows)
}

// MonitorChanges returns a monitor's status changes from since on, newest
// first, at most limit of them.
func (s *Store) MonitorChanges(ctx context.Context, id int64, since time.Time, limit int) ([]Beat, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT monitor_id, at, status, latency_us, message, important, cpu_bp, memory_bp, value FROM heartbeats
		WHERE monitor_id = ? AND at >= ? AND important = ? ORDER BY at DESC, id DESC LIMIT ?`), id, since.UnixMilli(), true, limit)
	if err != nil {
		return nil, err
	}
	return scanBeats(rows)
}

// Change is a heartbeat that changed its monitor's status, with its ID.
type Change struct {
	ID int64
	Beat
}

// Changes returns every monitor's status changes, newest first: limit of
// them (see AuditFilter.Limit) after skipping offset, only those with an ID
// below before when it is above 0.
func (s *Store) Changes(ctx context.Context, before int64, offset, n int) ([]Change, error) {
	if before <= 0 {
		before = math.MaxInt64
	}
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT id, monitor_id, at, status, latency_us, message, important FROM heartbeats
		WHERE important = ? AND id < ? ORDER BY id DESC LIMIT ? OFFSET ?`), true, before, limit(n), max(offset, 0))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		var c Change
		var at, latency int64
		if err := rows.Scan(&c.ID, &c.MonitorID, &at, &c.Status, &latency, &c.Message, &c.Important); err != nil {
			return nil, err
		}
		c.At, c.Latency = fromMillis(at), fromLatency(latency)
		out = append(out, c)
	}
	return out, rows.Err()
}

// CountChanges returns how many status changes there are.
func (s *Store) CountChanges(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM heartbeats WHERE important = ?`), true).Scan(&n)
	return n, err
}

// RecentBeats returns the last n heartbeats of every monitor, oldest first.
// Each monitor's are read from the end of its index, so the time taken
// does not grow with the heartbeats kept.
func (s *Store) RecentBeats(ctx context.Context, n int) (map[int64][]Beat, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT h.monitor_id, h.at, h.status, h.latency_us, h.message, h.important, h.cpu_bp, h.memory_bp, h.value
		FROM monitors m JOIN heartbeats h ON h.id IN (
			SELECT id FROM heartbeats WHERE monitor_id = m.id ORDER BY at DESC, id DESC LIMIT ?)
		ORDER BY h.monitor_id, h.at, h.id`), n)
	if err != nil {
		return nil, err
	}
	beats, err := scanBeats(rows)
	out := map[int64][]Beat{}
	for _, b := range beats {
		out[b.MonitorID] = append(out[b.MonitorID], b)
	}
	return out, err
}

// Totals are check counts over a period.
type Totals struct {
	Up, Down     int64
	LatencySum   int64 // microseconds
	LatencyCount int64
	// CPUSum and MemorySum add up the checks' use in hundredths of a
	// percent; UsageCount is how many checks had it.
	CPUSum, MemorySum, UsageCount int64
	// ValueSum adds up the numbers the checks measured; ValueCount is how
	// many checks had one.
	ValueSum   float64
	ValueCount int64
}

// Uptime is the share of checks that were up, from 0 to 1; -1 without checks.
func (t Totals) Uptime() float64 {
	if t.Up+t.Down == 0 {
		return -1
	}
	return float64(t.Up) / float64(t.Up+t.Down)
}

// AvgLatency is the mean response time; -1 without any.
func (t Totals) AvgLatency() time.Duration {
	if t.LatencyCount == 0 {
		return -1
	}
	return time.Duration(t.LatencySum/t.LatencyCount) * time.Microsecond
}

// AvgUsage is the mean use; nil without any.
func (t Totals) AvgUsage() *Usage {
	if t.UsageCount == 0 {
		return nil
	}
	return &Usage{CPU: float64(t.CPUSum) / float64(t.UsageCount) / 100, Memory: float64(t.MemorySum) / float64(t.UsageCount) / 100}
}

// AvgValue is the mean of the numbers the checks measured; nil without any.
func (t Totals) AvgValue() *float64 {
	if t.ValueCount == 0 {
		return nil
	}
	v := t.ValueSum / float64(t.ValueCount)
	return &v
}

// HourlyTotals adds up every monitor's hourly stats from the hour that
// contains since.
func (s *Store) HourlyTotals(ctx context.Context, since time.Time) (map[int64]Totals, error) {
	return s.cachedTotals(ctx, "stats_hourly", hour, since.UnixMilli()-since.UnixMilli()%hour)
}

// DailyTotals adds up every monitor's daily stats from the day that
// contains since.
func (s *Store) DailyTotals(ctx context.Context, since time.Time) (map[int64]Totals, error) {
	return s.cachedTotals(ctx, "stats_daily", day, since.UnixMilli()-since.UnixMilli()%day)
}

// MonitorHourlyTotals adds up one monitor's hourly stats from the hour that
// contains since.
func (s *Store) MonitorHourlyTotals(ctx context.Context, id int64, since time.Time) (Totals, error) {
	t, err := s.totals(ctx, "stats_hourly", since.UnixMilli()-since.UnixMilli()%hour, 0, id)
	return t[id], err
}

// MonitorDailyTotals adds up one monitor's daily stats from the day that
// contains since.
func (s *Store) MonitorDailyTotals(ctx context.Context, id int64, since time.Time) (Totals, error) {
	t, err := s.totals(ctx, "stats_daily", since.UnixMilli()-since.UnixMilli()%day, 0, id)
	return t[id], err
}

// totals adds up the stats in table from the period that starts at from,
// until the one that starts at to (0: to the latest), of one monitor (0:
// of each).
func (s *Store) totals(ctx context.Context, table string, from, to, monitor int64) (map[int64]Totals, error) {
	where, args := "bucket >= ?", []any{from}
	if to > 0 {
		where, args = where+" AND bucket < ?", append(args, to)
	}
	if monitor > 0 {
		where, args = where+" AND monitor_id = ?", append(args, monitor)
	}
	// The latest periods of every monitor are a few rows, found by the
	// index on bucket; SQLite would rather read every row in monitor_id
	// order to group them, unless told not to.
	id := "monitor_id"
	if to == 0 && monitor == 0 && s.dialect == SQLite {
		id = "+monitor_id"
	}
	// The table name is one of two constants and the rest fixed text; the
	// values are bound arguments.
	// nosemgrep
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT `+id+`, CAST(SUM(up) AS BIGINT), CAST(SUM(down) AS BIGINT),
		CAST(SUM(latency_us_sum) AS BIGINT), CAST(SUM(latency_count) AS BIGINT), CAST(SUM(cpu_bp_sum) AS BIGINT),
		CAST(SUM(memory_bp_sum) AS BIGINT), CAST(SUM(usage_count) AS BIGINT), SUM(value_sum), CAST(SUM(value_count) AS BIGINT)
		FROM `+table+` WHERE `+where+` GROUP BY `+id), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]Totals{}
	for rows.Next() {
		var id int64
		var t Totals
		if err := rows.Scan(&id, &t.Up, &t.Down, &t.LatencySum, &t.LatencyCount, &t.CPUSum, &t.MemorySum,
			&t.UsageCount, &t.ValueSum, &t.ValueCount); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// HourBucket is one monitor's counts for one hour, or one day from Days.
type HourBucket struct {
	Start time.Time
	Totals
}

// Hours returns a monitor's hourly stats from the hour that contains since,
// oldest first.
func (s *Store) Hours(ctx context.Context, id int64, since time.Time) ([]HourBucket, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT bucket, up, down, latency_us_sum, latency_count, cpu_bp_sum, memory_bp_sum,
		usage_count, value_sum, value_count FROM stats_hourly WHERE monitor_id = ? AND bucket >= ? ORDER BY bucket`),
		id, since.UnixMilli()-since.UnixMilli()%hour)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HourBucket
	for rows.Next() {
		var b HourBucket
		var start int64
		if err := rows.Scan(&start, &b.Up, &b.Down, &b.LatencySum, &b.LatencyCount, &b.CPUSum, &b.MemorySum, &b.UsageCount,
			&b.ValueSum, &b.ValueCount); err != nil {
			return nil, err
		}
		b.Start = fromMillis(start)
		out = append(out, b)
	}
	return out, rows.Err()
}

// AllHours returns every monitor's hourly stats from the hour that contains
// since, oldest first, by monitor ID.
func (s *Store) AllHours(ctx context.Context, since time.Time) (map[int64][]HourBucket, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT monitor_id, bucket, up, down, latency_us_sum, latency_count, cpu_bp_sum,
		memory_bp_sum, usage_count, value_sum, value_count FROM stats_hourly WHERE bucket >= ? ORDER BY monitor_id, bucket`),
		since.UnixMilli()-since.UnixMilli()%hour)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]HourBucket{}
	for rows.Next() {
		var b HourBucket
		var id, start int64
		if err := rows.Scan(&id, &start, &b.Up, &b.Down, &b.LatencySum, &b.LatencyCount, &b.CPUSum, &b.MemorySum,
			&b.UsageCount, &b.ValueSum, &b.ValueCount); err != nil {
			return nil, err
		}
		b.Start = fromMillis(start)
		out[id] = append(out[id], b)
	}
	return out, rows.Err()
}

// Days returns every monitor's daily stats from the day that contains
// since (days in UTC), oldest first, by monitor ID.
func (s *Store) Days(ctx context.Context, since time.Time) (map[int64][]HourBucket, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT monitor_id, bucket, up, down, latency_us_sum, latency_count FROM stats_daily
		WHERE bucket >= ? ORDER BY monitor_id, bucket`), since.UnixMilli()-since.UnixMilli()%day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]HourBucket{}
	for rows.Next() {
		var b HourBucket
		var id, start int64
		if err := rows.Scan(&id, &start, &b.Up, &b.Down, &b.LatencySum, &b.LatencyCount); err != nil {
			return nil, err
		}
		b.Start = fromMillis(start)
		out[id] = append(out[id], b)
	}
	return out, rows.Err()
}

// FleetHours returns every monitor's hourly stats added together, from the
// hour that contains since, oldest first: how many checks Eyrie made.
func (s *Store) FleetHours(ctx context.Context, since time.Time) ([]HourBucket, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT bucket, SUM(up), SUM(down), SUM(latency_us_sum), SUM(latency_count)
		FROM stats_hourly WHERE bucket >= ? GROUP BY bucket ORDER BY bucket`), since.UnixMilli()-since.UnixMilli()%hour)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HourBucket
	for rows.Next() {
		var b HourBucket
		var start int64
		if err := rows.Scan(&start, &b.Up, &b.Down, &b.LatencySum, &b.LatencyCount); err != nil {
			return nil, err
		}
		b.Start = fromMillis(start)
		out = append(out, b)
	}
	return out, rows.Err()
}

// Prune deletes heartbeats older than beats, hourly stats and storage
// samples older than hours
// and daily stats and audit log entries older than days.
func (s *Store) Prune(ctx context.Context, beats, hours, days time.Time) error {
	for _, p := range []struct {
		query  string
		before time.Time
	}{
		{`DELETE FROM heartbeats WHERE at < ?`, beats},
		{`DELETE FROM stats_hourly WHERE bucket < ?`, hours},
		{`DELETE FROM storage_samples WHERE bucket < ?`, hours},
		{`DELETE FROM stats_daily WHERE bucket < ?`, days},
		{`DELETE FROM audit_log WHERE at < ?`, days},
	} {
		if _, err := s.db.ExecContext(ctx, s.q(p.query), p.before.UnixMilli()); err != nil {
			return err
		}
	}
	s.cache.reset()
	return nil
}

// StorageSample is what an SNMP storage check read of its device.
type StorageSample struct {
	At   time.Time
	Data json.RawMessage // a check.StorageDevice
}

// StorageSamples returns a monitor's storage samples since a time, oldest
// first.
func (s *Store) StorageSamples(ctx context.Context, monitor int64, since time.Time) ([]StorageSample, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT at, data FROM storage_samples WHERE monitor_id = ? AND bucket >= ? ORDER BY bucket`),
		monitor, since.UnixMilli()-since.UnixMilli()%storageBucket)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StorageSample
	for rows.Next() {
		var at int64
		var data string
		if err := rows.Scan(&at, &data); err != nil {
			return nil, err
		}
		out = append(out, StorageSample{At: fromMillis(at), Data: json.RawMessage(data)})
	}
	return out, rows.Err()
}
