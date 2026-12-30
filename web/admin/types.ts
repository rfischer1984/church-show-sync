// Shapes of the server's answers that the admin page reads.

export interface User {
  id: string;
  email: string;
  name: string;
  admin: boolean;
  disabled: boolean;
}

export interface Me {
  user: User;
  device_id: string;
}

export interface Login {
  token: string;
  user: User;
}

export interface SetupNeeded {
  needed: boolean;
  /** What an installed server is called until it gets a name. With Docker it isn't there. */
  server_name?: string;
}

export interface ComputerInfo {
  installed: boolean;
  /** What Church Show calls the server. Empty with Docker. */
  name: string;
  sleeps: boolean;
  public_network: boolean;
}

export interface Health {
  ok: boolean;
  version: string;
}

export interface Account extends User {
  devices: number;
  storage_used: number;
  created: number;
}

export interface AccountCreated {
  user: User;
  password: string | null;
}

export interface PasswordSet {
  password: string | null;
}

export interface Release {
  app: string;
  platform: string;
  version: string;
  file_name: string;
  size: number;
  published: number;
}

export interface Published {
  app: string;
  version: string;
  platforms: string[];
}

export interface Team {
  id: string;
  name: string;
}

export interface Teams {
  teams: Team[];
}

export interface TeamMember {
  id: string;
  name: string;
  email: string;
  lead: boolean;
  disabled?: boolean;
}

export interface TeamMembers {
  members: TeamMember[];
}

export interface TeamService {
  id: string;
  name: string;
  date?: string;
  time?: string;
  team_id: string;
  team_name: string;
  owner_id: string;
  owner_name: string;
}

export interface TeamServices {
  services: TeamService[];
}

export type Permission = 'view' | 'comment' | 'edit';

export interface ServicePermissions {
  owner_id: string;
  members: { id: string; name: string; permission: Permission }[];
}

export interface ServiceEvent {
  action: string;
  display_name: string;
  created_at: number;
}

export interface ServiceActivity {
  events: ServiceEvent[];
}

export interface Person {
  id: string;
  name: string;
  email: string;
}

export interface Folder {
  id: string;
  name: string;
}

export interface Share {
  space_id: string;
  owner: Person;
  folders: Folder[];
  members: Person[];
}

/** A signed-in computer: what the Devices list and a computer's page both have. */
export interface DeviceBase {
  id: string;
  name: string;
  app: string;
  account: Person;
  created: number;
  last_seen: number;
}

export interface AdminDevice extends DeviceBase {
  /** What the computer last reported (Church Show 0.81.0 or later for os and free_bytes). */
  version: string | null;
  os: string | null;
  free_bytes: number | null;
}

export interface AdminDevices {
  devices: AdminDevice[];
}

/** What a computer last told the server about itself; each field is null until it reports it. */
export interface DeviceInfo {
  version: string | null;
  os: string | null;
  arch: string | null;
  free_bytes: number | null;
  free_at: number | null;
  ip: string | null;
  ip_at: number | null;
}

/** Whether the computer checked in after the latest change (`changed`, null when there's none). */
export interface SyncStatus {
  up_to_date: boolean;
  changed: number | null;
}

export interface AdminDeviceDetails extends DeviceBase {
  /** Everything the computer reported; null until it reports anything. */
  info: DeviceInfo | null;
  /** When this computer last sent library changes, and how many in that minute. */
  last_sync: { at: number; changes: number } | null;
  personal_library: boolean;
  personal_status: SyncStatus | null;
  shared: { owner: Person; folders: string[]; status: SyncStatus }[];
  teams: { id: string; name: string; lead: boolean; status: SyncStatus }[];
}

export interface AdminShow {
  id: string;
  name: string;
  date?: string;
  time?: string;
  team_id: string;
  team_name: string;
  owner_id: string;
  owner_name: string;
  revision: number;
  updated_at: number;
  updated_by: string;
  versions: number;
  files: number;
  size: number;
}

export interface AdminShows {
  shows: AdminShow[];
}

export interface AdminShowDetails extends AdminShow {
  history: { revision: number; updated_at: number; updated_by: string }[];
  attachments: { name: string; size: number }[];
  activity: ServiceEvent[];
}

export interface ServiceComputer extends AdminDevice {
  online: boolean;
  ready: boolean;
}

/** Service Mode while it's on. */
export interface ServiceSession {
  started: number;
  ends: number;
  started_by: string;
}

/** The Service Mode page's state. `session` is null while Service Mode is off. */
export interface ServiceMode {
  session: ServiceSession | null;
  checked: number;
  show: AdminShow | null;
  computers: ServiceComputer[];
  /** The team's computers not seen in `stale_days` days, which aren't counted. */
  stale: number;
  stale_days: number;
}

/** A computer or account on the Sync Activity page. `id` is missing when the server has only the name. */
export interface ActivityRef {
  id?: string;
  name: string;
}

export type ActivityKind = 'library' | 'save' | 'restore' | 'show' | 'comment' | 'signin' | 'signout' | 'release' | 'service-mode' | 'backup' | 'settings';

/** One line on the Sync Activity page, as the server recorded it. */
export interface ActivityEvent {
  at: number;
  kind: ActivityKind;
  device?: ActivityRef;
  account?: ActivityRef;
  text: string;
  /** A page address such as #devices/{id} or #shows/{team}/{id}. */
  link?: string;
}

export interface ActivityPage {
  events: ActivityEvent[];
  /** The `before` that asks for older events, when there may be more. */
  next_before?: number;
}

export type SettingKey = 'quota_mb' | 'max_upload_mb' | 'backup_keep' | 'service_mode_hours' | 'stale_days' | 'activity_days' | 'device_days' | 'update_check';

/** One setting on the Settings page. `setup` is its value without one saved here. */
export interface SettingInfo {
  value: number;
  /** `value` as the page shows it: "10 GB", "No limit", "3 hours". */
  value_words: string;
  source: 'saved' | 'env' | 'default';
  setup: number;
  /** Where `setup` comes from, also when a value is saved: the setup file or the default. */
  setup_source: 'env' | 'default';
  setup_words: string;
  default: number;
  min: number;
  max: number;
  /** 0 means no limit. */
  no_limit: boolean;
  /** The environment variable in the server's setup file, when it has one. */
  env?: string;
  updated?: number;
  updated_by?: string;
}

export interface BackupFile {
  name: string;
  size: number;
  created: number;
  /** Made with Back Up Now (kept apart from the nightly backups). */
  manual: boolean;
  /** Not checked: made by an older version, or a file it needs isn't repaired yet. */
  check: 'good' | 'damaged' | 'not_checked';
}

/** An uploaded file with no good copy in the server's live data. */
export interface TroubledFile {
  hash: string;
  size: number;
  /** Empty when the server doesn't know a name or it's private. */
  name: string;
  where: string;
  /** The live copy is there but damaged, rather than gone. */
  damaged: boolean;
  /** The Second Copy hasn't been looked in yet, so it may not be lost. */
  searching: boolean;
  /** The Second Copy couldn't be looked in, so it may still have the file. */
  unchecked: boolean;
}

/** How backups to one place are going. */
export interface BackupStatus {
  /** When the newest complete backup was made. */
  last_good: number | null;
  /** Set while the newest try failed. */
  failure: { since: number; tries: number; reason: string } | null;
  /** When every backed-up file was last reread. */
  last_check: number | null;
  /** No good copy found, unless a file says it's searching or unchecked. */
  lost: TroubledFile[];
  /** A good copy only in the backup folder. */
  backup_only: TroubledFile[];
  /** How each backup there came out of its newest check, by file name. */
  checked: Record<string, string> | null;
}

export interface BackupsInfo {
  folder: string;
  /** Newest first. */
  files: BackupFile[];
  running: boolean;
  /** The weekly check is rereading the files now. */
  checking: boolean;
  /** By place; main is the backup folder. */
  status: { main: BackupStatus; second_copy: BackupStatus };
  second_copy: SecondCopy;
  /** The places whose disk is too full for the next backup. */
  low_space: { main: SpaceWarning | null; second_copy: SpaceWarning | null };
  /** Newest first. They aren't Backups: they hold only the database. */
  safety_copies: SafetyCopy[];
}

/** The database as it was before a different server version first used it. */
export interface SafetyCopy {
  path: string;
  size: number;
  created: number;
  /** The version before, "unknown" when it didn't record itself. */
  from: string;
  to: string;
}

/** A disk with less free than the next backup needs, in bytes. */
export interface SpaceWarning {
  since: number;
  needed: number;
  free: number;
  /** The backup folder and the Second Copy are both on it, and `needed` is for the two together. */
  shared: boolean;
}

/** The Second Copy's folder, empty when it's off. */
export interface SecondCopy {
  folder: string;
  source: 'saved' | 'env' | 'default';
  /** The folder in the server's setup file, or empty. */
  setup: string;
  /** The folder was last seen on the same disk as the live data. */
  same_disk: boolean;
  running: boolean;
  /** The weekly check is rereading the files there now. */
  checking: boolean;
  updated?: number;
  updated_by?: string;
}

export interface SettingsPage {
  settings: Record<SettingKey, SettingInfo>;
  storage: { used: number; largest: number; accounts: number };
  backups: BackupsInfo;
  server_version: ServerVersionInfo;
}

/** The running server version and what the last check that worked found. */
export interface ServerVersionInfo {
  running: string;
  /** Whether the server looks for newer versions. */
  on: boolean;
  last_worked?: number;
  newer: { version: string; link: string } | null;
}

/** The email settings. The password is never sent to the page. */
export interface EmailInfo {
  /** Empty when email isn't set up. */
  host: string;
  port: number;
  security: 'tls' | 'starttls' | 'none';
  /** Empty for a mail server that needs no sign-in. */
  user: string;
  from: string;
  password_saved: boolean;
  updated?: number;
  updated_by?: string;
  /** Set while the newest email couldn't be sent. */
  failure: { since: number; to: string; reason: string } | null;
}

/** The Local Connections card. `setup` is `on` without one saved here. */
export interface LocalInfo {
  on: boolean;
  source: 'saved' | 'env' | 'default';
  setup: boolean;
  setup_source: 'env' | 'default';
  /** Why they don't work, or empty. */
  problem: string;
  server_code: string | null;
  addresses: string[];
  /** SYNC_LOCAL_ADDRESS in the setup file says where computers connect. */
  address_from_setup: boolean;
  name: string;
  announce: boolean;
  /** Empty when there's none. */
  web_address: string;
  updated?: number;
  updated_by?: string;
}

export interface BackupMade {
  backup: BackupFile;
  backups: BackupsInfo;
}
