import type {
  Finding,
  StatusProxyResponse,
  StatusProxyResult,
  AlertTestResult,
  AnalyticsRangeName,
  AgentFirewall,
  AttackView,
  FirewallRule,
  FirewallStatus,
  AnalyticsResponse,
  HostAnalytics,
  AppConfig,
  AppJob,
  AppsResponse,
  CheckResult,
  ConnectionTest,
  DrivesResponse,
  CheckSpec,
  ChecksResponse,
  HistoryResponse,
  HostBody,
  HostsResponse,
  HostSSH,
  LoginTest,
  SSHAction,
  SSHKey,
  SSHAccess,
  TailscaleSettings,
  TailscaleState,
  LogsResponse,
  NetworkResponse,
  Mute,
  NotificationCounts,
  NotificationQuery,
  NotificationRules,
  NotificationsResponse,
  NotificationSummary,
  AlertRules,
  QuietHours,
  PlexResponse,
  RemoteHost,
  PlexView,
  PublicStatus,
  QBAction,
  QBResponse,
  SaveResult,
  ServicesResponse,
  SetupStatus,
  Plugin,
  PluginCard,
  PluginChange,
  PluginsResponse,
  StatusDesign,
  StatusDesignResponse,
  SettingsResponse,
  Stats,
  TestTarget,
  Unit,
  UnitAction,
  UnitsResponse,
  UpdateSettings,
  UpdateSpec,
  UpdateTarget,
  UpdatesResponse,
  HostUpdatesSummary,
  Appearance,
  IncidentsResponse,
  RepairAttempt,
  RepairsResponse,
  ContainersResponse,
  IncidentFeedback,
  IncidentNotice,
  MaintenanceResponse,
  MaintenanceWindow,
  ReportResponse,
  PlexStats,
  CleanupView,
  ActivityEntry,
  Viewer,
} from './types';

export class UnauthorizedError extends Error {
  constructor() {
    super('Unauthorized');
  }
}

export class ApiError extends Error {
  constructor(
    message: string,
    readonly fields: Record<string, string> = {},
    readonly hostKey?: string,
  ) {
    super(message);
  }
}

export const errorText = (e: unknown): string => (e instanceof Error ? e.message : String(e));

let transport: typeof fetch = (input, init) => fetch(input, init);
let demo = false;

export const isDemo = () => demo;

const demoAllowed = import.meta.env.DEV || import.meta.env.VITE_DEMO === 'true';

export async function connect(): Promise<void> {
  if (!demoAllowed) return;
  if (import.meta.env.VITE_DEMO !== 'true' && (await backendAnswers())) return;
  const { demoFetch } = await import('./demo');
  transport = demoFetch;
  demo = true;
}

async function backendAnswers(): Promise<boolean> {
  try {
    const res = await fetch('/api/config', { cache: 'no-store', signal: AbortSignal.timeout(3000) });
    return res.ok && (res.headers.get('Content-Type') ?? '').includes('application/json');
  } catch {
    return false;
  }
}

let unauthorizedHandler = () => {};

export function onUnauthorized(handler: () => void): void {
  unauthorizedHandler = handler;
}

let writing = 0;
let inFlight = 0;

export function whenQuiet(waitMs = 8000): Promise<void> {
  const until = Date.now() + waitMs;
  return new Promise((resolve) => {
    let calm = 0;
    const look = () => {
      calm = inFlight === 0 ? calm + 1 : 0;
      if (calm >= 2 || Date.now() >= until) resolve();
      else setTimeout(look, 150);
    };
    look();
  });
}

export const writesPending = () => writing > 0;

const signInPaths = new Set(['/api/auth/login', '/api/auth/setup']);

function earlyConfig(path: string, method: string): Promise<Response> | undefined {
  const w = window as unknown as { __nightjarConfig?: Promise<Response> };
  const early = w.__nightjarConfig;
  if (!early || path !== '/api/config' || method !== 'GET') return undefined;
  w.__nightjarConfig = undefined;
  if (!demo) return early;
  early.then((r) => r.body?.cancel()).catch(() => undefined);
  return undefined;
}

async function request<T>(path: string, init: { method?: string; body?: unknown } = {}, timeoutMs = 15000): Promise<T> {
  const method = init.method ?? 'GET';
  const body = init.body ?? (method === 'GET' || method === 'DELETE' ? undefined : {});
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  const headers: Record<string, string> = {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const write = method !== 'GET';
  if (write) writing++;
  inFlight++;
  try {
    const send = () => transport(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), signal: controller.signal, cache: 'no-store' });
    const early = earlyConfig(path, method);
    const res = early ? await early.catch(send) : await send();
    if (res.status === 401 && !signInPaths.has(path)) {
      res.body?.cancel().catch(() => undefined);
      unauthorizedHandler();
      throw new UnauthorizedError();
    }
    if (!res.ok) {
      const err = (await res.json().catch(() => ({}))) as { error?: string; fields?: Record<string, string>; host_key?: string };
      throw new ApiError(err.error ?? `${path}: HTTP ${res.status}`, err.fields, err.host_key);
    }
    return (res.status === 204 ? undefined : await res.json()) as T;
  } catch (e) {
    if (controller.signal.aborted) throw new ApiError(`No answer from Nightjar within ${Math.round(timeoutMs / 1000)} seconds`);
    throw e;
  } finally {
    clearTimeout(timer);
    if (write) writing--;
    inFlight--;
  }
}

export async function waitForRestart(): Promise<void> {
  await new Promise((r) => setTimeout(r, 1500));
  for (let i = 0; i < 60; i++) {
    try {
      await api.config();
      window.location.reload();
      return;
    } catch {
      await new Promise((r) => setTimeout(r, 1000));
    }
  }
  window.location.reload();
}

const checkPath = (name: string) => `/api/checks/${encodeURIComponent(name)}`;
const updatePath = (id: string) => `/api/updates/${encodeURIComponent(id)}`;
const hostUpdatePath = (host: string, id?: string) => `/api/hosts/${encodeURIComponent(host)}/updates${id ? `/${encodeURIComponent(id)}` : ''}`;

const SSHD_WAIT = 65000;

const TAILSCALE_WAIT = 65000;

const DETECT_WAIT = 170000;

export const api = {
  config: () => request<AppConfig>('/api/config'),
  createAdmin: (username: string, password: string, setupCode: string) => request<{ username: string }>('/api/auth/setup', { method: 'POST', body: { username, password, setup_code: setupCode } }),
  login: (username: string, password: string, code = '') => request<{ username: string }>('/api/auth/login', { method: 'POST', body: { username, password, code } }),
  twoFactorBegin: () => request<{ secret: string; link: string }>('/api/auth/2fa/begin', { method: 'POST', body: {} }),
  twoFactorEnable: (password: string, code: string) => request<{ recovery: string[] }>('/api/auth/2fa/enable', { method: 'POST', body: { password, code } }),
  twoFactorDisable: (password: string, code: string) => request<void>('/api/auth/2fa/disable', { method: 'POST', body: { password, code } }),
  activity: (before = 0) => request<{ activity: ActivityEntry[] }>(`/api/activity?limit=100${before ? `&before=${before}` : ''}`),
  backup: (secrets: boolean) => request<Record<string, unknown>>(`/api/backup${secrets ? '?secrets=1' : ''}`),
  restoreBackup: (backup: unknown) => request<{ restored: Record<string, number>; restarting: boolean }>('/api/backup/restore', { method: 'POST', body: backup }),
  logout: () => request<void>('/api/auth/logout', { method: 'POST', body: {} }),
  viewers: () => request<{ viewers: Viewer[] }>('/api/auth/viewers'),
  addViewer: (username: string, password: string) => request<{ viewers: Viewer[] }>('/api/auth/viewers', { method: 'POST', body: { username, password } }),
  setViewerPassword: (username: string, password: string) => request<{ viewers: Viewer[] }>(`/api/auth/viewers/${encodeURIComponent(username)}`, { method: 'PUT', body: { password } }),
  removeViewer: (username: string) => request<{ viewers: Viewer[] }>(`/api/auth/viewers/${encodeURIComponent(username)}`, { method: 'DELETE' }),
  changePassword: (current: string, next: string) => request<{ changed: boolean }>('/api/auth/password', { method: 'POST', body: { current, new: next } }),
  stats: (since?: number) => request<Stats>(since === undefined ? '/api/stats' : `/api/stats?since=${since}`),
  services: () => request<ServicesResponse>('/api/services'),
  history: (name: string, hours: number) => request<HistoryResponse>(`/api/services/history?name=${encodeURIComponent(name)}&hours=${hours}`),
  status: () => request<PublicStatus>('/api/status'),
  plugins: () => request<PluginsResponse>('/api/plugins'),
  rescanPlugins: () => request<PluginsResponse>('/api/plugins/rescan', { method: 'POST', body: {} }),
  configurePlugin: (id: string, c: PluginChange) => request<{ plugin: Plugin }>(`/api/plugins/${encodeURIComponent(id)}`, { method: 'PUT', body: c }),
  tryPlugin: (id: string, mode: 'check' | 'card', argument = '') =>
    request<{ check?: CheckResult; card?: PluginCard }>(`/api/plugins/${encodeURIComponent(id)}/try`, { method: 'POST', body: { mode, argument } }, 130000),
  pluginCards: () => request<{ cards: PluginCard[] }>('/api/plugins/cards'),
  incidents: (days = 14) => request<IncidentsResponse>(`/api/incidents?days=${days}`),
  feedback: (id: number, f: Pick<IncidentFeedback, 'verdict' | 'actual' | 'note'> | null) =>
    f ? request<{ feedback: IncidentFeedback }>(`/api/incidents/${id}/feedback`, { method: 'PUT', body: f }) : request<void>(`/api/incidents/${id}/feedback`, { method: 'DELETE' }),
  notice: (id: number, n: Pick<IncidentNotice, 'title' | 'text' | 'published'> | null) =>
    n ? request<{ notice: IncidentNotice }>(`/api/incidents/${id}/notice`, { method: 'PUT', body: n }) : request<void>(`/api/incidents/${id}/notice`, { method: 'DELETE' }),
  maintenance: () => request<MaintenanceResponse>('/api/maintenance'),
  saveMaintenance: (w: MaintenanceWindow) => request<{ window: MaintenanceWindow }>(w.id ? `/api/maintenance/${w.id}` : '/api/maintenance', { method: w.id ? 'PUT' : 'POST', body: w }),
  deleteMaintenance: (id: string) => request<void>(`/api/maintenance/${id}`, { method: 'DELETE' }),
  containers: () => request<ContainersResponse>('/api/docker/containers'),
  report: () => request<ReportResponse>('/api/report'),
  sendReport: () => request<{ sent: boolean }>('/api/report/send', { method: 'POST', body: {} }, 60000),
  repairs: (check = '') => request<RepairsResponse>(`/api/repairs${check ? `?check=${encodeURIComponent(check)}` : ''}`),
  repairCheck: (name: string) => request<{ repair: RepairAttempt }>(`/api/checks/${encodeURIComponent(name)}/repair`, { method: 'POST', body: {} }, 190000),
  appearance: () => request<{ appearance: Appearance }>('/api/appearance'),
  saveAppearance: (a: Appearance) => request<{ appearance: Appearance }>('/api/appearance', { method: 'PUT', body: a }),
  statusDesign: () => request<StatusDesignResponse>('/api/statuspage'),
  saveStatusDesign: (d: StatusDesign) => request<{ design: StatusDesign }>('/api/statuspage', { method: 'PUT', body: d }),
  statusProxy: () => request<StatusProxyResponse>('/api/statuspage/proxy'),
  setUpStatusProxy: (email: string) => request<StatusProxyResult>('/api/statuspage/proxy', { method: 'POST', body: { email } }, 5.5 * 60 * 1000),
  removeStatusProxy: () => request<StatusProxyResult>('/api/statuspage/proxy', { method: 'DELETE' }, 90 * 1000),
  checks: () => request<ChecksResponse>('/api/checks'),
  saveCheck: (spec: CheckSpec, original?: string) =>
    original ? request<{ check: CheckSpec }>(checkPath(original), { method: 'PUT', body: spec }) : request<{ check: CheckSpec }>('/api/checks', { method: 'POST', body: spec }),
  deleteCheck: (name: string) => request<void>(checkPath(name), { method: 'DELETE' }),
  testCheck: (spec: CheckSpec, original?: string) => request<{ result: CheckResult }>('/api/checks/test', { method: 'POST', body: { ...spec, original } }, 30000),
  settings: () => request<SettingsResponse>('/api/settings'),
  testAlerts: () => request<{ results: AlertTestResult[] }>('/api/alerts/test', { method: 'POST', body: {} }),
  saveSettings: (values: Record<string, string>) => request<SaveResult>('/api/settings', { method: 'PUT', body: { values } }),
  testSettings: (target: TestTarget, values: Record<string, string>) => request<ConnectionTest>('/api/settings/test', { method: 'POST', body: { target, values } }, 30000),
  setup: () => request<SetupStatus>('/api/setup'),
  qbittorrent: () => request<QBResponse>('/api/qbittorrent'),
  qbCategories: () => request<{ categories: string[] }>('/api/qbittorrent/categories'),
  qbAction: (action: QBAction, hashes: string[], deleteFiles = false) => request<QBResponse>('/api/qbittorrent/action', { method: 'POST', body: { action, hashes, delete_files: deleteFiles } }),
  qbAdd: (urls: string, category: string, stopped: boolean) => request<{ added: number }>('/api/qbittorrent/add', { method: 'POST', body: { urls, category, stopped } }),
  units: () => request<UnitsResponse>('/api/units'),
  unitLogs: (name: string, lines = 80) => request<{ lines: string[]; findings?: Finding[] }>(`/api/units/${encodeURIComponent(name)}/logs?lines=${lines}`),
  controlUnit: (name: string, action: UnitAction) => request<{ unit: Unit }>(`/api/units/${encodeURIComponent(name)}/${action}`, { method: 'POST', body: {} }, 95000),
  drives: () => request<DrivesResponse>('/api/drives'),
  attacks: () => request<{ enabled: boolean; attacks?: AttackView }>('/api/attacks'),
  setDefense: (on: boolean) => request<{ enabled: boolean; attacks?: AttackView }>('/api/attacks/defense', { method: 'PUT', body: { on } }),
  unblock: (address: string) => request<{ enabled: boolean; attacks?: AttackView }>(`/api/attacks/blocked/${encodeURIComponent(address)}`, { method: 'DELETE' }),
  firewall: () => request<{ enabled: boolean; firewall?: FirewallStatus }>('/api/firewall'),
  addFirewallRule: (rule: Partial<FirewallRule>) => request<{ enabled: boolean; firewall?: FirewallStatus }>('/api/firewall/rules', { method: 'POST', body: rule }),
  removeFirewallRule: (id: string) => request<{ enabled: boolean; firewall?: FirewallStatus }>(`/api/firewall/rules/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  updateFirewallRule: (id: string, rule: Partial<FirewallRule>) =>
    request<{ enabled: boolean; firewall?: FirewallStatus }>(`/api/firewall/rules/${encodeURIComponent(id)}`, { method: 'PUT', body: rule }),
  orderFirewall: (ids: string[]) => request<{ enabled: boolean; firewall?: FirewallStatus }>('/api/firewall/order', { method: 'PUT', body: { ids } }),
  setFirewallDefault: (def: '' | 'drop') => request<{ enabled: boolean; firewall?: FirewallStatus }>('/api/firewall/default', { method: 'PUT', body: { default: def } }),
  keepFirewallDefault: (keep: boolean) => request<{ enabled: boolean; firewall?: FirewallStatus }>('/api/firewall/default/keep', { method: 'POST', body: { keep } }),
  lockPort: (port: number, proto: string) => request<{ enabled: boolean; firewall?: FirewallStatus }>('/api/firewall/locks', { method: 'POST', body: { port, proto } }),
  relockPort: (lock: string) => request<{ enabled: boolean; firewall?: FirewallStatus }>(`/api/firewall/locks/${encodeURIComponent(lock)}`, { method: 'PUT' }),
  unlockPort: (lock: string) => request<{ enabled: boolean; firewall?: FirewallStatus }>(`/api/firewall/locks/${encodeURIComponent(lock)}`, { method: 'DELETE' }),
  lockHostPort: (id: string, port: number, proto: string) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/locks`, { method: 'POST', body: { port, proto } }, 40000),
  relockHostPort: (id: string, lock: string) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/locks/${encodeURIComponent(lock)}`, { method: 'PUT' }, 40000),
  unlockHostPort: (id: string, lock: string) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/locks/${encodeURIComponent(lock)}`, { method: 'DELETE' }, 40000),
  hostFirewall: (id: string) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall`, undefined, 40000),
  addHostRule: (id: string, rule: Partial<FirewallRule>) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/rules`, { method: 'POST', body: rule }, 40000),
  removeHostRule: (id: string, rule: string) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/rules/${encodeURIComponent(rule)}`, { method: 'DELETE' }, 40000),
  updateHostRule: (id: string, rule: string, r: Partial<FirewallRule>) =>
    request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/rules/${encodeURIComponent(rule)}`, { method: 'PUT', body: r }, 40000),
  orderHostRules: (id: string, ids: string[]) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/order`, { method: 'PUT', body: { ids } }, 40000),
  setHostDefault: (id: string, def: '' | 'drop') => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/default`, { method: 'PUT', body: { default: def } }, 40000),
  keepHostDefault: (id: string, keep: boolean) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/firewall/default/keep`, { method: 'POST', body: { keep } }, 40000),
  setHostDefense: (id: string, on: boolean) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/defense`, { method: 'PUT', body: { on } }, 40000),
  unblockHost: (id: string, address: string) => request<AgentFirewall>(`/api/hosts/${encodeURIComponent(id)}/blocked/${encodeURIComponent(address)}`, { method: 'DELETE' }, 40000),
  sshd: () => request<SSHAccess>('/api/sshd', undefined, SSHD_WAIT),
  addSSHDKey: (user: string, key: string) => request<SSHAccess>('/api/sshd/keys', { method: 'POST', body: { user, key } }, SSHD_WAIT),
  setKeysOnly: (on: boolean, user?: string) => request<SSHAccess>('/api/sshd/keys-only', { method: 'PUT', body: { on, user } }, SSHD_WAIT),
  keepKeysOnly: (keep: boolean) => request<SSHAccess>('/api/sshd/keys-only/keep', { method: 'POST', body: { keep } }, SSHD_WAIT),
  tailscale: () => request<TailscaleState>('/api/tailscale', undefined, TAILSCALE_WAIT),
  tailscaleLogin: (authKey?: string) => request<TailscaleState>('/api/tailscale/login', { method: 'POST', body: { auth_key: authKey ?? '' } }, TAILSCALE_WAIT),
  tailscaleAction: (action: 'up' | 'down' | 'logout') => request<TailscaleState>(`/api/tailscale/${action}`, { method: 'POST', body: {} }, TAILSCALE_WAIT),
  setTailscale: (s: Partial<TailscaleSettings>) => request<TailscaleState>('/api/tailscale/settings', { method: 'PUT', body: s }, TAILSCALE_WAIT),
  keepTailscale: (keep: boolean) => request<TailscaleState>('/api/tailscale/keep', { method: 'POST', body: { keep } }, TAILSCALE_WAIT),
  hostTailscale: (id: string) => request<TailscaleState>(`/api/hosts/${encodeURIComponent(id)}/tailscale`, undefined, TAILSCALE_WAIT),
  hostTailscaleLogin: (id: string, authKey?: string) =>
    request<TailscaleState>(`/api/hosts/${encodeURIComponent(id)}/tailscale/login`, { method: 'POST', body: { auth_key: authKey ?? '' } }, TAILSCALE_WAIT),
  hostTailscaleAction: (id: string, action: 'up' | 'down' | 'logout') =>
    request<TailscaleState>(`/api/hosts/${encodeURIComponent(id)}/tailscale/${action}`, { method: 'POST', body: {} }, TAILSCALE_WAIT),
  setHostTailscale: (id: string, s: Partial<TailscaleSettings>) => request<TailscaleState>(`/api/hosts/${encodeURIComponent(id)}/tailscale/settings`, { method: 'PUT', body: s }, TAILSCALE_WAIT),
  keepHostTailscale: (id: string, keep: boolean) => request<TailscaleState>(`/api/hosts/${encodeURIComponent(id)}/tailscale/keep`, { method: 'POST', body: { keep } }, TAILSCALE_WAIT),
  hostSSHD: (id: string) => request<SSHAccess>(`/api/hosts/${encodeURIComponent(id)}/sshd`, undefined, SSHD_WAIT),
  addHostSSHDKey: (id: string, user: string, key: string) => request<SSHAccess>(`/api/hosts/${encodeURIComponent(id)}/sshd/keys`, { method: 'POST', body: { user, key } }, SSHD_WAIT),
  setHostKeysOnly: (id: string, on: boolean, user?: string) => request<SSHAccess>(`/api/hosts/${encodeURIComponent(id)}/sshd/keys-only`, { method: 'PUT', body: { on, user } }, SSHD_WAIT),
  keepHostKeysOnly: (id: string, keep: boolean) => request<SSHAccess>(`/api/hosts/${encodeURIComponent(id)}/sshd/keys-only/keep`, { method: 'POST', body: { keep } }, SSHD_WAIT),
  network: (since?: number) => request<NetworkResponse>(since === undefined ? '/api/network' : `/api/network?since=${since}`, {}, 5000),
  logs: (q: { after?: number; level?: string; component?: string; q?: string; limit?: number }) => {
    const p = new URLSearchParams();
    for (const [k, v] of Object.entries(q)) if (v) p.set(k, String(v));
    return request<LogsResponse>(`/api/logs?${p}`);
  },
  notifications: (q: NotificationQuery = {}) => {
    const p = new URLSearchParams();
    if (q.q) p.set('q', q.q);
    if (q.severity?.length) p.set('severity', q.severity.join(','));
    if (q.area) p.set('area', q.area);
    if (q.unread) p.set('unread', '1');
    if (q.before) p.set('before', String(q.before));
    const qs = p.toString();
    return request<NotificationsResponse>(`/api/notifications${qs ? `?${qs}` : ''}`);
  },
  notificationSummary: () => request<NotificationSummary>('/api/notifications/summary'),
  markRead: (ids?: number[], unread = false) => request<{ counts: NotificationCounts }>('/api/notifications/read', { method: 'POST', body: ids ? { ids, unread } : { all: true, unread } }),
  notificationRules: () => request<NotificationRules>('/api/notifications/rules'),
  saveNotificationRules: (rules: AlertRules, quiet: QuietHours) => request<NotificationRules>('/api/notifications/rules', { method: 'PUT', body: { rules, quiet } }),
  mute: (subject: string, label: string, minutes: number) => request<{ mutes: Mute[] }>('/api/notifications/mute', { method: 'POST', body: { subject, label, minutes } }),
  hosts: () => request<HostsResponse>('/api/hosts'),
  host: (id: string) => request<{ host: RemoteHost }>(`/api/hosts/${encodeURIComponent(id)}`),
  hostToken: () => request<{ token: string; port: number }>('/api/hosts/token', { method: 'POST', body: {} }),
  addHost: (body: HostBody) => request<{ host: RemoteHost; test?: LoginTest }>('/api/hosts', { method: 'POST', body }, 60000),
  updateHost: (id: string, body: HostBody) => request<{ host: RemoteHost }>(`/api/hosts/${encodeURIComponent(id)}`, { method: 'PUT', body }),
  analytics: (range: AnalyticsRangeName) => request<AnalyticsResponse>(`/api/analytics?range=${range}`),
  hostAnalytics: (id: string, range: AnalyticsRangeName) => request<{ host: HostAnalytics; step: number }>(`/api/analytics/${encodeURIComponent(id)}?range=${range}`),
  deleteHost: (id: string) => request<void>(`/api/hosts/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  sshKeys: () => request<{ keys: SSHKey[] }>('/api/ssh/keys'),
  newSSHKey: (name: string) => request<{ key: SSHKey }>('/api/ssh/keys', { method: 'POST', body: { name } }),
  importSSHKey: (name: string, privateKey: string) => request<{ key: SSHKey }>('/api/ssh/keys', { method: 'POST', body: { name, private: privateKey } }),
  setHostSSH: (id: string, ssh: HostSSH | null) =>
    request<{ host: RemoteHost; test?: LoginTest }>(`/api/hosts/${encodeURIComponent(id)}/ssh`, ssh ? { method: 'PUT', body: ssh } : { method: 'DELETE' }, 60000),
  authorizeSSHKey: (body: { id?: string; login: HostSSH; password: string }) => request<{ ok: boolean; output?: string }>('/api/ssh/authorize', { method: 'POST', body }, 100000),
  trustSSHHostKey: (body: { id?: string; login: HostSSH; host_key: string }) => request<{ ok: boolean }>('/api/ssh/trust', { method: 'POST', body }, 75000),
  runHostSSH: (id: string, action: SSHAction) => request<{ output: string }>(`/api/hosts/${encodeURIComponent(id)}/ssh/${action}`, { method: 'POST', body: {} }, 340000),
  apps: () => request<AppsResponse>('/api/apps'),
  appJob: (after = 0) => request<{ job: AppJob | null }>(`/api/apps/job?after=${after}`),
  installApp: (id: string, port: number, check: boolean) => request<{ job: AppJob }>(`/api/apps/${encodeURIComponent(id)}/install`, { method: 'POST', body: { port, check } }),
  removeApp: (id: string, purge: boolean) => request<{ job: AppJob }>(`/api/apps/${encodeURIComponent(id)}/remove`, { method: 'POST', body: { purge } }),
  updates: () => request<UpdatesResponse>('/api/updates'),
  saveUpdate: (spec: UpdateSpec, isNew: boolean) =>
    isNew ? request<{ target: UpdateTarget }>('/api/updates', { method: 'POST', body: spec }) : request<{ target: UpdateTarget }>(updatePath(spec.id), { method: 'PUT', body: spec }),
  deleteUpdate: (id: string) => request<void>(updatePath(id), { method: 'DELETE' }),
  checkUpdates: (id?: string) => request<{ queued: boolean }>(id ? `${updatePath(id)}/check` : '/api/updates/check', { method: 'POST', body: {} }),
  applyUpdate: (id: string) => request<{ queued: boolean }>(`${updatePath(id)}/update`, { method: 'POST', body: {} }),
  detectUpdates: () => request<{ added: UpdateTarget[] | null }>('/api/updates/detect', { method: 'POST', body: {} }, DETECT_WAIT),
  hostUpdatesSummary: () => request<{ hosts: HostUpdatesSummary[] }>('/api/hosts/updates'),
  hostUpdates: (host: string) => request<UpdatesResponse>(hostUpdatePath(host), undefined, 40000),
  saveHostUpdate: (host: string, spec: UpdateSpec, isNew: boolean) =>
    request<{ target: UpdateTarget }>(isNew ? hostUpdatePath(host) : hostUpdatePath(host, spec.id), { method: isNew ? 'POST' : 'PUT', body: spec }, 40000),
  deleteHostUpdate: (host: string, id: string) => request<void>(hostUpdatePath(host, id), { method: 'DELETE' }, 40000),
  checkHostUpdates: (host: string, id?: string) => request<{ queued: boolean }>(`${hostUpdatePath(host, id)}/check`, { method: 'POST', body: {} }, 40000),
  applyHostUpdate: (host: string, id: string) => request<{ queued: boolean }>(`${hostUpdatePath(host, id)}/update`, { method: 'POST', body: {} }, 40000),
  detectHostUpdates: (host: string) => request<{ added: UpdateTarget[] | null }>(`${hostUpdatePath(host)}/detect`, { method: 'POST', body: {} }, DETECT_WAIT),
  saveHostUpdateSettings: (host: string, s: UpdateSettings) => request<UpdatesResponse>(`${hostUpdatePath(host)}/settings`, { method: 'PUT', body: s }, 40000),
  cleanup: () => request<CleanupView>('/api/cleanup'),
  cleanupScan: () => request<CleanupView>('/api/cleanup/scan', { method: 'POST', body: {} }, 310000),
  cleanupKeep: (key: string, keep: boolean) => request<CleanupView>(`/api/cleanup/${encodeURIComponent(key)}/keep`, keep ? { method: 'PUT', body: {} } : { method: 'DELETE' }),
  plexStats: (days = 7) => request<{ enabled: boolean; stats?: PlexStats }>(`/api/plex/stats?days=${days}`),
  plex: (view: PlexView = 'full') => request<PlexResponse>(view === 'summary' ? '/api/plex?view=summary' : '/api/plex'),
  stopPlexStream: (id: string, message: string) => request<PlexResponse>(`/api/plex/streams/${encodeURIComponent(id)}/stop`, { method: 'POST', body: { message } }),
};
