// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zjcochran/eyrie/internal/engine"
)

// hub sends events to the browsers that listen at /api/v1/events. A slow
// browser misses events rather than holding the others up.
type hub struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
}

func newHub() *hub { return &hub{clients: map[chan []byte]struct{}{}} }

// publish sends an event to every listener. It never blocks.
func (h *hub) publish(kind string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	msg := fmt.Appendf(nil, "event: %s\ndata: %s\n\n", kind, payload)
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		select {
		case c <- msg:
		default:
		}
	}
}

// Publish sends a heartbeat from the engine to listeners.
func (s *Server) Publish(ev engine.Event) {
	v := viewBeat(ev.Beat)
	v.Details = ev.Details
	s.hub.publish("beat", v)
}

// keepalive is how often an idle stream gets a comment, so proxies keep it
// open, and is checked for a session or token that ended.
const keepalive = 25 * time.Second

// events streams Server-Sent Events: "beat" with a heartbeat, "monitors"
// when a monitor is added, changed or deleted.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		invalid(w, http.StatusInternalServerError, "Streaming is not supported here.")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // nginx: do not buffer
	c := make(chan []byte, 64)
	s.hub.mu.Lock()
	s.hub.clients[c] = struct{}{}
	s.hub.mu.Unlock()
	defer func() {
		s.hub.mu.Lock()
		delete(s.hub.clients, c)
		s.hub.mu.Unlock()
	}()
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	tick := time.NewTicker(s.keepalive)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopping:
			return
		case msg := <-c:
			w.Write(msg) //nolint:errcheck,gosec // the next write or the context ends a gone client
		case <-tick.C:
			// A stream outlives the request that opened it: it ends when
			// its session or API token has.
			if !s.stillAllowed(r) {
				return
			}
			fmt.Fprint(w, ": keepalive\n\n")
		}
		flusher.Flush()
	}
}

// stillAllowed reports whether the session or API token a read request
// came with is still good: not signed out, expired, disabled or revoked.
func (s *Server) stillAllowed(r *http.Request) bool {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		_, ok, err := s.Store.UseAPIToken(r.Context(), strings.TrimSpace(token), s.now())
		return ok && err == nil
	}
	sess, err := s.loadSession(r)
	return sess != nil && err == nil
}
