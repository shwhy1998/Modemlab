import { useState, useId } from "react"
import { Globe, Network, Tv } from "lucide-react"
import type { BridgeRule, PortStatus, BridgePageConfig } from "./types"
import { useDevice, modes } from "./shared"

function Fiber() {
  const uid = useId()
  const paint = (name: string) => `url(#${uid}-${name})`
  return (
    <svg viewBox="0 0 80 80" aria-hidden="true">
      <defs>
        <linearGradient id={uid + "-ceramic"} x2="0" y2="1">
          <stop stopColor="#99adc5" />
          <stop offset=".27" stopColor="#fff" />
          <stop offset=".54" stopColor="#eff6ff" />
          <stop offset="1" stopColor="#849cb7" />
        </linearGradient>
        <linearGradient id={uid + "-boot"} x2="0" y2="1">
          <stop stopColor="#0d8b5e" />
          <stop offset=".26" stopColor="#59e7a2" />
          <stop offset=".65" stopColor="#13b874" />
          <stop offset="1" stopColor="#056345" />
        </linearGradient>
        <linearGradient id={uid + "-body"} x2=".2" y2="1">
          <stop stopColor="#39e69e" />
          <stop offset=".6" stopColor="#0fbc7b" />
          <stop offset="1" stopColor="#049161" />
        </linearGradient>
      </defs>
      <g transform="rotate(-27 40 40)" strokeLinejoin="round">
        <rect x="1" y="36.5" width="18" height="8" rx="4" fill={paint("ceramic")} stroke="#91a5ba" />
        <path d="M10 35.5 30 29V52L10 45.5Q7 40.5 10 35.5Z" fill={paint("boot")} stroke="#07805a" />
        {[12, 16.5, 21].map((x, i) => (
          <g key={x} transform={`translate(${x} 40.5) scale(1 ${1 + i * .24})`}>
            <path d="M1-5.5Q-1.8 0 1 5.5" fill="none" stroke="#02704d" strokeWidth="2" />
            <path d="M2-5.5Q0 0 2 5.5" fill="none" stroke="#7bffc1" strokeOpacity=".7" />
          </g>
        ))}
        <path d="M25 29 33 23H62L54 29Z" fill="#79f5b9" stroke="#17af76" />
        <path d="M33 26V22L38 19H54V23L49 26Z" fill="#0b9964" />
        <path d="M33 22 38 19H54L49 22Z" fill="#74f5b9" />
        <path d="M33 22H49V26H33Z" fill="#33d68c" />
        <rect x="25" y="29" width="29" height="29" rx="1" fill={paint("body")} stroke="#02895a" />
        <path d="M26 30H53M27 55H52" stroke="#9affcd" strokeWidth="1.3" />
        <path d="M25 53H54V57H25Z" fill="#027e57" opacity=".6" />
        <path d="M29 33H47L50 36V50H29Z" fill="#079961" />
        {[32, 36.5, 41, 45.5].map((x) => (
          <g key={x}>
            <rect x={x} y="35" width="2.4" height="13" rx="1" fill="#28cc88" />
            <path d={`M${x} 48V35`} stroke="#8afbc2" />
          </g>
        ))}
        <path d="M54 29 62 23V51L54 58Z" fill="#006244" stroke="#006244" />
        <path d="M56 30 61 26V49L56 54Z" fill="#003f35" />
        <path d="M57 32 63 27H68V48L62 53H57Z" fill="#c1d2e3" stroke="#748ca2" />
        <path d="M57 32H62L68 27H63Z" fill="#f5faff" />
        <path d="M57 46H62V53H57Z" fill="#90a7bf" />
        <path d="M62 32 68 27V48L62 53Z" fill="#738da6" />
        <ellipse cx="65" cy="40" rx="3" ry="7" fill="#344e67" />
        <path d="M65 35H76V45H65Q61 40 65 35Z" fill={paint("ceramic")} stroke="#859db7" />
        <ellipse cx="76" cy="40" rx="2.6" ry="5" fill="#f7fbff" stroke="#90a5bf" />
        <ellipse cx="76" cy="40" rx=".9" ry="1.6" fill="#567492" />
      </g>
    </svg>
  )
}

function Jack() {
  const uid = useId()
  const paint = (name: string) => `url(#${uid}-${name})`
  const wires = ["#ffdbc0", "#ef7c24", "#c6f8d5", "#266cdc", "#c7e1ff", "#1eaf66", "#f5e5d3", "#9a6041"]
  return (
    <svg viewBox="0 0 80 80" aria-hidden="true">
      <defs>
        <linearGradient id={uid + "-boot"} x2="0" y2="1">
          <stop stopColor="#3186f0" />
          <stop offset=".2" stopColor="#81caff" />
          <stop offset=".52" stopColor="#2b86f0" />
          <stop offset=".85" stopColor="#1657c3" />
          <stop offset="1" stopColor="#113e88" />
        </linearGradient>
        <linearGradient id={uid + "-glass"} x2=".28" y2="1">
          <stop stopColor="#fff" />
          <stop offset=".42" stopColor="#d8edff" stopOpacity=".78" />
          <stop offset=".86" stopColor="#98b8d7" stopOpacity=".91" />
          <stop offset="1" stopColor="#7793b1" />
        </linearGradient>
        <linearGradient id={uid + "-gold"}>
          <stop stopColor="#ce8122" />
          <stop offset=".28" stopColor="#fff6ad" />
          <stop offset=".68" stopColor="#ffcb50" />
          <stop offset="1" stopColor="#be7418" />
        </linearGradient>
      </defs>
      <g transform="rotate(-27 40 40)" strokeLinejoin="round">
        <rect x="57" y="36" width="22" height="10" rx="5" fill={paint("boot")} />
        <path d="M38 28H50L63 35H67V47H63L50 55H38Z" fill={paint("boot")} stroke="#1650a4" />
        {[51, 55.5, 60].map((x, i) => (
          <g key={x} transform={`translate(${x} 41) scale(1 ${1 - i * .2})`}>
            <path d="M0-11Q4-1 0 11" stroke="#0a438e" strokeWidth="2.4" fill="none" />
            <path d="M1-11Q5-1 1 11" stroke="#87caff" strokeWidth="1.1" fill="none" />
          </g>
        ))}
        <path d="M35 30 40 25H51L46 30Z" fill="#8fd3ff" />
        <path d="M35 30H46V58H35Z" fill={paint("boot")} stroke="#155abd" />
        <path d="M46 30 51 25V53L46 58Z" fill="#1752ad" />
        <path d="M12 29 18 23 40 17H45L43 21 23 27 21 30Z" fill={paint("glass")} stroke="#839db8" />
        <path d="M17 25 40 18H44" fill="none" stroke="#f5fbff" strokeWidth="1.4" />
        <path d="M6 29 11 25H41L36 29Z" fill="#eaf7ff" stroke="#a1bad5" />
        <rect x="6" y="29" width="31" height="29" rx="2" fill={paint("glass")} stroke="#7896b4" strokeWidth="1.3" />
        <rect x="8" y="31" width="26" height="25" rx="1" fill="#395371" />
        {wires.map((color, i) => (
          <g key={color} transform={`translate(0 ${33 + i * 3})`}>
            <path d={`M17 0H23L33 ${(3.5 - i) * 1.5}H36`} fill="none" stroke={color} strokeWidth="1.65" />
            <rect x="7" y="-1" width="12" height="2" rx=".55" fill={paint("gold")} />
          </g>
        ))}
        <path d="M20 30H36V57H20Z" fill="#d4ebff" opacity=".28" />
        <path d="M21 30H28L22 57H20V38Z" fill="#fff" opacity=".31" />
        <rect x="29" y="34" width="5" height="19" rx="1" fill="#def3ff" fillOpacity=".4" stroke="#e0f6ff" />
        <path d="M7 30H36M7 56.5H36M37 31H44" stroke="#ecf9ff" strokeWidth="1.3" />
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
