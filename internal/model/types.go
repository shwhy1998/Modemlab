package model

import "time"

type OverviewResponse struct {
	Timestamp time.Time       `json:"timestamp"`
	MockMode  bool            `json:"mock_mode"`
	ReadOnly  bool            `json:"readonly"`
	System    SystemBrief     `json:"system"`
	PON       PONStatus       `json:"pon"`
	PPU       PPUStatus       `json:"ppu"`
	Ports     []PortStatus    `json:"ports"`
	Rollback  *RollbackStatus `json:"rollback,omitempty"`
}

type SystemBrief struct {
	Hostname   string  `json:"hostname"`
	Model      string  `json:"model"`
	Firmware   string  `json:"firmware"`
	Kernel     string  `json:"kernel"`
	UptimeSec  int64   `json:"uptime_sec"`
	Load1      float64 `json:"load_1"`
	Load5      float64 `json:"load_5"`
	Load15     float64 `json:"load_15"`
	MemTotalKB int64   `json:"mem_total_kb"`
	MemAvailKB int64   `json:"mem_avail_kb"`
	SoCTempC   float64 `json:"soc_temp_c"`
	AppVersion string  `json:"app_version"`
	LocalTime  string  `json:"local_time,omitempty"`
	Timezone   string  `json:"timezone,omitempty"`
}

type PONStatus struct {
	Online       bool    `json:"online"`
	Mode         string  `json:"mode"`
	Operator     string  `json:"operator"`
	LinkState    string  `json:"link_state"`
	AuthState    string  `json:"auth_state"`
	LLID         string  `json:"llid"`
	RxPowerDBm   float64 `json:"rx_power_dbm"`
	TxPowerDBm   float64 `json:"tx_power_dbm"`
	TempC        float64 `json:"temp_c"`
	VoltageV     float64 `json:"voltage_v"`
	BiasMA       float64 `json:"bias_ma"`
	CRC32Err     uint64  `json:"crc32_err"`
	EOPErr       uint64  `json:"eop_err"`
	OpticalGrade string  `json:"optical_grade"` // ok, warn, loss
}

type PPUSlot struct {
	Index    int    `json:"index"`
	Bridge   string `json:"bridge"`
	Mode     string `json:"mode"`
	L3       bool   `json:"l3"`
	PONDev   string `json:"pon_dev"`
	McastDev string `json:"mcast_dev,omitempty"`
	LANDev   string `json:"lan_dev"`
	FDBSW    int    `json:"fdb_sw"`
	FDBHW    int    `json:"fdb_hw"`
	Raw      string `json:"raw"`
}

type PPUStatus struct {
	Available      bool      `json:"available"`
	PPUArmed       bool      `json:"ppu_armed"`
	D13UArmed      bool      `json:"d13u_armed"`
	VidKeyActive   bool      `json:"vid_key_active"`
	ActiveCount    int       `json:"active_count"`
	PONActiveCount int       `json:"pon_active_count"`
	FDBCache       int       `json:"fdb_cache"`
	FDBHW          int       `json:"fdb_hw"`
	Overflow       int       `json:"ovf"`
	Slots          []PPUSlot `json:"slots"`
}

type PortStatus struct {
	Name      string  `json:"name"`
	Role      string  `json:"role"` // pon, lan, bridge
	Up        bool    `json:"up"`
	SpeedMbps int     `json:"speed_mbps"`
	Duplex    string  `json:"duplex"`
	MAC       string  `json:"mac"`
	RxBytes   uint64  `json:"rx_bytes"`
	TxBytes   uint64  `json:"tx_bytes"`
	RxMbps    float64 `json:"rx_mbps"`
	TxMbps    float64 `json:"tx_mbps"`
}

type PONConfig struct {
	Mode             string `json:"mode"`         // 10gepon_asym, xgpon, epon, gpon
	OperatorID       string `json:"operator_id"`  // CTC, CU, CMCC, GENERIC
	OAMOperator      string `json:"oam_operator"` // ctc, standard
	LOID             string `json:"loid"`
	LOIDPassword     string `json:"loid_password"`
	SerialNumber     string `json:"serial_number"`
	PLOAMPass        string `json:"ploam_password"`
	PONMAC           string `json:"pon_mac"`
	EPONAuthMode     string `json:"epon_auth_mode,omitempty"`     // auto, loid, mac
	CTCOUI           string `json:"ctc_oui,omitempty"`            // 6 hex digits e.g. 111111
	ONUModel         string `json:"onu_model,omitempty"`          // 4-char EPON short model e.g. 769E
	VendorID         string `json:"vendor_id,omitempty"`          // 4 ASCII chars e.g. ZTEG
	EquipmentID      string `json:"equipment_id,omitempty"`       // up to 20 chars
	HardwareVersion  string `json:"hardware_version,omitempty"`   // up to 14 chars
	SoftwareVersionA string `json:"software_version_a,omitempty"` // up to 14 chars
	SoftwareVersionB string `json:"software_version_b,omitempty"` // up to 14 chars
	DDMRxOffset      string `json:"ddm_rx_offset,omitempty"`      // -20..+20 dB
	DDMTxOffset      string `json:"ddm_tx_offset,omitempty"`      // -20..+20 dB
	OMCCVersion      string `json:"omcc_version,omitempty"`       // 0x86/0xa0/0xb0/0xb4/0xc0
	EnhSecMode       string `json:"enh_sec_mode,omitempty"`       // auto, itu-hmac-sha256, itu, zte
	McastGEM         string `json:"mcast_gem,omitempty"`          // auto, on, off
}

type PONFactoryInfo struct {
	Model    string `json:"model"`
	HWVer    string `json:"hw_ver"`
	SN       string `json:"sn"`
	VendorID string `json:"vendor_id"`
	MAC      string `json:"mac"`
	PONDev   string `json:"pon_dev"`
}

type PONSignals struct {
	IsEPON          bool   `json:"is_epon"`
	Initialized     bool   `json:"initialized"`
	InitStage       string `json:"init_stage"`
	RxLOS           bool   `json:"rx_los"`
	OPSD            *bool  `json:"opsd,omitempty"`
	TxEnabled       bool   `json:"tx_enabled"`
	PLLLocked       bool   `json:"pll_locked"`
	CDRLocked       bool   `json:"cdr_locked"`
	DSSynced        bool   `json:"ds_synced"`
	KeysDerived     *bool  `json:"keys_derived,omitempty"`
	OMCIMICVerified *bool  `json:"omci_mic_verified,omitempty"`
}

type PONOpticalDetail struct {
	Chip           string  `json:"chip"`
	I2CBus         string  `json:"i2c_bus"`
	Calibrated     bool    `json:"calibrated"`
	CalibStatus    string  `json:"calib_status"`
	CalibSource    string  `json:"calib_source"`
	CalibPartition string  `json:"calib_partition"`
	A2Status       string  `json:"a2_status"`
	DDMValid       bool    `json:"ddm_valid"`
	RxPowerDBm     float64 `json:"rx_power_dbm"`
	TxPowerDBm     float64 `json:"tx_power_dbm"`
	TempC          float64 `json:"temp_c"`
	VccV           float64 `json:"vcc_v"`
	TxBiasMA       float64 `json:"tx_bias_ma"`
	DDMRxOffset    float64 `json:"ddm_rx_offset"`
	DDMTxOffset    float64 `json:"ddm_tx_offset"`
}

type PONFlow struct {
	Multicast bool   `json:"multicast"`
	Held      bool   `json:"held"`
	AllocID   string `json:"alloc_id"`
	GEMID     string `json:"gem_id"`
	UNIVID    string `json:"uni_vid"`
	ANIVID    string `json:"ani_vid"`
	VLANAct   string `json:"vlan_act"`
	PBitMask  string `json:"pbit_mask"`
	AESEnable bool   `json:"aes_enable"`
}

type PONDetail struct {
	Factory PONFactoryInfo   `json:"factory"`
	Signals PONSignals       `json:"signals"`
	Optical PONOpticalDetail `json:"optical"`
	Flows   []PONFlow        `json:"flows"`
}

type BridgeRule struct {
	Name         string   `json:"name"`
	Kind         string   `json:"kind,omitempty"` // broadband, iptv, custom
	Enabled      bool     `json:"enabled"`
	PONMode      string   `json:"pon_mode"` // untagged, vlan
	PONVLAN      int      `json:"pon_vlan,omitempty"`
	McastVLAN    int      `json:"mcast_vlan,omitempty"` // optional separate multicast VLAN
	LANPorts     []string `json:"lan_ports"`
	LANMode      string   `json:"lan_mode"` // untagged, vlan
	LANVLAN      int      `json:"lan_vlan,omitempty"`
	IGMPSnooping bool     `json:"igmp_snooping"`
	MTU          int      `json:"mtu,omitempty"`
	MACAddr      string   `json:"mac_addr,omitempty"`
	PPUHit       bool     `json:"ppu_hit,omitempty"`
	PPUSlot      string   `json:"ppu_slot,omitempty"`
}

type ManagementConfig struct {
	BridgeName string `json:"bridge_name"`
	IPAddr     string `json:"ip_addr"`
	Netmask    string `json:"netmask"`
	Gateway    string `json:"gateway,omitempty"`
	DNS        string `json:"dns,omitempty"`
}

type OffloadConfig struct {
	EPONUntagged bool `json:"epon_untagged"`
	GPONUntagged bool `json:"gpon_untagged"`
}

type BridgePageConfig struct {
	Bridges    []BridgeRule     `json:"bridges"`
	Offload    OffloadConfig    `json:"offload"`
	Management ManagementConfig `json:"management"`
}

type ConfigBundle struct {
	SchemaVersion int              `json:"schema_version"`
	ExportedAt    time.Time        `json:"exported_at"`
	PON           PONConfig        `json:"pon"`
	Bridge        BridgePageConfig `json:"bridge"`
	NTP           NTPConfig        `json:"ntp"`
	SSH           *SSHConfig       `json:"ssh,omitempty"`
}

type ApplyRequest struct {
	DryRun bool `json:"dry_run"`
}

type ApplyResponse struct {
	Applied         bool            `json:"applied"`
	DryRun          bool            `json:"dry_run"`
	Summary         string          `json:"summary"`
	PlannedSteps    []string        `json:"planned_steps,omitempty"`
	Rollback        *RollbackStatus `json:"rollback,omitempty"`
	NewManagementIP string          `json:"new_management_ip,omitempty"`
}

type RollbackStatus struct {
	Phase        string    `json:"phase"`
	Pending      bool      `json:"pending"`
	Token        string    `json:"token"`
	Scope        string    `json:"scope"`
	StartedAt    time.Time `json:"started_at"`
	DeadlineAt   time.Time `json:"deadline_at"`
	RemainingSec int       `json:"remaining_sec"`
}

type DiagResponse struct {
	PONRaw string `json:"pon_raw"`
	PPURaw string `json:"ppu_raw"`
	NetRaw string `json:"net_raw"`
	LogRaw string `json:"log_raw"`
}

type NTPConfig struct {
	Enabled bool     `json:"enabled"`
	Servers []string `json:"servers"`
}

type SSHConfig struct {
	Enabled          bool     `json:"enabled"`
	Port             int      `json:"port"`
	PasswordAuth     bool     `json:"password_auth"`
	RootPasswordAuth bool     `json:"root_password_auth"`
	Interface        string   `json:"interface"`
	IdleTimeout      int      `json:"idle_timeout,omitempty"`
	GatewayPorts     bool     `json:"gateway_ports,omitempty"`
	AuthorizedKeys   []string `json:"authorized_keys"`
}

type PortPHYConfig struct {
	Name      string `json:"name"`
	AutoNeg   bool   `json:"autoneg"`
	SpeedMbps int    `json:"speed_mbps"` // 0 = auto, 100, 1000, 2500
	EEE       bool   `json:"eee"`
	Pause     bool   `json:"pause"`
}

type PortPHYInfo struct {
	AutoKnown  bool   `json:"autoneg_known"`
	EEEKnown   bool   `json:"eee_known"`
	PauseKnown bool   `json:"pause_known"`
	PauseRX    bool   `json:"pause_rx"`
	PauseTX    bool   `json:"pause_tx"`
	Name       string `json:"name"`
	MaxMbps    int    `json:"max_mbps"`
	LinkUp     bool   `json:"link_up"`
	SpeedMbps  int    `json:"speed_mbps"`
	Duplex     string `json:"duplex"`
	AutoNeg    bool   `json:"autoneg"`
	EEE        bool   `json:"eee"`
	Pause      bool   `json:"pause"`
	RxErrors   uint64 `json:"rx_errors"`
	TxErrors   uint64 `json:"tx_errors"`
	RxDropped  uint64 `json:"rx_dropped"`
	TxDropped  uint64 `json:"tx_dropped"`
	Driver     string `json:"driver,omitempty"`
}

type PPUSelftestItem struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

type PPUSelftestResult struct {
	Passed    bool              `json:"passed"`
	Timestamp time.Time         `json:"timestamp"`
	Summary   string            `json:"summary"`
	Items     []PPUSelftestItem `json:"items"`
	Raw       string            `json:"raw,omitempty"`
}

type AccessACLConfig struct {
	Enabled      bool     `json:"enabled"`
	AllowedCIDRs []string `json:"allowed_cidrs"`
	ProtectWeb   bool     `json:"protect_web"`
	ProtectSSH   bool     `json:"protect_ssh"`
}

type CPUFreqStatus struct {
	Governor  string   `json:"governor"`
	Available []string `json:"available"`
	CurMHz    int      `json:"cur_mhz"`
	MinMHz    int      `json:"min_mhz"`
	MaxMHz    int      `json:"max_mhz"`
}

type LEDItem struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Brightness int    `json:"brightness"`
	Trigger    string `json:"trigger"`
}

type MTDPartition struct {
	Dev       string `json:"dev"`
	Name      string `json:"name"`
	SizeBytes uint64 `json:"size_bytes"`
	ReadOnly  bool   `json:"read_only"`
	Protected bool   `json:"protected"`
}

type UBIHealth struct {
	Available   bool   `json:"available"`
	VolumeName  string `json:"volume_name,omitempty"`
	UsedBytes   uint64 `json:"used_bytes,omitempty"`
	TotalBytes  uint64 `json:"total_bytes,omitempty"`
	BadPEBCount int    `json:"bad_peb_count"`
	MaxEraseCnt int    `json:"max_erase_cnt"`
}

type HardwareConfig struct {
	Governor     string `json:"governor"`
	LEDNightMode bool   `json:"led_night_mode"`
}

type HardwareStatus struct {
	CPUFreq      CPUFreqStatus  `json:"cpufreq"`
	LEDNightMode bool           `json:"led_night_mode"`
	LEDs         []LEDItem      `json:"leds"`
	MTD          []MTDPartition `json:"mtd"`
	UBI          UBIHealth      `json:"ubi"`
}
