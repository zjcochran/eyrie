// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zjcochran/eyrie/internal/agentauth"
	"github.com/zjcochran/eyrie/internal/store"
)

// eventually retries cond for up to 5 seconds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 100 {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s did not happen", what)
}

func portMonitor(name string) map[string]any {
	return map[string]any{"name": name, "type": "port", "settings": map[string]any{"host": "db.example.com", "port": 5432}}
}

// create makes a monitor as admin and returns it.
func create(t *testing.T, admin *client, body map[string]any) monitorView {
	t.Helper()
	var m monitorView
	if code, msg := admin.errorOf("POST", "/api/v1/monitors", body); code != http.StatusCreated {
		t.Fatalf("create %v: %d %s", body, code, msg)
	}
	var list []monitorView
	admin.call("GET", "/api/v1/monitors", nil, &list)
	for _, v := range list {
		if v.Name == body["name"] {
			m = v
		}
	}
	return m
}

// statusOf reads a monitor's status.
func statusOf(c *client, id int64) string {
	var m monitorView
	c.call("GET", fmt.Sprintf("/api/v1/monitors/%d", id), nil, &m)
	return m.Status.Status
}

func TestCreateMonitorDefaults(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	var m monitorView
	if code := admin.call("POST", "/api/v1/monitors", portMonitor("DB"), &m); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	if m.Interval != 60 || m.RetryInterval != 60 || m.Timeout != 48 || !m.Active || m.Retries != 0 || m.GroupID != nil ||
		string(m.Settings) != `{"host":"db.example.com","port":5432}` || m.PushURL != "" {
		t.Errorf("defaults %+v", m)
	}
	eventually(t, "the first check", func() bool { return statusOf(admin, m.ID) == "up" })
	var got monitorView
	admin.call("GET", fmt.Sprintf("/api/v1/monitors/%d", m.ID), nil, &got)
	if got.Status.Message != "Connected" || got.Status.LastCheck == nil || got.Status.LatencyMS == nil || got.Status.Since == nil {
		t.Errorf("status %+v", got.Status)
	}
	if !strings.Contains(e.log.String(), "monitor created") {
		t.Error("not logged")
	}
}

func TestMonitorValidation(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	var group groupView
	admin.call("POST", "/api/v1/groups", map[string]any{"name": "Site"}, &group)
	for _, c := range []struct {
		change map[string]any
		want   string
	}{
		{map[string]any{"name": " "}, "name"},
		{map[string]any{"type": "telepathy"}, "type must be one of"},
		{map[string]any{"interval": 10}, "interval"},
		{map[string]any{"interval": 60.5}, "interval"},
		{map[string]any{"retry_interval": 100000}, "retry interval"},
		{map[string]any{"timeout": 120}, "timeout"},
		{map[string]any{"retries": -1}, "retries"},
		{map[string]any{"resend_every": 10001}, "resend"},
		{map[string]any{"description": strings.Repeat("x", 2001)}, "description"},
		{map[string]any{"settings": map[string]any{"host": "db.example.com", "port": 0}}, "port"},
		{map[string]any{"type": "group"}, "type must be one of"},
		{map[string]any{"group_id": 9999}, "no group"},
	} {
		body := portMonitor("X")
		for k, v := range c.change {
			body[k] = v
		}
		if code, msg := admin.errorOf("POST", "/api/v1/monitors", body); code != http.StatusUnprocessableEntity ||
			!strings.Contains(strings.ToLower(msg), c.want) {
			t.Errorf("%v: %d %q", c.change, code, msg)
		}
	}
	body := portMonitor("In the group")
	body["group_id"] = group.ID
	if m := create(t, admin, body); m.GroupID == nil || *m.GroupID != group.ID {
		t.Errorf("group %+v", m.GroupID)
	}
}

func TestUpdateMonitor(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, portMonitor("DB"))
	path := fmt.Sprintf("/api/v1/monitors/%d", m.ID)
	change := portMonitor("Database")
	change["interval"], change["retries"], change["upside_down"] = 120, 2, true
	var got monitorView
	if code := admin.call("PUT", path, change, &got); code != http.StatusOK || got.Name != "Database" || got.Interval != 120 ||
		got.Retries != 2 || !got.UpsideDown {
		t.Fatalf("update: %d %+v", code, got)
	}
	change["type"] = "ping"
	if code, msg := admin.errorOf("PUT", path, change); code != http.StatusUnprocessableEntity || !strings.Contains(msg, "type") {
		t.Errorf("type change: %d %q", code, msg)
	}
	change["type"], change["name"] = "port", ""
	if code, _ := admin.errorOf("PUT", path, change); code != http.StatusUnprocessableEntity {
		t.Errorf("no name: %d", code)
	}
	change["name"], change["group_id"] = "Database", 9999
	if code, _ := admin.errorOf("PUT", path, change); code != http.StatusUnprocessableEntity {
		t.Errorf("into no group: %d", code)
	}
	if code := admin.call("PUT", "/api/v1/monitors/9999", portMonitor("x"), nil); code != http.StatusNotFound {
		t.Errorf("unknown: %d", code)
	}
}

func TestPauseCheckDelete(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, portMonitor("DB"))
	path := fmt.Sprintf("/api/v1/monitors/%d", m.ID)
	var got monitorView
	if code := admin.call("POST", path+"/pause", nil, &got); code != http.StatusOK || got.Active {
		t.Errorf("pause: %d %+v", code, got.Active)
	}
	if code, msg := admin.errorOf("POST", path+"/check", nil); code != http.StatusUnprocessableEntity || !strings.Contains(msg, "paused") {
		t.Errorf("check paused: %d %q", code, msg)
	}
	if code := admin.call("POST", path+"/resume", nil, &got); code != http.StatusOK || !got.Active {
		t.Errorf("resume: %d", code)
	}
	if code := admin.call("POST", path+"/check", nil, nil); code != http.StatusAccepted {
		t.Errorf("check: %d", code)
	}
	if code := admin.call("DELETE", path, nil, nil); code != http.StatusNoContent {
		t.Errorf("delete: %d", code)
	}
	for _, r := range [][2]string{{"DELETE", path}, {"GET", path}, {"POST", path + "/pause"}, {"POST", path + "/check"}} {
		if code := admin.call(r[0], r[1], nil, nil); code != http.StatusNotFound {
			t.Errorf("%s %s after delete: %d", r[0], r[1], code)
		}
	}
}

func TestMonitorAccess(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, portMonitor("DB"))
	bob, _ := e.addUser(admin, "bob", "viewer")
	var list []monitorView
	if code := bob.call("GET", "/api/v1/monitors", nil, &list); code != http.StatusOK || len(list) != 1 {
		t.Errorf("viewer list: %d %+v", code, list)
	}
	if code := bob.call("POST", "/api/v1/monitors", portMonitor("x"), nil); code != http.StatusForbidden {
		t.Errorf("viewer create: %d", code)
	}
	var tok newToken
	admin.call("POST", "/api/v1/tokens", map[string]string{"name": "ci"}, &tok)
	reader := e.client()
	if resp, _ := reader.do("GET", fmt.Sprintf("/api/v1/monitors/%d", m.ID), nil, "Authorization", "Bearer "+tok.Token); resp.StatusCode != http.StatusOK {
		t.Errorf("token read: %d", resp.StatusCode)
	}
	if resp, _ := reader.do("DELETE", fmt.Sprintf("/api/v1/monitors/%d", m.ID), nil, "Authorization", "Bearer "+tok.Token); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("token delete: %d", resp.StatusCode)
	}
	if code := e.client().call("GET", "/api/v1/monitors", nil, nil); code != http.StatusUnauthorized {
		t.Errorf("signed out: %d", code)
	}
	var types []struct {
		Name, Label string
		Agents      bool
		AgentOnly   bool `json:"agent_only"`
	}
	if bob.call("GET", "/api/v1/monitor-types", nil, &types); len(types) != 39 || types[0].Name != "dns" || !types[0].Agents || types[0].AgentOnly {
		t.Errorf("types %+v", types)
	}
	for i := 1; i < len(types); i++ {
		if strings.ToLower(types[i-1].Label) > strings.ToLower(types[i].Label) {
			t.Errorf("types not by label: %s before %s", types[i-1].Label, types[i].Label)
		}
	}
}

func TestHistory(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, portMonitor("DB"))
	path := fmt.Sprintf("/api/v1/monitors/%d", m.ID)
	var beats []beatView
	eventually(t, "a saved heartbeat", func() bool {
		admin.call("GET", path+"/heartbeats", nil, &beats)
		return len(beats) == 1
	})
	if b := beats[0]; b.Status != "up" || !b.Important || b.LatencyMS == nil || b.MonitorID != m.ID {
		t.Errorf("beat %+v", b)
	}
	if admin.call("GET", path+"/heartbeats?since=2100-01-01T00:00:00Z&limit=5", nil, &beats); len(beats) != 0 {
		t.Errorf("future: %+v", beats)
	}
	if code := admin.call("GET", path+"/heartbeats?since=yesterday", nil, nil); code != http.StatusBadRequest {
		t.Errorf("bad since: %d", code)
	}
	var hours []struct {
		Up, Down     int64
		AvgLatencyMS *float64 `json:"avg_latency_ms"`
	}
	// Worked out in the background.
	eventually(t, "the hourly stats", func() bool {
		admin.call("GET", path+"/hours?days=99", nil, &hours)
		return len(hours) == 1
	})
	if hours[0].Up != 1 || hours[0].AvgLatencyMS == nil {
		t.Errorf("hours %+v", hours)
	}
	// The uptime figures are worked out in the background.
	var list []monitorView
	eventually(t, "the uptime figures", func() bool {
		admin.call("GET", "/api/v1/monitors?beats=10", nil, &list)
		return len(list) == 1 && list[0].Uptime.Day != nil
	})
	if len(list[0].Beats) != 1 || *list[0].Uptime.Day != 1 || list[0].Uptime.Year == nil {
		t.Errorf("list with beats %+v", list)
	}
	for _, p := range []string{"/heartbeats", "/hours"} {
		if code := admin.call("GET", "/api/v1/monitors/9999"+p, nil, nil); code != http.StatusNotFound {
			t.Errorf("%s of unknown: %d", p, code)
		}
	}
}

func TestOverviewRoute(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, portMonitor("DB"))
	eventually(t, "a saved heartbeat", func() bool {
		var beats []beatView
		admin.call("GET", fmt.Sprintf("/api/v1/monitors/%d/heartbeats", m.ID), nil, &beats)
		return len(beats) == 1
	})
	var ov struct {
		Days []struct {
			MonitorID int64 `json:"monitor_id"`
			Days      []struct{ Up, Down int64 }
		}
		Hours []struct {
			Up, Down     int64
			AvgLatencyMS *float64 `json:"avg_latency_ms"`
		}
	}
	// Worked out in the background.
	eventually(t, "the overview", func() bool {
		admin.call("GET", "/api/v1/overview?days=500", nil, &ov)
		return len(ov.Days) == 1
	})
	if ov.Days[0].MonitorID != m.ID || len(ov.Days[0].Days) != 1 || ov.Days[0].Days[0].Up != 1 || len(ov.Hours) != 1 ||
		ov.Hours[0].Up != 1 || ov.Hours[0].AvgLatencyMS == nil {
		t.Errorf("overview %+v", ov)
	}
	// Sent again as encoded the first time; one monitor's alone.
	var again, one, other struct{ Days []json.RawMessage }
	admin.call("GET", "/api/v1/overview?days=90", nil, &again)
	admin.call("GET", fmt.Sprintf("/api/v1/overview?days=90&monitor=%d", m.ID), nil, &one)
	admin.call("GET", "/api/v1/overview?monitor=9999", nil, &other)
	if len(again.Days) != 1 || len(one.Days) != 1 || len(other.Days) != 0 {
		t.Errorf("again %v, one %v, other %v", again, one, other)
	}
	if code, _ := admin.errorOf("GET", "/api/v1/overview?monitor=x", nil); code != http.StatusBadRequest {
		t.Errorf("bad monitor: %d", code)
	}
}

func TestPushRoute(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, map[string]any{"name": "Backup", "type": "push"})
	if !strings.HasPrefix(m.PushURL, e.srv.URL+"/api/push/") || !strings.HasSuffix(m.PushURL, "?status=up&msg=OK&ping=") {
		t.Fatalf("push URL %q", m.PushURL)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(m.PushURL, e.srv.URL+"/api/push/"), "?status=up&msg=OK&ping=")
	script := e.client()
	if resp, body := script.do("GET", "/api/push/"+token+"?status=up&msg=done&ping=12.5", nil); resp.StatusCode != http.StatusOK ||
		string(body) != "{\"ok\":true}\n" {
		t.Errorf("push: %d %s", resp.StatusCode, body)
	}
	eventually(t, "the push", func() bool { return statusOf(admin, m.ID) == "up" })
	// POST from another origin works too: the token is the credential.
	if resp, _ := script.do("POST", "/api/push/"+token+"?status=down&msg="+strings.Repeat("x", 600), nil,
		"Sec-Fetch-Site", "cross-site"); resp.StatusCode != http.StatusOK {
		t.Errorf("cross-site push: %d", resp.StatusCode)
	}
	eventually(t, "the down push", func() bool { return statusOf(admin, m.ID) == "down" })
	if resp, body := script.do("GET", "/api/push/nope", nil); resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), `"ok":false`) {
		t.Errorf("unknown token: %d %s", resp.StatusCode, body)
	}
	admin.call("POST", fmt.Sprintf("/api/v1/monitors/%d/pause", m.ID), nil, nil)
	if resp, _ := script.do("GET", "/api/push/"+token, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("paused: %d", resp.StatusCode)
	}
	// Viewers and tokens do not see the URL: it can change the status.
	bob, _ := e.addUser(admin, "bob", "viewer")
	var seen monitorView
	if bob.call("GET", fmt.Sprintf("/api/v1/monitors/%d", m.ID), nil, &seen); seen.PushURL != "" {
		t.Errorf("a viewer sees the push URL")
	}
	// A new token, on request.
	var got monitorView
	body := map[string]any{"name": "Backup", "reset_push_token": true}
	if admin.call("PUT", fmt.Sprintf("/api/v1/monitors/%d", m.ID), body, &got); got.PushURL == m.PushURL || got.PushURL == "" {
		t.Errorf("reset token %q", got.PushURL)
	}
}

func TestManualStatus(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, map[string]any{"name": "Office power", "type": "manual"})
	path := fmt.Sprintf("/api/v1/monitors/%d/status", m.ID)
	if code := admin.call("POST", path, map[string]string{"status": "down", "message": "outage"}, nil); code != http.StatusOK {
		t.Fatalf("set: %d", code)
	}
	eventually(t, "the manual status", func() bool { return statusOf(admin, m.ID) == "down" })
	if code, _ := admin.errorOf("POST", path, map[string]string{"status": "sideways"}); code != http.StatusUnprocessableEntity {
		t.Errorf("bad status: %d", code)
	}
	db := create(t, admin, portMonitor("DB"))
	if code, _ := admin.errorOf("POST", fmt.Sprintf("/api/v1/monitors/%d/status", db.ID), map[string]string{"status": "up"}); code != http.StatusUnprocessableEntity {
		t.Errorf("set a port monitor: %d", code)
	}
	if code := admin.call("POST", path, []byte("{"), nil); code != http.StatusBadRequest {
		t.Errorf("bad JSON: %d", code)
	}
}

func TestEvents(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v1/events", nil)
	resp, err := admin.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type %q", resp.Header.Get("Content-Type"))
	}
	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	create(t, admin, portMonitor("DB"))
	seen := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for !seen["event: beat"] || !seen["event: monitors"] {
		select {
		case l := <-lines:
			seen[l] = true
			if strings.HasPrefix(l, "data: {\"monitor_id\"") && !strings.Contains(l, `"status":"up"`) {
				t.Errorf("beat %s", l)
			}
		case <-deadline:
			t.Fatalf("events seen: %v", seen)
		}
	}
}

func TestResourcesMonitor(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, map[string]any{"name": "Host", "type": "system-resources", "settings": map[string]any{"cpu_max": 90}})
	eventually(t, "the first check", func() bool { return statusOf(admin, m.ID) == "up" })
	var got monitorView
	admin.call("GET", fmt.Sprintf("/api/v1/monitors/%d", m.ID), nil, &got)
	if u := got.Status.Usage; u == nil || *u != (usageView{CPU: 30, Memory: 50}) || got.Status.Message != "CPU 30.0%, memory 50.0% of 8.0 GiB" {
		t.Errorf("status %+v", got.Status)
	}
	var beats []beatView
	eventually(t, "the heartbeat saved", func() bool {
		admin.call("GET", fmt.Sprintf("/api/v1/monitors/%d/heartbeats", m.ID), nil, &beats)
		return len(beats) > 0
	})
	if beats[0].Usage == nil || beats[0].Usage.CPU != 30 {
		t.Errorf("beats %+v", beats)
	}
	var hours []struct {
		AvgUsage *usageView `json:"avg_usage"`
	}
	// The hours come from the figures worked out in the background.
	eventually(t, "the hours worked out", func() bool {
		admin.call("GET", fmt.Sprintf("/api/v1/monitors/%d/hours?days=1", m.ID), nil, &hours)
		return len(hours) > 0
	})
	if hours[len(hours)-1].AvgUsage == nil || hours[len(hours)-1].AvgUsage.Memory != 50 {
		t.Errorf("hours %+v", hours)
	}
	_, body := e.client().do("GET", "/metrics", nil, "Authorization", "Bearer m3trics")
	for _, want := range []string{
		fmt.Sprintf(`eyrie_monitor_cpu_ratio{id="%d",monitor="Host",type="system-resources"} 0.3`, m.ID),
		fmt.Sprintf(`eyrie_monitor_memory_ratio{id="%d",monitor="Host",type="system-resources"} 0.5`, m.ID),
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestMetrics(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, portMonitor("DB \"main\""))
	eventually(t, "the first check", func() bool { return statusOf(admin, m.ID) == "up" })
	create(t, admin, map[string]any{"name": "Backup", "type": "push"})
	c := e.client()
	if resp, _ := c.do("GET", "/metrics", nil, "Authorization", "Bearer wrong"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", resp.StatusCode)
	}
	resp, body := c.do("GET", "/metrics", nil, "Authorization", "Bearer m3trics")
	text := string(body)
	for _, want := range []string{
		`eyrie_build_info{version="v1.2.3"} 1`,
		fmt.Sprintf(`eyrie_monitor_status{id="%d",monitor="DB \"main\"",type="port"} 1`, m.ID),
		`eyrie_monitor_status{id="2",monitor="Backup",type="push"} -1`,
		fmt.Sprintf(`eyrie_monitor_checks_total{id="%d",monitor="DB \"main\"",type="port",result="up"} 1`, m.ID),
		"eyrie_monitor_response_seconds{", "eyrie_monitor_active{", "eyrie_checks_running ", "go_goroutines ",
		"process_start_time_seconds ",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Errorf("metrics: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	e.s.MetricsToken = ""
	if resp, _ := c.do("GET", "/metrics", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("off: %d", resp.StatusCode)
	}
	if label("a\nb") != "a b" || float(0.25) != "0.25" {
		t.Error("helpers")
	}
}

func TestRetention(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	var r Retention
	if admin.call("GET", "/api/v1/settings/retention", nil, &r); r.HeartbeatDays != 90 {
		t.Errorf("default %+v", r)
	}
	for _, days := range []int{0, 3651} {
		if code, _ := admin.errorOf("PUT", "/api/v1/settings/retention", Retention{days}); code != http.StatusUnprocessableEntity {
			t.Errorf("%d days: %d", days, code)
		}
	}
	if code := admin.call("PUT", "/api/v1/settings/retention", Retention{30}, &r); code != http.StatusOK || r.HeartbeatDays != 30 {
		t.Errorf("save: %d %+v", code, r)
	}
	if admin.call("GET", "/api/v1/settings/retention", nil, &r); r.HeartbeatDays != 30 {
		t.Errorf("saved %+v", r)
	}
}

func TestUptimeSettings(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	var u UptimeSettings
	if admin.call("GET", "/api/v1/settings/uptime", nil, &u); u.RefreshMinutes != 30 {
		t.Errorf("default %+v", u)
	}
	for _, mins := range []int{0, 1441} {
		if code, _ := admin.errorOf("PUT", "/api/v1/settings/uptime", UptimeSettings{RefreshMinutes: mins}); code != http.StatusUnprocessableEntity {
			t.Errorf("%d minutes: %d", mins, code)
		}
	}
	if code := admin.call("PUT", "/api/v1/settings/uptime", UptimeSettings{RefreshMinutes: 5}, &u); code != http.StatusOK || u.RefreshMinutes != 5 {
		t.Errorf("save: %d %+v", code, u)
	}
	if admin.call("GET", "/api/v1/settings/uptime", nil, &u); u.RefreshMinutes != 5 {
		t.Errorf("saved %+v", u)
	}
	if got := e.s.uptimeSettings(context.Background()); got.RefreshMinutes != 5 {
		t.Errorf("the worker reads %+v", got)
	}
	if code, _ := admin.errorOf("PUT", "/api/v1/settings/uptime", "every minute"); code != http.StatusBadRequest {
		t.Errorf("not JSON: %d", code)
	}
}

// The figures come only from the background: none before it first runs,
// then those it worked out until it runs again.
func TestUptimeWorker(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "eyrie.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	m, _ := st.CreateMonitor(ctx, store.Monitor{Name: "A", Type: "manual", Config: []byte("{}")}, time.Now())
	s := &Server{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}
	var got stats
	s.uptime.read(&got)
	if got.day != nil {
		t.Errorf("figures before the first run: %+v", got)
	}
	rec := httptest.NewRecorder()
	s.overview(rec, httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil))
	if body := strings.TrimSpace(rec.Body.String()); body != `{"days":[],"hours":[]}` {
		t.Errorf("overview before the first run: %s", body)
	}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/monitors/%d/hours", m.ID), nil)
	req.SetPathValue("id", strconv.FormatInt(m.ID, 10))
	s.hours(rec, req)
	if body := strings.TrimSpace(rec.Body.String()); body != `[]` {
		t.Errorf("hours before the first run: %s", body)
	}
	if err := st.Save(ctx, []store.Record{{Beat: store.Beat{MonitorID: m.ID, At: time.Now(), Status: "up", Latency: -1},
		State: store.MonitorState{MonitorID: m.ID, Status: "up", LastCheck: time.Now(), Latency: -1}}}); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { s.RunUptime(run); close(done) }() // every 30 minutes: only the first run and refreshSoon
	eventually(t, "the first figures", func() bool { s.uptime.read(&got); return got.day[m.ID].Up == 1 })
	st.Save(ctx, []store.Record{{Beat: store.Beat{MonitorID: m.ID, At: time.Now(), Status: "down", Latency: -1}, //nolint:errcheck // checked below
		State: store.MonitorState{MonitorID: m.ID, Status: "down", LastCheck: time.Now(), Latency: -1}}})
	if s.uptime.read(&got); got.day[m.ID].Down != 0 {
		t.Errorf("a page worked out the figures: %+v", got.day[m.ID])
	}
	s.uptime.refreshSoon()
	eventually(t, "the figures worked out again", func() bool { s.uptime.read(&got); return got.day[m.ID].Down == 1 })
	stop()
	<-done
	// A closed database: the figures it had stay.
	st.Close()
	if err := s.refreshUptime(ctx); err == nil {
		t.Error("worked out figures from a closed database")
	}
	if s.uptime.read(&got); got.day[m.ID].Up != 1 {
		t.Errorf("figures after a failure %+v", got.day[m.ID])
	}
}

func TestMonitorSecrets(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	settings := map[string]any{"host": "radius.example.com", "username": "alice", "secret": "s3cret", "password": "pw"}
	m := create(t, admin, map[string]any{"name": "RADIUS", "type": "radius", "settings": settings})
	if strings.Contains(string(m.Settings), "s3cret") || strings.Contains(string(m.Settings), "pw\"") ||
		strings.Join(m.SecretsSet, ",") != "password,secret" {
		t.Errorf("shown %s %v", m.Settings, m.SecretsSet)
	}
	saved, _ := e.st.MonitorByID(t.Context(), m.ID)
	if strings.Contains(string(saved.Config), "s3cret") || !strings.Contains(string(saved.Config), `"v1:`) {
		t.Errorf("not sealed: %s", saved.Config)
	}
	// Saving the settings as shown keeps the secrets; clear_secrets drops one.
	var got monitorView
	path := fmt.Sprintf("/api/v1/monitors/%d", m.ID)
	body := map[string]any{"name": "RADIUS", "settings": m.Settings}
	if code := admin.call("PUT", path, body, &got); code != http.StatusOK || strings.Join(got.SecretsSet, ",") != "password,secret" {
		t.Errorf("kept: %d %v", code, got.SecretsSet)
	}
	body["clear_secrets"] = []string{"password"}
	if code := admin.call("PUT", path, body, &got); code != http.StatusOK || strings.Join(got.SecretsSet, ",") != "secret" {
		t.Errorf("cleared: %d %v", code, got.SecretsSet)
	}
	body["clear_secrets"] = []string{"secret"}
	if code, msg := admin.errorOf("PUT", path, body); code != http.StatusUnprocessableEntity || !strings.Contains(msg, "shared secret") {
		t.Errorf("required: %d %s", code, msg)
	}
}

// stream opens the event stream as c (or with header) and returns a channel
// that closes when the server ends it.
func (c *client) stream(header ...string) <-chan string {
	c.e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, c.e.srv.URL+"/api/v1/events", nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	c.e.t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		c.e.t.Fatalf("event stream: %d", resp.StatusCode)
	}
	lines := make(chan string, 1000)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			default:
			}
		}
	}()
	return lines
}

// ended waits for a stream to end, or reports that it did not.
func ended(t *testing.T, what string, lines <-chan string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, open := <-lines:
			if !open {
				return
			}
		case <-deadline:
			t.Errorf("the stream is still open after %s", what)
			return
		}
	}
}

// keptAlive waits for a keepalive: the stream outlived a check of its
// session or token.
func keptAlive(t *testing.T, lines <-chan string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case l, open := <-lines:
			if !open {
				t.Fatal("the stream ended while its session was good")
			}
			if l == ": keepalive" {
				return
			}
		case <-deadline:
			t.Fatal("no keepalive")
		}
	}
}

// An event stream ends when its session or API token does: it is checked
// again at every keepalive.
func TestEventsEndWithSession(t *testing.T) {
	e := newEnv(t)
	e.s.keepalive = 20 * time.Millisecond
	admin := e.setup()
	bob, u := e.addUser(admin, "bob", "viewer")
	var tok newToken
	admin.call("POST", "/api/v1/tokens", map[string]string{"name": "ci"}, &tok)

	out, disabled, revoked := admin.stream(), bob.stream(), e.client().stream("Authorization", "Bearer "+tok.Token)
	keptAlive(t, out)
	keptAlive(t, disabled)
	keptAlive(t, revoked)

	if code := admin.call("PATCH", fmt.Sprintf("/api/v1/users/%d", u.ID), map[string]bool{"disabled": true}, nil); code != http.StatusOK {
		t.Fatalf("disable bob: %d", code)
	}
	ended(t, "its user was disabled", disabled)
	if code := admin.call("DELETE", fmt.Sprintf("/api/v1/tokens/%d", tok.ID), nil, nil); code != http.StatusNoContent {
		t.Fatalf("revoke: %d", code)
	}
	ended(t, "its token was revoked", revoked)
	keptAlive(t, out)
	admin.do("POST", "/api/v1/logout", nil)
	ended(t, "signing out", out)
}

// Stop ends the requests that stay open, so the web server can shut down.
func TestStop(t *testing.T) {
	e, admin, a := agentEnv(t)
	e.s.jobsWait = time.Minute
	lines := admin.stream()
	jobs := make(chan int, 1)
	go func() {
		code, _ := a.post(agentauth.PathJobs, struct{}{})
		jobs <- code
	}()
	time.Sleep(100 * time.Millisecond) // the agent waits for a job
	e.s.Stop()
	e.s.Stop() // twice is fine
	ended(t, "Stop", lines)
	select {
	case code := <-jobs:
		if code != http.StatusOK {
			t.Errorf("the agent's wait ended with %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Error("the agent still waits for jobs after Stop")
	}
}

// A refused channel or tag leaves the monitor as it was: nothing is saved
// for the engine not to know.
func TestUpdateMonitorRefusedLinks(t *testing.T) {
	e := newEnv(t)
	admin := e.setup()
	m := create(t, admin, portMonitor("DB"))
	var tag tagView
	if code := admin.call("POST", "/api/v1/tags", map[string]string{"name": "prod", "color": "#2563eb"}, &tag); code != http.StatusCreated {
		t.Fatalf("tag: %d", code)
	}
	path := fmt.Sprintf("/api/v1/monitors/%d", m.ID)
	one := map[string]any{"id": tag.ID, "value": ""}
	for what, links := range map[string]map[string]any{
		"no notification channel 9999": {"channels": []int64{9999}},
		"no tag 9999":                  {"tags": []map[string]any{{"id": 9999, "value": ""}}},
		"given twice":                  {"tags": []map[string]any{one, one}},
		"at most 100 characters":       {"tags": []map[string]any{{"id": tag.ID, "value": strings.Repeat("x", 101)}}},
	} {
		change := portMonitor("Database")
		change["interval"] = 120
		for k, v := range links {
			change[k] = v
		}
		if code, msg := admin.errorOf("PUT", path, change); code != http.StatusUnprocessableEntity || !strings.Contains(msg, what) {
			t.Errorf("%s: %d %q", what, code, msg)
		}
		var got monitorView
		if admin.call("GET", path, nil, &got); got.Name != "DB" || got.Interval != 60 || len(got.Tags) != 0 {
			t.Errorf("%s: the monitor changed: %q every %v s, tags %v", what, got.Name, got.Interval, got.Tags)
		}
		if saved, err := e.st.MonitorByID(context.Background(), m.ID); err != nil || saved.Name != "DB" {
			t.Errorf("%s: saved as %q %v", what, saved.Name, err)
		}
	}
	// Good ones are saved with the rest.
	change := portMonitor("Database")
	change["tags"] = []map[string]any{one}
	var got monitorView
	if code := admin.call("PUT", path, change, &got); code != http.StatusOK || got.Name != "Database" || len(got.Tags) != 1 {
		t.Errorf("update with a tag: %d %+v", code, got)
	}
}
