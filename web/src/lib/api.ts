// SPDX-License-Identifier: AGPL-3.0-or-later
// Calls to Eyrie's JSON API (/api/v1), documented in
// docs/technical/http-interface.md.
import type { Appearance } from './appearance.ts';

/** What GET /api/v1/info answers. */
export interface Info {
  name: string;
  version: string;
  license: string;
  source: string;
}

export interface User {
  id: number;
  username: string;
  role: 'admin' | 'viewer';
  disabled: boolean;
  password: boolean;
  sso: boolean;
  two_factor: boolean;
  picture: string;
  sso_picture: boolean;
  created_at: string;
  last_login: string | null;
  role_from_group: boolean;
  appearance: Appearance;
}

export interface SSOButton {
  enabled: boolean;
  name: string;
}

/** What GET /api/v1/session answers, and a finished sign-in. */
export interface Session {
  setup: boolean;
  user: User | null;
  csrf?: string;
  sso: SSOButton;
  password_sign_in: boolean;
  version: string;
  /** Where this version's source code is (AGPL section 13); "" when unknown. */
  source: string;
}

export interface Account {
  user: User;
  identities: { issuer: string; email: string; linked_at: string }[];
  two_factor: { available: boolean; on: boolean; codes_left: number };
  sso: SSOButton;
}

export interface TwoFactorSetup {
  secret: string;
  uri: string;
  qr: string;
  sealed: string;
}

export interface SSOSettings {
  enabled: boolean;
  issuer: string;
  client_id: string;
  has_secret: boolean;
  display_name: string;
  auto_provision: boolean;
  allowed_group: string;
  admin_group: string;
  sso_only: boolean;
  callback_url: string;
}

export interface SSOSettingsChange extends Omit<SSOSettings, 'has_secret' | 'callback_url'> {
  client_secret: string;
  clear_secret: boolean;
}

export interface AnalysisSettings {
  enabled: boolean;
  /** 'api': Claude with an Anthropic API key; 'claude-code': Claude with a
   * subscription, through Claude Code; 'local': an OpenAI-compatible server. */
  provider: 'api' | 'claude-code' | 'local';
  model: string;
  has_api_key: boolean;
  base_url: string;
  has_local_api_key: boolean;
  timeout_s: number;
  default_model: string;
  /** The Claude Code download; null unless EYRIE_CLAUDE_CODE=true. */
  claude_code: { state: 'installing' | 'ready' | 'failed'; version?: string; error?: string } | null;
}

export interface AnalysisSettingsChange {
  enabled: boolean;
  provider: 'api' | 'claude-code' | 'local';
  model: string;
  base_url: string;
  timeout_s: number;
  /** The chosen provider's key: '' keeps the saved one. */
  api_key: string;
  clear_api_key: boolean;
}

/** One line of the audit log. */
export interface AuditEntry {
  id: number;
  at: string;
  user: string;
  ip: string;
  action: string;
  details: string;
}

/** A page of the audit log, with how many entries match and the actions and users to filter by. */
export interface AuditPage {
  entries: AuditEntry[];
  total: number;
  actions: string[];
  users: string[];
}

/** How many rows a page of a list shows. */
export type PageSize = number | 'all';

/** A release of Eyrie on GitHub; notes are Markdown. */
export interface Release {
  version: string;
  name: string;
  notes: string;
  url: string;
  published: string;
}

/** Eyrie was updated: from and to which version, and the notes of the releases between, newest first. */
export interface Upgrade {
  from: string;
  to: string;
  at: string;
  releases: Release[];
}

/** The update check's settings, with the last check and the running version. */
export interface UpdateSettings {
  enabled: boolean;
  interval_hours: number;
  proxy: string;
  proxy_user: string;
  has_proxy_password: boolean;
  notify: boolean;
  channels: number[];
  current: string;
  repo: string;
  status: { checked: string; latest: Release | null; error: string };
  available: Release | null;
}

/** Saved update settings. An empty proxy_password keeps the saved one. */
export interface UpdateChange {
  enabled: boolean;
  interval_hours: number;
  proxy: string;
  proxy_user: string;
  proxy_password: string;
  clear_proxy_password: boolean;
  notify: boolean;
  channels: number[];
}

/** One of Eyrie's agents on another host. */
export interface Agent {
  id: number;
  name: string;
  status: 'pending' | 'online' | 'offline';
  platform: string;
  hostname: string;
  version: string;
  last_seen: string | null;
  last_address: string;
  error: string;
  workloads: number;
  /** The key's fingerprint; empty until it enrolls. */
  key: string;
  key_created: string | null;
  /** When the enrollment token expires; null when none waits. */
  token_expires: string | null;
  created_at: string;
}

/** Something an agent reports: a container, service, Kubernetes workload or Proxmox guest. */
/** A monitor type; agents: it can be checked on an agent, agent_only: only there. */
export interface MonitorType {
  name: string;
  label: string;
  agents: boolean;
  agent_only: boolean;
}

export interface Workload {
  key: string;
  name: string;
  kind: string;
  group?: string;
  up: boolean;
  status: string;
}

/** Something discovery found: a monitor that could be added. */
export interface Found {
  name: string;
  detail: string;
  group?: string;
  up: boolean;
  /** The monitor's settings, over those discovery was given. */
  settings: Record<string, unknown>;
}

export interface Discovered {
  /** An SNMP device's name and description. */
  device?: string;
  found: Found[];
  /** How many were found but left out: a monitor checks them already. */
  monitored: number;
}

export interface Token {
  id: number;
  name: string;
  created_at: string;
  created_by: string;
  last_used: string | null;
}

export type Status = 'unknown' | 'up' | 'pending' | 'down' | 'maintenance';

export interface Beat {
  monitor_id: number;
  at: string;
  status: Status;
  latency_ms: number | null;
  message: string;
  important: boolean;
  /** A host's use, from a system-resources check. */
  usage?: Usage;
  /** The number the check measured, for its chart. */
  value?: number;
  /** In the live event: what the monitor's last check found. */
  details?: Detail[];
}

/** One thing a check found, such as {name: 'Players', value: '5 of 24'}. */
export interface Detail {
  name: string;
  value: string;
}

/** How busy a host is, in percent. */
/** A NAS volume's space, as an SNMP storage check read it. */
export interface StorageVolume {
  name: string;
  total: number;
  free: number;
  percent: number;
  /** -1: not known. */
  inode_percent: number;
}

/** How a volume, pool, disk or the system is. */
export interface StorageState {
  name: string;
  state: string;
  ok: boolean;
  repairing?: boolean;
}

/** What an SNMP storage check last read of a NAS, and how it went over time. */
export interface Storage {
  at: string | null;
  device: {
    name: string;
    description: string;
    volumes: StorageVolume[] | null;
    pools: StorageState[] | null;
    disks: StorageState[] | null;
    temps: { name: string; celsius: number }[] | null;
    system?: StorageState;
    commands: { name: string; status: number; output: string }[] | null;
    /** Only when the monitor reads Synology's connected UPS data. */
    ups?: { model: string; status: string; items: { name: string; value: string; level: 'ok' | 'warn' | 'bad' }[] | null };
  } | null;
  history: { at: string; volumes: Record<string, number>; temps: Record<string, number> }[];
}

export interface Usage {
  cpu: number;
  memory: number;
}

/** A heartbeat that changed its monitor's status. */
export interface StatusChange extends Beat {
  id: number;
}

/** A monitor's settings, as created or changed. */
export interface MonitorChange {
  name: string;
  type?: string;
  /** The group it is in; null for none. */
  group_id: number | null;
  /** The agent it is checked on; null for Eyrie. */
  agent_id: number | null;
  active: boolean;
  interval: number;
  retry_interval: number;
  retries: number;
  resend_every: number;
  timeout: number;
  upside_down: boolean;
  description: string;
  settings: Record<string, unknown>;
  reset_push_token?: boolean;
  /** Secret settings to remove; an empty secret otherwise keeps the saved one. */
  clear_secrets?: string[];
  /** Notification channels; left out, a new monitor gets the default ones. */
  channels?: number[];
  /** Tags, each with a value ('' for none); left out, a changed monitor keeps its own. */
  tags?: { id: number; value: string }[];
}

export interface Tag {
  id: number;
  name: string;
  /** Such as #1f5fbf. */
  color: string;
  monitors: number;
  created_at: string;
}

/** A tag on a monitor, with the monitor's value for it. */
export interface MonitorTag {
  id: number;
  name: string;
  color: string;
  value: string;
}

export interface Monitor extends Omit<MonitorChange, 'type' | 'channels' | 'tags'> {
  id: number;
  /** Its place among the groups and monitors in its group. */
  position: number;
  channels: number[];
  tags: MonitorTag[];
  type: string;
  /** The name of the agent it is checked on, unless that was removed. */
  agent_name?: string;
  push_url?: string;
  /** The secret settings that are set; settings never include them. */
  secrets_set: string[];
  created_at: string;
  updated_at: string;
  status: {
    status: Status;
    since: string | null;
    message: string;
    last_check: string | null;
    latency_ms: number | null;
    cert_expires: string | null;
    /** Of the last check, for system-resources monitors. */
    usage?: Usage;
    /** What the last check found, by name, in order. */
    details: Detail[];
    checking: boolean;
    /** The maintenance window it is in; '' for none. */
    maintenance: string;
  };
  uptime: { '24h': number | null; '30d': number | null; '1y': number | null; avg_latency_24h_ms: number | null };
  beats?: Beat[];
}

/** When a group alerts its channels: never, when its first member goes down, or when one of alert_monitors does. */
export type GroupAlert = 'none' | 'any' | 'selected';

/** A group's settings, as created or changed. */
export interface GroupChange {
  name: string;
  /** The group it is in; null for none. */
  parent_id: number | null;
  alert: GroupAlert;
  channels: number[];
  alert_monitors: number[];
}

/** A folder of monitors and other groups. */
export interface Group extends GroupChange {
  id: number;
  position: number;
  created_at: string;
  updated_at: string;
}

/** Where a group or monitor goes: into group_id (null for none), in the order of the list. */
export interface LayoutItem {
  type: 'group' | 'monitor';
  id: number;
  group_id: number | null;
}

/** When a maintenance window is on; docs/user/maintenance.md. */
export interface Schedule {
  strategy: 'manual' | 'once' | 'interval' | 'weekdays' | 'monthdays' | 'cron';
  time_zone: string;
  start?: string;
  end?: string;
  from?: string;
  to?: string;
  every_days?: number;
  weekdays?: number[];
  month_days?: number[];
  cron?: string;
  duration_minutes?: number;
  first_day?: string;
  last_day?: string;
}

export interface WindowChange {
  title: string;
  description: string;
  enabled: boolean;
  schedule: Schedule;
  all_monitors: boolean;
  monitors: number[];
  groups: number[];
  tags: number[];
}

export interface Window extends WindowChange {
  id: number;
  /** on; scheduled (change: when it starts); ended; paused (turned off). */
  state: 'on' | 'scheduled' | 'ended' | 'paused';
  /** When it starts (scheduled) or ends (on); null for never. */
  change: string | null;
  created_at: string;
  updated_at: string;
}

export interface PageSection {
  title: string;
  /** The tag whose monitors it shows; null for none. */
  tag_id: number | null;
  /** Monitors it shows besides the tag's. */
  monitors: number[];
}

/** A status page's settings, as created or changed. */
export interface StatusPageChange {
  slug: string;
  title: string;
  description: string;
  footer: string;
  published: boolean;
  theme: 'auto' | 'light' | 'dark';
  /** Such as #1f5fbf; '' for Eyrie's. */
  accent: string;
  show_tags: boolean;
  show_cert_expiry: boolean;
  sections: PageSection[];
}

export interface StatusPage extends StatusPageChange {
  id: number;
  /** '' for none. */
  logo_url: string;
  created_at: string;
  updated_at: string;
}

export type IncidentStatus = 'investigating' | 'identified' | 'monitoring' | 'resolved';

export interface Incident {
  id: number;
  title: string;
  status: IncidentStatus;
  /** Newest first. author is only there for signed-in users. */
  updates: { status: IncidentStatus; message: string; author?: string; created_at: string }[];
  created_at: string;
  updated_at: string;
  resolved_at: string | null;
}

export type PublicStatus = 'up' | 'down' | 'maintenance' | 'paused' | 'unknown';

/** What GET /api/v1/status/{slug} answers: a status page as anyone sees it. */
export interface PublicPage {
  slug: string;
  title: string;
  description: string;
  footer: string;
  published: boolean;
  theme: 'auto' | 'light' | 'dark';
  accent: string;
  logo_url: string;
  show_cert_expiry: boolean;
  status: 'up' | 'partial' | 'down' | 'maintenance' | 'unknown';
  sections: {
    title: string;
    monitors: {
      id: number;
      name: string;
      status: PublicStatus;
      uptime: { '24h': number | null; '30d': number | null; '90d': number | null };
      days: { date: string; uptime: number | null }[];
      tags?: { name: string; color: string; value: string }[];
      cert_expires?: string;
    }[];
  }[];
  incidents: Incident[];
  maintenance: { title: string; description: string; state: 'on' | 'scheduled'; change: string | null }[];
  generated_at: string;
}

export interface HourStats {
  start: string;
  up: number;
  down: number;
  avg_latency_ms: number | null;
  avg_usage?: Usage;
  /** The mean of the hour's measured values. */
  avg_value?: number;
}

/** A day's or an hour's checks. */
export interface Count {
  start: string;
  up: number;
  down: number;
  /** For hours: the mean response time of every check. */
  avg_latency_ms?: number | null;
}

/** What GET /api/v1/overview answers: each monitor's days, and the checks of all of them by hour. */
export interface History {
  days: { monitor_id: number; days: Count[] }[];
  hours: Count[];
}

export interface Channel {
  id: number;
  name: string;
  kind: string;
  url_host: string;
  has_url: boolean;
  has_token: boolean;
  has_user: boolean;
  to: string;
  from: string;
  enabled: boolean;
  default: boolean;
  monitors: number;
  last: { at: string; error: string } | null;
}

/** A channel as saved or tested. Empty secrets keep the saved ones. */
export interface ChannelChange {
  id?: number;
  name: string;
  kind: string;
  url: string;
  token: string;
  user: string;
  to: string;
  from: string;
  enabled: boolean;
  default: boolean;
  apply_to_all?: boolean;
  clear_url?: boolean;
  clear_token?: boolean;
  clear_user?: boolean;
}

/** The scheduled backups; docs/user/backup-and-restore.md. */
export interface BackupSchedule {
  enabled: boolean;
  /** HH:MM, the server's local time. */
  time: string;
  keep: number;
  /** none, 30, 60, 90 or all. */
  history: string;
  has_passphrase: boolean;
  last: { at: string; file: string; error: string; success: string | null } | null;
  files: { name: string; size: number; time: string }[];
  dir: string;
  not_mounted: boolean;
  error: string;
}

export interface BackupScheduleChange {
  enabled: boolean;
  time: string;
  keep: number;
  history: string;
  /** '' keeps the saved one. */
  passphrase: string;
}

/** What a restore answers: the backup's description. */
export interface RestoreAnswer {
  restored: { app_version: string; created: string; history: string; database: string };
}

/** The file name of a Content-Disposition header, or a default. */
export function fileName(disposition: string | null): string {
  const d = disposition ?? '';
  const start = d.indexOf('filename="');
  if (start < 0) return 'eyrie-backup.json';
  const rest = d.slice(start + 'filename="'.length);
  const end = rest.indexOf('"');
  return end > 0 ? rest.slice(0, end) : 'eyrie-backup.json';
}

function backupForm(file: Blob, passphrase: string): FormData {
  const f = new FormData();
  f.append('file', file);
  f.append('passphrase', passphrase);
  return f;
}

/** An error the server answered, with its message for people. */
export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

type Fetch = typeof fetch;

/** Talks to the API, sending the session's CSRF token with every change. */
export class Client {
  csrf = '';
  private readonly fetchFn: Fetch;

  constructor(fetchFn: Fetch = fetch.bind(globalThis)) {
    this.fetchFn = fetchFn;
  }

  /** Sends a request; a Blob or FormData body goes as is, anything else as JSON. */
  async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    return this.answer<T>(await this.send(method, path, body), method, path);
  }

  /** Sends a request whose answer is a file; returns it with its name. */
  async download(path: string, body: unknown): Promise<{ blob: Blob; name: string }> {
    const resp = await this.send('POST', path, body);
    if (!resp.ok) {
      await this.answer(resp, 'POST', path); // throws the server's error
    }
    return { blob: await resp.blob(), name: fileName(resp.headers.get('Content-Disposition')) };
  }

  /** Reads a JSON answer, throwing the server's error for a failure. */
  private async answer<T>(resp: Response, method: string, path: string): Promise<T> {
    if (resp.status === 204) {
      return undefined as T;
    }
    const text = await resp.text();
    let data: unknown = undefined;
    try {
      data = text ? JSON.parse(text) : undefined;
    } catch {
      // not JSON: reported below by status
    }
    if (!resp.ok) {
      const msg = (data as { error?: string } | undefined)?.error;
      throw new ApiError(resp.status, msg || `${method} ${path} answered ${resp.status}`);
    }
    return data as T;
  }

  private send(method: string, path: string, body?: unknown): Promise<Response> {
    const headers: Record<string, string> = { Accept: 'application/json' };
    let payload: BodyInit | undefined;
    if (body instanceof Blob || body instanceof FormData) {
      payload = body;
    } else if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      payload = JSON.stringify(body);
    }
    if (method !== 'GET' && this.csrf) {
      headers['X-CSRF-Token'] = this.csrf;
    }
    return this.fetchFn(path, { method, headers, body: payload, credentials: 'same-origin' });
  }

  /** Keeps the CSRF token of a session answer. */
  private keep(s: Session): Session {
    this.csrf = s.csrf ?? '';
    return s;
  }

  info = () => this.request<Info>('GET', '/api/v1/info');
  session = async () => this.keep(await this.request<Session>('GET', '/api/v1/session'));
  setup = async (username: string, password: string) =>
    this.keep(await this.request<Session>('POST', '/api/v1/setup', { username, password }));

  /** Signs in; null means a two-factor code must follow (loginCode). */
  async login(username: string, password: string): Promise<Session | null> {
    const r = await this.request<Session | { two_factor: true }>('POST', '/api/v1/login', { username, password });
    return 'two_factor' in r ? null : this.keep(r);
  }

  loginCode = async (code: string) => this.keep(await this.request<Session>('POST', '/api/v1/login/code', { code }));

  async logout(): Promise<void> {
    await this.request<void>('POST', '/api/v1/logout');
    this.csrf = '';
  }

  account = () => this.request<Account>('GET', '/api/v1/account');
  changePassword = async (current: string, next: string) =>
    this.keep(await this.request<Session>('PUT', '/api/v1/account/password', { current, new: next }));
  twoFactorSetup = () => this.request<TwoFactorSetup>('POST', '/api/v1/account/two-factor/setup');
  twoFactorEnable = (sealed: string, code: string, password: string) =>
    this.request<{ codes: string[] }>('POST', '/api/v1/account/two-factor/enable', { sealed, code, password });
  newRecoveryCodes = (password: string) =>
    this.request<{ codes: string[] }>('POST', '/api/v1/account/two-factor/recovery-codes', { password });
  twoFactorDisable = (password: string) =>
    this.request<void>('POST', '/api/v1/account/two-factor/disable', { password });
  setAppearance = (a: Appearance) => this.request<User>('PUT', '/api/v1/account/appearance', a);
  uploadPicture = (file: Blob) => this.request<User>('PUT', '/api/v1/account/picture', file);
  removePicture = () => this.request<User>('DELETE', '/api/v1/account/picture');
  useSSOPicture = () => this.request<User>('POST', '/api/v1/account/picture/sso');
  linkSSO = () => this.request<{ url: string }>('POST', '/api/v1/account/sso');
  unlinkSSO = () => this.request<void>('DELETE', '/api/v1/account/sso');

  users = () => this.request<User[]>('GET', '/api/v1/users');
  createUser = (username: string, password: string, role: string) =>
    this.request<User>('POST', '/api/v1/users', { username, password, role });
  updateUser = (id: number, change: { role?: string; disabled?: boolean }) =>
    this.request<User>('PATCH', `/api/v1/users/${id}`, change);
  resetPassword = (id: number, password: string) =>
    this.request<void>('PUT', `/api/v1/users/${id}/password`, { password });
  resetTwoFactor = (id: number) => this.request<void>('DELETE', `/api/v1/users/${id}/two-factor`);
  deleteUser = (id: number) => this.request<void>('DELETE', `/api/v1/users/${id}`);

  ssoSettings = () => this.request<SSOSettings>('GET', '/api/v1/settings/sso');
  saveSSOSettings = (s: SSOSettingsChange) => this.request<SSOSettings>('PUT', '/api/v1/settings/sso', s);
  testSSO = (issuer: string) =>
    this.request<{ ok: boolean; message: string }>('POST', '/api/v1/settings/sso/test', { issuer });

  monitorTypes = () => this.request<MonitorType[]>('GET', '/api/v1/monitor-types');
  monitors = (beats = 0) => this.request<Monitor[]>('GET', `/api/v1/monitors${beats ? `?beats=${beats}` : ''}`);
  monitor = (id: number) => this.request<Monitor>('GET', `/api/v1/monitors/${id}`);
  heartbeats = (id: number, since: Date) =>
    this.request<Beat[]>('GET', `/api/v1/monitors/${id}/heartbeats?since=${encodeURIComponent(since.toISOString())}`);
  /** A monitor's status changes since a time, newest first. */
  changes = (id: number, since: Date) =>
    this.request<Beat[]>('GET', `/api/v1/monitors/${id}/heartbeats?changes=true&since=${encodeURIComponent(since.toISOString())}`);
  /** Every monitor's status changes, newest first: 100, older than before when set. */
  statusChanges = (before?: number) =>
    this.request<StatusChange[]>('GET', '/api/v1/status-changes' + (before ? `?before=${before}` : ''));
  /** A page of the status changes, newest first, with how many there are. */
  statusChangePage = async (offset: number, size: PageSize) => {
    const path = `/api/v1/status-changes?offset=${offset}&limit=${size}`;
    const resp = await this.send('GET', path);
    const changes = await this.answer<StatusChange[]>(resp, 'GET', path);
    return { changes, total: Number(resp.headers.get('X-Total-Count') ?? changes.length) };
  };
  /** The overview: every monitor's daily counts, or one monitor's. */
  history = (days: number, monitor?: number) =>
    this.request<History>('GET', `/api/v1/overview?days=${days}${monitor ? `&monitor=${monitor}` : ''}`);
  hours = (id: number, days: number) => this.request<HourStats[]>('GET', `/api/v1/monitors/${id}/hours?days=${days}`);
  storage = (id: number, days: number) => this.request<Storage>('GET', `/api/v1/monitors/${id}/storage?days=${days}`);
  createMonitor = (m: MonitorChange) => this.request<Monitor>('POST', '/api/v1/monitors', m);
  updateMonitor = (id: number, m: MonitorChange) => this.request<Monitor>('PUT', `/api/v1/monitors/${id}`, m);
  deleteMonitor = (id: number) => this.request<void>('DELETE', `/api/v1/monitors/${id}`);
  pauseMonitor = (id: number) => this.request<Monitor>('POST', `/api/v1/monitors/${id}/pause`);
  resumeMonitor = (id: number) => this.request<Monitor>('POST', `/api/v1/monitors/${id}/resume`);
  checkMonitor = (id: number) => this.request<void>('POST', `/api/v1/monitors/${id}/check`);
  setManualStatus = (id: number, status: 'up' | 'down', message: string) =>
    this.request<Monitor>('POST', `/api/v1/monitors/${id}/status`, { status, message });
  groups = () => this.request<Group[]>('GET', '/api/v1/groups');
  createGroup = (g: GroupChange) => this.request<Group>('POST', '/api/v1/groups', g);
  updateGroup = (id: number, g: GroupChange) => this.request<Group>('PUT', `/api/v1/groups/${id}`, g);
  deleteGroup = (id: number) => this.request<void>('DELETE', `/api/v1/groups/${id}`);
  /** Moves groups and monitors: each item into its group, in the list's order. */
  arrange = (items: LayoutItem[]) => this.request<void>('PUT', '/api/v1/layout', { items });
  tags = () => this.request<Tag[]>('GET', '/api/v1/tags');
  createTag = (name: string, color: string) => this.request<Tag>('POST', '/api/v1/tags', { name, color });
  updateTag = (id: number, name: string, color: string) =>
    this.request<Tag>('PUT', `/api/v1/tags/${id}`, { name, color });
  deleteTag = (id: number) => this.request<void>('DELETE', `/api/v1/tags/${id}`);
  windows = () => this.request<Window[]>('GET', '/api/v1/maintenance');
  createWindow = (w: WindowChange) => this.request<Window>('POST', '/api/v1/maintenance', w);
  updateWindow = (id: number, w: WindowChange) => this.request<Window>('PUT', `/api/v1/maintenance/${id}`, w);
  deleteWindow = (id: number) => this.request<void>('DELETE', `/api/v1/maintenance/${id}`);
  statusPages = () => this.request<StatusPage[]>('GET', '/api/v1/status-pages');
  statusPage = (id: number) => this.request<StatusPage>('GET', `/api/v1/status-pages/${id}`);
  createStatusPage = (p: StatusPageChange) => this.request<StatusPage>('POST', '/api/v1/status-pages', p);
  updateStatusPage = (id: number, p: StatusPageChange) =>
    this.request<StatusPage>('PUT', `/api/v1/status-pages/${id}`, p);
  deleteStatusPage = (id: number) => this.request<void>('DELETE', `/api/v1/status-pages/${id}`);
  uploadLogo = (id: number, file: Blob) => this.request<StatusPage>('PUT', `/api/v1/status-pages/${id}/logo`, file);
  removeLogo = (id: number) => this.request<StatusPage>('DELETE', `/api/v1/status-pages/${id}/logo`);
  incidents = (pageID: number) => this.request<Incident[]>('GET', `/api/v1/status-pages/${pageID}/incidents`);
  openIncident = (pageID: number, title: string, status: IncidentStatus, message: string) =>
    this.request<Incident>('POST', `/api/v1/status-pages/${pageID}/incidents`, { title, status, message });
  updateIncident = (id: number, status: IncidentStatus, message: string) =>
    this.request<Incident>('POST', `/api/v1/incidents/${id}/updates`, { status, message });
  renameIncident = (id: number, title: string) => this.request<Incident>('PUT', `/api/v1/incidents/${id}`, { title });
  deleteIncident = (id: number) => this.request<void>('DELETE', `/api/v1/incidents/${id}`);
  publicStatus = (slug: string) => this.request<PublicPage>('GET', `/api/v1/status/${encodeURIComponent(slug)}`);
  channelKinds = () => this.request<{ id: string; name: string }[]>('GET', '/api/v1/channel-kinds');
  channels = () => this.request<Channel[]>('GET', '/api/v1/channels');
  createChannel = (c: ChannelChange) => this.request<Channel>('POST', '/api/v1/channels', c);
  updateChannel = (id: number, c: ChannelChange) => this.request<Channel>('PUT', `/api/v1/channels/${id}`, c);
  deleteChannel = (id: number) => this.request<void>('DELETE', `/api/v1/channels/${id}`);
  testChannel = (c: ChannelChange) =>
    this.request<{ ok: boolean; message: string }>('POST', '/api/v1/channels/test', c);
  notifySettings = () => this.request<{ cert_expiry_days: number[] }>('GET', '/api/v1/settings/notifications');
  saveNotifySettings = (days: number[]) =>
    this.request<{ cert_expiry_days: number[] }>('PUT', '/api/v1/settings/notifications', { cert_expiry_days: days });
  analysisSettings = () => this.request<AnalysisSettings>('GET', '/api/v1/settings/analysis');
  saveAnalysisSettings = (s: AnalysisSettingsChange) =>
    this.request<AnalysisSettings>('PUT', '/api/v1/settings/analysis', s);
  /** channel_id also sends the made-up alert, with the answer, to that saved channel. */
  testAnalysis = (s: AnalysisSettingsChange & { channel_id?: number }) =>
    this.request<{ ok: boolean; message: string }>('POST', '/api/v1/settings/analysis/test', s);
  /** The models the form's provider offers, or why they could not be listed. */
  analysisModels = (s: AnalysisSettingsChange) =>
    this.request<{ models: string[]; error?: string }>('POST', '/api/v1/settings/analysis/models', s);
  /** A backup file of the data, encrypted with passphrase. */
  makeBackup = (history: string, passphrase: string) => this.download('/api/v1/backup', { history, passphrase });
  /** Replaces the data with a backup's; everyone is signed out. */
  restore = (file: Blob, passphrase: string) => this.request<RestoreAnswer>('POST', '/api/v1/restore', backupForm(file, passphrase));
  /** Restores a backup in place of setup. */
  setupRestore = (file: Blob, passphrase: string) =>
    this.request<RestoreAnswer>('POST', '/api/v1/setup/restore', backupForm(file, passphrase));
  backupSchedule = () => this.request<BackupSchedule>('GET', '/api/v1/settings/backup');
  saveBackupSchedule = (change: BackupScheduleChange) => this.request<BackupSchedule>('PUT', '/api/v1/settings/backup', change);
  runBackup = () => this.request<BackupSchedule>('POST', '/api/v1/backups/run');

  updateSettings = () => this.request<UpdateSettings>('GET', '/api/v1/settings/updates');
  saveUpdateSettings = (c: UpdateChange) => this.request<UpdateSettings>('PUT', '/api/v1/settings/updates', c);
  checkUpdates = () => this.request<UpdateSettings>('POST', '/api/v1/settings/updates/check');
  /** The release to remind the signed-in admin of, if any. */
  availableUpdate = () => this.request<{ current: string; release: Release | null }>('GET', '/api/v1/updates');
  remindUpdate = (version: string, choice: 'later' | 'never') =>
    this.request<void>('PUT', '/api/v1/updates/reminder', { version, choice });
  whatsNew = () => this.request<{ upgrade: Upgrade | null; url: string }>('GET', '/api/v1/updates/news');
  seenNews = (version: string) => this.request<void>('PUT', '/api/v1/updates/news', { version });
  retention = () => this.request<{ heartbeat_days: number }>('GET', '/api/v1/settings/retention');
  saveRetention = (days: number) =>
    this.request<{ heartbeat_days: number }>('PUT', '/api/v1/settings/retention', { heartbeat_days: days });
  uptimeSettings = () => this.request<{ refresh_minutes: number }>('GET', '/api/v1/settings/uptime');
  saveUptimeSettings = (minutes: number) =>
    this.request<{ refresh_minutes: number }>('PUT', '/api/v1/settings/uptime', { refresh_minutes: minutes });

  audit = (f: { action?: string; user?: string; before?: number; offset?: number; size?: PageSize }) => {
    const q = new URLSearchParams();
    if (f.action) q.set('action', f.action);
    if (f.user) q.set('user', f.user);
    if (f.before) q.set('before', String(f.before));
    if (f.offset) q.set('offset', String(f.offset));
    if (f.size) q.set('limit', String(f.size));
    const s = q.toString();
    return this.request<AuditPage>('GET', '/api/v1/audit' + (s ? '?' + s : ''));
  };
  agents = () => this.request<Agent[]>('GET', '/api/v1/agents');
  addAgent = (name: string) => this.request<{ agent: Agent; token: string }>('POST', '/api/v1/agents', { name });
  /** A new enrollment token; the agent must enroll again. */
  renewAgentToken = (id: number) => this.request<{ agent: Agent; token: string }>('POST', `/api/v1/agents/${id}/token`);
  removeAgent = (id: number) => this.request<void>('DELETE', `/api/v1/agents/${id}`);
  workloads = (id: number) => this.request<Workload[]>('GET', `/api/v1/agents/${id}/workloads`);
  /** What a source has, from Eyrie (agentID 0) or an agent; settings: an SNMP device's. */
  discover = (type: string, agentID: number, settings?: Record<string, unknown>) =>
    this.request<Discovered>('POST', '/api/v1/discover', { type, agent_id: agentID, settings });
  tokens = () => this.request<Token[]>('GET', '/api/v1/tokens');
  createToken = (name: string) => this.request<Token & { token: string }>('POST', '/api/v1/tokens', { name });
  deleteToken = (id: number) => this.request<void>('DELETE', `/api/v1/tokens/${id}`);
}

/** The message of an error, for people. */
export function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
