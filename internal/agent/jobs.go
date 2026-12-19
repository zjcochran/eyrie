// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/zjcochran/eyrie/internal/agentauth"
	"github.com/zjcochran/eyrie/internal/check"
)

// Workers is how many checks an agent runs at once.
const Workers = 64

// jobLoop asks Eyrie for checks to run until ctx ends. Eyrie holds the
// request until it has one, up to agentauth.JobsWait, so the agent asks
// again at once; after an error it waits Reconnect, or longer after a
// refusal.
func (a *Agent) jobLoop(ctx context.Context) {
	sem := make(chan struct{}, Workers)
	var wg sync.WaitGroup
	defer wg.Wait()
	for ctx.Err() == nil {
		var resp agentauth.Jobs
		err := a.call(ctx, agentauth.PathJobs, struct{}{}, &resp)
		wait := time.Duration(0)
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, errRefused):
			wait = refusedWait // reportLoop says why
		case err != nil:
			a.Log.Warn("cannot ask Eyrie for checks", "err", err)
			wait = a.Reconnect
		}
		for _, job := range resp.Jobs {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			wg.Go(func() {
				defer func() { <-sem }()
				a.runJob(ctx, job)
			})
		}
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	}
}

// runJob runs one check, or discovery, and sends its result.
func (a *Agent) runJob(ctx context.Context, job agentauth.Job) {
	if job.Discover {
		a.post(ctx, a.discover(ctx, job))
		return
	}
	a.send1(ctx, job.ID, a.check(ctx, job))
}

// discover runs a discovery job, with its timeout.
func (a *Agent) discover(ctx context.Context, job agentauth.Job) agentauth.Result {
	r := agentauth.Result{ID: job.ID, LatencyUS: -1}
	cctx, cancel := context.WithTimeout(ctx, timeout(job))
	defer cancel()
	var d any
	var err error
	switch job.Type {
	case "snmp":
		d, err = check.DiscoverSNMP(cctx, a.Env, job.Settings)
	case "snmp-storage":
		d, err = check.DiscoverStorage(cctx, a.Env, job.Settings)
	default:
		r.Message = "The agent cannot discover " + job.Type
		return r
	}
	if err != nil {
		r.Message = err.Error()
		return r
	}
	r.OK = true
	r.Found, _ = json.Marshal(d) //nolint:errchkjson // structs of strings and numbers
	return r
}

// send1 sends the result of a check.
func (a *Agent) send1(ctx context.Context, id string, res check.Result) {
	r := agentauth.Result{ID: id, OK: res.OK, Message: res.Message, LatencyUS: -1}
	if res.Latency >= 0 {
		r.LatencyUS = res.Latency.Microseconds()
	}
	if !res.CertExpires.IsZero() {
		t := res.CertExpires
		r.CertExpires = &t
	}
	if res.Usage != nil {
		r.Usage = &agentauth.Usage{CPU: res.Usage.CPU, Memory: res.Usage.Memory}
	}
	if res.Storage != nil {
		r.Storage, _ = json.Marshal(res.Storage) //nolint:errchkjson // a struct of strings and numbers
	}
	r.Value = res.Value
	for _, d := range res.Details {
		r.Details = append(r.Details, agentauth.Detail{Name: d.Name, Value: d.Value})
	}
	a.post(ctx, r)
}

// post sends the result of a job.
func (a *Agent) post(ctx context.Context, r agentauth.Result) {
	if err := a.do(ctx, agentauth.PathResults, agentauth.Results{Results: []agentauth.Result{r}}); err != nil && ctx.Err() == nil {
		a.Log.Warn("cannot send a check's result to Eyrie", "err", err)
	}
}

// check runs a job's check, with its timeout. A check that panics fails,
// so that one bad check does not end the agent.
func (a *Agent) check(ctx context.Context, job agentauth.Job) (res check.Result) {
	defer func() {
		if p := recover(); p != nil {
			a.Log.Error("a check panicked", "monitor", job.Monitor, "type", job.Type, "panic", p, "stack", string(debug.Stack()))
			res = check.Result{Message: fmt.Sprintf("The agent's check panicked: %v", p), Latency: -1}
		}
	}()
	_, c, err := check.Parse(a.Env, job.Type, job.Settings)
	if err != nil {
		return check.Result{Message: "The agent cannot check this monitor: " + err.Error(), Latency: -1}
	}
	if c == nil {
		return check.Result{Message: "The agent cannot check this type of monitor", Latency: -1}
	}
	cctx, cancel := context.WithTimeout(ctx, timeout(job))
	defer cancel()
	return c.Check(cctx)
}

// timeout is a job's timeout: 48 seconds when it has none, or one over 10
// minutes.
func timeout(job agentauth.Job) time.Duration {
	t := time.Duration(job.TimeoutMS) * time.Millisecond
	if t <= 0 || t > 10*time.Minute {
		t = 48 * time.Second
	}
	return t
}
