// SPDX-License-Identifier: AGPL-3.0-or-later
// The monitors, their groups and latest heartbeats, kept up to date by the
// server's event stream (/api/v1/events).
import type { Beat, Group, Monitor, Status } from './api.ts';
import { retryDelay } from './reconnect.ts';
import { api, refresh } from './session.svelte.ts';

/** How many recent heartbeats each monitor keeps for its bar. */
export const recent = 50;

// lost is set while the event stream is down: what is shown may be out of date.
export const live = $state<{ monitors: Monitor[]; groups: Group[]; loaded: boolean; error: string; lost: boolean }>({
  monitors: [],
  groups: [],
  loaded: false,
  error: '',
  lost: false,
});

const listeners = new Set<(b: Beat, before: Status | null) => void>();
let source: EventSource | null = null;
// Whether the stream is wanted (signed in), the failures in a row, and the
// wait before the next try.
let wanted = false;
let failures = 0;
let retry: ReturnType<typeof setTimeout> | undefined;

/** Loads every monitor with its recent heartbeats, and every group. */
export async function loadMonitors() {
  try {
    const [monitors, groups] = await Promise.all([api.monitors(recent), api.groups()]);
    live.monitors = monitors;
    live.groups = groups;
    live.error = '';
  } catch (e) {
    live.error = e instanceof Error ? e.message : String(e);
  }
  live.loaded = true;
}

/** Starts listening to the server's events, and keeps listening until disconnect. */
export function connect() {
  if (wanted) return;
  wanted = true;
  listen();
}

function listen() {
  const s = new EventSource('/api/v1/events');
  source = s;
  s.addEventListener('beat', (e) => apply(JSON.parse((e as MessageEvent).data) as Beat));
  s.addEventListener('monitors', () => loadMonitors());
  // After a lost connection, catch up on what was missed.
  s.addEventListener('open', () => {
    failures = 0;
    live.lost = false;
    if (live.loaded) loadMonitors();
  });
  s.addEventListener('error', () => {
    if (source !== s) return;
    live.lost = true;
    // The browser reconnects by itself after a dropped connection, but gives
    // up after an answer that is not the stream: signed out, or a proxy's
    // error page while Eyrie restarts. Then the session is asked for again
    // (signed out: the sign-in page follows) and the stream tried again,
    // waiting longer each time.
    if (s.readyState !== EventSource.CLOSED) return;
    source = null;
    void refresh();
    retry = setTimeout(() => {
      if (wanted && !source) listen();
    }, retryDelay(failures++));
  });
}

/** Stops listening, when signing out. */
export function disconnect() {
  wanted = false;
  clearTimeout(retry);
  failures = 0;
  source?.close();
  source = null;
  live.lost = false;
  live.monitors = [];
  live.groups = [];
  live.loaded = false;
}

/**
 * Calls f with every heartbeat, and its monitor's status before it (null
 * for a monitor not in the list), until the returned function is called.
 */
export function onBeat(f: (b: Beat, before: Status | null) => void): () => void {
  listeners.add(f);
  return () => listeners.delete(f);
}

function apply(b: Beat) {
  const m = live.monitors.find((x) => x.id === b.monitor_id);
  const before = m ? m.status.status : null;
  if (m) {
    // A maintenance window started or ended: its title comes with the
    // monitor.
    if (b.important && (b.status === 'maintenance') !== (m.status.status === 'maintenance')) loadMonitors();
    if (b.status !== 'maintenance') m.status.maintenance = '';
    m.beats = [...(m.beats ?? []), b].slice(-recent);
    m.status.status = b.status;
    m.status.message = b.message;
    m.status.last_check = b.at;
    m.status.latency_ms = b.latency_ms;
    if (b.important) m.status.since = b.at;
  }
  for (const f of listeners) f(b, before);
}
