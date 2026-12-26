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
	Hostname      string  `json:"hostname"`
	Model         string  `json:"model"`
	Firmware      string  `json:"firmware"`
	Kernel        string  `json:"kernel"`
	UptimeSec     int64   `json:"uptime_sec"`
	Load1         float64 `json:"load_1"`
	Load5         float64 `json:"load_5"`
	Load15        float64 `json:"load_15"`
	MemTotalKB    int64   `json:"mem_total_kb"`
	MemAvailKB    int64   `json:"mem_avail_kb"`
	SoCTempC      float64 `json:"soc_temp_c"`
	AppVersion    string  `json:"app_version"`
	LocalTime     string  `json:"local_time,omitempty"`
	Timezone      string  `json:"timezone,omitempty"`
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
	Mode         string `json:"mode"`          // 10gepon_asym, xgpon, epon, gpon
	OperatorID   string `json:"operator_id"`   // CTC, CU, CMCC, GENERIC
	OAMOperator  string `json:"oam_operator"`  // ctc, standard
	LOID         string `json:"loid"`
	LOIDPassword string `json:"loid_password"`
	SerialNumber string `json:"serial_number"`
	PLOAMPass    string `json:"ploam_password"`
	PONMAC       string `json:"pon_mac"`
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
	PPUHit       bool     `json:"ppu_hit,omitempty"`
	PPUSlot      string   `json:"ppu_slot,omitempty"`
}

type ManagementConfig struct {
	BridgeName string `json:"bridge_name"`
	IPAddr     string `json:"ip_addr"`
	Netmask    string `json:"netmask"`
	Gateway    string `json:"gateway,omitempty"`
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
	AuthorizedKeys   []string `json:"authorized_keys"`
}
