// SPDX-License-Identifier: AGPL-3.0-or-later

package analysis

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// A download that stalls is given up at the install's deadline, so the
// next try can come.
func TestClaudeCodeInstallDeadline(t *testing.T) {
	stalled := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/stable":
			io.WriteString(w, "2.1.308\n") //nolint:errcheck // a test's answer
		case "/2.1.308/manifest.json":
			json.NewEncoder(w).Encode(map[string]any{"platforms": map[string]any{ //nolint:errcheck,errchkjson // a test's answer
				"linux-x64": map[string]any{"checksum": strings.Repeat("a", 64), "size": 1000}}})
		default:
			// The binary starts, then nothing more comes.
			w.Header().Set("Content-Length", "1000")
			io.WriteString(w, "#!/bin/sh\n") //nolint:errcheck // a test's answer
			w.(http.Flusher).Flush()
			select {
			case <-stalled:
			case <-req.Context().Done():
			}
		}
	}))
	t.Cleanup(func() {
		close(stalled)
		srv.Close()
	})
	c := newClaudeCode(t, &releases{srv: srv})
	c.Timeout = 200 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- c.Install(context.Background()) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "did not finish within 200ms") {
			t.Errorf("install: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the install waits for a stalled download without end")
	}
	if s := c.Status(); s.State != "failed" {
		t.Errorf("status %+v", s)
	}
}

func TestClaudeEnv(t *testing.T) {
	got := claudeEnv([]string{
		"EYRIE_SECRET_KEY=k", "EYRIE_DATABASE_URL=postgres://db.example.com/eyrie", "CLAUDE_CODE_OAUTH_TOKEN=tok",
		"HOME=/root", "PATH=/usr/bin", "HTTPS_PROXY=http://proxy.example.com:3128", "SSL_CERT_FILE=/ca.pem", "PATHS=x", "broken",
	})
	want := []string{"CLAUDE_CODE_OAUTH_TOKEN=tok", "HOME=/root", "PATH=/usr/bin", "HTTPS_PROXY=http://proxy.example.com:3128", "SSL_CERT_FILE=/ca.pem"}
	if !slices.Equal(got, want) {
		t.Errorf("env %q", got)
	}
}

// Claude Code is run with its sign-in, not with Eyrie's own secrets.
func TestRunCommandEnvironment(t *testing.T) {
	t.Setenv("EYRIE_SECRET_KEY", "eyrie's own")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "the sign-in")
	out, err := runCommand(context.Background(), t.TempDir(), []string{"DISABLE_AUTOUPDATER=1"}, nil,
		"sh", "-c", `echo "[$EYRIE_SECRET_KEY] [$CLAUDE_CODE_OAUTH_TOKEN] [$DISABLE_AUTOUPDATER]"`)
	if err != nil || string(out) != "[] [the sign-in] [1]\n" {
		t.Errorf("%q %v", out, err)
	}
}
