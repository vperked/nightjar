export interface Memory {
  total: number;
  used: number;
  free: number;
  available: number;
  percent: number;
}

export interface Partition {
  device: string;
  mountpoint: string;
  fstype: string;
  total: number;
  used: number;
  free: number;
  percent: number;
  is_nvme: boolean;
}

export interface Process {
  pid: number;
  name: string;
  username?: string;
  cpu_percent: number;
  memory_percent: number;
}

export interface HostInfo {
  hostname: string;
  platform: string;
  platform_release: string;
  platform_version: string;
  architecture: string;
  uptime_seconds: number;
  uptime_formatted: string;
  users: number;
}

export interface Stats {
  timestamp: number;
  system: HostInfo;
  cpu: { percent: number; per_core: number[] | null; cores: number; freq: { current: number; min: number; max: number }; load: number[] | null };
  memory: Memory;
  swap: Memory;
  disk: { total: { total: number; used: number; free: number; percent: number; partitions: number }; partitions: Partition[] };
  gpu: { name: string; utilization: number; memory_percent: number; memory_used_mb: number; memory_total_mb: number; temperature: number; power_draw: number; power_limit: number } | null;
  temperature: number | null;
  fans: { label: string; speed_rpm: number }[];
  network: { bandwidth: { bytes_sent_per_sec: number; bytes_recv_per_sec: number } | null; interfaces: { name: string; addresses: string[] | null; is_up: boolean; speed: number }[] | null };
  processes: { total: number; by_status: Record<string, number>; top_cpu: Process[] | null; top_memory: Process[] | null };
  history: Sample[];
}

export interface Sample {
  ts: number;
  cpu: number;
  memory: number;
  disk: number;
  rx_bps: number | null;
  tx_bps: number | null;
}

export type ServiceStatus = 'up' | 'down' | 'unknown' | 'paused' | 'maintenance';

export interface Beat {
  ts: number;
  up: boolean;
  latency_ms?: number | null;
}

export interface Service {
  name: string;
  type: string;
  target: string;
  status: ServiceStatus;
  latency_ms: number | null;
  detail: string;
  last_check: number | null;
  last_change: number | null;
  uptime_24h: number | null;
  uptime_7d: number | null;
  uptime_30d: number | null;
  recent: Beat[];
  cause?: Finding;
  schedule?: string;
  pings?: Pings;
  repair?: Repair;
  server?: string;
}

export interface Pings {
  seen: number;
  start: number;
  ok: number;
  fail: number;
  exit: number;
  output?: string;
}

export interface ServicesResponse {
  services: Service[];
}

export type CheckType = 'http' | 'tcp' | 'ping' | 'tls' | 'dns' | 'postgres' | 'mysql' | 'redis' | 'plugin' | 'heartbeat' | 'docker';

export type DNSRecordType = 'A' | 'AAAA' | 'CNAME' | 'MX' | 'TXT' | 'NS';

export interface CheckSpec {
  name: string;
  type: CheckType;
  target: string;
  interval: number;
  timeout: number;
  retries: number;
  expected_status: number[] | null;
  keyword: string;
  verify_tls: boolean;
  tls_warn_days: number;
  paused: boolean;
  retry_interval: number;
  ping_count: number;
  ping_interval: number;
  schedule?: string;
  grace?: number;
  max_runtime?: number;
  record_type?: DNSRecordType;
  dns_server?: string;
  password?: string;
  password_set?: boolean;
  clear_password?: boolean;
  repair?: Repair;
  server?: string;
}

export interface Repair {
  action: 'restart' | 'container' | 'script';
  unit?: string;
  container?: string;
  script?: string;
  max: number;
  wait: number;
}

export interface RepairAttempt {
  id: number;
  ts: number;
  check: string;
  action: Repair['action'];
  target: string;
  ok: boolean;
  detail: string;
  output: string;
  fixed: boolean;
}

export interface RepairsResponse {
  repairs: RepairAttempt[];
  dir: string;
  scripts: { name: string; problem?: string }[];
}

export type IncidentRole = 'before' | 'problem' | 'recovery' | 'action' | 'note';

export interface IncidentEvent {
  id: number;
  ts: number;
  area: string;
  severity: Notification['severity'];
  title: string;
  body?: string;
  subject?: string;
  role: IncidentRole;
}

export interface IncidentCause {
  kind: 'memory' | 'disk' | 'hardware' | 'restart' | 'crash' | 'network' | 'change' | 'overload' | 'check' | 'first';
  text: string;
  confidence: 'likely' | 'possibly';
  event?: number;
  learned?: boolean;
}

export interface IncidentFeedback {
  verdict: 'right' | 'wrong';
  kind: string;
  actual?: IncidentCause['kind'] | '';
  note?: string;
  subjects: string[];
  at: number;
}

export interface IncidentNotice {
  id: number;
  title: string;
  text: string;
  started: number;
  ended: number | null;
  published: boolean;
  updated?: number;
}

export interface MaintenanceWindow {
  id: string;
  title: string;
  checks: string[];
  start?: number;
  end?: number;
  days?: number[];
  from?: string;
  to?: string;
  public: boolean;
  note?: string;
}

export interface MaintenanceResponse {
  windows: MaintenanceWindow[];
  upcoming: { window: MaintenanceWindow; start: number; end: number; on: boolean }[];
}

export interface Container {
  name: string;
  image: string;
  state: string;
  status: string;
  health?: string;
}

export interface ContainersResponse {
  available: boolean;
  error?: string;
  containers: Container[];
}

export interface PlexStats {
  days: number;
  from: number;
  to: number;
  plays: number;
  hours: number;
  users: PlexCount[];
  titles: PlexCount[];
  players: PlexCount[];
  peak: number;
  peak_at: number;
  transcoded: number | null;
  remote: number | null;
  reasons?: PlexCount[];
  weekdays: number[];
  watched: number;
  viewers: PlexCount[];
  finished: PlexCount[];
  history?: string;
  added: { library: string; items: number; label: string }[];
}

export interface PlexCount {
  name: string;
  n: number;
  hours?: number;
}

export interface CleanupItem {
  key: string;
  kind: 'movie' | 'show';
  title: string;
  year?: number;
  library: string;
  added: number;
  size: number;
  status: 'preview' | 'leaving' | 'waiting' | 'removed' | 'failed';
  listed: number;
  leaving_at: number;
  reason?: string;
  manager: 'radarr' | 'sonarr' | 'plex';
  torrents: { hash: string; name: string; ratio: number; size: number }[];
  removed_at?: number;
}

export interface CleanupView {
  enabled: boolean;
  items: CleanupItem[];
  kept: { key: string; title: string; at: number }[];
  scanned: number;
  error?: string;
  freed: number;
  found?: string[];
  days: number;
  notice_days: number;
  ratio: number;
  ratio_days: number;
  managers: string[];
}

export interface WeeklyReport {
  from: number;
  to: number;
  checks: { name: string; uptime: number | null }[];
  overall: number | null;
  incidents: number;
  open: number;
  down: number;
  causes: { name: string; n: number }[];
  top: { id: number; title: string; cause: string; started: number; length: number; open: boolean }[];
  repairs: number;
  fixed: number;
  alerts: number;
  noisiest: { name: string; n: number }[];
  forecasts: string[];
  plex?: PlexStats;
}

export interface ReportResponse {
  report: WeeklyReport;
  enabled: boolean;
  at: string;
  next?: number;
}

export interface Incident {
  id: number;
  started: number;
  ended: number | null;
  severity: Notification['severity'];
  title: string;
  cause: IncidentCause | null;
  also: IncidentCause[];
  affected: { subject: string; label: string; kind: 'check' | 'service' | 'drive' | 'other'; down: number; up?: number }[];
  events: IncidentEvent[];
  series: { t: number; cpu: number | null; mem: number | null; disk: number | null }[];
  peaks: { cpu: number | null; mem: number | null; disk: number | null };
  feedback: IncidentFeedback | null;
  notice: IncidentNotice | null;
  draft: IncidentNotice | null;
}

export interface IncidentsResponse {
  incidents: Incident[];
  days: number;
}

export interface CheckResult {
  up: boolean;
  latency_ms: number | null;
  detail: string;
}

export interface ChecksResponse {
  checks: CheckSpec[];
  types: CheckType[];
}

export type SettingKind = 'bool' | 'int' | 'number' | 'text' | 'secret' | 'list';

export interface SettingField {
  key: string;
  group: string;
  label: string;
  help?: string;
  unit?: string;
  kind: SettingKind;
  default: string;
  min?: number;
  max?: number;
  options?: string[];
  startup?: boolean;
  live?: boolean;
  advanced?: boolean;
  value: string;
  set: boolean;
  source: 'dashboard' | 'environment' | 'default';
}

export interface AlertTestResult {
  channel: string;
  ok: boolean;
  error?: string;
}

export interface SettingsResponse {
  groups: { name: string; fields: SettingField[] }[];
}

export interface HistoryPoint {
  ts: number;
  up: boolean;
  latency_ms: number | null;
  detail?: string;
  fails?: number;
}

export interface HistoryResponse {
  name: string;
  hours: number;
  points: HistoryPoint[];
}

export interface PublicService {
  name: string;
  status: ServiceStatus;
  uptime_24h: number | null;
  uptime_30d: number | null;
  uptime_90d?: number | null;
  recent: Beat[];
  days?: PublicDay[];
}

export interface PublicDay {
  t: number;
  uptime: number | null;
  down_s: number;
}

export interface PublicStatus {
  title: string;
  overall: 'operational' | 'degraded' | 'outage';
  updated: number;
  description?: string;
  footer?: string;
  show_uptime?: boolean;
  show_history?: boolean;
  announcement?: { text: string; tone: 'info' | 'warning' | 'crit' };
  groups?: { name: string; services: PublicService[] }[];
  services: PublicService[];
  css?: string;
  header_html?: string;
  footer_html?: string;
  maintenance?: { title: string; note?: string; start: number; end: number; on: boolean; covers: string[]; all: boolean }[];
  incidents?: IncidentNotice[];
}

export interface StatusDesign {
  title: string;
  description: string;
  announcement: string;
  tone: 'info' | 'warning' | 'crit';
  show_uptime: boolean;
  show_history: boolean;
  footer: string;
  groups: { name: string; items: { check: string; label?: string }[] }[];
  css?: string;
  header_html?: string;
  footer_html?: string;
}

export interface StatusDesignResponse {
  enabled: boolean;
  designed: boolean;
  design: StatusDesign;
  checks: string[];
  days?: Record<string, PublicDay[]>;
}

export interface AppConfig {
  auth_required: boolean;
  authorized: boolean;
  account?: { configured: boolean; username?: string; role?: 'admin' | 'viewer'; service?: string; two_factor?: boolean; recovery_left?: number };
  status_page_enabled: boolean;
  status_page_title: string;
  status_page_domain?: string;
  status_page_path?: string;
  plex_enabled?: boolean;
  qbittorrent_enabled?: boolean;
  needs_setup?: boolean;
  hidden?: string[];
  appearance?: Appearance;
  version?: string;
  time_zone?: { name: string; offset: number };
}

export interface Appearance {
  style: 'matrix' | 'cards';
  charts: '' | 'dots' | 'lines';
  density: 'comfortable' | 'compact';
  css: string;
}

export type PlexDecision = 'direct play' | 'direct stream' | 'transcode';

export interface PlexStream {
  id: string;
  user: string;
  kind: string;
  title: string;
  subtitle: string;
  player: string;
  product: string;
  platform: string;
  state: string;
  local: boolean;
  decision: PlexDecision;
  video_decision?: string;
  audio_decision?: string;
  hw_transcode: boolean;
  throttled: boolean;
  reason?: string;
  fix?: string;
  speed?: number;
  quality: string;
  bitrate_kbps: number;
  bandwidth_kbps: number;
  duration_ms: number;
  offset_ms: number;
  progress: number;
  started_at: number;
  address?: string;
  source?: PlexFormat;
  output?: PlexFormat;
  audio_track?: string;
  subtitle_track?: string;
  subtitle_decision?: string;
  hw_decode?: string;
  hw_encode?: string;
  peak_kbps?: number;
}

export interface PlexFormat {
  video?: string;
  audio?: string;
  container?: string;
  resolution?: string;
}

export interface PlexLibrary {
  key: string;
  title: string;
  type: string;
  count: number;
  child_count?: number;
  child_label?: string;
  refreshing: boolean;
}

export interface PlexSample {
  ts: number;
  direct: number;
  transcode: number;
  bandwidth_kbps: number;
}

export interface PlexPlay {
  user: string;
  kind?: string;
  title: string;
  subtitle: string;
  player: string;
  decision: PlexDecision;
  started: number;
  ended: number;
  progress: number;
  local?: boolean;
  duration_ms?: number;
  reason?: string;
  last?: PlexStream;
}

export interface PlexState {
  url: string;
  status: 'up' | 'down' | 'pending';
  detail: string;
  since: number;
  checked_at: number;
  latency_ms: number | null;
  server: { name: string; version: string; platform: string; platform_version: string; update_available?: string } | null;
  streams: PlexStream[];
  direct: number;
  transcode: number;
  bandwidth_kbps: number;
  wan_kbps: number;
  libraries: PlexLibrary[];
  libraries_at: number;
  samples: PlexSample[];
  recent: PlexPlay[];
}

export type PlexView = 'full' | 'summary';

export interface PlexResponse {
  enabled: boolean;
  plex?: PlexState;
}

export type UpdateKind = 'system' | 'snap' | 'apt' | 'arr' | 'git' | 'release';

export interface UpdateSpec {
  id: string;
  name: string;
  kind: UpdateKind;
  auto: boolean;
  paused: boolean;
  unit?: string;
  restart?: boolean;
  package?: string;
  url?: string;
  api_key?: string;
  config_file?: string;
  dir?: string;
  repo?: string;
  tag_prefix?: string;
  version_command?: string;
  update_command?: string;
  self?: boolean;
}

export interface UpdateRun {
  at: number;
  from?: string;
  to?: string;
  ok: boolean;
  auto: boolean;
  detail?: string;
  log?: string[];
}

export interface UpdateTarget extends UpdateSpec {
  installed?: string;
  latest?: string;
  available: boolean;
  pending?: string[] | null;
  checked?: number;
  error?: string;
  runs?: UpdateRun[] | null;
  api_key_set?: boolean;
  can_update: boolean;
  busy?: 'checking' | 'updating' | 'queued';
  live?: { started: number; lines: string[]; now?: number };
}

export interface UpdatesResponse {
  enabled: boolean;
  interval: number;
  window: { start: number; end: number; label: string };
  commands_editable: boolean;
  kinds: UpdateKind[];
  checking: boolean;
  last_check: number;
  targets: UpdateTarget[];
  notify?: boolean;
  time_zone?: { name: string; offset: number };
}

export interface UpdateSettings {
  enabled: boolean;
  interval: number;
  window: { start: number; end: number };
  notify: boolean;
}

export interface HostUpdatesSummary {
  id: string;
  name: string;
  available: number;
  applying: string;
  checked: number;
  error: string;
}

export interface QBTorrent {
  hash: string;
  name: string;
  size: number;
  progress: number;
  state: string;
  dlspeed: number;
  upspeed: number;
  ratio: number;
  eta: number;
  num_seeds: number;
  num_leechs: number;
  added_on: number;
  completion_on: number;
  category: string;
  save_path: string;
  downloaded: number;
  uploaded: number;
  stalled_for?: number;
  recoveries?: number;
}

export interface QBTransfer {
  dl_info_speed: number;
  up_info_speed: number;
  dl_info_data: number;
  up_info_data: number;
  dl_rate_limit: number;
  up_rate_limit: number;
  connection_status: string;
  dht_nodes: number;
}

export interface QBState {
  connected: boolean;
  error?: string;
  version?: string;
  url: string;
  updated: number;
  transfer: QBTransfer | null;
  torrents: QBTorrent[];
  history: { ts: number; dl: number; up: number }[];
}

export type QBAction = 'start' | 'stop' | 'reannounce' | 'recheck' | 'delete';

export interface QBResponse {
  enabled: boolean;
  qbittorrent?: QBState;
}

export interface SaveResult {
  restarting: boolean;
  applied?: boolean;
  restart_for?: string[];
}

export type TestTarget = 'plex' | 'qbittorrent' | 'alerts';

export interface ConnectionTest {
  ok: boolean;
  detail?: string;
  results?: AlertTestResult[];
}

export interface CheckSuggestion {
  name: string;
  type: CheckType;
  target: string;
}

export interface SetupStatus {
  alerts: { configured: boolean; channels: string[] | null; webhook_set: boolean };
  plex: { enabled: boolean; url: string; token_set: boolean; detected: { running: boolean; url: string; version?: string; token_found: boolean } };
  qbittorrent: {
    enabled: boolean;
    host: string;
    port: number;
    username: string;
    password_set: boolean;
    detected: { found: boolean; host: string; port: number; username?: string; local_bypass: boolean; answering: boolean };
  };
  checks: { count: number; suggestions: CheckSuggestion[] };
  updates: { enabled: boolean; targets: number; window: string };
}

export interface Finding {
  id: string;
  title: string;
  explain: string;
  fix?: string;
  severity: 'critical' | 'warning';
  line?: string;
  count: number;
  known: boolean;
}

export interface Unit {
  name: string;
  description: string;
  active: string;
  sub: string;
  enabled?: string;
  result?: string;
  exit_status?: number;
  restarts: number;
  since?: number;
  flapping?: number;
  ignored?: boolean;
  cause?: Finding;
}

export interface UnitsResponse {
  enabled: boolean;
  self?: string;
  units: Unit[];
}

export type UnitAction = 'start' | 'stop' | 'restart';

export interface Drive {
  device: string;
  type: string;
  model?: string;
  serial?: string;
  capacity?: number;
  rotational: boolean;
  passed?: boolean;
  temperature?: number;
  power_on_hours?: number;
  reallocated?: number;
  pending?: number;
  uncorrectable?: number;
  crc_errors?: number;
  critical_warning?: number;
  percent_used?: number;
  bytes_written?: number;
  available_spare?: number;
  media_errors?: number;
  asleep: boolean;
  checked?: number;
  error?: string;
  health: 'good' | 'warning' | 'failing' | 'unknown';
  problems?: string[] | null;
  notes?: string[] | null;
}

export interface DrivesResponse {
  enabled: boolean;
  error?: string;
  drives: Drive[];
  limits?: { hdd: number; ssd: number };
}

export interface NetInterface {
  name: string;
  up: boolean;
  default: boolean;
  virtual: boolean;
  speed_mbps?: number;
  rx_bps: number;
  tx_bps: number;
  rx_pps: number;
  tx_pps: number;
  rx_peak: number;
  tx_peak: number;
  rx_avg: number;
  tx_avg: number;
  rx_total: number;
  tx_total: number;
  errors: number;
  drops: number;
  new_errors?: number;
  new_drops?: number;
}

export interface NetSample {
  ts: number;
  rx: number;
  tx: number;
}

export interface NetTalker {
  name: string;
  unit?: string;
  pids?: number[] | null;
  connections: number;
  rx_bps: number;
  tx_bps: number;
  source?: string;
}

export interface NetHost {
  peer: string;
  process?: string;
  connections: number;
  rx_bps: number;
  tx_bps: number;
}

export interface NetworkView {
  interfaces: NetInterface[];
  samples: Record<string, NetSample[]>;
  processes: NetTalker[];
  hosts: NetHost[];
  connections: number;
  since: number;
}

export interface NetworkResponse {
  enabled: boolean;
  network?: NetworkView;
  history?: Sample[];
}

export type Severity = 'critical' | 'warning' | 'ok' | 'info';
export type NotificationStatus = 'sent' | 'failed' | 'held' | 'digest' | 'muted' | 'kept' | 'throttled' | 'maintenance';
export type AlertLevel = 'all' | 'warning' | 'critical' | 'off';

export interface Notification {
  id: number;
  ts: number;
  area: string;
  severity: Severity;
  title: string;
  body: string;
  fields: { name: string; value: string }[];
  subject?: string;
  status: NotificationStatus;
  channels: string[];
  error?: string;
  read: boolean;
}

export interface NotificationCounts {
  unread: number;
  alerts: number;
  worst?: Severity;
  latest: number;
}

export interface NotificationsResponse {
  items: Notification[];
  total: number;
  counts: NotificationCounts;
  kept: boolean;
}

export interface Mute {
  subject: string;
  label: string;
  until: number;
}

export interface NotificationSummary {
  counts: NotificationCounts;
  mutes: Mute[];
  quiet: boolean;
  held: number;
}

export interface QuietHours {
  enabled: boolean;
  start: string;
  end: string;
  critical: boolean;
}

export type AlertRules = Record<string, Record<string, AlertLevel>>;

export interface NotificationRules {
  areas: { id: string; label: string }[];
  channels: string[];
  rules: AlertRules;
  defaults: AlertRules;
  quiet: QuietHours;
  quiet_active: boolean;
  held: number;
  mutes: Mute[];
}

export interface NotificationQuery {
  q?: string;
  severity?: Severity[];
  area?: string;
  unread?: boolean;
  before?: number;
}

export type LogLevel = 'debug' | 'info' | 'warn' | 'error';

export interface LogEntry {
  seq: number;
  time: number;
  level: LogLevel;
  component?: string;
  message: string;
  attrs?: { key: string; value: string }[];
}

export interface LogsResponse {
  entries: LogEntry[];
  latest: number;
  components: string[];
  level: string;
  file: string;
  kept: number;
  findings?: Finding[];
}

export interface StoreApp {
  id: string;
  name: string;
  category: string;
  summary: string;
  homepage: string;
  port: number;
  sign_in?: string;
  color: string;
  installed: boolean;
  by?: 'store' | 'swizzin' | 'system';
  running: boolean;
  version?: string;
  unit?: string;
  available: boolean;
}

export interface AppJob {
  id: number;
  app: string;
  action: 'install' | 'remove';
  step: string;
  started: number;
  finished?: number;
  ok: boolean;
  error?: string;
  lines: string[];
}

export interface AppsResponse {
  apps: StoreApp[];
  job: AppJob | null;
  user: string;
}

export interface RemoteReadings {
  version: number;
  agent: string;
  attacks?: AttackView;
  time: number;
  system: HostInfo & { boot_time: number };
  cpu: { percent: number; cores: number[] | null; count: number; load: number[] | null; freq_mhz: number };
  memory: Memory;
  swap: Memory;
  temperature: number | null;
  fans: { name: string; label: string; speed_rpm: number }[];
  gpu: Stats['gpu'];
  disks: Partition[];
  network: { bytes_sent_per_sec: number; bytes_recv_per_sec: number };
  disk_io: { read_per_sec: number; write_per_sec: number };
  drives: Drive[];
  drives_error?: string;
  started?: number;
  restarted?: { at: number; reason: string };
  vnc?: boolean;
  vnc_ports?: number[];
}

export interface HostRecovery {
  state: 'recovering' | 'restarted' | 'reinstalled' | 'unreachable' | 'failed';
  detail?: string;
  at?: number;
  attempts: number;
  next?: number;
  log?: string[];
}

export interface HostPoint {
  t: number;
  cpu: number | null;
  mem: number | null;
  temp: number | null;
}

export type HostBody = { kind: 'agent'; name: string; address: string; token: string } | { kind: 'ssh'; name: string; ssh?: HostSSH };

export interface RemoteHost {
  id: string;
  name: string;
  address: string;
  added: number;
  kind: 'agent' | 'ssh';
  ssh?: HostSSH;
  ssh_command?: string;
  ssh_check?: SSHCheck;
  update?: AgentUpdate;
  status: 'waiting' | 'online' | 'offline';
  last_seen?: number;
  error?: string;
  readings: RemoteReadings | null;
  history: HostPoint[];
  problems: string[];
  recovery?: HostRecovery;
}

export interface HostSSH {
  host?: string;
  port: number;
  user: string;
  key: string;
}

export interface SSHCheck {
  ok: boolean;
  at: number;
  as?: string;
  error?: string;
  host_key?: string;
}

export interface AgentUpdate {
  state: 'current' | 'updating' | 'updated' | 'failed' | 'manual';
  detail?: string;
  at?: number;
}

export interface SSHKey {
  path: string;
  name: string;
  type: string;
  fingerprint: string;
  comment?: string;
  public: string;
  own: boolean;
}

export type SSHAction = 'test' | 'restart-agent' | 'reinstall-agent' | 'reboot';

export interface LoginTest {
  ok: boolean;
  output?: string;
  error?: string;
}

export interface AgentBuild {
  arch: 'amd64' | 'arm64';
  file: string;
  size: number;
}

export interface HostsResponse {
  hosts: RemoteHost[];
  port: number;
  agents: AgentBuild[];
}

export interface AnalyticsPoint {
  t: number;
  up: number;
  cpu: number | null;
  cpu_max: number | null;
  mem: number | null;
  mem_max: number | null;
  temp: number | null;
  temp_max: number | null;
  disk: number | null;
  rx: number | null;
  tx: number | null;
  latency: number | null;
  latency_max: number | null;
  minutes: number;
}

export interface AnalyticsSummary {
  coverage: number;
  uptime: number | null;
  downtime_s: number;
  incidents: number;
  cpu_avg: number | null;
  cpu_peak: number | null;
  mem_avg: number | null;
  mem_peak: number | null;
  temp_avg: number | null;
  temp_peak: number | null;
  disk_now: number | null;
  disk_change: number | null;
  disk_full_days: number | null;
  rx_bytes: number;
  tx_bytes: number;
  latency_avg: number | null;
  latency_peak: number | null;
}

export interface Outage {
  start: number;
  end: number;
  ongoing?: boolean;
}

export interface HostAnalytics {
  id: string;
  name: string;
  kind: 'local' | 'agent';
  status: string;
  points: AnalyticsPoint[];
  summary: AnalyticsSummary;
  incidents: Outage[];
}

export type AnalyticsRangeName = '1h' | '24h' | '7d' | '30d' | '90d' | '1y';

export interface AnalyticsResponse {
  range: { name: AnalyticsRangeName; label: string };
  ranges: { name: AnalyticsRangeName; label: string }[];
  step: number;
  hosts: HostAnalytics[];
  kept: boolean;
}

export type PluginProvides = 'check' | 'card' | 'notify';

export interface PluginSetting {
  key: string;
  label: string;
  type?: 'text' | 'secret' | 'number' | 'bool' | 'select' | '';
  default?: string;
  help?: string;
  placeholder?: string;
  options?: string[];
  required?: boolean;
}

export interface PluginRun {
  mode: string;
  at: number;
  ok: boolean;
  output?: string;
  ms: number;
}

export interface Plugin {
  id: string;
  name: string;
  version: string;
  description: string;
  author?: string;
  homepage?: string;
  provides: PluginProvides[];
  run: string;
  interval?: number;
  timeout?: number;
  settings?: PluginSetting[];
  check?: { argument?: string; placeholder?: string };
  dir: string;
  problem?: string;
  enabled: boolean;
  values: Record<string, string>;
  secrets_set: string[];
  missing?: string[];
  last?: PluginRun;
}

export interface PluginsResponse {
  dir: string;
  plugins: Plugin[];
  restarting?: boolean;
}

export interface PluginCard {
  plugin: string;
  title: string;
  text?: string;
  items?: { label: string; value: string; tone?: 'good' | 'warn' | 'crit'; hint?: string }[];
  link?: string;
  updated: number;
  error?: string;
}

export interface PluginChange {
  enabled?: boolean;
  settings?: Record<string, string>;
  clear?: string[];
}

export interface ActivityEntry {
  id: number;
  ts: number;
  who: string;
  kind: string;
  action: string;
  target?: string;
  detail?: string;
}

export interface AttackMethod {
  id: string;
  name: string;
  how: string;
  unit: string;
}

export interface AttackFinding {
  method: string;
  value: number;
  threshold: number;
  normal: number;
  expected?: string;
}

export interface AttackSource {
  address: string;
  established: number;
  syn_recv: number;
  requests: number;
  network?: string;
  ssh?: boolean;
}

export interface AttackKind {
  id: string;
  name: string;
  share: number;
  detail?: string;
  how: string;
}

export interface Attack {
  id: string;
  start: number;
  end?: number;
  methods: AttackFinding[];
  kinds?: AttackKind[];
  peak_rx_bits: number;
  peak_rx_packets: number;
  sources: AttackSource[];
}

export interface AttackView {
  attacking: boolean;
  current?: Attack;
  findings: AttackFinding[];
  busy: { installing?: string; torrents?: string };
  rx_bits: number;
  rx_packets: number;
  learning: boolean;
  history: Attack[];
  methods?: AttackMethod[];
  defense?: AttackDefense;
}

export interface AttackDefense {
  on: boolean;
  problem?: string;
  active: boolean;
  measures: { id: string; name: string; how: string }[];
  blocked: AttackBlock[];
  cannot?: string[];
  error?: string;
  web: boolean;
}

export interface AttackBlock {
  address: string;
  until: number;
  why: string;
  where: 'firewall' | 'web';
}

export interface FirewallRule {
  id: string;
  action: 'allow' | 'block' | 'limit';
  direction?: 'out';
  source?: string;
  port?: string;
  proto?: 'tcp' | 'udp';
  rate?: string;
  note?: string;
  paused?: boolean;
  added: number;
}

export interface FirewallPort {
  port: number;
  proto: 'tcp' | 'udp';
  program?: string;
  exe?: string;
  unit?: string;
  local?: boolean;
  allowed?: boolean;
  blocked?: boolean;
  only?: string[];
}

export interface FirewallLock {
  id: string;
  port: number;
  proto: 'tcp' | 'udp';
  program?: string;
  exe?: string;
  unit?: string;
  added: number;
  state: 'held' | 'idle' | 'taken';
  holder?: { program?: string; exe?: string; unit?: string };
  since?: number;
  watch_only?: boolean;
}

export interface FirewallDrop {
  at: number;
  rule: string;
  direction?: 'out';
  source: string;
  dest?: string;
  proto?: string;
  port?: number;
}

export interface FirewallStatus {
  full?: boolean;
  tool: 'ufw' | 'firewalld' | 'iptables';
  policy?: string;
  default?: '' | 'drop';
  pending?: { default: '' | 'drop'; until: number };
  open?: { port: number; what: string }[];
  rules: FirewallRule[];
  listening: FirewallPort[];
  locks?: FirewallLock[] | null;
  hits?: Record<string, { packets: number; bytes: number }>;
  since?: number;
  drops?: FirewallDrop[];
  drops_note?: string;
  native?: string;
  problem?: string;
  now?: number;
  skew?: number;
  dashboard?: string;
}

export interface AgentFirewall {
  firewall: FirewallStatus;
  defense?: AttackDefense;
  dashboard?: string;
}

export interface SSHAccess {
  now?: number;
  skew?: number;
  ports: number[];
  password_login: boolean;
  keys_only: boolean;
  pending?: { until: number };
  users: SSHUser[];
  problem?: string;
}

export interface SSHUser {
  name: string;
  keys: number;
  fingerprints?: string[];
}

export interface TailscaleState {
  installed: boolean;
  running: boolean;
  backend: string;
  logged_in: boolean;
  auth_url?: string;
  version?: string;
  tailnet?: string;
  magic_dns?: string;
  self?: TailscaleNode;
  peers: TailscaleNode[];
  health: string[];
  settings: TailscaleSettings;
  pending?: { until: number; what: string };
  problem?: string;
  now?: number;
  skew?: number;
}

export interface TailscaleNode {
  id: string;
  name: string;
  dns_name?: string;
  os?: string;
  ips: string[];
  user?: string;
  tags?: string[];
  online: boolean;
  active: boolean;
  last_seen?: number;
  direct?: string;
  relay?: string;
  rx: number;
  tx: number;
  exit_node: boolean;
  exit_node_option: boolean;
  routes?: string[];
  key_expiry?: number;
  expired?: boolean;
}

export interface TailscaleSettings {
  accept_routes: boolean;
  accept_dns: boolean;
  ssh: boolean;
  shields_up: boolean;
  advertise_exit_node: boolean;
  advertise_routes: string[];
  exit_node: string;
  exit_node_allow_lan: boolean;
  hostname: string;
}

export interface StatusProxyStep {
  name: string;
  ok: boolean;
  detail?: string;
}

export interface StatusProxyState {
  nginx: boolean;
  certbot: boolean;
  installed: boolean;
  https: boolean;
  file?: string;
  site: string;
}

export interface StatusProxyResponse {
  domain: string;
  state?: StatusProxyState;
}

export interface StatusProxyResult {
  ok: boolean;
  steps: StatusProxyStep[];
  state: StatusProxyState;
}

export interface Viewer {
  username: string;
  created: number;
  sessions: number;
}
