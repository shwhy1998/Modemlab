import { useEffect, useState } from "react"
import {
  Cpu,
  EthernetPort,
  Globe,
  Network,
  Pencil,
  Plus,
  SlidersHorizontal,
  Trash2,
  Tv,
  Waypoints,
} from "lucide-react"
import {
  Dialog,
  DialogContent,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog"
import { Button } from "@/components/ui/button"
import {
  Actions,
  api,
  Choices,
  errorText,
  Field,
  Modal,
  Resource,
  Toggle,
  useDevice,
  useSubTab,
} from "./shared"
import type {
  BridgeRule,
  BridgePageConfig,
  PortPHYConfig,
  PortPHYInfo,
} from "./types"
import { lanPorts, validateManagement, validateRoutes } from "./bridgeRules"
import "./bridge.css"

const bridgeTabs = ["channels", "ports", "offload", "mgmt"] as const
type BridgeTab = (typeof bridgeTabs)[number]

const kinds: Record<string, string> = {
  broadband: "宽带",
  iptv: "IPTV",
  custom: "自定义",
}
const tagging = { untagged: "无标签", vlan: "指定 VLAN" }
const kindOf = (b: BridgeRule) =>
  b.kind ||
  (b.mcast_vlan || b.name.includes("iptv")
    ? "iptv"
    : b.name === "br-lan"
      ? "broadband"
      : "custom")
const tag = (mode: string, id?: number) =>
  mode === "vlan" ? "VLAN " + (id || "—") : "无标签"

function Editor({
  index,
  port,
  bridges,
  save,
  close,
  onDelete,
}: {
  index: number
  port?: string
  bridges: BridgeRule[]
  save: (b: BridgeRule[]) => void
  close: () => void
  onDelete?: () => void
}) {
  const original = bridges[index]
  const [b, set] = useState<BridgeRule>(
    () =>
      original || {
        name: bridges.some((v) => v.name === "br-lan") ? "br-" : "br-lan",
        kind: "broadband",
        enabled: true,
        pon_mode: "vlan",
        lan_mode: "untagged",
        lan_ports: port ? [port] : [],
        igmp_snooping: false,
      },
  )
  const [seed] = useState(b)
  const patch = (p: Partial<BridgeRule>) => set({ ...b, ...p })
  const [multi, setMulti] = useState(!!b.mcast_vlan)
  const [confirmClose, setConfirmClose] = useState(false)
  const changed =
    JSON.stringify(seed) !== JSON.stringify(b) || !!seed.mcast_vlan !== multi
  const next = [...bridges]
  next[index] = b
  const badMTU =
    b.mtu !== undefined &&
    b.mtu !== 0 &&
    (!Number.isInteger(b.mtu) || b.mtu < 576 || b.mtu > 9000)
  const error =
    (multi && !b.mcast_vlan ? "请填写组播 VLAN" : "") ||
    (badMTU ? "MTU 应在 576 至 9000 之间" : "") ||
    validateRoutes(next)

  function vlan(label: string, key: "pon_vlan" | "lan_vlan" | "mcast_vlan") {
    return (
      <Field
        label={label}
        type="number"
        min={1}
        max={4094}
        placeholder="1 – 4094"
        value={b[key] ?? ""}
        onChange={(e) =>
          patch({ [key]: e.target.value ? Number(e.target.value) : undefined })
        }
      />
    )
  }
  function direction(side: "pon" | "lan") {
    const mode = side === "pon" ? "pon_mode" : "lan_mode",
      vid = side === "pon" ? "pon_vlan" : "lan_vlan"
    return (
      <div className="br-pair">
        <div>
          <div className="mb-2 font-medium">
            {side === "pon" ? "光口入站" : "网口出站"}
          </div>
          <Choices
            items={tagging}
            value={b[mode] || "untagged"}
            set={(v) => {
              if (side === "pon" && v === "untagged") {
                setMulti(false)
                patch({
                  pon_mode: v,
                  pon_vlan: undefined,
                  mcast_vlan: undefined,
                })
              } else patch({ [mode]: v, [vid]: undefined })
            }}
          />
        </div>
        {b[mode] === "vlan" &&
          vlan(side === "pon" ? "入站 VLAN" : "出站 VLAN", vid)}
      </div>
    )
  }
  const cancel = () => {
    if (changed) setConfirmClose(true)
    else close()
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) cancel()
      }}
    >
      <DialogContent className="br-drawer" data-ml-dirty={changed || undefined}>
        <div>
          <DialogTitle>{original ? "编辑通道" : "新增通道"}</DialogTitle>
          <DialogDescription>
            保存到草稿后，可集中预览所有变更。
          </DialogDescription>
        </div>
        <div className="br-drawer-body grid gap-4 min-w-0">
          <Choices
            items={kinds}
            value={kindOf(b)}
            set={(kind) => patch({ kind })}
          />
          <Field
            label="网桥名称"
            value={b.name}
            disabled={original?.name === "br-lan"}
            maxLength={15}
            onChange={(e) => patch({ name: e.target.value.trim() })}
          />
          {direction("pon")}
          {b.pon_mode === "vlan" && (
            <>
              <Toggle
                label="独立组播 VLAN"
                hint="自动隔离单播与组播，防止回流"
                value={multi}
                set={(v) => {
                  setMulti(v)
                  patch({ mcast_vlan: undefined })
                }}
              />
              {multi && vlan("组播 VLAN", "mcast_vlan")}
            </>
          )}
          {direction("lan")}
          <div className="grid grid-cols-4 gap-2">
            {lanPorts.map((p, i) => {
              const on = b.lan_ports.includes(p)
              return (
                <button
                  className="br-port"
                  key={p}
                  aria-pressed={on}
                  onClick={() =>
                    patch({
                      lan_ports: on
                        ? b.lan_ports.filter((v) => v !== p)
                        : [...b.lan_ports, p].sort(),
                    })
                  }
                >
                  <EthernetPort size={20} />
                  {p.toUpperCase()}
                  <small>{i ? "1G" : "2.5G"}</small>
                </button>
              )
            })}
          </div>
          <div className="grid gap-3 border-t border-[var(--line)] pt-3.5">
            <Field
              label="MTU（可选）"
              type="number"
              min={576}
              max={9000}
              placeholder="默认 1500（RFC 4638 可填 1508）"
              value={b.mtu ?? ""}
              onChange={(e) =>
                patch({
                  mtu: e.target.value ? Number(e.target.value) : undefined,
                })
              }
            />
            {b.name === "br-lan" && (
              <Field
                label="自定义网桥 MAC（可选）"
                placeholder="留空使用出厂 MAC（如 AA:BB:CC:DD:EE:FF）"
                value={b.mac_addr ?? ""}
                onChange={(e) =>
                  patch({ mac_addr: e.target.value.trim() || undefined })
                }
              />
            )}
          </div>
          <Toggle
            label="IGMP Snooping"
            value={b.igmp_snooping}
            set={(v) => patch({ igmp_snooping: v })}
          />
          {error && (
            <p role="alert" className="warning">
              {error}
            </p>
          )}
        </div>
        <div className="br-foot">
          {onDelete && (
            <Button
              variant="ghost"
              className="text-destructive mr-auto"
              onClick={onDelete}
            >
              删除通道
            </Button>
          )}
          <Button variant="outline" onClick={cancel}>
            取消
          </Button>
          <Button disabled={!!error || !changed} onClick={() => save(next)}>
            保存到草稿
          </Button>
        </div>
      </DialogContent>
      {confirmClose && (
        <Modal
          title="放弃本次通道编辑？"
          description="当前抽屉内的修改尚未保存到草稿，关闭后将丢失。"
          close={() => setConfirmClose(false)}
        >
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => setConfirmClose(false)}>
              继续编辑
            </Button>
            <Button
              variant="destructive"
              onClick={() => {
                setConfirmClose(false)
                close()
              }}
            >
              放弃并关闭
            </Button>
          </div>
        </Modal>
      )}
    </Dialog>
  )
}

function pauseLabel(port: PortPHYInfo) {
  if (!port.pause_known) return "未知"
  if (port.pause_rx !== port.pause_tx) return port.pause_rx ? "仅接收" : "仅发送"
  return port.pause ? "开" : "关"
}

function PHYModal({
  port,
  close,
}: {
  port: PortPHYInfo
  close: () => void
}) {
  const { plan } = useDevice()
  const [cfg, setCfg] = useState<PortPHYConfig>({
    name: port.name,
    autoneg: port.autoneg,
    speed_mbps: port.autoneg ? 0 : port.speed_mbps || port.max_mbps,
    eee: port.eee,
    pause: port.pause,
  })
  const speedChoices: Record<string, string> =
    port.max_mbps >= 2500
      ? { "2500": "2.5G", "1000": "1G", "100": "100M" }
      : { "1000": "1G", "100": "100M" }
  const initialSpeed = port.autoneg ? 0 : port.speed_mbps || port.max_mbps
  const changed =
    cfg.autoneg !== port.autoneg ||
    (!cfg.autoneg && cfg.speed_mbps !== initialSpeed) ||
    cfg.eee !== port.eee ||
    cfg.pause !== port.pause

  return (
    <Dialog open onOpenChange={(open) => !open && close()}>
      <DialogContent className="br-drawer" data-ml-dirty={changed || undefined}>
        <div>
          <DialogTitle>{port.name.toUpperCase()} 物理层参数</DialogTitle>
          <DialogDescription>
            {port.driver || "以太网 PHY"} · 实时下发 ethtool 参数。
          </DialogDescription>
        </div>
        <div className="br-drawer-body grid gap-4 min-w-0">
          <Toggle
            label="自动协商 (Auto-Negotiation)"
            hint="推荐开启；仅在与特定交换机/光模块兼容性排查时手动锁速"
            value={cfg.autoneg}
            set={(autoneg) =>
              setCfg({
                ...cfg,
                autoneg,
                speed_mbps: autoneg ? 0 : cfg.speed_mbps || port.max_mbps,
              })
            }
          />
          {!cfg.autoneg && (
            <div>
              <div className="mb-2 font-medium text-[13px]">强制全双工速率</div>
              <Choices
                items={speedChoices}
                value={String(cfg.speed_mbps || port.max_mbps)}
                set={(v) => setCfg({ ...cfg, speed_mbps: Number(v) })}
              />
            </div>
          )}
          {port.eee_known ? <Toggle
            label="EEE 节能以太网"
            hint="关闭可避免部分 2.5G 网卡唤醒抖动或降速"
            value={cfg.eee}
            set={(eee) => setCfg({ ...cfg, eee })}
          /> : <small>无法读取 EEE 状态，保留原设置。</small>}
          {port.pause_known ? <Toggle
            label="流控帧 (Pause RX/TX)"
            hint={`当前流控：${pauseLabel(port)}。不切换时保留原有收发设置。`}
            value={cfg.pause}
            set={(pause) => setCfg({ ...cfg, pause })}
          /> : <small>无法读取流控状态，保留原设置。</small>}
        </div>
        <div className="br-foot">
          <Button variant="outline" onClick={close}>
            取消
          </Button>
          <Button
            disabled={!changed}
            onClick={() => {
              close()
              plan("ports/phy", { config: cfg }, `${port.name.toUpperCase()} 物理层`)
            }}
          >
            预览变更
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}

function Channels({ initial }: { initial: BridgePageConfig }) {
  const { o, plan, busy, pending } = useDevice()
  const [tab, setTab] = useSubTab<BridgeTab>("bridge", bridgeTabs, "channels")
  const [cfg, set] = useState(initial)
  const [port, setPort] = useState<string>()
  const [editing, edit] = useState<number>()
  const [removing, remove] = useState<number>()

  // Live PHY state via ethtool API
  const [phyPorts, setPhyPorts] = useState<PortPHYInfo[]>([])
  const [phyEditing, setPhyEditing] = useState<PortPHYInfo>()
  const [phyTick, setPhyTick] = useState(0)
  const [phyState, setPhyState] = useState<"loading" | "ready" | "error">("loading")

  function switchTab(next: BridgeTab) {
    setTab(next)
    window.scrollTo({ top: 0, behavior: "instant" })
  }

  useEffect(() => {
    if (tab !== "ports") return
    const controller = new AbortController()
    setPhyState("loading")
    setPhyPorts([])
    api<{ ports: PortPHYInfo[] }>("ports/phy", undefined,
      AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]))
      .then((res) => {
        if (controller.signal.aborted) return
        setPhyPorts(res.ports || [])
        setPhyState(res.ports?.length ? "ready" : "error")
      })
      .catch(() => {
        if (!controller.signal.aborted) setPhyState("error")
      })
    return () => controller.abort()
  }, [tab, phyTick])

  const { bridges, management: m, offload } = cfg
  const { ppu } = o
  const error = validateManagement(cfg) || validateRoutes(bridges)
  const channelsDirty =
    JSON.stringify(bridges) !== JSON.stringify(initial.bridges)
  const offloadDirty =
    JSON.stringify(offload) !== JSON.stringify(initial.offload)
  const mgmtDirty =
    JSON.stringify(m) !== JSON.stringify(initial.management)
  const dirty = channelsDirty || offloadDirty || mgmtDirty

  const onlineLan = (o.ports || []).filter(
    (p) => p.role === "lan" && p.up,
  ).length



  return (
    <div className="ml-pane" data-ml-dirty={dirty || undefined}>
      <aside className="ml-pane-side" aria-label="通道转发导航">
        <div className="ml-pane-head">
          <h1>通道转发</h1>
          <div className="ml-pane-status">
            <span
              className={
                ppu.d13u_armed || ppu.ppu_armed ? "ml-pane-ok" : "ml-pane-warn"
              }
            >
              {ppu.d13u_armed
                ? "D13U 硬件直通"
                : ppu.ppu_armed
                  ? "PPU 硬件直通"
                  : "软件桥接"}
            </span>
            <span className="ml-pane-sub">
              {bridges.length} 条通道 · {onlineLan}/4 网口在线
            </span>
          </div>
        </div>

        <nav className="ml-pane-nav">
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "channels" ? "page" : undefined}
            onClick={() => switchTab("channels")}
          >
            <Waypoints size={16} />
            <span>业务通道</span>
            {channelsDirty ? (
              <span className="ml-pane-dot" aria-label="有未保存修改" />
            ) : (
              <em className="ml-pane-meta">{bridges.length}</em>
            )}
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "ports" ? "page" : undefined}
            onClick={() => switchTab("ports")}
          >
            <EthernetPort size={16} />
            <span>物理网口与 PHY</span>
            <em className="ml-pane-meta">{onlineLan}/4</em>
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "offload" ? "page" : undefined}
            onClick={() => switchTab("offload")}
          >
            <Cpu size={16} />
            <span>硬件卸载 (PPU)</span>
            {offloadDirty && (
              <span className="ml-pane-dot" aria-label="有未保存修改" />
            )}
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "mgmt" ? "page" : undefined}
            onClick={() => switchTab("mgmt")}
          >
            <Globe size={16} />
            <span>管理入口</span>
            {mgmtDirty && (
              <span className="ml-pane-dot" aria-label="有未保存修改" />
            )}
          </button>
        </nav>

        <div className="ml-pane-ops">
          <span className="ml-pane-ops-label">快捷操作</span>
          <button
            type="button"
            className="ml-pane-op"
            disabled={busy}
            onClick={() => {
              setTab("channels")
              setPort(undefined)
              edit(bridges.length)
            }}
          >
            <Plus size={14} />
            <span>新增业务通道</span>
          </button>
        </div>
      </aside>

      <div className="ml-pane-main">
        {tab === "channels" && (
          <div className="ml-pane-content ml-pane-wide">
            <header className="ml-pane-title">
              <div>
                <h2>业务通道</h2>
                <small>
                  管理光口到网口的二层直通网桥、VLAN 映射、MTU 与组播隔离规则。
                </small>
              </div>
              <Button
                size="sm"
                onClick={() => {
                  setPort(undefined)
                  edit(bridges.length)
                }}
              >
                <Plus />
                新增通道
              </Button>
            </header>

            <section className="ml-pane-group first">
              <div className="scroll br-list br-channels-table">
                <table aria-label="业务通道">
                  <thead>
                    <tr>
                      {[
                        "业务",
                        "网桥",
                        "光口入站",
                        "组播 VLAN",
                        "网口出站",
                        "关联端口",
                        "转发方式",
                        "操作",
                      ].map((col) => (
                        <th scope="col" key={col}>{col}</th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {bridges.length === 0 && (
                      <tr>
                        <td
                          colSpan={8}
                          className="text-center text-muted-foreground"
                        >
                          暂无业务通道
                        </td>
                      </tr>
                    )}
                    {bridges.map((b, i) => {
                      const kind = kindOf(b),
                        Icon =
                          kind === "iptv"
                            ? Tv
                            : kind === "broadband"
                              ? Globe
                              : Network
                      const slot = ppu.slots?.find(
                        (s) => s.bridge === b.name && s.mode !== "local",
                      )
                      const changed = !initial.bridges.some(
                        (v) => JSON.stringify(v) === JSON.stringify(b),
                      )
                      return (
                        <tr key={b.name} onClick={() => edit(i)} className={kind}>
                          <td>
                            <button
                              className="br-name"
                              aria-label={"查看 " + b.name}
                            >
                              <Icon size={16} />
                              {kinds[kind] || "自定义"}
                            </button>
                          </td>
                          <td>
                            <code>{b.name}</code>
                          </td>
                          <td data-label="光口入站">
                            <code>{tag(b.pon_mode, b.pon_vlan)}</code>
                          </td>
                          <td data-label="组播 VLAN">
                            <code>{b.mcast_vlan || "—"}</code>
                          </td>
                          <td data-label="网口出站">
                            <code>{tag(b.lan_mode, b.lan_vlan)}</code>
                          </td>
                          <td className="br-bound-ports" data-label="关联端口">
                            <code>{b.lan_ports.join(" · ").toUpperCase()}</code>
                          </td>
                          <td>
                            <span
                              className={
                                changed
                                  ? "ml-pill-warn"
                                  : slot
                                    ? "ml-pill-ok"
                                    : "ml-pill-muted"
                              }
                              title={slot ? "PPU 槽位 " + slot.index : undefined}
                            >
                              {changed
                                ? "待应用"
                                : slot
                                  ? "硬件直通"
                                  : "软件桥接"}
                            </span>
                          </td>
                          <td className="br-row-actions" onClick={(e) => e.stopPropagation()}>
                            <Button
                              variant="ghost"
                              size="icon"
                              aria-label={"编辑 " + b.name}
                              onClick={() => edit(i)}
                            >
                              <Pencil />
                            </Button>
                            <Button
                              variant="ghost"
                              size="icon"
                              aria-label={"删除 " + b.name}
                              disabled={b.name === "br-lan"}
                              onClick={() => remove(i)}
                            >
                              <Trash2 />
                            </Button>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            </section>
          </div>
        )}

        {tab === "ports" && (
          <div className="ml-pane-content ml-pane-wide">
            <header className="ml-pane-title">
              <div>
                <h2>物理网口与 PHY</h2>
                <small>
                  链路和速率随总览更新。手动刷新可读取 PHY 参数与错包、丢包计数。
                </small>
              </div>
              <Button variant="outline" size="sm" disabled={phyState === "loading" || busy}
                onClick={() => setPhyTick((v) => v + 1)}>
                {phyState === "loading" ? "读取中…" : "刷新 PHY"}
              </Button>
            </header>
            {phyState === "error" && <p role="alert" className="warning">PHY 读取失败，请刷新重试。</p>}
            {dirty && <p className="warning">请先应用或还原通道转发草稿，再调整网口参数。</p>}

            <section className="ml-pane-group first">
              <div className="scroll br-list br-ports-table">
                <table aria-label="物理网口与 PHY">
                  <thead>
                    <tr>
                      {[
                        "物理端口",
                        "链路状态",
                        "协商速率",
                        "EEE / 流控",
                        "绑定业务",
                        "错包 / 丢包",
                        "PHY",
                      ].map((k) => (
                        <th scope="col" key={k}>{k}</th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {lanPorts.map((id) => {
                      const ovPort = o.ports?.find((v) => v.name === id)
                      const phy = phyPorts.find((v) => v.name === id)
                      const up = ovPort?.up ?? phy?.link_up
                      const speed = ovPort?.speed_mbps ?? phy?.speed_mbps ?? 0
                      const assigned = bridges.filter((b) =>
                        b.lan_ports.includes(id),
                      )
                      const errs =
                        (phy?.rx_errors || 0) + (phy?.tx_errors || 0)
                      const drops =
                        (phy?.rx_dropped || 0) + (phy?.tx_dropped || 0)
                      return (
                        <tr key={id}>
                          <td>
                            <div className="br-name">
                              <EthernetPort
                                size={17}
                                className={up ? "br-live" : ""}
                              />
                              <div>
                                <code>{id.toUpperCase()}</code>
                                <small className="block text-[11px]">
                                  {id === "lan1" ? "2.5G · RTL8221B" : "1G · GE"}
                                </small>
                              </div>
                            </div>
                          </td>
                          <td>
                            <span className={up ? "ml-pill-ok" : "ml-pill-muted"}>
                              {up == null ? "—" : up ? "已连接" : "未连接"}
                            </span>
                          </td>
                          <td>
                            <code>
                              {up && speed
                                ? speed >= 1000
                                  ? `${speed / 1000} GbE${phy?.autoneg_known && !phy.autoneg ? " (锁定)" : ""}`
                                  : `${speed} Mbps${phy?.autoneg_known && !phy.autoneg ? " (锁定)" : ""}`
                                : "—"}
                            </code>
                          </td>
                          <td className="br-port-mode">
                            <small className="mono">
                              {phy
                                ? `EEE ${phy.eee_known ? (phy.eee ? "开" : "关") : "未知"} · 流控 ${pauseLabel(phy)}`
                                : "—"}
                            </small>
                          </td>
                          <td className="br-assigned">
                            {assigned.length ? (
                              <div className="flex flex-wrap gap-1.5">
                                {assigned.map((b) => (
                                  <button
                                    className="br-link"
                                    key={b.name}
                                    onClick={() => {
                                      setTab("channels")
                                      edit(bridges.indexOf(b))
                                    }}
                                  >
                                    {kinds[kindOf(b)]}
                                    {b.lan_mode === "vlan"
                                      ? ` · VLAN ${b.lan_vlan}`
                                      : ` · ${b.name}`}
                                  </button>
                                ))}
                              </div>
                            ) : (
                              <button
                                type="button"
                                className="br-link"
                                onClick={() => {
                                  setPort(id)
                                  edit(bridges.length)
                                }}
                              >
                                + 绑定通道
                              </button>
                            )}
                          </td>
                          <td className="br-counters" data-label="错包 / 丢包">
                            <code className={errs > 0 ? "warning" : ""}>
                              {phy ? `${errs} / ${drops}` : "—"}
                            </code>
                          </td>
                          <td className="br-row-actions">
                            <Button
                              variant="ghost"
                              size="sm"
                              title={`调整 ${id.toUpperCase()} 物理层参数`}
                              disabled={!phy?.autoneg_known || dirty || o.readonly || pending || busy}
                              onClick={() => phy && setPhyEditing(phy)}
                            >
                              <SlidersHorizontal size={14} />
                              调整
                            </Button>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            </section>
          </div>
        )}

        {tab === "offload" && (
          <div className="ml-pane-content">
            <header className="ml-pane-title">
              <div>
                <h2>硬件卸载 (PPU / ZFP V4.0)</h2>
                <small>
                  配置 npu_pon 二层无标签直通开关并查看当前硬件卸载槽位，完整硬件自检已统一归口至「诊断与日志 · PPU 硬件转发」。
                </small>
              </div>
            </header>

            <section className="ml-pane-group first">
              <div className="stats">
                <div>
                  <small>引擎状态</small>
                  <strong>
                    {ppu.d13u_armed
                      ? "D13U 就绪"
                      : ppu.ppu_armed
                        ? "PPU 就绪"
                        : "未就绪"}
                  </strong>
                </div>
                <div>
                  <small>VID 键</small>
                  <strong>{ppu.vid_key_active ? "已启用" : "未启用"}</strong>
                </div>
                <div>
                  <small>硬件槽位</small>
                  <strong>{ppu.slots?.length || 0} 个</strong>
                </div>
                <div>
                  <small>表项溢出</small>
                  <strong>{ppu.ovf}</strong>
                </div>
              </div>
            </section>

            <section className="ml-pane-group">
              <h3>无标签直通参数</h3>
              <Toggle
                label="EPON 无标签直通 (l2br_epon_untagged)"
                hint="上海电信等 10G-EPON 无 VLAN 标签 PPPoE 桥接需开启以命中硬件卸载"
                value={offload.epon_untagged}
                set={(v) =>
                  set({ ...cfg, offload: { ...offload, epon_untagged: v } })
                }
              />
              <Toggle
                label="GPON 无标签直通 (l2br_gpon_untagged)"
                hint="XG-PON / GPON 无标签业务桥接硬件直通开关"
                value={offload.gpon_untagged}
                set={(v) =>
                  set({ ...cfg, offload: { ...offload, gpon_untagged: v } })
                }
              />
            </section>

            <section className="ml-pane-group">
              <div className="ml-pane-group-head">
                <h3>PPU 硬件槽位表</h3>
                <small>当前由内核 npu_pon 实时同步</small>
              </div>
              <div className="scroll">
                <table>
                  <thead>
                    <tr>
                      <th>槽位</th>
                      <th>网桥</th>
                      <th>模式</th>
                      <th>PON 接口</th>
                      <th>LAN 接口</th>
                      <th>硬件 FDB</th>
                    </tr>
                  </thead>
                  <tbody>
                    {!ppu.slots?.length && (
                      <tr>
                        <td
                          colSpan={6}
                          className="text-center text-muted-foreground"
                        >
                          暂无活跃硬件槽位
                        </td>
                      </tr>
                    )}
                    {ppu.slots?.map((sl) => (
                      <tr key={sl.index}>
                        <td>
                          <code>#{sl.index}</code>
                        </td>
                        <td>
                          <code>{sl.bridge}</code>
                        </td>
                        <td>
                          <code>{sl.mode}</code>
                        </td>
                        <td>
                          <code>{sl.pon_dev || "—"}</code>
                        </td>
                        <td>
                          <code>{sl.lan_dev || "—"}</code>
                        </td>
                        <td>
                          <code>
                            {sl.fdb_hw} / {sl.fdb_sw}
                          </code>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>

          </div>
        )}

        {tab === "mgmt" && (
          <div className="ml-pane-content ml-pane-form">
            <header className="ml-pane-title">
              <div>
                <h2>管理入口</h2>
                <small>
                  固定挂载在 br-lan（DHCP 与 RA 已禁用），修改 IP 后 60
                  秒内未确认将自动回滚。
                </small>
              </div>
            </header>

            <section className="ml-pane-group first">
              <h3>静态管理地址</h3>
              <div className="grid gap-3">
                <Field
                  label="管理 IP 地址"
                  value={m.ip_addr}
                  onChange={(e) =>
                    set({
                      ...cfg,
                      management: { ...m, ip_addr: e.target.value.trim() },
                    })
                  }
                />
                <Field
                  label="子网掩码"
                  value={m.netmask}
                  onChange={(e) =>
                    set({
                      ...cfg,
                      management: { ...m, netmask: e.target.value.trim() },
                    })
                  }
                />
                <Field
                  label="默认网关（可选）"
                  placeholder="留空不设网关；指向主路由可支持跨网段访问"
                  value={m.gateway || ""}
                  onChange={(e) =>
                    set({
                      ...cfg,
                      management: {
                        ...m,
                        gateway: e.target.value.trim() || undefined,
                      },
                    })
                  }
                />
                <Field
                  label="DNS 服务器（可选）"
                  placeholder="如 192.168.1.2（用于局域网 NTP 域名解析）"
                  value={m.dns || ""}
                  onChange={(e) =>
                    set({
                      ...cfg,
                      management: {
                        ...m,
                        dns: e.target.value.trim() || undefined,
                      },
                    })
                  }
                />
              </div>
            </section>
          </div>
        )}

        {dirty && (
          <div
            className={
              tab === "channels" || tab === "ports"
                ? "ml-pane-content ml-pane-wide"
                : "ml-pane-content"
            }
          >
            <div className="ml-pane-dirty">
              {error ? (
                <p role="alert" className="warning mr-auto">
                  {error}
                </p>
              ) : (
                <small>通道转发有未应用的草稿变更</small>
              )}
              <Actions
                disabled={!!error}
                reset={() => set(initial)}
                preview={() => plan("bridge", { config: cfg }, "通道转发")}
              />
            </div>
          </div>
        )}
      </div>

      {editing !== undefined && (
        <Editor
          index={editing}
          port={port}
          bridges={bridges}
          save={(next) => {
            set({ ...cfg, bridges: next })
            setPort(undefined)
            edit(undefined)
          }}
          close={() => {
            setPort(undefined)
            edit(undefined)
          }}
          onDelete={
            bridges[editing] && bridges[editing].name !== "br-lan"
              ? () => {
                  const target = editing
                  setPort(undefined)
                  edit(undefined)
                  remove(target)
                }
              : undefined
          }
        />
      )}
      {phyEditing && (
        <PHYModal
          port={phyEditing}
          close={() => setPhyEditing(undefined)}
        />
      )}
      {removing !== undefined && (
        <Modal
          title={"删除 " + bridges[removing].name + "？"}
          description="应用变更后，将停止该通道的业务转发。"
          close={() => remove(undefined)}
        >
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={() => remove(undefined)}>
              取消
            </Button>
            <Button
              variant="destructive"
              onClick={() => {
                set({
                  ...cfg,
                  bridges: bridges.filter((_, i) => i !== removing),
                })
                remove(undefined)
              }}
            >
              从草稿删除
            </Button>
          </div>
        </Modal>
      )}
    </div>
  )
}

export function Bridge() {
  return (
    <Resource<BridgePageConfig> path="bridge">
      {(initial) => (
        <Channels initial={{ ...initial, bridges: initial.bridges || [] }} />
      )}
    </Resource>
  )
}
