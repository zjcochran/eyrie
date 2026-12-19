// SPDX-License-Identifier: AGPL-3.0-or-later

package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A gRPC status below zero is no index into the status names, and a Host
// among the metadata is the request's authority.
func TestGRPCNegativeStatusAndHost(t *testing.T) {
	var host atomic.Value
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.Store(r.Host)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Grpc-Status", "-1")
	}))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	defer srv.Close()
	proto, _ := json.Marshal(shopProto)
	r := run(t, testEnv(), "grpc-keyword", `{"address":"`+strings.TrimPrefix(srv.URL, "http://")+`","proto":`+string(proto)+
		`,"service":"shop.v1.Health","method":"Check","metadata":{"host":"shop.example.com"}}`)
	if r.OK || r.Message != "-1" {
		t.Errorf("negative status: %+v", r)
	}
	if host.Load() != "shop.example.com" {
		t.Errorf("host %v", host.Load())
	}
}

// flood answers a request with more bytes than a check reads, without a
// line's end, then closes.
func flood(start string, n int) func(net.Conn) {
	return func(c net.Conn) {
		go io.Copy(io.Discard, c) // the request does not matter
		c.Write([]byte(start))
		c.Write(bytes.Repeat([]byte("a"), n))
	}
}

func TestEndlessLines(t *testing.T) {
	const tooMuch = "sent more than Eyrie reads"
	for _, c := range []struct {
		typ, settings string
		serve         func(net.Conn)
	}{
		{"redis", `{"connection_string":"redis://cache.example.com"}`, flood("+", MaxBody+maxTalk+1<<20)},
		{"sip-options", `{"host":"pbx.example.com","transport":"tcp"}`, flood("SIP/2.0 200 ", 2*maxTalk)},
		{"smtp", `{"host":"mail.example.com","security":"none"}`, flood("220 ", 2*maxTalk)},
		{"websocket-upgrade", `{"url":"ws://ws.example.com/"}`, flood("HTTP/1.1 101 Switching Protocols\r\nX-Pad: ", 2*maxTalk)},
	} {
		env := testEnv()
		env.Dial = pipeDial(c.serve, nil)
		if r := run(t, env, c.typ, c.settings); r.OK || !strings.Contains(r.Message, tooMuch) {
			t.Errorf("%s: %+v", c.typ, r)
		}
	}
}

func TestLimitConn(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		server.Write([]byte("abcdef"))
		server.Close()
	}()
	c := &limitConn{Conn: client, left: 4}
	if b, err := io.ReadAll(c); string(b) != "abcd" || !errors.Is(err, errTooMuch) {
		t.Errorf("limited: %q %v", b, err)
	}
	c.left = -1
	if b, err := io.ReadAll(c); string(b) != "ef" || err != nil {
		t.Errorf("unlimited: %q %v", b, err)
	}
}

// An agent's answer to a signed request must be signed, and encrypted when
// the request was; it must be a response, to this request.
func TestSNMPv3Downgrade(t *testing.T) {
	for _, c := range []struct{ auth, priv string }{{"SHA", "none"}, {"SHA-256", "AES"}} {
		s := `{"host":"router.example.com","version":"3","oid":"1.3.6.1.2.1.1.5.0","username":"alice",` +
			`"auth_protocol":"` + c.auth + `","auth_password":"authpass1","priv_protocol":"` + c.priv + `","priv_password":"privpass1"}`
		agent := func() (*fakeAgent, *Env) {
			env := testEnv()
			a := newAgent()
			a.user, a.authProto, a.authPass, a.privProto, a.privPass = "alice", c.auth, "authpass1", c.priv, "privpass1"
			env.Dial = pipeDial(a.serve, nil)
			return a, env
		}
		a, env := agent()
		a.plain = true
		if r := run(t, env, "snmp", s); r.OK || r.Message != "The answer is not secured as the request was" {
			t.Errorf("%s/%s plain answer: %+v", c.auth, c.priv, r)
		}
		for _, set := range []func(*fakeAgent){func(a *fakeAgent) { a.otherReqID = true }, func(a *fakeAgent) { a.echo = true }} {
			a, env := agent()
			set(a)
			_, ch, err := Parse(env, "snmp", []byte(s))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			if r := ch.Check(ctx); r.OK || r.Message != "Timed out" {
				t.Errorf("%s/%s not the response: %+v", c.auth, c.priv, r)
			}
			cancel()
		}
	}
}

func TestPathQuoteAndNaN(t *testing.T) {
	for _, p := range []string{`["]`, `$.a["]`, `["`} {
		if _, err := parsePath(p); err == nil {
			t.Errorf("%s parsed", p)
		}
	}
	if got, err := Query([]byte(`{"a.b":{"c":[1,"x"]}}`), `["a.b"]["c"][1]`); err != nil || got != "x" {
		t.Errorf("quoted keys: %q %v", got, err)
	}
	for _, c := range []struct {
		got, op, want string
		is            bool
	}{
		// Neither above nor below a number.
		{"NaN", "<=", "80", false},
		{"nan", "==", "5", false},
		{"NaN", ">=", "10", false},
		{"NaN", "!=", "10", true},
		{"Inf", "<", "5", false},
		{"-inf", ">", "5", false},
		{"5", "<", "inf", false},
		{"NaN", "==", "NaN", true},
		{"9", "<", "10", true},
	} {
		if compare(c.got, c.op, c.want) != c.is {
			t.Errorf("%s %s %s is not %v", c.got, c.op, c.want, c.is)
		}
	}
}

// A Host header names the host asked for, and the redirect after the last
// one followed is the answer.
func TestHTTPHostAndLastRedirect(t *testing.T) {
	var host atomic.Value
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.Store(r.Host)
		hits.Add(1)
		switch r.URL.Path {
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusMovedPermanently)
		case "/ws":
			upgrade(func(s wsServer) { s.Read() }, wsAccept)(w, r)
		}
	}))
	defer srv.Close()
	env := testEnv()
	if r := run(t, env, "http", `{"url":"`+srv.URL+`","headers":{"host":"app.example.com"}}`); !r.OK || host.Load() != "app.example.com" {
		t.Errorf("host %v: %+v", host.Load(), r)
	}
	ws := "ws" + strings.TrimPrefix(srv.URL, "http")
	if r := run(t, env, "websocket-upgrade", `{"url":"`+ws+`/ws","headers":{"Host":"ws.example.com"}}`); !r.OK || host.Load() != "ws.example.com" {
		t.Errorf("websocket host %v: %+v", host.Load(), r)
	}
	hits.Store(0)
	r := run(t, env, "http", `{"url":"`+srv.URL+`/loop","max_redirects":2,"accepted_status_codes":["301"]}`)
	if !r.OK || r.Message != "301 Moved Permanently" || hits.Load() != 3 {
		t.Errorf("last redirect: %+v after %d requests", r, hits.Load())
	}
}

func TestStorageSameSizeVolumes(t *testing.T) {
	const dsk, hr = "1.3.6.1.4.1.2021.9.1.", "1.3.6.1.2.1.25.2.3.1."
	disk := func(i, name, device string) map[string]any {
		return map[string]any{dsk + "2." + i: name, dsk + "3." + i: device, dsk + "11." + i: 1000000, dsk + "12." + i: 0,
			dsk + "13." + i: 900000, dsk + "14." + i: 0, dsk + "15." + i: 100000, dsk + "16." + i: 0}
	}
	hrDisk := func(i, name string) map[string]any {
		return map[string]any{hr + "2." + i: "oid:" + oidHrFixedDisk, hr + "3." + i: name, hr + "4." + i: 4096, hr + "5." + i: 1000, hr + "6." + i: 100}
	}
	box := func(parts ...map[string]any) *fakeAgent {
		all := map[string]any{}
		for _, p := range parts {
			for k, v := range p {
				all[k] = v
			}
		}
		return nas(all)
	}
	for _, c := range []struct {
		name  string
		agent *fakeAgent
		want  []string
	}{
		{"two disks", box(disk("1", "/mnt/disk1", "/dev/sdb1"), disk("2", "/mnt/disk2", "/dev/sdc1")), []string{"/mnt/disk1", "/mnt/disk2"}},
		{"one device twice", box(disk("1", "/srv/pool", "/dev/md0"), disk("2", "/var/lib/shares/media", "/dev/md0")), []string{"/srv/pool"}},
		{"two disks, devices unknown", box(hrDisk("1", "/mnt/disk1"), hrDisk("2", "/mnt/disk2")), []string{"/mnt/disk1", "/mnt/disk2"}},
		{"inside, device unknown", box(hrDisk("1", "/mnt/disk1"), hrDisk("2", "/mnt/disk1/share")), []string{"/mnt/disk1"}},
	} {
		env := testEnv()
		env.Dial = pipeDial(c.agent.serve, nil)
		d, err := DiscoverStorage(context.Background(), env, []byte(`{"host":"nas.example.com"}`))
		var names []string
		for _, v := range d.Volumes {
			names = append(names, v.Name)
		}
		if err != nil || !reflect.DeepEqual(names, c.want) {
			t.Errorf("%s: %q %v", c.name, names, err)
		}
	}
	// A mount point a monitor names stays, whatever it is mounted again as.
	env := testEnv()
	env.Dial = pipeDial(healthy(synology(), map[string]int{"1.3.6.1.4.1.6574.2.1.1.13.2": 1, "1.3.6.1.4.1.6574.2.1.1.6.2": 45}).serve, nil)
	r := run(t, env, "snmp-storage", `{"host":"nas.example.com","volumes":["/volume1/@docker"]}`)
	if !r.OK || !strings.HasPrefix(r.Message, "/volume1/@docker: 40% used") {
		t.Errorf("named bind mount: %+v", r)
	}
	r = run(t, env, "snmp-storage", `{"host":"nas.example.com","volumes":["/volume1/@docker","/volume1"]}`)
	if !r.OK || len(r.Storage.Volumes) != 2 {
		t.Errorf("both named: %+v", r)
	}
}
