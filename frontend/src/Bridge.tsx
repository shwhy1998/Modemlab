import { useEffect, useRef, useState } from "react"
import {
  Cpu,
  EthernetPort,
  Globe,
  Network,
  Pencil,
  Plus,
  RefreshCw,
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

const bridgeTabs = ["channels", "ports", "offload"] as const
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
            编辑完成后，在通道列表统一保存并应用。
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
  return port.pause ? "双向" : "关闭"
}

function linkRate(speed: number) {
  return speed >= 1000 ? `${speed / 1000} GbE` : speed > 0 ? `${speed} Mbps` : "—"
}

function UnavailablePHY({ label }: { label: string }) {
  return (
    <div className="phy-unavailable">
      <div>{label}<small>未读取到状态，将保留原设置。</small></div>
      <span>不可用</span>
    </div>
  )
}

function PHYModal({
  port,
  close,
}: {
  port: PortPHYInfo
  close: () => void
}) {
  const { saveConfig, o, busy, pending, offline } = useDevice()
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
      <DialogContent className="phy-dialog" data-ml-dirty={changed || undefined}>
        <div className="phy-heading">
          <span className={port.link_up ? "phy-icon online" : "phy-icon"}><EthernetPort size={22} /></span>
          <div>
            <DialogTitle>{port.name.toUpperCase()} 网口设置</DialogTitle>
            <DialogDescription>{port.driver || "以太网 PHY"}</DialogDescription>
          </div>
        </div>
        <div className="phy-summary">
          <span className={port.link_up ? "phy-state online" : "phy-state"}>
            {port.link_up ? "已连接" : "未连接"}
          </span>
          <span>{port.link_up ? linkRate(port.speed_mbps) + (port.autoneg ? "" : " · 锁定") : "最高 " + linkRate(port.max_mbps)}</span>
          {port.link_up && port.duplex && /^(half|full)$/i.test(port.duplex) &&
            <span>{port.duplex.toLowerCase() === "full" ? "全双工" : "半双工"}</span>}
        </div>
        <div className="phy-fields">
          <div>
            <Toggle
              label="自动协商"
              hint={cfg.autoneg ? "与对端自动选择合适的速率和双工模式。" : "请确保对端支持所选的全双工速率。"}
              value={cfg.autoneg}
              set={(autoneg) => setCfg({
                ...cfg, autoneg, speed_mbps: autoneg ? 0 : cfg.speed_mbps || port.max_mbps,
              })}
            />
            {!cfg.autoneg && (
              <div className="phy-rate">
                <span>固定速率</span>
                <Choices items={speedChoices} value={String(cfg.speed_mbps || port.max_mbps)}
                  set={(v) => setCfg({ ...cfg, speed_mbps: Number(v) })} />
              </div>
            )}
          </div>
          {port.eee_known ? (
            <Toggle label="节能以太网（EEE）" hint="链路空闲时降低功耗。"
              value={cfg.eee} set={(eee) => setCfg({ ...cfg, eee })} />
          ) : <UnavailablePHY label="节能以太网（EEE）" />}
          {port.pause_known ? (
            <Toggle label="流量控制"
              hint={cfg.pause !== port.pause ? (cfg.pause ? "将同时开启接收与发送。" : "将同时关闭接收与发送。")
                : "当前：" + pauseLabel(port) + "。切换后同时调整接收与发送。"}
              value={cfg.pause} set={(pause) => setCfg({ ...cfg, pause })} />
          ) : <UnavailablePHY label="流量控制" />}
        </div>
        <div className="phy-footer">
          <Button variant="outline" onClick={close}>
            取消
          </Button>
          <Button
            disabled={!changed || o.readonly || busy || pending || offline}
            onClick={() => {
              close()
              saveConfig("ports/phy", { config: cfg }, `${port.name.toUpperCase()} 物理层`)
            }}
          >
            保存并应用
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}

// Both pages use a full bridge payload. Merge only the edited section into
// a fresh device read, never the other page's draft or a cached response.
export function useBridgeSave() {
  const { saveConfig, notify } = useDevice()
  const [reading, wait] = useState(false)
  const request = useRef<AbortController | null>(null)
  useEffect(() => () => request.current?.abort(), [])

  async function save(title: string, changes: Partial<BridgePageConfig>) {
    if (request.current) return
    const controller = new AbortController()
    request.current = controller
    wait(true)
    try {
      const current = await api<BridgePageConfig>("bridge", undefined,
        AbortSignal.any([controller.signal, AbortSignal.timeout(15000)]))
      if (!controller.signal.aborted)
        saveConfig("bridge", { config: { ...current, ...changes }, management_only: !!changes.management }, title)
    } catch (e) {
      if (!controller.signal.aborted) notify(errorText(e))
    } finally {
      request.current = null
      if (!controller.signal.aborted) wait(false)
    }
  }
  return { save, reading }
}

function Channels({ initial }: { initial: BridgePageConfig }) {
  const { o, busy, pending, offline } = useDevice()
  const { save, reading } = useBridgeSave()
  const [tab, setTab] = useSubTab<BridgeTab>("bridge", bridgeTabs, "channels")
  const [draft, set] = useState<Partial<Pick<BridgePageConfig, "bridges" | "offload">>>({})
  const cfg = { ...initial, ...draft }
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

  const { bridges, offload } = cfg
  const { ppu } = o
  const error = validateManagement(cfg) || validateRoutes(bridges)
  const channelsDirty =
    JSON.stringify(bridges) !== JSON.stringify(initial.bridges)
  const offloadDirty =
    JSON.stringify(offload) !== JSON.stringify(initial.offload)
  const dirty = channelsDirty || offloadDirty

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
              <div className="scroll br-channels-table">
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
                  链路实时更新，手动刷新可获取 PHY 参数和错包、丢包计数。
                </small>
              </div>
              <Button variant="outline" size="sm" disabled={phyState === "loading" || busy}
                onClick={() => setPhyTick((v) => v + 1)}>
                <RefreshCw size={14} />{phyState === "loading" ? "读取中…" : "刷新 PHY"}
              </Button>
            </header>
            {phyState === "error" && <p role="alert" className="warning">PHY 读取失败，请刷新重试。</p>}
            {dirty && <p className="warning">请先保存通道转发变更，再调整网口参数。</p>}

            <section className="ml-pane-group first">
              <div className="scroll br-ports-table">
                <table aria-label="物理网口与 PHY">
                  <thead>
                    <tr>
                      {[
                        "网口", "链路", "绑定业务", "EEE", "流控", "错包 / 丢包", "PHY",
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
                              <span className={up ? "phy-icon online" : "phy-icon"}><EthernetPort size={19} /></span>
                              <div>
                                <strong>{id.toUpperCase()}</strong>
                                <small title={phy?.driver}>{id === "lan1" ? "最高 2.5G" : "最高 1G"}</small>
                              </div>
                            </div>
                          </td>
                          <td className="phy-link">
                            <span className={up ? "phy-state online" : "phy-state"}>
                              {up == null ? "未知" : up ? "已连接" : "未连接"}
                            </span>
                          </td>
                          <td className="br-assigned">
                            {assigned.length ? (
                              <div className="phy-services">
                                {assigned.map((b) => {
                                  const kind = kindOf(b)
                                  const name = kind === "custom" ? b.name.replace(/^br-/, "") || "自定义" : kinds[kind] || kind
                                  const Icon = kind === "iptv" ? Tv : kind === "broadband" ? Globe : Network
                                  return (
                                    <button type="button" className={"phy-service " + kind} key={b.name}
                                      aria-label={"编辑" + name + "业务"}
                                      onClick={() => { setTab("channels"); edit(bridges.indexOf(b)) }}>
                                      <Icon size={14} />{name}
                                    </button>
                                  )
                                })}
                              </div>
                            ) : (
                              <button type="button" className="phy-add"
                                onClick={() => { setPort(id); edit(bridges.length) }}>
                                <Plus size={14} />绑定业务
                              </button>
                            )}
                          </td>
                          <td data-label="EEE" className="phy-eee">
                            {phy?.eee_known ? (phy.eee ? "开启" : "关闭") : <span title="未读取到 EEE 状态" className="phy-na">—</span>}
                          </td>
                          <td data-label="流控" className="phy-pause">
                            {phy?.pause_known ? pauseLabel(phy) : <span className="phy-na">—</span>}
                          </td>
                          <td className="br-counters" data-label="错包 / 丢包">
                            {phy ? <><span className={errs ? "phy-count" : ""}>{errs}</span>
                              <span className="phy-divider"> / </span>
                              <span className={drops ? "phy-count" : ""}>{drops}</span></> : "—"}
                          </td>
                          <td className="br-row-actions">
                            <Button
                              variant="ghost"
                              size="sm"
                              aria-label={`设置 ${id.toUpperCase()} PHY`}
                              disabled={!phy?.autoneg_known || dirty || o.readonly || pending || busy || offline}
                              onClick={() => phy && setPhyEditing({ ...phy, link_up: !!up, speed_mbps: speed })}
                            >
                              <SlidersHorizontal size={14} />设置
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
                  set({ ...draft, offload: { ...offload, epon_untagged: v } })
                }
              />
              <Toggle
                label="GPON 无标签直通 (l2br_gpon_untagged)"
                hint="XG-PON / GPON 无标签业务桥接硬件直通开关"
                value={offload.gpon_untagged}
                set={(v) =>
                  set({ ...draft, offload: { ...offload, gpon_untagged: v } })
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
                disabled={!!error || reading}
                save={() => save("通道转发", {
                  ...(channelsDirty && { bridges }),
                  ...(offloadDirty && { offload }),
                })}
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
            set({ ...draft, bridges: next })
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
                  ...draft,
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
