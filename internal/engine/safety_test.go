// SPDX-License-Identifier: AGPL-3.0-or-later

package engine

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zjcochran/eyrie/internal/check"
	"github.com/zjcochran/eyrie/internal/store"
)

// sync waits until the engine's loop has done what was asked before.
func (h *harness) sync() {
	h.t.Helper()
	if err := h.e.do(context.Background(), func() error { return nil }); err != nil {
		h.t.Fatal(err)
	}
}

// A restore goes on, and the monitors are loaded again, when the request
// that asked for it is gone.
func TestReplaceOutlivesItsRequest(t *testing.T) {
	h := newHarness(t)
	h.start()
	h.add(monitor("DB", "port", portConfig))
	h.next()
	ctx, cancel := context.WithCancel(context.Background())
	var swapErr error
	h.e.Replace(ctx, func(ctx context.Context) error { //nolint:errcheck // the request is cancelled; checked below
		cancel() // the client went away
		_, swapErr = h.st.Monitors(ctx)
		return swapErr
	})
	h.sync()
	if swapErr != nil {
		t.Errorf("the swap was cancelled with its request: %v", swapErr)
	}
	if st := h.e.Statuses(); len(st) != 1 {
		t.Errorf("monitors after a restore whose request was cancelled: %+v\n%s", st, h.logged())
	}
}

// When the monitors cannot be loaded, the engine says so and tries again.
func TestReloadTriesAgain(t *testing.T) {
	h := newHarness(t)
	h.start()
	m := h.add(monitor("DB", "port", portConfig))
	h.next()
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	h.e.do(context.Background(), func() error { //nolint:errcheck // the error is the point
		if err := h.e.reload(gone); err == nil {
			t.Error("loaded without a database")
		}
		return nil
	})
	if len(h.e.Statuses()) != 0 || !strings.Contains(h.logged(), "level=ERROR msg=\"cannot load the monitors") {
		t.Fatalf("after a failed load: %+v\n%s", h.e.Statuses(), h.logged())
	}
	h.clock.Advance(reloadEvery)
	deadline := time.Now().Add(5 * time.Second)
	for len(h.e.Statuses()) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("the monitors were not loaded again")
		}
		time.Sleep(5 * time.Millisecond)
		h.sync()
	}
	// They are checked again.
	h.clock.Advance(time.Minute)
	if b := h.next(); b.MonitorID != m.ID {
		t.Errorf("check after the reload %+v", b)
	}
}

// panicAgents checks with a checker that panics.
type panicAgents struct{}

func (panicAgents) Checker(*check.Env, store.Monitor) (check.Checker, error) {
	return panicAgents{}, nil
}

func (panicAgents) Check(context.Context) check.Result { panic("index out of range") }

func TestCheckPanicIsAFailedCheck(t *testing.T) {
	h := newHarness(t)
	h.e.Agents = panicAgents{}
	h.start()
	m := monitor("Edge", "port", portConfig)
	m.AgentID = 7
	m = h.add(m)
	b := h.next()
	if b.MonitorID != m.ID || b.Status != "down" || !strings.Contains(b.Message, "panic: index out of range") {
		t.Errorf("heartbeat %+v", b)
	}
	if log := h.logged(); !strings.Contains(log, "level=ERROR msg=\"a check panicked\" monitor=Edge") {
		t.Errorf("log %s", log)
	}
	// The engine goes on.
	local := h.add(monitor("DB", "port", portConfig))
	if b := h.next(); b.MonitorID != local.ID || b.Status != "up" {
		t.Errorf("next heartbeat %+v", b)
	}
}

// A check on an agent waits for the agent, so it takes none of the
// workers that run Eyrie's own checks.
func TestAgentChecksTakeNoWorker(t *testing.T) {
	h := newHarness(t)
	h.e.Agents = fakeAgents{check.Result{OK: true, Message: "Checked on the agent", Latency: -1}}
	h.start()
	for i := 0; i < Workers; i++ {
		h.e.sem <- struct{}{} // every worker is busy
	}
	defer func() {
		for i := 0; i < Workers; i++ {
			<-h.e.sem
		}
	}()
	m := monitor("Edge", "port", portConfig)
	m.AgentID = 7
	m = h.add(m)
	if b := h.next(); b.MonitorID != m.ID || b.Status != "up" {
		t.Errorf("heartbeat %+v", b)
	}
}

func TestCleanMessage(t *testing.T) {
	for in, want := range map[string]string{
		"":                  "",
		"200 OK":            "200 OK",
		"caf\xc3":           "caf�", // cut in the middle of é
		"a\x00b\xff":        "ab�",
		"Zażółć gęślą jaźń": "Zażółć gęślą jaźń",
	} {
		if got := cleanMessage(in); got != want {
			t.Errorf("cleanMessage(%q) = %q, want %q", in, got, want)
		}
	}
	long := cleanMessage(strings.Repeat("é", MaxMessage))
	if len(long) > MaxMessage || !utf8.ValidString(long) || !strings.HasSuffix(long, "é…") {
		t.Errorf("long message: %d bytes, valid %v, ends %q", len(long), utf8.ValidString(long), long[len(long)-8:])
	}
}

// A message no database keeps as text is cleaned where the heartbeat is
// made.
func TestBeatMessageIsCleaned(t *testing.T) {
	h := newHarness(t)
	var notified atomic.Value
	h.e.OnNotify = func(_ store.Monitor, b store.Beat, _ time.Time) { notified.Store(b.Message) }
	h.start()
	m := h.add(monitor("Job", "push", `{}`))
	if err := h.e.Push(context.Background(), m.ID, false, "disk\x00 full \xff", -1); err != nil {
		t.Fatal(err)
	}
	if b := h.next(); b.Message != "disk full �" {
		t.Errorf("heartbeat message %q", b.Message)
	}
	if got := h.e.Statuses()[m.ID].Message; got != "disk full �" {
		t.Errorf("status message %q", got)
	}
	if got, _ := notified.Load().(string); got != "disk full �" {
		t.Errorf("notified message %q", got)
	}
}

// A batch that cannot be saved is tried once more; records the database
// refuses are not.
func TestWriterTriesOnceMore(t *testing.T) {
	h := newHarness(t)
	var calls atomic.Int32
	h.e.save = func(ctx context.Context, recs []store.Record) error {
		switch calls.Add(1) {
		case 1:
			return errors.New("database is locked")
		case 2:
			if err := h.st.Save(ctx, recs); err != nil {
				return err
			}
			return &store.SkippedError{Count: 3, Err: errors.New("invalid byte sequence")}
		}
		return h.st.Save(ctx, recs)
	}
	h.start()
	m := h.add(monitor("DB", "port", portConfig))
	b := h.next()
	h.stop()
	if n := calls.Load(); n != 2 {
		t.Errorf("%d saves, want the failed one and one more", n)
	}
	beats, err := h.st.Heartbeats(context.Background(), m.ID, b.At.Add(-time.Second), 10)
	if err != nil || len(beats) != 1 {
		t.Errorf("saved after one failure: %+v %v", beats, err)
	}
	log := h.logged()
	if !strings.Contains(log, "trying once more") || !strings.Contains(log, "some are dropped\" count=3") {
		t.Errorf("log %s", log)
	}
}

// A host that answers with two certificates is warned of each once, not
// every time the certificate seen changes.
func TestCertWarningsOfAlternatingCertificates(t *testing.T) {
	h := newHarness(t)
	warnings := make(chan int, 10)
	h.e.CertDays = func() []int { return []int{21, 14, 7} }
	h.e.OnCert = func(_ store.Monitor, _ time.Time, days int) { warnings <- days }
	first, second := t0.Add(10*24*time.Hour+time.Hour), t0.Add(80*24*time.Hour)
	h.setCert(first)
	h.start()
	h.add(monitor("Shop", "http", `{"url":"https://shop.example.com","notify_cert_expiry":true}`))
	h.next()
	if d := <-warnings; d != 10 {
		t.Errorf("first warning %d", d)
	}
	for i, cert := range []time.Time{second, first, second, first} {
		h.setCert(cert)
		h.clock.Advance(time.Minute)
		h.next()
		select {
		case d := <-warnings:
			t.Errorf("check %d: warned again, %d days", i+1, d)
		default:
		}
	}
	// The other certificate is still warned of when its time comes.
	h.setCert(second)
	h.clock.Advance(70 * 24 * time.Hour)
	h.next()
	if d := <-warnings; d != 9 {
		t.Errorf("warning of the second certificate %d", d)
	}
}
