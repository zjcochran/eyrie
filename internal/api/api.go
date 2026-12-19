// SPDX-License-Identifier: AGPL-3.0-or-later

// Package api is Eyrie's HTTP interface: the JSON API under /api/, single
// sign-on under /auth/, the health check, and the web app for every other
// path.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/zjcochran/eyrie/internal/agentauth"
	"github.com/zjcochran/eyrie/internal/agents"
	"github.com/zjcochran/eyrie/internal/analysis"
	"github.com/zjcochran/eyrie/internal/backup"
	"github.com/zjcochran/eyrie/internal/check"
	"github.com/zjcochran/eyrie/internal/engine"
	"github.com/zjcochran/eyrie/internal/notify"
	"github.com/zjcochran/eyrie/internal/secrets"
	"github.com/zjcochran/eyrie/internal/sso"
	"github.com/zjcochran/eyrie/internal/store"
	"github.com/zjcochran/eyrie/internal/update"
	"github.com/zjcochran/eyrie/internal/workload"
)

// Server answers HTTP requests. Set its fields, then call Handler once.
type Server struct {
	Store   *store.Store
	Secrets *secrets.Box // seals the two-factor secrets and the single sign-on client secret
	Version string
	// SourceURL is where this version's source code is (AGPL section 13);
	// the app links to it from every page.
	SourceURL string
	Log       *slog.Logger
	UI        http.Handler // the web app, served for every path not handled here
	// BaseURL is how browsers reach Eyrie (EYRIE_BASE_URL); empty: the
	// address of each request.
	BaseURL string
	// TrustedProxies are reverse proxies whose X-Forwarded-* headers are
	// believed.
	TrustedProxies []netip.Prefix
	// ForceLocal lets passwords work even when single sign-on is the only
	// way in (EYRIE_LOCAL_LOGIN=force).
	ForceLocal bool
	// HTTP fetches profile pictures from the single sign-on provider; nil:
	// http.DefaultClient.
	HTTP *http.Client
	// Engine runs the monitors; Env is what their checks use, to check
	// settings.
	Engine *engine.Engine
	Env    *check.Env
	// MetricsToken turns on /metrics behind this Bearer token.
	MetricsToken string
	// Notifier sends notifications; the API manages its channels and tests
	// them.
	Notifier *notify.Notifier
	// Analyzer asks a model about down alerts; the API manages its settings.
	Analyzer *analysis.Analyzer
	// Backups makes and restores backup files.
	Backups *backup.Backups
	// Updates checks GitHub for newer releases; the API manages its
	// settings and reminders.
	Updates *update.Checker
	// Agents are Eyrie's agents on other hosts; nil: none yet, kept in
	// memory only (for tests).
	Agents *agents.Manager

	now     func() time.Time
	limiter *limiter
	// enrollLimit limits failed agent enrollments per client address.
	enrollLimit *limiter
	// jobsWait is how long an agent's request for jobs waits for one.
	jobsWait time.Duration
	// dockerLister lists the containers of Eyrie's Docker engine, for
	// discovery; nil: workload.NewDocker.
	dockerLister func(host string) (workload.Lister, error)
	codes        *pendingCodes
	sso          *sso.Client
	hub          *hub
	// keepalive is how often an idle event stream gets a comment, and is
	// checked for a session or token that ended.
	keepalive time.Duration
	// stopping is closed by Stop: event streams and agents' waits end.
	stopping    chan struct{}
	stopOnce    sync.Once
	uptime      uptimeWorker
	uptimeEvery time.Duration // in place of the setting, for tests
}

// Handler returns the routes, wrapped in cross-origin protection and the
// security headers.
func (s *Server) Handler() http.Handler {
	if s.now == nil {
		s.now = time.Now
	}
	s.limiter = newLimiter(5, 15*time.Minute)
	s.enrollLimit = newLimiter(10, time.Minute)
	if s.jobsWait == 0 {
		s.jobsWait = agentauth.JobsWait
	}
	if s.Agents == nil {
		s.Agents = agents.New(s.Store, s.Log)
		s.Agents.Now = s.now
	}
	if s.Agents.Changed == nil && s.Engine != nil {
		// What an agent reports changed: check its monitors at once.
		s.Agents.Changed = func(agent int64, keys []string) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := s.Engine.CheckMatching(ctx, agents.Matcher(agent, keys)); err != nil {
				s.Log.Warn("cannot check an agent's monitors", "err", err)
			}
		}
	}
	s.codes = &pendingCodes{m: map[string]*pendingCode{}}
	s.sso = sso.New(s.Log)
	s.hub = newHub()
	s.stopping = make(chan struct{})
	if s.keepalive == 0 {
		s.keepalive = keepalive
	}
	if s.HTTP == nil {
		s.HTTP = http.DefaultClient
	}
	if s.dockerLister == nil {
		s.dockerLister = func(host string) (workload.Lister, error) { return workload.NewDocker(host) }
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /api/v1/info", s.info)

	mux.HandleFunc("GET /api/v1/session", s.getSession)
	mux.HandleFunc("POST /api/v1/setup", s.setup)
	mux.HandleFunc("POST /api/v1/setup/restore", s.setupRestore)
	mux.HandleFunc("POST /api/v1/login", s.login)
	mux.HandleFunc("POST /api/v1/login/code", s.loginCode)
	mux.HandleFunc("POST /api/v1/logout", s.logout)
	mux.HandleFunc("GET /auth/oidc/login", s.ssoLogin)
	mux.HandleFunc("GET /auth/oidc/callback", s.ssoCallback)

	mux.Handle("GET /api/v1/account", s.user(s.account))
	mux.Handle("PUT /api/v1/account/password", s.user(s.changePassword))
	mux.Handle("POST /api/v1/account/two-factor/setup", s.user(s.startTwoFactor))
	mux.Handle("POST /api/v1/account/two-factor/enable", s.user(s.enableTwoFactor))
	mux.Handle("POST /api/v1/account/two-factor/recovery-codes", s.user(s.newRecoveryCodes))
	mux.Handle("POST /api/v1/account/two-factor/disable", s.user(s.disableTwoFactor))
	mux.Handle("PUT /api/v1/account/appearance", s.user(s.setAppearance))
	mux.Handle("PUT /api/v1/account/picture", s.user(s.uploadPicture))
	mux.Handle("DELETE /api/v1/account/picture", s.user(s.removePicture))
	mux.Handle("POST /api/v1/account/picture/sso", s.user(s.useSSOPicture))
	mux.Handle("POST /api/v1/account/sso", s.user(s.linkSSO))
	mux.Handle("DELETE /api/v1/account/sso", s.user(s.unlinkSSO))
	mux.Handle("GET /api/v1/users/{id}/picture", s.user(s.userPicture))

	mux.Handle("GET /api/v1/users", s.admin(s.listUsers))
	mux.Handle("POST /api/v1/users", s.admin(s.createUser))
	mux.Handle("PATCH /api/v1/users/{id}", s.admin(s.updateUser))
	mux.Handle("PUT /api/v1/users/{id}/password", s.admin(s.resetPassword))
	mux.Handle("DELETE /api/v1/users/{id}/two-factor", s.admin(s.resetTwoFactor))
	mux.Handle("DELETE /api/v1/users/{id}", s.admin(s.deleteUser))

	mux.Handle("GET /api/v1/settings/sso", s.admin(s.getSSOSettings))
	mux.Handle("PUT /api/v1/settings/sso", s.admin(s.saveSSOSettings))
	mux.Handle("POST /api/v1/settings/sso/test", s.admin(s.testSSO))

	mux.Handle("POST /api/v1/backup", s.admin(s.makeBackup))
	mux.Handle("POST /api/v1/restore", s.admin(s.restoreBackup))
	mux.Handle("GET /api/v1/settings/backup", s.admin(s.getSchedule))
	mux.Handle("PUT /api/v1/settings/backup", s.admin(s.saveSchedule))
	mux.Handle("POST /api/v1/backups/run", s.admin(s.runBackup))
	mux.Handle("GET /api/v1/backups/{name}", s.admin(s.storedBackup))

	mux.Handle("GET /api/v1/audit", s.admin(s.listAudit))
	mux.Handle("GET /api/v1/agents", s.admin(s.listAgents))
	mux.Handle("POST /api/v1/agents", s.admin(s.addAgent))
	mux.Handle("POST /api/v1/agents/{id}/token", s.admin(s.renewAgentToken))
	mux.Handle("DELETE /api/v1/agents/{id}", s.admin(s.removeAgent))
	mux.Handle("GET /api/v1/agents/{id}/workloads", s.admin(s.agentWorkloads))
	mux.Handle("POST /api/v1/discover", s.admin(s.discover))
	mux.HandleFunc("POST "+agentauth.PathEnroll, s.agentEnroll)
	mux.HandleFunc("POST "+agentauth.PathReport, s.agentReport)
	mux.HandleFunc("POST "+agentauth.PathRotate, s.agentRotate)
	mux.HandleFunc("POST "+agentauth.PathJobs, s.agentJobs)
	mux.HandleFunc("POST "+agentauth.PathResults, s.agentResults)
	mux.Handle("GET /api/v1/tokens", s.admin(s.listTokens))
	mux.Handle("POST /api/v1/tokens", s.admin(s.createToken))
	mux.Handle("DELETE /api/v1/tokens/{id}", s.admin(s.deleteToken))

	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET /api/push/{token}", s.push)
	mux.HandleFunc("POST /api/push/{token}", s.push)
	mux.Handle("GET /api/v1/events", s.read(s.events))
	mux.Handle("GET /api/v1/monitor-types", s.read(s.monitorTypes))
	mux.Handle("GET /api/v1/status-changes", s.read(s.changes))
	mux.Handle("GET /api/v1/monitors", s.read(s.listMonitors))
	mux.Handle("GET /api/v1/monitors/{id}", s.read(s.getMonitor))
	mux.Handle("GET /api/v1/monitors/{id}/heartbeats", s.read(s.heartbeats))
	mux.Handle("GET /api/v1/monitors/{id}/hours", s.read(s.hours))
	mux.Handle("GET /api/v1/monitors/{id}/storage", s.read(s.storage))
	mux.Handle("GET /api/v1/overview", s.read(s.overview))
	mux.Handle("POST /api/v1/monitors", s.admin(s.createMonitor))
	mux.Handle("PUT /api/v1/monitors/{id}", s.admin(s.updateMonitor))
	mux.Handle("DELETE /api/v1/monitors/{id}", s.admin(s.deleteMonitor))
	mux.Handle("POST /api/v1/monitors/{id}/pause", s.admin(s.setActive(false)))
	mux.Handle("POST /api/v1/monitors/{id}/resume", s.admin(s.setActive(true)))
	mux.Handle("POST /api/v1/monitors/{id}/check", s.admin(s.checkMonitor))
	mux.Handle("POST /api/v1/monitors/{id}/status", s.admin(s.setManualStatus))
	mux.Handle("GET /api/v1/groups", s.read(s.listGroups))
	mux.Handle("GET /api/v1/groups/{id}", s.read(s.getGroup))
	mux.Handle("POST /api/v1/groups", s.admin(s.createGroup))
	mux.Handle("PUT /api/v1/groups/{id}", s.admin(s.updateGroup))
	mux.Handle("DELETE /api/v1/groups/{id}", s.admin(s.deleteGroup))
	mux.Handle("PUT /api/v1/layout", s.admin(s.arrange))
	mux.Handle("GET /api/v1/tags", s.read(s.listTags))
	mux.Handle("POST /api/v1/tags", s.admin(s.createTag))
	mux.Handle("PUT /api/v1/tags/{id}", s.admin(s.updateTag))
	mux.Handle("DELETE /api/v1/tags/{id}", s.admin(s.deleteTag))
	mux.Handle("GET /api/v1/maintenance", s.read(s.listWindows))
	mux.Handle("GET /api/v1/maintenance/{id}", s.read(s.getWindow))
	mux.Handle("POST /api/v1/maintenance", s.admin(s.createWindow))
	mux.Handle("PUT /api/v1/maintenance/{id}", s.admin(s.updateWindow))
	mux.Handle("DELETE /api/v1/maintenance/{id}", s.admin(s.deleteWindow))
	mux.Handle("GET /api/v1/status-pages", s.read(s.listPages))
	mux.Handle("GET /api/v1/status-pages/{id}", s.read(s.getPage))
	mux.Handle("POST /api/v1/status-pages", s.admin(s.createPage))
	mux.Handle("PUT /api/v1/status-pages/{id}", s.admin(s.updatePage))
	mux.Handle("DELETE /api/v1/status-pages/{id}", s.admin(s.deletePage))
	mux.Handle("PUT /api/v1/status-pages/{id}/logo", s.admin(s.uploadLogo))
	mux.Handle("DELETE /api/v1/status-pages/{id}/logo", s.admin(s.removeLogo))
	mux.Handle("GET /api/v1/status-pages/{id}/incidents", s.read(s.listIncidents))
	mux.Handle("POST /api/v1/status-pages/{id}/incidents", s.admin(s.openIncident))
	mux.Handle("POST /api/v1/incidents/{id}/updates", s.admin(s.updateIncident))
	mux.Handle("PUT /api/v1/incidents/{id}", s.admin(s.renameIncident))
	mux.Handle("DELETE /api/v1/incidents/{id}", s.admin(s.deleteIncident))
	// Public: published status pages, their logos, and badges of the
	// monitors on them.
	mux.HandleFunc("GET /api/v1/status/{slug}", s.statusPage)
	mux.HandleFunc("GET /api/v1/status/{slug}/logo", s.pageLogo)
	mux.HandleFunc("GET /api/badge/{id}/{kind}", s.badgeFor)
	mux.Handle("GET /api/v1/channel-kinds", s.admin(s.channelKinds))
	mux.Handle("GET /api/v1/channels", s.admin(s.listChannels))
	mux.Handle("POST /api/v1/channels", s.admin(s.createChannel))
	mux.Handle("PUT /api/v1/channels/{id}", s.admin(s.updateChannel))
	mux.Handle("DELETE /api/v1/channels/{id}", s.admin(s.deleteChannel))
	mux.Handle("POST /api/v1/channels/test", s.admin(s.testChannel))
	mux.Handle("GET /api/v1/settings/notifications", s.admin(s.getNotifySettings))
	mux.Handle("PUT /api/v1/settings/notifications", s.admin(s.saveNotifySettings))
	mux.Handle("GET /api/v1/settings/analysis", s.admin(s.getAnalysis))
	mux.Handle("PUT /api/v1/settings/analysis", s.admin(s.saveAnalysis))
	mux.Handle("POST /api/v1/settings/analysis/test", s.admin(s.testAnalysis))
	mux.Handle("POST /api/v1/settings/analysis/models", s.admin(s.analysisModels))
	mux.Handle("GET /api/v1/settings/updates", s.admin(s.getUpdates))
	mux.Handle("PUT /api/v1/settings/updates", s.admin(s.saveUpdates))
	mux.Handle("POST /api/v1/settings/updates/check", s.admin(s.checkUpdates))
	mux.Handle("GET /api/v1/updates", s.admin(s.availableUpdate))
	mux.Handle("PUT /api/v1/updates/reminder", s.admin(s.remindUpdate))
	mux.Handle("GET /api/v1/updates/news", s.user(s.whatsNew))
	mux.Handle("PUT /api/v1/updates/news", s.user(s.seenNews))
	mux.Handle("GET /api/v1/settings/retention", s.admin(s.getRetention))
	mux.Handle("PUT /api/v1/settings/retention", s.admin(s.saveRetention))
	mux.Handle("GET /api/v1/settings/uptime", s.admin(s.getUptimeSettings))
	mux.Handle("PUT /api/v1/settings/uptime", s.admin(s.saveUptimeSettings))

	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, errorBody{"no such API route"})
	})
	mux.Handle("/", s.UI)

	cop := http.NewCrossOriginProtection()
	if s.BaseURL != "" {
		// A proxy that rewrites Host would otherwise make the browser's
		// Origin look foreign. config.Load checked the URL.
		cop.AddTrustedOrigin(s.BaseURL) //nolint:errcheck,gosec // checked by config.Load
	}
	// Pushes are authenticated by their token, so a push from any origin is
	// fine.
	cop.AddInsecureBypassPattern("POST /api/push/{token}")
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusForbidden, errorBody{"cross-origin request refused"})
	}))
	return s.logRequests(securityHeaders(cop.Handler(mux)))
}

// Stop ends the requests that otherwise stay open, the event streams and
// the agents' waits for jobs, so that the web server can shut down. Call it
// after Handler; http.Server.RegisterOnShutdown takes it.
func (s *Server) Stop() { s.stopOnce.Do(func() { close(s.stopping) }) }

// logRequests logs every request at the debug level: the method, the
// route's pattern (not the path, which can hold a push token), the
// status and how long it took.
func (s *Server) logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.Log.Enabled(r.Context(), slog.LevelDebug) {
			h.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &recorder{ResponseWriter: w}
		h.ServeHTTP(rec, r)
		s.Log.Debug("request", "method", r.Method, "route", r.Pattern, "status", rec.status,
			"took", time.Since(start).Round(time.Microsecond), "ip", s.clientIP(r))
	})
}

// recorder notes a response's status; it still flushes, for the events
// stream.
type recorder struct {
	http.ResponseWriter
	status int
}

func (w *recorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *recorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *recorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *recorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// securityHeaders are on every response. The app has no inline scripts, so
// scripts may come only from Eyrie itself; Svelte sets inline styles.
func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("Content-Security-Policy",
			"default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.ServeHTTP(w, r)
	})
}

// healthz answers 200 "ok" while the database answers within 2 seconds,
// 503 otherwise. Docker's health check calls it.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.Store.Ping(ctx); err != nil {
		s.Log.Warn("health check: the database does not answer", "err", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("database unavailable\n"))
		return
	}
	w.Write([]byte("ok\n"))
}

// License is Eyrie's license, as an SPDX identifier.
const License = "AGPL-3.0-or-later"

// Info is the answer of GET /api/v1/info.
type Info struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	License string `json:"license"`
	Source  string `json:"source"` // "" when the build does not say
}

func (s *Server) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, Info{Name: "Eyrie", Version: s.Version, License: License, Source: s.SourceURL})
}

type errorBody struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v) //nolint:errcheck,gosec // fails only when the client has gone
}

// maxJSONBody is the largest JSON request body read.
const maxJSONBody = 64 << 10

// readJSON decodes the request body into v, answering 400 when it is not
// JSON of the right shape.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody)).Decode(v); err != nil {
		invalid(w, http.StatusBadRequest, "The request body must be JSON: "+err.Error())
		return false
	}
	return true
}

// invalid answers a request the client got wrong, with a message for people.
func invalid(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, errorBody{msg})
}

// fail logs an unexpected error and answers 500. The log has the route's
// pattern, not the path, which can hold a push token. Only a signed-in
// user is told what failed: the error can name files, hosts or queries.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	s.Log.Error("request failed", "method", r.Method, "route", r.Pattern, "err", err)
	msg := "Something went wrong."
	if sessionFrom(r) != nil {
		msg = "Something went wrong: " + err.Error()
	}
	writeJSON(w, http.StatusInternalServerError, errorBody{msg})
}
