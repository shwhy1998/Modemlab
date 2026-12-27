export interface OverviewResponse {
  timestamp: string
  mock_mode: boolean
  readonly: boolean
  system: SystemBrief
  pon: PONStatus
  ppu: PPUStatus
  ports: PortStatus[]
  rollback?: RollbackStatus | null
}
export interface SystemBrief {
  hostname: string
  model: string
  firmware: string
  kernel: string
  uptime_sec: number
  load_1: number
  load_5: number
  load_15: number
  mem_total_kb: number
  mem_avail_kb: number
  soc_temp_c: number
  app_version: string
  local_time?: string
  timezone?: string
}
export interface PONStatus {
  online: boolean
  mode: string
  operator: string
  link_state: string
  auth_state: string
  llid: string
  rx_power_dbm: number
  tx_power_dbm: number
  temp_c: number
  voltage_v: number
  bias_ma: number
  crc32_err: number
  eop_err: number
  optical_grade: string
}
export interface PPUSlot {
  index: number
  bridge: string
  mode: string
  l3: boolean
  pon_dev: string
  mcast_dev?: string
  lan_dev: string
  fdb_sw: number
  fdb_hw: number
  raw: string
}
export interface PPUStatus {
  available: boolean
  ppu_armed: boolean
  d13u_armed: boolean
  vid_key_active: boolean
  active_count: number
  pon_active_count: number
  fdb_cache: number
  fdb_hw: number
  ovf: number
  slots: PPUSlot[]
}
export interface PortStatus {
  name: string
  role: string
  up: boolean
  speed_mbps: number
  duplex: string
  mac: string
  rx_bytes: number
  tx_bytes: number
  rx_mbps: number
  tx_mbps: number
}
export interface PONConfig {
  mode: string
  operator_id: string
  oam_operator: string
  loid: string
  loid_password: string
  serial_number: string
  ploam_password: string
  pon_mac: string
  epon_auth_mode?: string
  ctc_oui?: string
  onu_model?: string
  vendor_id?: string
  equipment_id?: string
  hardware_version?: string
  software_version_a?: string
  software_version_b?: string
  ddm_rx_offset?: string
  ddm_tx_offset?: string
  omcc_version?: string
  enh_sec_mode?: string
  mcast_gem?: string
}
export interface PONFactoryInfo {
  model: string
  hw_ver: string
  sn: string
  vendor_id: string
  mac: string
  pon_dev: string
}
export interface PONSignals {
  is_epon: boolean
  initialized: boolean
  init_stage: string
  rx_los: boolean
  opsd?: boolean
  tx_enabled: boolean
  pll_locked: boolean
  cdr_locked: boolean
  ds_synced: boolean
  keys_derived?: boolean
  omci_mic_verified?: boolean
}
export interface PONOpticalDetail {
  chip: string
  i2c_bus: string
  calibrated: boolean
  calib_status: string
  calib_source: string
  calib_partition: string
  a2_status: string
  ddm_valid: boolean
  rx_power_dbm: number
  tx_power_dbm: number
  temp_c: number
  vcc_v: number
  tx_bias_ma: number
  ddm_rx_offset: number
  ddm_tx_offset: number
}
export interface PONFlow {
  multicast: boolean
  held: boolean
  alloc_id: string
  gem_id: string
  uni_vid: string
  ani_vid: string
  vlan_act: string
  pbit_mask: string
  aes_enable: boolean
}
export interface PONDetail {
  factory: PONFactoryInfo
  signals: PONSignals
  optical: PONOpticalDetail
  flows: PONFlow[]
}
export interface BridgeRule {
  name: string
  kind?: string
  enabled: boolean
  pon_mode: string
  pon_vlan?: number
  mcast_vlan?: number
  lan_ports: string[]
  lan_mode: string
  lan_vlan?: number
  igmp_snooping: boolean
  mtu?: number
  mac_addr?: string
  ppu_hit?: boolean
  ppu_slot?: string
}
export interface ManagementConfig {
  bridge_name: string
  ip_addr: string
  netmask: string
  gateway?: string
  dns?: string
}
export interface OffloadConfig {
  epon_untagged: boolean
  gpon_untagged: boolean
}
export interface BridgePageConfig {
  bridges: BridgeRule[]
  offload: OffloadConfig
  management: ManagementConfig
}
export interface ConfigBundle {
  schema_version: number
  exported_at: string
  pon: PONConfig
  bridge: BridgePageConfig
  ntp: NTPConfig
  ssh?: SSHConfig | null
}
export interface ApplyRequest {
  dry_run: boolean
}
export interface ApplyResponse {
  applied: boolean
  dry_run: boolean
  summary: string
  planned_steps?: string[]
  rollback?: RollbackStatus | null
  new_management_ip?: string
}
export interface RollbackStatus {
  phase: string
  pending: boolean
  token: string
  scope: string
  started_at: string
  deadline_at: string
  remaining_sec: number
}
export interface DiagResponse {
  pon_raw: string
  ppu_raw: string
  net_raw: string
  log_raw: string
}
export interface NTPConfig {
  enabled: boolean
  servers: string[]
}
export interface SSHConfig {
  enabled: boolean
  port: number
  password_auth: boolean
  root_password_auth: boolean
  interface: string
  idle_timeout?: number
  gateway_ports?: boolean
  authorized_keys: string[]
}
export interface PortPHYConfig {
  name: string
  autoneg: boolean
  speed_mbps: number
  eee: boolean
  pause: boolean
}
export interface PortPHYInfo {
  autoneg_known: boolean
  eee_known: boolean
  pause_known: boolean
  pause_rx: boolean
  pause_tx: boolean
  name: string
  max_mbps: number
  link_up: boolean
  speed_mbps: number
  duplex: string
  autoneg: boolean
  eee: boolean
  pause: boolean
  rx_errors: number
  tx_errors: number
  rx_dropped: number
  tx_dropped: number
  driver?: string
}
export interface PPUSelftestItem {
  name: string
  passed: boolean
  detail: string
}
export interface PPUSelftestResult {
  passed: boolean
  timestamp: string
  summary: string
  items: PPUSelftestItem[]
  raw?: string
}
export interface AccessACLConfig {
  enabled: boolean
  allowed_cidrs: string[]
  protect_web: boolean
  protect_ssh: boolean
}
export interface CPUFreqStatus {
  governor: string
  available: string[]
  cur_mhz: number
  min_mhz: number
  max_mhz: number
}
export interface LEDItem {
  name: string
  label: string
  brightness: number
  trigger: string
}
export interface MTDPartition {
  dev: string
  name: string
  size_bytes: number
  read_only: boolean
  protected: boolean
}
export interface UBIHealth {
  available: boolean
  volume_name?: string
  used_bytes?: number
  total_bytes?: number
  bad_peb_count: number
  max_erase_cnt: number
}
export interface HardwareConfig {
  governor: string
  led_night_mode: boolean
}
export interface HardwareStatus {
  cpufreq: CPUFreqStatus
  led_night_mode: boolean
  leds: LEDItem[]
  mtd: MTDPartition[]
  ubi: UBIHealth
}
export interface ONUReport {
  mode: string
  epon: Record<string, string|number|boolean>
  driver: Record<string, string|number|boolean>
  pond: Record<string, string|number|boolean>
  events: ONUEvent[]
  ports: PortErrors[]
  warnings: string[]
}
export interface ONUEvent {
  sequence: number
  timestamp_ms: number
  kind: string
  summary: string
}
export interface PortErrors {
  name: string
  rx_errors: number | null
  tx_errors: number | null
  rx_dropped: number | null
  tx_dropped: number | null
}
export interface FrameReport {
  total_captured: number | null
  frames: ONUFrame[]
  warnings: string[]
}
export interface ONUFrame {
  mono_ns: number
  dir: string
  len: number
  protocol: string
  summary: string
}
export interface OpticalSample {
  at: number
  rx?: number | null
  tx?: number | null
  temp?: number | null
  corr?: number | null
  uncorr?: number | null
  crc?: number | null
  eop?: number | null
  reset?: boolean
}
export interface IPTVReport {
  auto_snooping: boolean | null
  npu: IPTVNPU | null
  snooping_bridges: SnoopingBridge[]
  bridges: IPTVBridge[]
}
export interface SnoopingBridge {
  name: string
  snooping_config: boolean
  snooping: boolean | null
  querier: boolean | null
}
export interface IPTVBridge extends SnoopingBridge {
  pon_vlan: number
  mcast_vlan: number
  lan_vlan: number
  members: string[]
  members_ok: boolean | null
  learning_off: boolean | null
  flood_off: boolean | null
  isolation: boolean | null
  ppu: boolean | null
  mdb_ok: boolean
  router_ports: string[]
  groups: IPTVGroup[]
}
export interface IPTVGroup {
  address: string
  port: string
  ttl_seconds: number | null
  gid: number | null
  in_vid: number | null
  out_vid: number | null
  state: string
}
export interface IPTVNPU {
  enabled: boolean
  active_groups: number
  active_acls: number
  syncs: number
  installs: number
  updates: number
  removals: number
  errors: number
}
