import { useCallback, useEffect, useState, type ReactNode } from "react"
import {
  Activity,
  Cable,
  Check,
  CircleDashed,
  Copy,
  Layers,
  RefreshCw,
  RotateCcw,
  SlidersHorizontal,
  Wrench,
} from "lucide-react"
import {
  Actions,
  api,
  Choices,
  Field,
  modes,
  Resource,
  Rows,
  useDevice,
  useSubTab,
} from "./shared"
import type { PONConfig, PONDetail } from "./types"
import "./pon.css"

const ponSections = ["auth", "spoof", "hardware", "flows"] as const
type Section = (typeof ponSections)[number]

const rates: Record<string, string> = {
  "10gepon_asym": "10G / 1G",
  xgpon: "10G / 2.5G",
  epon: "1G / 1G",
  gpon: "2.5G / 1.25G",
}
const operators: Record<string, string> = {
  CTC: "电信",
  CU: "联通",
  CMCC: "移动",
  GENERIC: "通用",
}
const eponAuthModes = { auto: "自动", loid: "LOID 认证", mac: "仅 MAC" }
const omccVersions = {
  default: "默认",
  "0x86": "0x86",
  "0xa0": "0xA0",
  "0xb0": "0xB0",
  "0xb4": "0xB4",
  "0xc0": "0xC0",
}
const enhSecModes = {
  default: "默认",
  auto: "自动",
  "itu-hmac-sha256": "SHA-256",
  itu: "ITU",
  zte: "中兴",
}
const mcastGemModes = { default: "默认", auto: "自动", on: "开启", off: "关闭" }

const authKeys: Array<keyof PONConfig> = [
  "mode",
  "operator_id",
  "oam_operator",
  "epon_auth_mode",
  "omcc_version",
  "enh_sec_mode",
  "mcast_gem",
  "loid",
  "loid_password",
  "serial_number",
  "pon_mac",
  "ploam_password",
]
const spoofKeys: Array<keyof PONConfig> = [
  "vendor_id",
  "equipment_id",
  "hardware_version",
  "software_version_a",
  "software_version_b",
  "ctc_oui",
  "onu_model",
  "ddm_rx_offset",
  "ddm_tx_offset",
]

function fmtOffset(v?: number) {
  if (typeof v !== "number" || !Number.isFinite(v) || v === 0) return "0"
  return (v > 0 ? "+" : "") + v.toFixed(2).replace(/\.?0+$/, "")
}

function statusText(ok: boolean | undefined, good: string, bad: string) {
  if (ok === undefined) return "—"
  return <span className={ok ? "pon-ok" : "pon-warn"}>{ok ? good : bad}</span>
}

function Copyable({ value, label }: { value?: string; label: string }) {
  const [copied, setCopied] = useState(false)
  if (!value) return <>—</>
  return (
    <span className="pon-copy-val">
      <code>{value}</code>
      <button
        type="button"
        className={"pon-copy-btn" + (copied ? " copied" : "")}
        title={copied ? "已复制" : "复制" + label}
        aria-label={"复制" + label}
        onClick={() =>
          navigator.clipboard?.writeText(value).then(() => {
            setCopied(true)
            setTimeout(() => setCopied(false), 1500)
          })
        }
      >
        {copied ? <Check size={12} /> : <Copy size={12} />}
      </button>
    </span>
  )
}

function RegistrationBar() {
  const {
    o: { pon: p },
  } = useDevice()
  const epon = p.mode.toLowerCase().includes("epon")
  const light =
    Number.isFinite(p.rx_power_dbm) && p.rx_power_dbm > -35 && p.rx_power_dbm !== 0
  const steps = [
    [
      "接收光信号",
      light,
      light ? p.rx_power_dbm.toFixed(2) + " dBm" : "检查光纤",
    ],
    [
      "链路协商",
      p.online || p.link_state?.includes("UP"),
      modes[p.mode] || p.mode,
    ],
    [
      "身份认证",
      p.online || p.auth_state === "authenticated",
      p.online ? "认证通过" : "核对凭据",
    ],
    [
      epon ? "分配 LLID" : "ONU 注册",
      epon ? !!p.llid : p.online,
      epon ? p.llid || "等待分配" : p.online ? "已注册" : "等待注册",
    ],
  ] as const

  return (
    <ol className="pon-steps" aria-label="光口注册进度">
      {steps.map(([name, ok, note]) => (
        <li key={name} className={ok ? "passed" : ""}>
          <span>{ok ? <Check size={13} /> : <CircleDashed size={13} />}</span>
          <div>
            <b>{name}</b>
            <small>{note}</small>
          </div>
        </li>
      ))}
    </ol>
  )
}

function PonWorkspace({
  initial,
  detail,
  onRefresh,
}: {
  initial: PONConfig
  detail?: PONDetail
  onRefresh: () => void
}) {
  const { o, busy, pending, confirm, notify, plan } = useDevice()
  const [section, setSection] = useSubTab<Section>("pon", ponSections, "auth")
  const [cfg, set] = useState(initial)
  const optical = cfg.mode === "gpon" || cfg.mode === "xgpon"
  const dirty = JSON.stringify(cfg) !== JSON.stringify(initial)
  const authDirty = authKeys.some((k) => (cfg[k] ?? "") !== (initial[k] ?? ""))
  const spoofDirty = spoofKeys.some(
    (k) => (cfg[k] ?? "") !== (initial[k] ?? ""),
  )
  const disabled = o.readonly || busy || pending
  const p = o.pon
  const sig = detail?.signals
  const opt = detail?.optical
  const fac = detail?.factory
  const flows = detail?.flows || []

  const preview = () => {
    const config = Object.fromEntries(
      Object.entries(cfg).map(([key, value]) => [
        key,
        String(value ?? "").trim(),
      ]),
    )
    if (!optical) {
      config.ploam_password = ""
      config.omcc_version = ""
      config.enh_sec_mode = ""
      config.mcast_gem = ""
    } else {
      config.epon_auth_mode = ""
      config.ctc_oui = ""
      config.onu_model = ""
    }
    plan("pon", { config }, "光口认证")
  }

  const trigger = (
    action: "register" | "calibrate" | "reinit",
    title: string,
    desc: string,
    label: string,
    danger = false,
  ) =>
    confirm({
      title,
      detail: desc,
      label,
      danger,
      run: async () => {
        const res = await api<{ ok: boolean; message: string }>("pon/action", {
          action,
        })
        notify(res.message || title + "已执行")
        onRefresh()
      },
    })

  const navItems: Array<{
    id: Section
    label: string
    Icon: typeof Cable
    dot?: boolean
    meta?: string
  }> = [
    { id: "auth", label: "接入与认证", Icon: Cable, dot: authDirty },
    {
      id: "spoof",
      label: "身份伪装与校准",
      Icon: SlidersHorizontal,
      dot: spoofDirty,
    },
    { id: "hardware", label: "物理层与硬件", Icon: Activity },
    {
      id: "flows",
      label: "OLT 业务流",
      Icon: Layers,
      meta: flows.length ? String(flows.length) : undefined,
    },
  ]

  const phyItems: Record<string, ReactNode> = sig
    ? {
        "接收光信号 (LOS)": statusText(!sig.rx_los, "正常", "光丢失"),
        ...(sig.opsd != null
          ? { "光信号检测 (OPSD)": statusText(sig.opsd, "有光", "无光") }
          : {}),
        "TX 激光器": statusText(sig.tx_enabled, "已开启", "已关闭"),
        "PLL / CDR 锁定": statusText(
          sig.pll_locked && sig.cdr_locked,
          "已锁定",
          "未锁定",
        ),
        "下行帧同步 (DS SYNC)": statusText(sig.ds_synced, "已同步", "未同步"),
        ...(!sig.is_epon
          ? {
              密钥派生: statusText(sig.keys_derived, "就绪", "未派生"),
              "OMCI MIC": statusText(sig.omci_mic_verified, "已校验", "未通过"),
            }
          : {}),
        "BOSA 芯片": opt?.chip ? <code>{opt.chip}</code> : "—",
        校准状态: opt
          ? statusText(
              opt.calibrated,
              ["已校准", opt.calib_source, opt.calib_partition]
                .filter(Boolean)
                .join(" · "),
              "未校准",
            )
          : "—",
        "I2C / A2 状态":
          [opt?.i2c_bus ? "I2C-" + opt.i2c_bus : "", opt?.a2_status]
            .filter(Boolean)
            .join(" · ") || "—",
        "DDM 偏移 (RX / TX)": opt ? (
          <code>
            {fmtOffset(opt.ddm_rx_offset)} / {fmtOffset(opt.ddm_tx_offset)} dB
          </code>
        ) : (
          "—"
        ),
      }
    : {}

  const facItems: Record<string, ReactNode> = fac
    ? {
        出厂型号: fac.model || "—",
        硬件版本: fac.hw_ver ? <code>{fac.hw_ver}</code> : "—",
        "出厂 SN": <Copyable value={fac.sn} label="出厂 SN" />,
        "Vendor ID": fac.vendor_id ? <code>{fac.vendor_id}</code> : "—",
        "出厂 MAC": <Copyable value={fac.mac} label="出厂 MAC" />,
        光口设备: fac.pon_dev ? <code>{fac.pon_dev}</code> : "—",
      }
    : {}

  return (
    <div className="pon-shell" data-ml-dirty={dirty || undefined}>
      <aside className="pon-sidebar" aria-label="光口认证目录">
        <div className="pon-side-head">
          <h1>光口认证</h1>
          <div className="pon-side-status">
            <span className={p.online ? "pon-side-ok" : "pon-side-warn"}>
              {p.online ? "在线" : "未上线"} · {modes[p.mode] || p.mode}
            </span>
            {p.llid && <small className="pon-side-llid">LLID {p.llid}</small>}
          </div>
        </div>

        <nav className="pon-nav">
          {navItems.map(({ id, label, Icon, dot, meta }) => (
            <button
              key={id}
              type="button"
              className="pon-nav-item"
              aria-current={section === id ? "page" : undefined}
              onClick={() => {
                setSection(id)
                window.scrollTo({ top: 0, behavior: "instant" })
              }}
            >
              <Icon size={16} />
              <span>{label}</span>
              {dot && <i className="pon-nav-dot" aria-label="有未保存更改" />}
              {meta && <em className="pon-nav-meta">{meta}</em>}
            </button>
          ))}
        </nav>

        <div className="pon-side-ops">
          <div className="pon-ops-label">光口运维</div>
          <button
            type="button"
            className="pon-op-btn"
            disabled={disabled}
            onClick={() =>
              trigger(
                "register",
                "重新注册光口",
                "将重新触发光口向 OLT 注册认证，期间宽带和 IPTV 会短暂中断数秒。",
                "重新注册",
              )
            }
          >
            <RefreshCw size={14} />
            重新注册
          </button>
          <button
            type="button"
            className="pon-op-btn"
            disabled={disabled}
            onClick={() =>
              trigger(
                "calibrate",
                "校准 BOSA 光模块",
                "将从出厂分区重新加载 BOSA 激光器校准参数并更新光模块 DDM 读数。",
                "立即校准",
              )
            }
          >
            <Wrench size={14} />
            校准 BOSA
          </button>
          <button
            type="button"
            className="pon-op-btn danger"
            disabled={disabled}
            onClick={() =>
              trigger(
                "reinit",
                "重初始化光口",
                "将重置 PON 硬件驱动与注册状态机，光口会完全断开并重新上线。",
                "确认重初始化",
                true,
              )
            }
          >
            <RotateCcw size={14} />
            重初始化
          </button>
        </div>
      </aside>

      <div className="pon-main">
        <div
          className={
            "pon-content" + (section === "flows" ? " pon-content-wide" : "")
          }
        >
          {section === "auth" && (
            <>
              <header className="pon-title">
                <h2>接入与认证</h2>
                <small>配置光口接入制式、运营商协议与 OLT 认证凭据。</small>
              </header>

              <RegistrationBar />

              <section className="pon-group">
                <h3>接入制式</h3>
                <div className="pon-field-row pon-row-top">
                  <span className="pon-label">
                    光口模式
                    <small>下行 / 上行</small>
                  </span>
                  <div className="pon-modes" role="group" aria-label="光口模式">
                    {Object.entries(modes).map(([id, text]) => (
                      <button
                        key={id}
                        type="button"
                        aria-pressed={cfg.mode === id}
                        onClick={() => set({ ...cfg, mode: id })}
                      >
                        <b>{text}</b>
                        <small>↓ {rates[id].replace("/", "/ ↑")}</small>
                      </button>
                    ))}
                  </div>
                </div>
                <div className="pon-field-row">
                  <span className="pon-label">运营商</span>
                  <Choices
                    value={cfg.operator_id}
                    items={operators}
                    set={(operator_id) => set({ ...cfg, operator_id })}
                  />
                </div>
                {!optical ? (
                  <>
                    <div className="pon-field-row">
                      <span className="pon-label">OAM 协议</span>
                      <Choices
                        value={cfg.oam_operator}
                        items={{ ctc: "CTC 扩展", standard: "标准协议" }}
                        set={(oam_operator) => set({ ...cfg, oam_operator })}
                      />
                    </div>
                    <div className="pon-field-row">
                      <span className="pon-label">EPON 认证模式</span>
                      <Choices
                        value={cfg.epon_auth_mode || "auto"}
                        items={eponAuthModes}
                        set={(v) =>
                          set({
                            ...cfg,
                            epon_auth_mode: v === "auto" ? "" : v,
                          })
                        }
                      />
                    </div>
                  </>
                ) : (
                  <>
                    <div className="pon-field-row">
                      <span className="pon-label">OMCC 版本</span>
                      <Choices
                        value={cfg.omcc_version || "default"}
                        items={omccVersions}
                        set={(v) =>
                          set({
                            ...cfg,
                            omcc_version: v === "default" ? "" : v,
                          })
                        }
                      />
                    </div>
                    <div className="pon-field-row">
                      <span className="pon-label">增强安全握手</span>
                      <Choices
                        value={cfg.enh_sec_mode || "default"}
                        items={enhSecModes}
                        set={(v) =>
                          set({
                            ...cfg,
                            enh_sec_mode: v === "default" ? "" : v,
                          })
                        }
                      />
                    </div>
                    <div className="pon-field-row">
                      <span className="pon-label">组播 GEM 准入</span>
                      <Choices
                        value={cfg.mcast_gem || "default"}
                        items={mcastGemModes}
                        set={(v) =>
                          set({
                            ...cfg,
                            mcast_gem: v === "default" ? "" : v,
                          })
                        }
                      />
                    </div>
                  </>
                )}
              </section>

              <section className="pon-group">
                <div className="pon-group-head">
                  <h3>认证凭据</h3>
                  <small>留空保留出厂值</small>
                </div>
                <form
                  className="pon-inputs"
                  autoComplete="off"
                  onSubmit={(e) => e.preventDefault()}
                >
                  <Field
                    label="LOID"
                    name="loid"
                    value={cfg.loid}
                    onChange={(e) => set({ ...cfg, loid: e.target.value })}
                  />
                  <Field
                    label="LOID 密码"
                    name="loid_password"
                    autoComplete="new-password"
                    secret
                    value={cfg.loid_password}
                    onChange={(e) =>
                      set({ ...cfg, loid_password: e.target.value })
                    }
                  />
                  <Field
                    label="序列号 SN"
                    name="serial_number"
                    placeholder={fac?.sn || "留空使用出厂 SN"}
                    value={cfg.serial_number}
                    onChange={(e) =>
                      set({ ...cfg, serial_number: e.target.value })
                    }
                  />
                  <Field
                    label="PON MAC"
                    name="pon_mac"
                    placeholder={fac?.mac || "留空使用出厂 MAC"}
                    value={cfg.pon_mac}
                    onChange={(e) => set({ ...cfg, pon_mac: e.target.value })}
                  />
                  {optical && (
                    <Field
                      label="PLOAM 密码"
                      name="ploam_password"
                      autoComplete="new-password"
                      secret
                      value={cfg.ploam_password}
                      onChange={(e) =>
                        set({ ...cfg, ploam_password: e.target.value })
                      }
                    />
                  )}
                </form>
              </section>
            </>
          )}

          {section === "spoof" && (
            <>
              <header className="pon-title">
                <h2>身份伪装与校准</h2>
                <small>
                  留空跟随设备出厂参数；仅在换猫防 OLT 校验或微调 DDM 光功率读数时填写。
                </small>
              </header>

              <section className="pon-group">
                <h3>ONU 身份伪装</h3>
                <form
                  className="pon-inputs"
                  autoComplete="off"
                  onSubmit={(e) => e.preventDefault()}
                >
                  <Field
                    label="Vendor ID"
                    name="vendor_id"
                    placeholder={fac?.vendor_id || "4 位字符，如 ZTEG"}
                    value={cfg.vendor_id || ""}
                    onChange={(e) => set({ ...cfg, vendor_id: e.target.value })}
                  />
                  <Field
                    label="设备型号"
                    name="equipment_id"
                    placeholder={fac?.model || "最多 20 字符"}
                    value={cfg.equipment_id || ""}
                    onChange={(e) =>
                      set({ ...cfg, equipment_id: e.target.value })
                    }
                  />
                  <Field
                    label="硬件版本"
                    name="hardware_version"
                    placeholder={fac?.hw_ver || "最多 14 字符"}
                    value={cfg.hardware_version || ""}
                    onChange={(e) =>
                      set({ ...cfg, hardware_version: e.target.value })
                    }
                  />
                  <Field
                    label="软件版本 A"
                    name="software_version_a"
                    placeholder="留空不修改"
                    value={cfg.software_version_a || ""}
                    onChange={(e) =>
                      set({ ...cfg, software_version_a: e.target.value })
                    }
                  />
                  <Field
                    label="软件版本 B"
                    name="software_version_b"
                    placeholder="留空不修改"
                    value={cfg.software_version_b || ""}
                    onChange={(e) =>
                      set({ ...cfg, software_version_b: e.target.value })
                    }
                  />
                  {!optical && (
                    <>
                      <Field
                        label="CTC OUI"
                        name="ctc_oui"
                        placeholder="6 位十六进制，如 111111"
                        value={cfg.ctc_oui || ""}
                        onChange={(e) =>
                          set({ ...cfg, ctc_oui: e.target.value })
                        }
                      />
                      <Field
                        label="EPON 短型号"
                        name="onu_model"
                        placeholder="最多 4 字符，如 769E"
                        value={cfg.onu_model || ""}
                        onChange={(e) =>
                          set({ ...cfg, onu_model: e.target.value })
                        }
                      />
                    </>
                  )}
                </form>
              </section>

              <section className="pon-group">
                <div className="pon-group-head">
                  <h3>光模块 DDM 功率偏移</h3>
                  <small>允许范围 -20 ~ +20 dB</small>
                </div>
                <form
                  className="pon-inputs"
                  autoComplete="off"
                  onSubmit={(e) => e.preventDefault()}
                >
                  <Field
                    label="RX 功率偏移 (dB)"
                    name="ddm_rx_offset"
                    placeholder="留空默认 0"
                    value={cfg.ddm_rx_offset || ""}
                    onChange={(e) =>
                      set({ ...cfg, ddm_rx_offset: e.target.value })
                    }
                  />
                  <Field
                    label="TX 功率偏移 (dB)"
                    name="ddm_tx_offset"
                    placeholder="留空默认 0"
                    value={cfg.ddm_tx_offset || ""}
                    onChange={(e) =>
                      set({ ...cfg, ddm_tx_offset: e.target.value })
                    }
                  />
                </form>
              </section>
            </>
          )}

          {section === "hardware" && (
            <>
              <header className="pon-title">
                <h2>物理层与硬件</h2>
                <small>
                  只读光口物理层锁定状态、BOSA 激光器校准与出厂固件身份。
                </small>
              </header>

              <section className="pon-group pon-kv-block">
                <h3>物理层与 BOSA 校准</h3>
                {sig ? (
                  <Rows items={phyItems} />
                ) : (
                  <small>正在读取物理层状态…</small>
                )}
              </section>

              <section className="pon-group pon-kv-block">
                <h3>出厂硬件身份</h3>
                {fac ? (
                  <Rows items={facItems} />
                ) : (
                  <small>正在读取出厂硬件信息…</small>
                )}
              </section>
            </>
          )}

          {section === "flows" && (
            <>
              <header className="pon-title">
                <h2>OLT 下发业务流</h2>
                <small>当前由 OLT 下发到本机光口的单播与组播流表规则。</small>
              </header>

              <section className="pon-group">
                <div className="scroll pon-table">
                  <table>
                    <thead>
                      <tr>
                        <th>业务类型</th>
                        <th>Alloc ID</th>
                        <th>GEM ID</th>
                        <th>UNI VLAN</th>
                        <th>ANI VLAN</th>
                        <th>VLAN 动作</th>
                        <th>P-bit</th>
                        <th>加密</th>
                      </tr>
                    </thead>
                    <tbody>
                      {flows.length ? (
                        flows.map((flow, i) => (
                          <tr key={i}>
                            <td>{flow.multicast ? "组播" : "单播"}</td>
                            <td className="mono">{flow.alloc_id || "—"}</td>
                            <td className="mono">{flow.gem_id || "—"}</td>
                            <td className="mono">{flow.uni_vid || "—"}</td>
                            <td className="mono">{flow.ani_vid || "—"}</td>
                            <td className="mono">{flow.vlan_act || "—"}</td>
                            <td className="mono">{flow.pbit_mask || "—"}</td>
                            <td>
                              <span className={flow.aes_enable ? "pon-ok" : ""}>
                                {flow.aes_enable ? "AES" : "明文"}
                              </span>
                            </td>
                          </tr>
                        ))
                      ) : (
                        <tr>
                          <td colSpan={8}>
                            {sig?.is_epon
                              ? "当前为 EPON / 10G-EPON 制式，业务由本地二层网桥与 OAM CTC 承载（无 GPON OMCI Alloc / GEM 流表）"
                              : "暂无 OLT 下发流表"}
                          </td>
                        </tr>
                      )}
                    </tbody>
                  </table>
                </div>
              </section>
            </>
          )}

          {dirty && (
            <div className="pon-dirty">
              <small>光口认证有未应用的变更</small>
              <Actions reset={() => set(initial)} preview={preview} />
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

export function Pon() {
  const {
    o: { pon },
  } = useDevice()
  const [detail, setDetail] = useState<PONDetail>()
  const [tick, bump] = useState(0)
  const refresh = useCallback(() => bump((v) => v + 1), [])

  useEffect(() => {
    const controller = new AbortController()
    api<PONDetail>("pon/status", undefined, controller.signal)
      .then(setDetail)
      .catch(() => {})
    return () => controller.abort()
  }, [tick, pon.online, pon.link_state, pon.auth_state, pon.llid])

  return (
    <Resource<PONConfig> path="pon">
      {(data) => (
        <PonWorkspace initial={data} detail={detail} onRefresh={refresh} />
      )}
    </Resource>
  )
}
