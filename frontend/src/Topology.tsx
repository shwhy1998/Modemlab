import { useState, useId } from "react"
import { Globe, Network, Tv } from "lucide-react"
import type { BridgeRule, PortStatus, BridgePageConfig } from "./types"
import { useDevice, modes } from "./shared"

function Fiber() {
  const uid = useId()
  return (
    <svg viewBox="0 0 80 80" aria-hidden="true">
      <defs>
        <linearGradient id={uid + "tpFiber"} x2="0" y2="1">
          <stop stopColor="#f1f4fc" />
          <stop offset=".35" stopColor="#fff" />
          <stop offset=".85" stopColor="#cad7e7" />
          <stop offset="1" stopColor="#98adc4" />
        </linearGradient>
        <linearGradient id={uid + "tpGreen"} x2=".25" y2="1">
          <stop stopColor="#50e3bc" />
          <stop offset=".46" stopColor="#18c396" />
          <stop offset="1" stopColor="#0ca580" />
        </linearGradient>
      </defs>
      <g transform="rotate(-27 40 40)" strokeLinejoin="round">
        <rect
          x="1"
          y="36"
          width="26"
          height="9"
          rx="4.5"
          fill={"url(#" + uid + "tpFiber)"}
          stroke="#c0cfe1"
        />
        <path d="M10 35L28 31V50L10 46Z" fill={"url(#" + uid + "tpGreen)"} />
        <path
          d="M12 35V46M16 34V47M20 33V48M24 32V49"
          stroke="#0d9878"
          strokeWidth="1.6"
        />
        <path fill="#b7c8da" d="M52 30H67V51H52Z" />
        <rect
          x="62"
          y="36"
          width="15"
          height="9"
          rx="3"
          fill={"url(#" + uid + "tpFiber)"}
          stroke="#acbfd3"
        />
        <ellipse
          cx="76"
          cy="40.5"
          rx="2.3"
          ry="4.4"
          fill="#dbe6f0"
          stroke="#a3b7cd"
        />
        <path d="M26 29H56L64 23V49L56 56H26Z" fill="#088668" />
        <path d="M26 29L34 23H64L56 29Z" fill="#69e4bd" />
        <rect
          x="26"
          y="29"
          width="30"
          height="27"
          rx="1.5"
          fill={"url(#" + uid + "tpGreen)"}
        />
        <path d="M27 31H55M27 53H55" stroke="#96f6cf" opacity=".8" />
        <path
          d="M34 34V49M38 34V49M42 34V49M46 34V49"
          stroke="#079677"
          strokeWidth="1.9"
        />
        <path d="M35 25V20H49V25" fill="#23b68b" />
        <path d="M56 38H61V46H56" fill="#06674f" />
      </g>
    </svg>
  )
}
function Jack() {
  const uid = useId()
  return (
    <svg viewBox="0 0 80 80" aria-hidden="true">
      <defs>
        <linearGradient id={uid + "tpCable"} x1="0" y1="0" x2="0" y2="1">
          <stop stopColor="#6eb4ff" />
          <stop offset=".45" stopColor="#2f82eb" />
          <stop offset="1" stopColor="#1b59b5" />
        </linearGradient>
        <linearGradient id={uid + "tpBoot"} x1="0" y1="0" x2="0" y2="1">
          <stop stopColor="#85c0ff" />
          <stop offset=".35" stopColor="#3c8ef2" />
          <stop offset=".85" stopColor="#246bd1" />
          <stop offset="1" stopColor="#194f9e" />
        </linearGradient>
        <linearGradient id={uid + "tpShell"} x1="0" y1="0" x2="0" y2="1">
          <stop stopColor="#f8fbff" />
          <stop offset=".42" stopColor="#dce7f5" />
          <stop offset=".82" stopColor="#b9cbe0" />
          <stop offset="1" stopColor="#93aac6" />
        </linearGradient>
        <linearGradient id={uid + "tpGold"} x1="0" y1="0" x2="1" y2="0">
          <stop stopColor="#f3c96b" />
          <stop offset=".55" stopColor="#dfa43a" />
          <stop offset="1" stopColor="#b87c1e" />
        </linearGradient>
      </defs>
      <g transform="rotate(-27 40 40)" strokeLinejoin="round">
        <rect
          x="56"
          y="36.5"
          width="22"
          height="9"
          rx="4.5"
          fill={"url(#" + uid + "tpCable)"}
        />
        <path
          d="M42 30H54Q58 30 61 35L66 36.5V45.5L61 47Q58 52 54 52H42Z"
          fill={"url(#" + uid + "tpBoot)"}
        />
        <path
          d="M47 33V49M51 33.5V48.5M55 34.5V47.5"
          stroke="#1952a6"
          strokeWidth="1.5"
          strokeLinecap="round"
          opacity=".75"
        />
        <path
          d="M17 29L27 22.5H40.5Q43 22.5 43.5 24.5L42 26.5H28.5L22 30Z"
          fill="#eaf2fb"
          stroke="#9ab1cb"
          strokeWidth="1"
        />
        <rect
          x="10"
          y="29"
          width="33"
          height="24"
          rx="2.5"
          fill={"url(#" + uid + "tpShell)"}
          stroke="#8ea6c2"
          strokeWidth="1.1"
        />
        <path d="M12 31.2H41" stroke="#ffffff" strokeWidth="1.4" opacity=".85" />
        <path d="M12 50.8H41" stroke="#7d96b4" strokeWidth="1.2" opacity=".55" />
        <rect
          x="22"
          y="33.5"
          width="17"
          height="15"
          rx="1.5"
          fill="#9ab2cc"
          opacity=".45"
        />
        <path
          d="M24 36.5H37M24 39.5H37M24 42.5H37M24 45.5H37"
          stroke="#5c7fa6"
          strokeWidth="1.3"
          strokeLinecap="round"
          opacity=".75"
        />
        <g fill={"url(#" + uid + "tpGold)"}>
          <rect x="10.8" y="32" width="9" height="1.6" rx=".6" />
          <rect x="10.8" y="34.6" width="9" height="1.6" rx=".6" />
          <rect x="10.8" y="37.2" width="9" height="1.6" rx=".6" />
          <rect x="10.8" y="39.8" width="9" height="1.6" rx=".6" />
          <rect x="10.8" y="42.4" width="9" height="1.6" rx=".6" />
          <rect x="10.8" y="45" width="9" height="1.6" rx=".6" />
          <rect x="10.8" y="47.6" width="9" height="1.6" rx=".6" />
        </g>
        <path d="M10.5 30.5V51.5" stroke="#c8d8ea" strokeWidth="1" />
      </g>
    </svg>
  )
}

export function speed(p?: PortStatus) {
  if (!p?.up || !(p.speed_mbps > 0)) return "—"
  return p.speed_mbps >= 1000
    ? p.speed_mbps / 1000 + " GbE"
    : p.speed_mbps + " Mbps"
}
export function label(b: BridgeRule) {
  return b.kind === "iptv" || b.mcast_vlan || b.name.includes("iptv")
    ? "IPTV"
    : b.kind === "broadband" || b.name === "br-lan"
      ? "宽带"
      : "自定义"
}
export const vlan = (b: BridgeRule, side: "pon" | "lan") =>
  b[(side + "_mode") as "pon_mode" | "lan_mode"] === "vlan"
    ? "VLAN " + (b[(side + "_vlan") as "pon_vlan" | "lan_vlan"] ?? "—")
    : "无标签"
const inbound = (b: BridgeRule) =>
  vlan(b, "pon") + (b.mcast_vlan ? " + 组播 " + b.mcast_vlan : "")

const paths = [
  [
    "horizontal topo-left",
    "M0 130 H16 Q36 130 36 110 V82.4 Q36 62.4 56 62.4 H300",
    "M0 130 H16 Q36 130 36 150 V177.6 Q36 197.6 56 197.6 H300",
    "M0 130 H300",
    "M0 130h.01",
  ],
  [
    "horizontal topo-right",
    "M0 62.4 H244 Q264 62.4 264 82.4 V110 Q264 130 284 130 H300",
    "M0 197.6 H244 Q264 197.6 264 177.6 V150 Q264 130 284 130 H300",
    "M0 130 H300",
    "M300 130h.01",
  ],
  [
    "vertical topo-upper",
    "M150 0 V12 Q150 40 138 40 H84 Q72 40 72 78 V260",
    "M150 0 V12 Q150 40 162 40 H216 Q228 40 228 78 V260",
    "M150 0 V260",
    "M150 0v.01",
  ],
  [
    "vertical topo-lower",
    "M72 0 V182 Q72 220 84 220 H138 Q150 220 150 248 V260",
    "M228 0 V182 Q228 220 216 220 H162 Q150 220 150 248 V260",
    "M150 0 V260",
    "M150 260v.01",
  ],
]
type Props = { cfg?: BridgePageConfig | null; inspect: (key: string) => void }
export function Topology({ cfg, inspect }: Props) {
  const { o } = useDevice()
  const [active, set] = useState("全部")
  const routes = cfg?.bridges ?? []
  const forwarding = (b: BridgeRule) =>
    b.enabled !== false &&
    o.pon.online &&
    b.lan_ports?.some((id) => port(id)?.up) &&
    o.ppu.available &&
    o.ppu.slots?.some(
      (slot) =>
        slot.bridge === b.name &&
        slot.mode !== "local" &&
        slot.pon_dev &&
        slot.pon_dev !== "-",
    )
  const ports = Array.from(new Set(routes.flatMap((b) => b.lan_ports || [])))
  const port = (id: string) => o.ports?.find((v) => v.name === id)
  const simple =
    routes.length <= 2 &&
    ports.length === 1 &&
    routes.every((r) => r.lan_ports?.includes(ports[0]))
  const filters = Array.from(new Set(["全部", ...routes.map(label)]))
  const muted = (b: BridgeRule) =>
    filters.includes(active) && active !== "全部" && active !== label(b)
  const tone = (b: BridgeRule) => (label(b) === "IPTV" ? "iptv" : "wan")
  function endpoint(name: string) {
    const optical = name === "pon"
    const p = port(name)
    const up = optical ? o.pon.online : p?.up
    return (
      <button
        type="button"
        key={name}
        className={
          "topo-node topo-end " +
          (optical ? "topo-pon" : "topo-lan") +
          (up ? "" : " disconnected")
        }
        onClick={() => inspect(name)}
      >
        {optical ? <Fiber /> : <Jack />}
        <span>
          <b>{name.toUpperCase()}</b>
          <small>
            {optical
              ? up == null
                ? "—"
                : up
                  ? modes[o.pon.mode] || o.pon.mode
                  : "未注册"
              : p?.up == null
                ? "—"
                : up
                  ? speed(p)
                  : "未连接"}
          </small>
        </span>
      </button>
    )
  }
  function service(b: BridgeRule) {
    const Icon =
      label(b) === "宽带" ? Globe : label(b) === "IPTV" ? Tv : Network
    return (
      <button
        type="button"
        className="topo-node topo-mid"
        disabled={muted(b)}
        onClick={() => inspect(b.name)}
        title={b.name}
      >
        <Icon strokeWidth={1.8} />
        <span>
          <b>{label(b)}</b>
          <small>{b.name}</small>
          {!forwarding(b) && (
            <em>{b.enabled === false ? "已关闭" : "配置路径"}</em>
          )}
        </span>
      </button>
    )
  }
  return (
    <div className="topo-frame">
      <div className={"topo" + (!simple ? " multi" : "")}>
        <div className="topo-heading">
          <h2 className="topo-title">转发拓扑</h2>
          <div className="topo-filters" role="group" aria-label="筛选通道">
            {filters.map((f) => (
              <button
                key={f}
                aria-pressed={
                  f === (filters.includes(active) ? active : "全部")
                }
                onClick={() => set(f)}
              >
                {f}
              </button>
            ))}
          </div>
        </div>
        {!routes.length ? (
          <div className="topo-empty" role="status">
            {cfg === undefined
              ? "正在读取通道…"
              : cfg === null
                ? "暂时无法获取转发拓扑"
                : "暂无转发通道"}
          </div>
        ) : simple ? (
          <div className="topo-net">
            {paths.map(([cl, a, b, single, j]) => (
              <svg
                key={cl}
                className={"topo-wires topo-" + cl}
                viewBox="0 0 300 260"
                preserveAspectRatio="none"
                aria-hidden="true"
              >
                {routes.map((route, index) => {
                  const d = routes.length === 1 ? single : index ? b : a
                  const valid = forwarding(route)
                  return (
                    <g
                      key={route.name}
                      data-route={tone(route)}
                      className={
                        muted(route) ? "dimmed" : valid ? "" : "disconnected"
                      }
                    >
                      <path d={d} />
                      {valid && !muted(route) && (
                        <path className="topo-flow" d={d} />
                      )}
                    </g>
                  )
                })}
                <path className="topo-joint" d={j} />
              </svg>
            ))}
            {endpoint("pon")}
            {endpoint(ports[0])}
            {routes.map((b, i) => (
              <div
                key={b.name}
                className={muted(b) ? "dimmed" : ""}
                data-route={tone(b)}
                style={
                  {
                    "--row": routes.length === 1 ? "50%" : i ? "76%" : "24%",
                  } as React.CSSProperties
                }
              >
                {service(b)}
                <span className="topo-tag topo-tag-in">{inbound(b)}</span>
                <span className="topo-tag topo-tag-out">{vlan(b, "lan")}</span>
              </div>
            ))}
          </div>
        ) : (
          <div className="topo-list">
            {routes.map((b) => (
              <div
                inert={muted(b)}
                className={
                  "topo-line" +
                  (!forwarding(b) ? " disconnected" : "") +
                  (muted(b) ? " dimmed" : "")
                }
                key={b.name}
                data-route={tone(b)}
              >
                {endpoint("pon")}
                <span>{inbound(b)}</span>
                {service(b)}
                <span>{vlan(b, "lan")}</span>
                <div className="topo-outs">
                  {b.lan_ports?.length
                    ? b.lan_ports.map(endpoint)
                    : "未配置网口"}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  )
}
