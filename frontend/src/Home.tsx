import { useContext, useEffect, useState } from "react"
import { Dialog } from "radix-ui"
import { ChevronRight, X } from "lucide-react"
import { Switch } from "@/components/ui/switch"
import { modes, useDevice } from "./shared"
import { BridgeContext } from "./Shell"
import { Topology, speed, label, vlan } from "./Topology"
import { Traffic, type Point } from "./Traffic"
import { lanPorts } from "./bridgeRules"
import type { BridgeRule, PONStatus, PortStatus } from "./types"
import "./home.css"

const duplex = (p?: PortStatus) =>
  p?.duplex === "full" ? "全双工" : p?.duplex === "half" ? "半双工" : ""
const state = (p?: PortStatus) =>
  p?.up == null ? "—" : p.up ? "已连接" : "未连接"
const related = (routes: BridgeRule[], name: string) =>
  routes.filter((r) => r.lan_ports?.includes(name))

function opticalReadings(pon: PONStatus) {
  const { rx_power_dbm: rx, temp_c: temp } = pon
  // The collector returns zero for missing measurements, and UNKNOWN
  // for both states when it cannot read the ONU.
  const known = [pon.link_state, pon.auth_state].some(
    (v) => typeof v === "string" && v.trim() && !/^unknown$/i.test(v.trim()),
  )
  return {
    registration: !known || typeof pon.online !== "boolean"
      ? "—"
      : pon.online ? "已注册" : "未注册",
    power: Number.isFinite(rx) && rx > -35 && rx < 0 ? rx.toFixed(2) + " dBm" : "—",
    temperature: Number.isFinite(temp) && temp !== 0 && Math.abs(temp) < 128
      ? temp.toFixed(1) + " °C"
      : "—",
  }
}

function OpticalSummary({ open }: { open: () => void }) {
  const { o: { pon }, offline } = useDevice()
  const { registration, power, temperature } = opticalReadings(pon)
  return (
    <button type="button" className="home-optical" onClick={open} aria-haspopup="dialog">
      <strong>{offline ? "上次读数" : "PON " + registration}</strong>
      <span>接收 <b>{power}</b></span>
      <span>模块温度 <b>{temperature}</b></span>
      <ChevronRight size={15} aria-hidden="true" />
      <span className="sr-only">查看光口详情</span>
    </button>
  )
}

function Rate({ port, down }: { port?: PortStatus; down: boolean }) {
  const rate = port?.[down ? "tx_mbps" : "rx_mbps"]
  if (!port?.up || rate == null) return <td>—</td>
  return (
    <td style={{ color: down ? "var(--blue)" : "var(--purple)" }}>
      {rate.toFixed(1)}
      <span className="ms-units"> Mbps</span>
      {port.speed_mbps > 0 && (
        <span
          className="ms-bar"
          title={
            "链路利用率 " + ((rate * 100) / port.speed_mbps).toFixed(2) + "%"
          }
        >
          <b
            style={{
              width: Math.min(100, (rate * 100) / port.speed_mbps) + "%",
              minWidth: rate > 0 ? 2 : 0,
            }}
          />
        </span>
      )}
    </td>
  )
}

function PortTable({
  routes,
  inspect,
}: {
  routes: BridgeRule[]
  inspect: (id: string) => void
}) {
  const { o } = useDevice()
  const [linkedOnly, toggle] = useState(true)
  const ports = lanPorts.map((name) => ({
    name,
    p: o.ports?.find((p) => p.name === name),
  }))
  const count = ports.filter(({ p }) => p?.up).length
  return (
    <div className="home-ports" id="ports">
      <div className="ms-top">
        <h2>物理端口</h2>
        <span className="ms-count">
          {ports.every(({ p }) => p?.up == null) ? "—" : count} / {ports.length}{" "}
          已连接
        </span>
        <label className="ms-toggle">
          仅已连接{" "}
          <Switch size="sm" checked={linkedOnly} onCheckedChange={toggle} />
        </label>
      </div>
      <table aria-label="物理端口">
        <thead>
          <tr>
            {["端口", "状态", "协商速率", "关联业务", "下行", "上行"].map(
              (h) => (
                <th key={h}>
                  {h}
                  {(h === "下行" || h === "上行") && (
                    <span className="ms-mobile">Mbps</span>
                  )}
                </th>
              ),
            )}
          </tr>
        </thead>
        <tbody>
          {ports
            .filter(({ p }) => !linkedOnly || p?.up)
            .map(({ name, p }) => {
              const services = related(routes, name).map(label).join(" + ")
              return (
                <tr
                  key={name}
                  onClick={() => inspect(name)}
                  className={p?.up ? "connected" : ""}
                >
                  <td>
                    <button
                      className="ms-jack"
                      aria-label={name.toUpperCase() + " 详情"}
                    >
                      <svg
                        width="18"
                        height="16"
                        viewBox="0 0 18 16"
                        aria-hidden="true"
                      >
                        <rect
                          x=".6"
                          y=".6"
                          width="16.8"
                          height="14.8"
                          rx="2.3"
                          fill="currentColor"
                          fillOpacity=".1"
                          stroke="currentColor"
                        />
                        <path d="M3 3h12v7h-3v2H6v-2H3Z" fill="currentColor" />
                        <path
                          d="M5 3v3m2-3v3m2-3v3m2-3v3m2-3v3"
                          stroke="var(--paper)"
                          strokeWidth=".9"
                        />
                      </svg>
                      {name.toUpperCase()}
                    </button>
                  </td>
                  <td>{state(p)}</td>
                  <td>
                    {speed(p)}
                    <span className="ms-duplex">{duplex(p)}</span>
                    <span className="ms-mobile">
                      {p?.up && services ? services : state(p)}
                    </span>
                  </td>
                  <td title={services}>{services || "—"}</td>
                  <Rate port={p} down />
                  <Rate port={p} down={false} />
                </tr>
              )
            })}
        </tbody>
      </table>
      {linkedOnly && !count && (
        <p className="my-4 text-center text-[var(--muted)]">
          {ports.some(({ p }) => p?.up == null)
            ? "部分端口状态未知"
            : "当前没有已连接的端口"}
        </p>
      )}
    </div>
  )
}

function Inspector({ id, close }: { id: string; close: () => void }) {
  const cfg = useContext(BridgeContext)
  const [trigger] = useState(() => document.activeElement)
  const {
    o: { pon, ppu, ports },
    offline,
  } = useDevice()
  const bridges = cfg?.bridges || []
  const rule = bridges.find((b) => b.name === id)
  const p = ports?.find((p) => p.name === id)
  let title = id.toUpperCase()
  const rows: [string, string | number][] = []
  let links: [string, string][]
  if (id === "pon") {
    title = "PON 光口"
    links = [["光口认证", "#pon/auth"], ["光链路趋势", "#diag/light"]]
    const readings = opticalReadings(pon)
    rows.push(
      ["接入制式", modes[pon.mode] || pon.mode],
      [
        "认证状态",
        pon.auth_state === "authenticated" ? "已认证" : /^unknown$/i.test(pon.auth_state) ? "—" : pon.auth_state,
      ],
      ["注册状态", readings.registration],
      ["运营商协议", pon.operator],
      ["接收功率", readings.power],
      ["光模块温度", readings.temperature],
      ["下行业务", bridges.map(label).join("、")],
      ["CRC / EOP", pon.crc32_err + " / " + pon.eop_err],
    )
  } else if (rule) {
    title = label(rule)
    links = [
      ["业务通道", "#bridge/channels"],
      title === "IPTV" ? ["IPTV 组播", "#diag/iptv"] : ["PPU 硬件转发", "#diag/forward"],
    ]
    rows.push(["网桥", rule.name], ["光口入站", vlan(rule, "pon")])
    if (rule.mcast_vlan) rows.push(["组播 VLAN", rule.mcast_vlan])
    rows.push(
      ["网口出站", vlan(rule, "lan")],
      ["物理端口", rule.lan_ports?.join("、").toUpperCase()],
    )
    if (cfg?.management.bridge_name === rule.name)
      rows.push(["管理 IP", cfg.management.ip_addr])
    const slot = ppu.slots?.find(
      (s) => s.bridge === rule.name && s.mode !== "local",
    )
    rows.push(
      [
        "转发方式",
        rule.enabled === false
          ? "已关闭"
          : !ppu.available
            ? "—"
            : slot
              ? "PPU 硬件槽位已分配"
              : "未检测到硬件槽位",
      ],
      ["IGMP Snooping 配置", rule.igmp_snooping ? "已开启" : "已关闭"],
    )
    if (slot)
      rows.push(
        ["硬件槽位", slot.index],
        ["FDB 硬件 / 软件", slot.fdb_hw + " / " + slot.fdb_sw],
      )
  } else {
    links = [["物理网口与 PHY", "#bridge/ports"], ["网口与链路", "#diag/ports"]]
    rows.push(
      ["链路状态", state(p)],
      ["最高速率", id === "lan1" ? "2.5 GbE" : "1 GbE"],
    )
    if (p?.up)
      rows.push(
        ["协商速率", speed(p)],
        ["双工模式", duplex(p)],
        [
          "下行 / 上行",
          p.tx_mbps == null && p.rx_mbps == null
            ? "—"
            : (p.tx_mbps?.toFixed(1) ?? "—") +
              " / " +
              (p.rx_mbps?.toFixed(1) ?? "—") +
              " Mbps",
        ],
      )
    for (const b of related(bridges, id)) {
      rows.push([label(b) + " 网桥", b.name + " · " + vlan(b, "lan")])
      if (b.mcast_vlan) rows.push(["组播 VLAN", b.mcast_vlan])
    }
  }
  return (
    <Dialog.Root
      open
      onOpenChange={(v) => {
        if (!v) close()
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="home-veil" />
        <Dialog.Content
          className="home-inspector"
          onCloseAutoFocus={(e) => {
            if (trigger instanceof HTMLElement && trigger.isConnected) {
              e.preventDefault()
              trigger.focus({ preventScroll: true })
            }
          }}
          aria-describedby={undefined}
        >
          <div>
            <Dialog.Title>{title}</Dialog.Title>
            <Dialog.Close aria-label="关闭详情">
              <X size={18} />
            </Dialog.Close>
          </div>
          {offline && <p className="warning">连接中断，以下为上次读数。</p>}
          <dl>
            {rows.map(([k, v], i) => (
              <div key={k + i}>
                <dt>{k}</dt>
                <dd>{v === "" || v == null ? "—" : v}</dd>
              </div>
            ))}
          </dl>
          <nav aria-label="相关配置与诊断">
            {links.map(([name, href]) => (
              <a key={href} href={href}>
                {name}<ChevronRight size={15} aria-hidden="true" />
              </a>
            ))}
          </nav>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

export function Home({ samples }: { samples: Point[] }) {
  const cfg = useContext(BridgeContext)
  const { offline } = useDevice()
  const [selected, inspect] = useState("")
  useEffect(() => {
    const open = (event: Event) => {
      const id = (event as CustomEvent<string>).detail
      if (id === "pon" || lanPorts.includes(id)) inspect(id)
    }
    window.addEventListener("ml-inspect", open)
    return () => window.removeEventListener("ml-inspect", open)
  }, [])
  return (
    <div className="home" data-stale={offline || undefined}>
      <OpticalSummary open={() => inspect("pon")} />
      <Topology cfg={cfg} inspect={inspect} />
      <Traffic samples={samples} />
      <PortTable routes={cfg?.bridges || []} inspect={inspect} />
      {selected && <Inspector id={selected} close={() => inspect("")} />}
    </div>
  )
}
