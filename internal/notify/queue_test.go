// SPDX-License-Identifier: AGPL-3.0-or-later

package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zjcochran/eyrie/internal/store"
)

// stuck is a receiver that answers nothing until released; it records the
// titles of the messages in the order they came.
type stuck struct {
	srv     *httptest.Server
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	titles  []string
}

func newStuck(t *testing.T) *stuck {
	s := &stuck{release: make(chan struct{})}
	s.srv = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		var m Message
		b, _ := io.ReadAll(req.Body)
		json.Unmarshal(b, &m) //nolint:errcheck // a test's own message
		s.mu.Lock()
		s.titles = append(s.titles, m.Title)
		s.mu.Unlock()
		<-s.release
	}))
	t.Cleanup(func() {
		s.free()
		s.srv.Close()
	})
	return s
}

func (s *stuck) free() { s.once.Do(func() { close(s.release) }) }

func (s *stuck) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.titles...)
}

// A channel that does not answer delays only its own messages, which
// still arrive in order.
func TestSlowChannelDelaysOnlyItself(t *testing.T) {
	n := newNotifier(t)
	slow, ok := newStuck(t), newReceiver(t)
	link(t, n, Channel{Name: "Slow", Kind: KindWebhook, URL: slow.srv.URL, Enabled: true})
	link(t, n, Channel{Name: "OK", Kind: KindWebhook, URL: ok.srv.URL, Enabled: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go n.Run(ctx)
	names := []string{"DB", "Web", "Mail"}
	for _, name := range names {
		n.Monitor(store.Monitor{ID: 1, Name: name}, store.Beat{MonitorID: 1, At: t0, Status: "down", Important: true, Latency: -1}, time.Time{})
	}
	waitFor(t, "every alert on the channel that answers", func() bool { return len(ok.got()) == len(names) })
	if got := slow.got(); len(got) != 1 {
		t.Errorf("the slow channel got %v while its first message waits", got)
	}
	slow.free()
	waitFor(t, "every alert on the slow channel", func() bool { return len(slow.got()) == len(names) })
	if got := strings.Join(slow.got(), ", "); got != "DB is down, Web is down, Mail is down" {
		t.Errorf("order on the slow channel: %s", got)
	}
}

// More messages than a channel's queue holds are dropped, and logged.
func TestChannelQueueFull(t *testing.T) {
	n := newNotifier(t)
	var log bytes.Buffer
	var logMu sync.Mutex
	n.Log = slog.New(slog.NewTextHandler(lockedWriter{&log, &logMu}, nil))
	slow := newStuck(t)
	link(t, n, Channel{Name: "Slow", Kind: KindWebhook, URL: slow.srv.URL, Enabled: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n.deliver(ctx, job{monitorID: 1, msg: testMessage()})
	waitFor(t, "the first message to be on its way", func() bool { return len(slow.got()) == 1 })
	for range perChannel + 2 {
		n.deliver(ctx, job{monitorID: 1, msg: testMessage()})
	}
	logMu.Lock()
	dropped := strings.Count(log.String(), "notification dropped: too many are waiting for the channel\" channel=Slow")
	logMu.Unlock()
	if _, failed := n.Counts(); dropped != 2 || failed != 2 {
		t.Errorf("%d drops logged, %d counted, want 2", dropped, failed)
	}
}

type lockedWriter struct {
	w  io.Writer
	mu *sync.Mutex
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
