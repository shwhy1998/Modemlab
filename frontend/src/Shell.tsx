import {
  useId,
  createContext,
  useContext,
  useState,
  useEffect,
  type ReactNode,
} from "react"
import {
  Network,
  Search,
  Sun,
  Moon,
  Monitor,
  UserRound,
  Pause,
  Play,
  LogOut,
  ChevronRight,
  Menu,
  Check,
  EthernetPort,
  Router,
  type LucideIcon,
} from "lucide-react"
import {
  Dialog,
  DialogContent,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Button } from "@/components/ui/button"
import { api, modes, useDevice, Rows } from "./shared"
import type { BridgePageConfig } from "./types"

export const hasDraft = () =>
  Boolean(document.querySelector('[data-ml-dirty="true"]'))
export const BridgeContext = createContext<BridgePageConfig | null | undefined>(
  undefined,
)
export type Theme = "light" | "dark" | "system"
const themes = [
  ["light", "浅色", Sun],
  ["dark", "深色", Moon],
  ["system", "跟随系统", Monitor],
] as const
type Pages = readonly (readonly [string, string, LucideIcon, unknown])[]
type Drawer = "menu" | "search" | "device" | "optic" | "account" | "theme"
const titles = {
  menu: "导航",
  search: "搜索设备、端口或功能",
  device: "设备信息",
  optic: "光信号",
  account: "管理员账户",
  theme: "外观",
}
export function Mark() {
  return (
    <svg width="25" height="23" viewBox="0 0 30 26" aria-hidden="true">
      <path
        d="M2 21V10m6 11V4m6 17v-7m6 7V7m6 14V2"
        stroke="currentColor"
        strokeWidth="3.4"
        strokeLinecap="round"
      />
    </svg>
  )
}
function Product() {
  const id = useId()
  return (
    <svg className="ml-product" aria-hidden="true" viewBox="0 0 220 130">
      <defs>
        <linearGradient id={id + "lid"} x2=".3" y2="1">
          <stop stopColor="#fefefe" />
          <stop offset="1" stopColor="#e6ebf1" />
        </linearGradient>
        <linearGradient id={id + "side"}>
          <stop stopColor="#bdc7d2" />
          <stop offset="1" stopColor="#dce2e9" />
        </linearGradient>
        <pattern
          id={id + "vent"}
          width="4"
          height="19"
          patternUnits="userSpaceOnUse"
        >
          <rect width="1.5" height="15" rx=".8" y="2" fill="#7f8a97" />
        </pattern>
      </defs>
      <path
        d="M12 58L208 39V73Q208 78 201 82L151 115Q145 119 136 117L18 94Q12 92 12 85Z"
        fill={"url(#" + id + "side)"}
        stroke="#b7c0cb"
      />
      <path d="M12 58L144 84V117L18 94Q12 92 12 85Z" fill="#f5f7fa" />
      <path
        d="M15 54L68 19Q73 15 82 16L202 37Q213 40 204 47L151 83Q145 87 136 85L18 64Q7 61 15 54Z"
        fill={"url(#" + id + "lid)"}
        stroke="#c5cfd9"
      />
      <g transform="translate(153 89) skewY(-34)">
        <rect width="47" height="19" fill={"url(#" + id + "vent)"} />
      </g>
      <g transform="translate(32 80) skewY(10)">
        <rect width="91" height="6" rx="3" fill="#dce2e8" />
        <path
          d="M5 3H51"
          stroke="#12bc90"
          strokeWidth="2.8"
          strokeDasharray="4 7"
        />
        <path
          d="M61 3H90"
          stroke="#abb5bf"
          strokeWidth="2.8"
          strokeDasharray="4 7"
        />
      </g>
      <path d="M91 47L121 52" stroke="#b6c0ca" strokeWidth="3" />
    </svg>
  )
}
function uptime(seconds: number) {
  const days = Math.floor(seconds / 86400),
    hours = Math.floor((seconds % 86400) / 3600),
    minutes = Math.floor((seconds % 3600) / 60)
  return days
    ? days + " 天 " + hours + " 小时"
    : hours + " 小时 " + minutes + " 分"
}
function read(n: number, unit: string, precision = 1, signed = false) {
  return Number.isFinite(n)
    ? (signed && n > 0 ? "+" : "") + n.toFixed(precision) + " " + unit
    : "—"
}
function Line({
  label,
  value,
  mono = false,
}: {
  label: string
  value: ReactNode
  mono?: boolean
}) {
  return (
    <div className="ml-kv">
      <span>{label}</span>
      <span className={mono ? "ml-mono" : undefined}>{value}</span>
    </div>
  )
}
function DevicePanel({
  show,
  expanded = false,
  offline,
}: {
  show: (key: Drawer) => void
  expanded?: boolean
  offline: boolean
}) {
  const {
    o: { pon: p, system: s },
  } = useDevice()
  const cfg = useContext(BridgeContext)
  const total = s.mem_total_kb,
    used = total - s.mem_avail_kb
  const memory = total > 0 && used >= 0 && used <= total
  const online = !offline && p.online
  const rx = Number.isFinite(p.rx_power_dbm) && p.rx_power_dbm !== 0
  const tx = Number.isFinite(p.tx_power_dbm) && (p.online || p.tx_power_dbm !== 0)
  const temp = Number.isFinite(p.temp_c) && (p.online || p.temp_c > 0)
  const mode = modes[p.mode] || p.mode
  const contents = (
    <>
      <Product />
      <b>
        {s.model?.replace(/^ZTE\s+/i, "").replace(/\s*\(.*\)$/, "") ||
          s.hostname}
      </b>
      <span className={online ? "ml-connected" : "ml-disconnected"}>
        {offline ? "连接中断" : online ? "在线" : "离线"} · {mode}
      </span>
    </>
  )
  return (
    <>
      {expanded ? (
        <div className="ml-identity">{contents}</div>
      ) : (
        <button className="ml-identity" onClick={() => show("device")}>
          {contents}
        </button>
      )}
      {cfg?.management?.ip_addr && (
        <Line label="管理 IP" value={cfg.management.ip_addr} mono />
      )}
      <Line label="运行时间" value={uptime(s.uptime_sec)} />
      <Line label="内核版本" value={"Linux " + s.kernel} mono />
      <Line label="控制台版本" value={s.app_version} mono />
      {expanded && (
        <>
          <Line label="主机名" value={s.hostname} mono />
          <Line label="固件版本" value={s.firmware} mono />
          <Line label="设备时间" value={s.local_time || "—"} />
        </>
      )}
      <button className="ml-heading" onClick={() => show("optic")}>
        光信号
        <ChevronRight size={15} />
      </button>
      <Line
        label="接收功率"
        value={rx ? read(p.rx_power_dbm, "dBm", 2) : "—"}
      />
      <div className="ml-meter ml-rx">
        {rx && (
          <span
            style={{
              left:
                Math.max(0, Math.min(100, ((p.rx_power_dbm + 30) / 30) * 100)) +
                "%",
            }}
          />
        )}
      </div>
      <div className="ml-ticks">
        <span>−30</span>
        <span>−24.5</span>
        <span>−8</span>
        <span>0 dBm</span>
      </div>
      <Line
        label="发送功率"
        value={tx ? read(p.tx_power_dbm, "dBm", 2, true) : "—"}
      />
      <Line label="光模块温度" value={temp ? read(p.temp_c, "°C") : "—"} />
      {expanded ? (
        <h3 className="ml-heading">系统资源</h3>
      ) : (
        <button className="ml-heading" onClick={() => show("device")}>
          系统资源
          <ChevronRight size={15} />
        </button>
      )}
      <Line label="CPU 负载 · 1 分钟" value={s.load_1?.toFixed(2) ?? "—"} />
      {expanded && (
        <Line
          label="5 / 15 分钟"
          value={s.load_5.toFixed(2) + " / " + s.load_15.toFixed(2)}
        />
      )}
      <Line
        label="内存使用"
        value={
          memory
            ? Math.round(used / 1024) + " / " + Math.round(total / 1024) + " MB"
            : "—"
        }
      />
      {memory && (
        <div className="ml-meter">
          <div style={{ width: (100 * used) / total + "%" }} />
        </div>
      )}
      <Line
        label="芯片温度"
        value={s.soc_temp_c > 0 ? read(s.soc_temp_c, "°C") : "—"}
      />
    </>
  )
}
function Optics() {
  const {
    o: { pon: p },
  } = useDevice()
  const rx = Number.isFinite(p.rx_power_dbm) && p.rx_power_dbm !== 0
  const tx = Number.isFinite(p.tx_power_dbm) && (p.online || p.tx_power_dbm !== 0)
  const temp = Number.isFinite(p.temp_c) && (p.online || p.temp_c > 0)
  return (
    <Rows
      items={{
        制式: modes[p.mode] || p.mode,
        注册状态: p.online ? "在线" : "离线",
        链路: p.link_state || "—",
        认证: p.auth_state || "—",
        接收功率: rx ? read(p.rx_power_dbm, "dBm", 2) : "—",
        发送功率: tx ? read(p.tx_power_dbm, "dBm", 2, true) : "—",
        模块温度: temp ? read(p.temp_c, "°C") : "—",
        电压: p.voltage_v > 0 ? read(p.voltage_v, "V", 2) : "—",
        偏置电流: p.bias_ma > 0 ? read(p.bias_ma, "mA") : "—",
        "CRC / EOP": p.crc32_err + " / " + p.eop_err,
      }}
    />
  )
}
// Keep the first entry of each group aligned with its useSubTab default.
const searchTabs: Record<string, readonly [string, string, string][]> = {
  pon: [
    ["auth", "接入与认证", "LOID SN 序列号 MAC PLOAM EPON GPON"],
    ["spoof", "身份伪装与校准", "伪装 DDM 功率偏移"],
    ["hardware", "物理层与硬件", "BOSA 出厂 光模块"],
    ["flows", "OLT 业务流", "OLT OMCI 业务流"],
  ],
  bridge: [
    ["channels", "业务通道", "VLAN 宽带 IPTV通道 桥接"],
    ["ports", "物理网口与 PHY", "PHY 物理层 EEE 流控 自动协商 锁速"],
    ["offload", "硬件卸载 (PPU)", "卸载 offload 硬件直通"],
    ["mgmt", "管理入口", "管理IP 管理地址 MTU 网关 DNS 子网掩码"],
  ],
  security: [
    ["account", "管理员与会话", "密码 root 管理员密码 登录"],
    ["ssh", "SSH 访问", "SSH Dropbear 公钥 密钥 SSH端口"],
    ["acl", "管理访问控制", "白名单 ACL nftables CIDR 访问白名单"],
  ],
  diag: [
    ["light", "光链路趋势", "光功率 收光 发光 趋势 FEC dBm"],
    ["protocol", "ONU 协议", "ONU 协议 事件"],
    ["frames", "控制报文抓包", "抓包 报文 控制帧"],
    ["forward", "PPU 硬件转发", "PPU PPU自检 自检 转发测试"],
    ["ports", "网口与链路", "网口诊断 丢包 错包"],
    ["iptv", "IPTV 组播", "IPTV 组播 IGMP"],
    ["logs", "系统日志", "日志 logread logs"],
  ],
  system: [
    ["update", "固件与热更新", "固件 热更新 升级 sysupgrade"],
    ["backup", "时间与备份", "NTP 校时 时间同步 备份 恢复配置 导出"],
    ["hardware", "硬件与电源", "CPU 调频 指示灯 LED 熄灯 闪存 UBI"],
    ["power", "重启与重置", "重启 重置 恢复出厂"],
  ],
}

function normalizeSearch(text: string) {
  return text.normalize("NFKC").toLowerCase().replace(/\s+/g, "")
}

function searchScore(query: string, name: string, keywords: string) {
  const title = normalizeSearch(name)
  const aliases = keywords.split(" ").map(normalizeSearch)
  if (title === query) return 5
  if (aliases.includes(query)) return 4
  if (title.startsWith(query)) return 3
  if (aliases.some((word) => word.startsWith(query))) return 2
  return title.includes(query) || aliases.some((word) => word.includes(query)) ? 1 : 0
}

function SearchPanel({
  pages,
  go,
  inspect,
  show,
}: {
  pages: Pages
  go: (key: string) => void
  inspect: (key: string) => void
  show: (key: Drawer) => void
}) {
  const { o } = useDevice()
  const [query, set] = useState("")
  const [selected, select] = useState(0)
  const listId = useId()
  const q = normalizeSearch(query)
  const targets = [
    {
      name: o.system.model || o.system.hostname,
      detail: "设备信息",
      keywords: `设备 设备信息 型号 内核 内存 温度 ${o.system.hostname}`,
      action: () => show("device"),
      Icon: Router,
    },
    ...["pon", "lan1", "lan2", "lan3", "lan4"].map((id) => ({
      name: id.toUpperCase(),
      detail: id === "pon" ? "光口" : "物理端口",
      keywords: id === "pon" ? "光口 光纤 光信号" : "网口 物理端口 端口 以太网",
      action: () => inspect(id),
      Icon: EthernetPort,
    })),
    ...pages.flatMap(([key, name, Icon]) => [
      {
        name,
        detail: "页面",
        keywords: key === "overview" ? "拓扑 流量 状态" : "",
        action: () => go(key),
        Icon,
      },
      ...(q ? searchTabs[key] || [] : []).map(([tab, label, keywords]) => ({
        name: label,
        detail: name,
        keywords,
        action: () => go(key + "/" + tab),
        Icon,
      })),
    ]),
  ]
  const results = targets
    .map((item) => ({ ...item, score: q ? searchScore(q, item.name, item.keywords) : 1 }))
    .filter((item) => item.score > 0)
    .sort((a, b) => b.score - a.score)
  const active = Math.min(selected, results.length - 1)
  const activeId = active >= 0 ? listId + "-" + active : undefined
  useEffect(() => {
    if (activeId) document.getElementById(activeId)?.scrollIntoView({ block: "nearest" })
  }, [activeId, q])
  return (
    <>
      <Input
        autoFocus
        role="combobox"
        aria-autocomplete="list"
        aria-expanded="true"
        aria-controls={listId}
        aria-activedescendant={activeId}
        aria-describedby={listId + "-hint"}
        aria-label={titles.search}
        placeholder="搜索设备、端口或功能，如 SSH"
        value={query}
        onChange={(e) => {
          set(e.target.value)
          select(0)
        }}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return
          if (e.key === "Enter") {
            e.preventDefault()
            results[active]?.action()
          } else if (results.length && (e.key === "ArrowDown" || e.key === "ArrowUp")) {
            e.preventDefault()
            const step = e.key === "ArrowDown" ? 1 : -1
            select((active + step + results.length) % results.length)
          }
        }}
      />
      <small className="ml-search-hint" id={listId + "-hint"}>↑ ↓ 选择　Enter 打开　Esc 关闭</small>
      <div className="ml-list ml-search-results" id={listId} role="listbox" aria-label="搜索结果">
        {results.map(({ name, detail, action, Icon }, index) => (
          <button
            key={detail + "/" + name}
            type="button"
            id={listId + "-" + index}
            role="option"
            tabIndex={-1}
            aria-selected={active === index}
            onMouseDown={(event) => event.preventDefault()}
            onClick={action}
          >
            <Icon size={17} />
            {name}
            <small>{detail}</small>
          </button>
        ))}
      </div>
      {!results.length && <small role="status">没有匹配的设备、端口或功能</small>}
    </>
  )
}
export function Shell({
  pages,
  page,
  title,
  children,
  offline,
  paused,
  togglePause,
  themePref,
  theme,
}: {
  pages: Pages
  page: string
  title: string
  children: ReactNode
  offline: boolean
  paused: boolean
  togglePause: () => void
  themePref: Theme
  theme: (t: Theme) => void
}) {
  const { o, auth, execute, checkAuth, confirm, busy, pending } = useDevice()
  const home = page === "overview"
  const [drawer, show] = useState<Drawer>()
  const [bridge, load] = useState<BridgePageConfig | null>()
  const [target, inspect] = useState("")
  const ThemeIcon = themes.find(([k]) => k === themePref)![2]
  useEffect(() => {
    if (!home) {
      load(undefined)
      return
    }
    const controller = new AbortController()
    api<BridgePageConfig>(
      "bridge",
      undefined,
      AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]),
    )
      .then((data) => {
        if (!controller.signal.aborted) load(data)
      })
      .catch(() => {
        if (!controller.signal.aborted) load(null)
      })
    return () => controller.abort()
  }, [home, pending])
  useEffect(() => {
    const shortcut = (e: KeyboardEvent) => {
      if (e.isComposing || e.keyCode === 229) return
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault()
        if (!document.querySelector('[role="dialog"],dialog[open]'))
          show("search")
      }
    }
    const cancel = () => inspect("")
    window.addEventListener("keydown", shortcut)
    window.addEventListener("ml-navigation-cancelled", cancel)
    return () => {
      window.removeEventListener("keydown", shortcut)
      window.removeEventListener("ml-navigation-cancelled", cancel)
    }
  }, [])
  useEffect(() => {
    show(undefined)
  }, [page, pending])
  useEffect(() => {
    if (target && home && !drawer) {
      // Let the search dialog release its focus trap and pointer-events lock before mounting the port inspector.
      let inner = 0
      const outer = requestAnimationFrame(() => {
        inner = requestAnimationFrame(() => {
          document
            .querySelector<HTMLButtonElement>(".ml-find")
            ?.focus({ preventScroll: true })
          window.dispatchEvent(new CustomEvent("ml-inspect", { detail: target }))
          inspect("")
        })
      })
      return () => {
        cancelAnimationFrame(outer)
        if (inner) cancelAnimationFrame(inner)
      }
    }
  }, [target, home, drawer])
  function go(key: string) {
    show(undefined)
    const [parent, tab] = key.split("/")
    const currentTab = location.hash.split("/")[1] || searchTabs[page]?.[0][0]
    if (parent !== page || (tab && tab !== currentTab)) {
      // Let the dashboard accept or cancel the route before moving the viewport.
      location.hash = key
      if (parent !== page || ((page === "security" || page === "system") && hasDraft())) return
    }
    window.scrollTo(0, 0)
  }
  const status = offline
    ? "连接中断"
    : o.mock_mode
      ? "演示数据"
      : o.pon.online
        ? "光口在线"
        : "光口离线"
  const pauseLabel = paused ? "继续采样" : "暂停采样"
  const clock =
    o.system.local_time?.match(/\d\d:\d\d:\d\d/)?.[0] ||
    new Date(o.timestamp).toLocaleTimeString()
  const links = pages.map(([key, name, Icon]) => (
    <button
      key={key}
      className="ml-icon"
      aria-label={name}
      aria-current={key === page ? "page" : undefined}
      onClick={() => go(key)}
    >
      <Icon size={19} />
      <span>{name}</span>
    </button>
  ))
  return (
    <BridgeContext.Provider value={bridge}>
      <header className="ml-header">
        <button
          className="ml-logo"
          aria-label="设备详情"
          onClick={() => show("device")}
        >
          <Mark />
        </button>
        <button
          className="ml-icon ml-menu"
          aria-label="导航"
          onClick={() => show("menu")}
        >
          <Menu />
        </button>
        <strong>Modemlab</strong>
        <button className="ml-cap" onClick={() => go("overview")}>
          <Network />
          网络
        </button>
        <button
          className="ml-find"
          aria-label={titles.search}
          aria-keyshortcuts="Control+k Meta+k"
          onClick={() => show("search")}
        >
          <Search />
          <span>{titles.search}</span>
          <kbd>Ctrl K</kbd>
        </button>
        <small className="ml-status">
          {o.readonly ? "只读 · " : ""}
          {status}
          <time>{clock}</time>
        </small>
        {home && (
          <button
            className="ml-icon ml-pause"
            onClick={togglePause}
            title={pauseLabel}
            aria-label={pauseLabel}
          >
            {paused ? <Play /> : <Pause />}
          </button>
        )}
        <button
          className="ml-icon"
          aria-label="切换主题"
          title="切换主题"
          onClick={() => show("theme")}
        >
          <ThemeIcon />
        </button>
        <button
          className="ml-icon ml-user"
          aria-label="管理员账户"
          onClick={() => show("account")}
        >
          <UserRound />
        </button>
      </header>
      <div className={home ? "ml-grid ml-overview" : "ml-grid"}>
        <nav className="ml-nav" aria-label="主导航">
          {links}
        </nav>
        {home && (
          <aside className="ml-aside" aria-label="设备信息">
            <DevicePanel show={show} offline={offline} />
          </aside>
        )}
        <main className={home ? "ml-home" : "ml-page"}>
          {!home && <h1>{title}</h1>}
          {home && <h1 className="sr-only">{title}</h1>}
          {children}
        </main>
      </div>
      {drawer && (
        <Dialog
          open
          onOpenChange={(v) => {
            if (!v) show(undefined)
          }}
        >
          <DialogContent
            className={drawer === "search" ? "ml-drawer ml-search-drawer" : "ml-drawer"}
            onEscapeKeyDown={(event) => {
              if (drawer === "search" && (event.isComposing || event.keyCode === 229))
                event.preventDefault()
            }}
            onCloseAutoFocus={(event) => {
              if (target) event.preventDefault()
            }}
          >
            <DialogTitle>{titles[drawer]}</DialogTitle>
            <DialogDescription className="sr-only">
              Modemlab · {titles[drawer]}
            </DialogDescription>
            {drawer === "menu" && <div className="ml-list">{links}</div>}
            {drawer === "search" && (
              <SearchPanel
                pages={pages}
                show={show}
                inspect={(key) => {
                  go("overview")
                  inspect(key)
                }}
                go={go}
              />
            )}
            {drawer === "device" && (
              <div>
                <DevicePanel expanded show={show} offline={offline} />
              </div>
            )}
            {drawer === "optic" && (
              <>
                <Optics />
                <Button variant="outline" onClick={() => go("diag")}>
                  查看诊断与日志
                </Button>
              </>
            )}
            {drawer === "theme" && (
              <div className="ml-list">
                {themes.map(([key, name, Icon]) => (
                  <button
                    key={key}
                    aria-pressed={themePref === key}
                    onClick={() => {
                      theme(key)
                      show(undefined)
                    }}
                  >
                    <Icon size={18} />
                    {name}
                    {key === themePref && (
                      <Check size={16} className="ml-auto" />
                    )}
                  </button>
                ))}
              </div>
            )}
            {drawer === "account" && (
              <>
                <Rows
                  items={{
                    账户: "root",
                    访问权限: o.readonly ? "只读" : "可管理",
                    会话: auth.auth_required ? "已登录" : "免登录",
                  }}
                />
                <Button variant="outline" onClick={() => go("security")}>
                  访问与安全
                </Button>
                {auth.auth_required && (
                  <Button
                    disabled={busy}
                    onClick={() => {
                      const logout = async () => {
                        show(undefined)
                        await api("auth/logout", {})
                        checkAuth()
                      }
                      if (hasDraft()) {
                        show(undefined)
                        confirm({
                          title: "放弃变更并退出登录？",
                          detail: "当前页面有未应用的变更，退出登录后将丢失。",
                          label: "退出登录",
                          danger: true,
                          local: true,
                          run: logout,
                        })
                      } else {
                        execute(logout)
                      }
                    }}
                  >
                    <LogOut />
                    退出登录
                  </Button>
                )}
              </>
            )}
          </DialogContent>
        </Dialog>
      )}
    </BridgeContext.Provider>
  )
}
