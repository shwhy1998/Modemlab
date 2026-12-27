import { useEffect, useRef, useState, type ReactNode } from "react"
import {
  Activity,
  ArrowDownWideNarrow,
  ArrowUpWideNarrow,
  Check,
  CheckCircle2,
  Copy,
  EthernetPort,
  FileCode2,
  MinusCircle,
  Network,
  Radio,
  RefreshCw,
  ScrollText,
  Tv,
  XCircle,
} from "lucide-react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { api, Choices, errorText, Rows, useSubTab } from "./shared"
import type {
  DiagResponse,
  FrameReport,
  IPTVReport,
  ONUReport,
  OpticalSample,
  PPUSelftestResult,
} from "./types"
import { Optics, pair, stamp, state } from "./Optics"
import "./diagnostics.css"

const diagTabs = [
  "light",
  "protocol",
  "frames",
  "forward",
  "ports",
  "iptv",
  "logs",
] as const
type DiagTab = (typeof diagTabs)[number]

type Snapshot = DiagResponse & {
  onu: ONUReport
  history: OpticalSample[]
  at: number
}

const auth: Record<string, string> = {
  authenticated: "已认证",
  authenticated_by_olt: "OLT 已认证",
  not_authenticated: "未认证",
  unauthenticated: "未认证",
  pending: "等待中",
  failed: "认证失败",
  denied: "已拒绝",
  unknown: "未知",
}
const groupStatus: Record<string, string> = {
  matched: "组与 VLAN 匹配",
  mdb_only: "仅软件订阅",
  npu_only: "仅硬件表项",
  unknown: "未确认",
}

function Grid({
  head,
  rows,
  empty = "暂无记录",
  className,
}: {
  head: string
  rows: ReactNode[][]
  empty?: string
  className?: string
}) {
  const cols = head.split("|")
  const columnClass = cols.map((v) =>
    /^(序号|字节|GID|启动后|剩余时间|槽位|FDB|[收发][发送接]|接收)/.test(v)
      ? "dg-num"
      : /^(接口|网桥|时间|设备时间|地址|VLAN|组播地址|端口|链路标志|PON|LAN|组播口)/.test(
            v,
          )
        ? "dg-id"
        : undefined,
  )
  return (
    <div className={"dg-table-wrap" + (className ? " " + className : "")}>
      <table>
        <thead>
          <tr>
            {cols.map((v, i) => (
              <th key={v} className={columnClass[i]}>
                {v}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.length ? (
            rows.map((row, i) => (
              <tr key={i}>
                {row.map((value, k) => (
                  <td className={columnClass[k]} key={k}>
                    {value ?? "—"}
                  </td>
                ))}
              </tr>
            ))
          ) : (
            <tr>
              <td colSpan={cols.length} className="dg-empty-cell">
                {empty}
              </td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  )
}

function check(v: unknown, on = "通过", off = "未通过") {
  return (
    <span className={v === true ? "dg-good" : v === false ? "dg-warn" : ""}>
      {state(v, on, off)}
    </span>
  )
}

function Protocol({ onu }: { onu: ONUReport }) {
  const e = onu.epon ?? {},
    d = onu.driver ?? {},
    p = onu.pond ?? {}
  const epon = /epon/i.test(onu.mode) || Object.keys(e).length > 0
  return (
    <div className="dg-stack">
      <div className="dg-kv-grid">
        <section className="dg-kv-card">
          <div className="dg-block-head">
            <h3>{epon ? "MPCP 注册与调度" : "PLOAM 与 OMCI"}</h3>
          </div>
          <Rows
            items={
              epon
                ? {
                    下行同步: check(e.ds_sync, "已同步", "未同步"),
                    注册状态: check(e.registered, "已注册", "未注册"),
                    LLID:
                      e.registered && e.assigned_llid !== 65535
                        ? e.assigned_llid
                        : "—",
                    "发现 / 常规 GATE": pair(
                      e.mpcp_rx_disgate,
                      e.mpcp_rx_norgate,
                    ),
                    "注册请求 / 接收": pair(
                      e.mpcp_tx_reg_req,
                      e.mpcp_rx_register,
                    ),
                    "注册确认 ACK": e.mpcp_tx_reg_ack,
                    "上行 REPORT": e.mpcp_tx_report,
                    "拒绝 / 注销": pair(e.mpcp_nack_cnt, e.mpcp_dereg_cnt),
                  }
                : {
                    "PLOAM 收 / 发": pair(d.ploam_rx_cnt, d.ploam_tx_cnt),
                    "OMCI 收 / 发": pair(d.omci_rx_cnt, d.omci_tx_cnt),
                    "去激活 / 禁用 SN": pair(d.deactivate_cnt, d.disable_sn_cnt),
                    硬件中断: d.irq_cnt,
                  }
            }
          />
        </section>

        <section className="dg-kv-card">
          <div className="dg-block-head">
            <h3>认证与守护进程</h3>
          </div>
          <Rows
            items={{
              协议发现: state(p.oam_discovery_complete, "完成", "等待中"),
              "CTC 版本":
                p.oam_ctc_supported === false ? "不支持" : p.oam_ctc_version,
              认证状态:
                auth[String(p.authentication_meaning)] ??
                (p.authentication_meaning || "—"),
              业务就绪: check(d.service_ready, "是", "否"),
              "OAM 收 / 发": pair(e.rx_oam_cnt, e.tx_oam_cnt),
              "守护进程收 / 发": pair(p.rx_messages, p.tx_messages),
              解析错误: p.parse_errors,
              三重搅动: state(e.churning_active),
            }}
          />
        </section>
      </div>

      <section className="dg-block">
        <div className="dg-block-head">
          <h3>光口事件记录</h3>
          <small>按序号倒序显示，启动校时前的时间可能不准确</small>
        </div>
        <Grid
          head="序号|设备时间|类型|事件摘要"
          rows={(onu.events ?? []).map((v) => [
            v.sequence,
            stamp(v.timestamp_ms, true),
            v.kind === "lifecycle" ? "状态变更" : v.kind.toUpperCase(),
            v.summary,
          ])}
          empty="暂无光口事件"
        />
      </section>
    </div>
  )
}

function FramesPane({
  frames,
  read,
  busy,
}: {
  frames?: FrameReport
  read: () => void
  busy: boolean
}) {
  return (
    <div className="dg-stack">
      <section className="dg-block">
        <div className="dg-block-head">
          <div>
            <h3>OAM / OMCI 控制帧快照</h3>
            <small>
              {frames
                ? `累计捕获 ${frames.total_captured ?? "—"} 条 · 当前展示 ${frames.frames?.length ?? 0} 条脱敏记录`
                : "按需抓取最近 32 条光口协议控制报文（已自动脱敏）"}
            </small>
          </div>
          <Button variant="default" size="sm" disabled={busy} onClick={read}>
            <RefreshCw size={14} className={busy ? "animate-spin" : undefined} />
            {frames ? "重新读取快照" : "读取报文快照"}
          </Button>
        </div>

        {frames ? (
          <>
            <Grid
              head="启动后 (s)|方向|协议|字节|脱敏摘要"
              rows={(frames.frames ?? []).map((v) => [
                (v.mono_ns / 1e9).toFixed(3),
                v.dir,
                v.protocol.replace("_", " ").toUpperCase(),
                v.len,
                v.summary,
              ])}
              empty="暂未捕获到控制帧"
            />
            {frames.warnings?.map((w) => (
              <p key={w} className="dg-warn">
                {w}
              </p>
            ))}
          </>
        ) : (
          <div className="dg-empty-card">
            点击右上角「读取报文快照」按需拉取 OAM / OMCI 控制帧记录。
          </div>
        )}
      </section>
    </div>
  )
}

const vid = (n: number | null) =>
  n == null ? "—" : n === 0 ? "无标签" : String(n)

function IPTV({ data }: { data: IPTVReport }) {
  const n = data.npu
  return (
    <div className="dg-stack">
      <section className="dg-block">
        <div className="dg-block-head">
          <h3>NPU 硬件组播引擎</h3>
          <span className={n?.enabled ? "ml-pill-ok" : "ml-pill-muted"}>
            {state(n?.enabled, "已开启", "已关闭")}
          </span>
        </div>
        {n ? (
          <div className="dg-kpis">
            <div className="dg-kpi">
              <small>活跃组播组</small>
              <strong>{n.active_groups}</strong>
            </div>
            <div className="dg-kpi">
              <small>活跃 ACL</small>
              <strong>{n.active_acls}</strong>
            </div>
            <div className="dg-kpi">
              <small>同步 / 安装</small>
              <strong>{pair(n.syncs, n.installs)}</strong>
            </div>
            <div className="dg-kpi">
              <small>更新 / 移除 · 错误</small>
              <strong>
                {pair(n.updates, n.removals)} · {n.errors}
              </strong>
            </div>
          </div>
        ) : (
          <div className="dg-empty-card">暂未读取到 NPU 硬件组播表。</div>
        )}
      </section>

      <section className="dg-block">
        <div className="dg-block-head">
          <h3>IGMP Snooping 状态</h3>
          <small>自动管理：{state(data.auto_snooping)} · 以内核运行值为准</small>
        </div>
        <Grid
          head="网桥|配置值|内核运行值|查询器"
          rows={(data.snooping_bridges ?? []).map((b) => [
            b.name,
            state(b.snooping_config),
            state(b.snooping),
            state(b.querier),
          ])}
        />
      </section>

      {!data.bridges?.length && (
        <div className="dg-empty-card">未发现可检查的 IPTV 组播通道。</div>
      )}

      {data.bridges?.map((b) => (
        <section className="dg-block" key={b.name}>
          <div className="dg-block-head">
            <h3>通道 {b.name}</h3>
            <small className="mono">
              单播 {vid(b.pon_vlan)} · 组播 {vid(b.mcast_vlan)} → 出口{" "}
              {vid(b.lan_vlan)}
            </small>
          </div>
          <div className="dg-kv-grid">
            <div className="dg-kv-card">
              <Rows
                items={{
                  实际成员: b.members?.join(" · ") || "—",
                  路由端口: b.router_ports?.join(" · ") || "—",
                  网桥成员: check(b.members_ok, "与配置一致", "与配置不符"),
                  "PPU 槽位": check(b.ppu, "已匹配", "未匹配"),
                }}
              />
            </div>
            <div className="dg-kv-card">
              <Rows
                items={{
                  "MDB 表": check(b.mdb_ok, "读取成功", "读取失败"),
                  ...(b.mcast_vlan
                    ? {
                        "MAC 学习": check(b.learning_off, "已关闭", "已开启"),
                        未知单播泛洪: check(b.flood_off, "已关闭", "已开启"),
                        双向防回流: b.pon_vlan
                          ? check(b.isolation, "已加载", "规则不完整")
                          : "不适用",
                      }
                    : {}),
                }}
              />
            </div>
          </div>
          <Grid
            head="组播地址|端口|剩余时间|GID|VLAN 入站 → 出站|软硬表对照"
            rows={(b.groups ?? []).map((g) => [
              g.address,
              g.port || "—",
              g.ttl_seconds == null ? "—" : Math.ceil(g.ttl_seconds) + " 秒",
              g.gid,
              vid(g.in_vid) + " → " + vid(g.out_vid),
              <span
                className={
                  g.state === "matched"
                    ? "dg-good"
                    : g.state === "unknown"
                      ? ""
                      : "dg-warn"
                }
              >
                {groupStatus[g.state] ?? "未确认"}
              </span>,
            ])}
            empty="当前无活跃组播订阅"
          />
        </section>
      ))}
    </div>
  )
}

function Forward({
  data,
  selftest,
  testing,
  runSelftest,
}: {
  data: Snapshot
  selftest?: PPUSelftestResult
  testing: boolean
  runSelftest: () => void
}) {
  const summary: Record<string, string> = {},
    slots: ReactNode[][] = [],
    punts: string[] = []
  let hasPunt = false
  for (const line of data.ppu_raw.trim().split(/\r?\n/)) {
    const slot = line.match(/^\s*slot\[(\d+)\]:?\s*(.*)/),
      punt = line.match(/^\s*(punt\[\d+\])[:=]?\s*(.*)/)
    const kv = Object.fromEntries(
      [...line.matchAll(/(\w+)=([^\s]+)/g)].map((m) => [m[1], m[2]]),
    )
    if (slot) {
      const lan = kv.lan || kv.ports
      const vlan = (explicit: string, dev?: string) =>
        Number(explicit || dev?.match(/\.(\d+)$/)?.[1]) || "—"
      slots.push([
        slot[1],
        kv.br || kv.bridge || slot[2].split(/\s/)[0],
        kv.mode,
        kv.pon,
        kv.mcast,
        lan,
        [
          vlan(kv.uni || kv.uni_vid, kv.pon),
          vlan(kv.mc_vid, kv.mcast),
          vlan(kv.lan_vid, lan),
        ].join(" / "),
        pair(kv.fdb_hw, kv.fdb_sw),
      ])
    } else if (punt) {
      hasPunt = true
      punt[2].split(/\s+/).forEach((v, i) => {
        if (Number(v.split("=").at(-1)) > 0)
          punts.push(punt[1] + " " + (v.includes("=") ? v : i + "=" + v))
      })
    } else Object.assign(summary, kv)
  }
  const flags = ["ppu_armed", "d13u_armed", "vid_key_active"]
    .filter((k) => /^(1|true|Y)$/i.test(summary[k]))
    .map((k) => k.split("_")[0].toUpperCase())

  return (
    <div className="dg-stack">
      <section className="dg-block">
        <div className="dg-block-head">
          <h3>PPU 硬件卸载槽位</h3>
          <small className="mono">{flags.join(" · ") || "未检测到启用项"}</small>
        </div>
        <div className="dg-kpis">
          <div className="dg-kpi">
            <small>活跃槽位</small>
            <strong>{summary.active_count ?? "—"}</strong>
          </div>
          <div className="dg-kpi">
            <small>PON 槽位</small>
            <strong>{summary.pon_active_count ?? "—"}</strong>
          </div>
          <div className="dg-kpi">
            <small>FDB 硬件 / 缓存</small>
            <strong>{pair(summary.fdb_hw, summary.fdb_cache)}</strong>
          </div>
          <div className="dg-kpi">
            <small>溢出计数</small>
            <strong>{summary.ovf ?? "0"}</strong>
          </div>
        </div>
        <Grid
          head="槽位|网桥|模式|PON 入站|组播口|LAN 出站|VLAN 单播 / 组播 / 出口|FDB 硬件 / 软件"
          rows={slots}
          empty="当前无活跃硬件槽位"
        />
        {hasPunt && (
          <small>软路径上送：{punts.join(" · ") || "计数均为 0"}</small>
        )}
        {["ut_slots_full", "tag_slots_full", "ovf", "ovf_busy"].some(
          (k) => Number(summary[k]) > 0,
        ) && <p className="dg-warn">检测到硬件槽位满或溢出</p>}
      </section>

      <section className="dg-block">
        <div className="dg-block-head">
          <div>
            <h3>PPU 硬件自检</h3>
            <small>执行 zwrt-ppu-selftest 全量核验硬件卸载微码与转发路径</small>
          </div>
          <Button
            size="sm"
            variant="outline"
            disabled={testing}
            onClick={runSelftest}
          >
            <Activity size={14} />
            {testing ? "正在自检…" : selftest ? "重新自检" : "运行自检"}
          </Button>
        </div>
        {selftest ? (
          <div className="dg-st-wrap">
            <div className="dg-st-summary">
              <strong>自检汇总</strong>
              <span
                className={selftest.passed ? "ml-pill-ok" : "ml-pill-warn"}
              >
                {selftest.summary}
              </span>
            </div>
            <div className="dg-st-list">
              {selftest.items.map((item) => {
                const skipped =
                  item.passed && /^\[跳过\]\s*/.test(item.detail || "")
                const detail = (item.detail || "").replace(/^\[跳过\]\s*/, "")
                return (
                  <div className="dg-st-item" key={item.name}>
                    <div className="dg-st-head">
                      <div className="dg-st-title">
                        {skipped ? (
                          <MinusCircle
                            size={15}
                            className="text-muted-foreground shrink-0"
                          />
                        ) : item.passed ? (
                          <CheckCircle2
                            size={15}
                            className="text-[var(--green)] shrink-0"
                          />
                        ) : (
                          <XCircle
                            size={15}
                            className="text-[var(--destructive)] shrink-0"
                          />
                        )}
                        <span className="dg-st-name mono">{item.name}</span>
                      </div>
                      <span
                        className={
                          "dg-st-badge " +
                          (skipped
                            ? "dg-st-skip"
                            : item.passed
                              ? "dg-st-ok"
                              : "dg-st-fail")
                        }
                      >
                        {skipped ? "跳过" : item.passed ? "通过" : "失败"}
                      </span>
                    </div>
                    {detail && <p className="dg-st-detail mono">{detail}</p>}
                  </div>
                )
              })}
            </div>
          </div>
        ) : (
          <div className="dg-empty-card">
            点击「运行自检」即时检测 PPU / D13U / PON SerDes / ZCAM 硬件状态。
          </div>
        )}
      </section>
    </div>
  )
}

function PortsPane({ data }: { data: Snapshot }) {
  const [all, show] = useState(false)
  const links = data.net_raw
    .trim()
    .split(/\r?\n/)
    .filter(Boolean)
    .map((line) => line.trim().split(/\s+/))
    .map(([name, s, ...rest]) => {
      const address = rest[0]?.includes(":") ? rest.shift() : null
      return [name.replace(/:$/, ""), s, address, rest.join(" ") || "—"]
    })
    .filter(
      ([id]) =>
        all ||
        !/^(ip6tnl0|tunl0|sit0|gre0|gretap0|erspan0|ip6gre0)(@|$)/.test(
          String(id),
        ),
    )

  return (
    <div className="dg-stack">
      <section className="dg-block">
        <div className="dg-block-head">
          <h3>接口错误与丢弃统计</h3>
          <small>物理网口与 PON 接口累计错误与丢包计数</small>
        </div>
        <Grid
          head="接口|接收错误|发送错误|接收丢弃|发送丢弃"
          rows={(data.onu.ports ?? []).map((p) => [
            p.name,
            p.rx_errors,
            p.tx_errors,
            p.rx_dropped,
            p.tx_dropped,
          ])}
        />
      </section>

      <section className="dg-block">
        <div className="dg-block-head">
          <h3>内核网口链路</h3>
          <label className="flex items-center gap-2 cursor-pointer">
            <small>显示虚拟隧道接口</small>
            <Switch checked={all} onCheckedChange={show} />
          </label>
        </div>
        <Grid head="接口|状态|MAC 地址|链路标志" rows={links} />
      </section>
    </div>
  )
}

function Logs({ raw }: { raw: string }) {
  const [query, search] = useState(""),
    [level, filter] = useState("all"),
    [reverse, sort] = useState(true),
    [copied, setCopied] = useState(false)
  const lines = raw.split(/\r?\n/).filter((v) => v.trim())
  const matched = lines
    .filter((s) => s.toLowerCase().includes(query.trim().toLowerCase()))
    .flatMap((line) => {
      const m = line.match(
        /^\w+\s+(\w+\s+\d+\s+\d+:\d+:\d+)\s+\d+\s+\w+\.(\w+)\s+([^:]+):\s*(.*)$/i,
      )
      const severity = m?.[2] ?? "—",
        error = /^(err|error|emerg|alert|crit)$/i.test(severity),
        warn = /^warn(ing)?$/i.test(severity)
      if ((level === "err" && !error) || (level === "warn" && !error && !warn))
        return []
      return [
        {
          raw: line,
          cells: [
            m?.[1],
            <span
              className={
                error
                  ? "dg-lvl dg-lvl-err"
                  : warn
                    ? "dg-lvl dg-lvl-warn"
                    : "dg-lvl"
              }
            >
              {severity}
            </span>,
            m?.[3],
            m?.[4] ?? line,
          ],
        },
      ]
    })
  const ordered = reverse ? [...matched].reverse() : matched
  return (
    <section className="dg-logs">
      <div className="dg-log-bar">
        <Choices
          items={{ all: "全部", warn: "警告及以上", err: "仅错误" }}
          value={level}
          set={filter}
        />
        <Input
          type="search"
          aria-label="搜索日志"
          placeholder="搜索模块、消息或时间…"
          value={query}
          onChange={(e) => search(e.target.value)}
        />
        <Button variant="outline" size="sm" onClick={() => sort(!reverse)}>
          {reverse ? <ArrowDownWideNarrow size={14} /> : <ArrowUpWideNarrow size={14} />}
          {reverse ? "最新在前" : "最早在前"}
        </Button>
        <Button
          variant="outline"
          size="sm"
          disabled={!ordered.length}
          onClick={() =>
            navigator.clipboard
              ?.writeText(ordered.map((r) => r.raw).join("\n"))
              .then(() => {
                setCopied(true)
                setTimeout(() => setCopied(false), 1500)
              })
          }
        >
          {copied ? <Check size={14} /> : <Copy size={14} />}
          {copied ? "已复制" : "复制"}
        </Button>
      </div>
      <Grid
        className="dg-log-table"
        head="时间|级别|模块|日志消息"
        rows={ordered.map((r) => r.cells)}
        empty={lines.length ? "无匹配结果" : "暂无日志"}
      />
      <div className="dg-log-foot">
        <small>
          显示 {ordered.length} / {lines.length} 条记录
        </small>
      </div>
    </section>
  )
}

export function Diagnostics() {
  const [tab, select] = useSubTab<DiagTab>("diag", diagTabs, "light")
  const [data, setData] = useState<Snapshot>(),
    [tv, setTv] = useState<IPTVReport & { at: number }>()
  const [frames, capture] = useState<FrameReport>(),
    [selftest, setSelftest] = useState<PPUSelftestResult>(),
    [testing, setTesting] = useState(false),
    [error, fail] = useState(""),
    [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)
  const iptv = tab === "iptv"

  async function load(kind: "frames" | "iptv" | "diag") {
    if (active.current) return
    const c = new AbortController()
    const timeout = window.setTimeout(() => c.abort("timeout"), 15000)
    active.current = c
    setBusy(true)
    const path = "system/diag" + (kind === "diag" ? "" : "/" + kind)
    try {
      if (kind === "frames")
        capture(await api<FrameReport>(path, undefined, c.signal))
      else if (kind === "iptv")
        setTv(await api<IPTVReport & { at: number }>(path, undefined, c.signal))
      else setData(await api<Snapshot>(path, undefined, c.signal))
      fail("")
    } catch (e) {
      if (c.signal.reason === "timeout") fail("设备响应超时")
      else if (!c.signal.aborted) fail(errorText(e))
    } finally {
      clearTimeout(timeout)
      if (active.current === c) {
        active.current = null
        setBusy(false)
      }
    }
  }

  async function runSelftest() {
    if (testing) return
    setTesting(true)
    select("forward")
    try {
      setSelftest(await api<PPUSelftestResult>("system/ppu-selftest", {}))
    } catch (e) {
      fail(errorText(e))
    } finally {
      setTesting(false)
    }
  }

  useEffect(() => {
    const refresh = () => load(iptv ? "iptv" : "diag")
    const timer = setInterval(refresh, 10000)
    let cancelled = false
    const start = async () => {
      while (active.current && !cancelled)
        await new Promise((r) => setTimeout(r, 100))
      if (!cancelled) void refresh()
    }
    void start()
    return () => {
      clearInterval(timer)
      cancelled = true
    }
  }, [iptv])

  useEffect(
    () => () => {
      active.current?.abort()
      active.current = null
    },
    [],
  )

  const updated = (iptv ? tv : data)?.at
  const warnings =
    tab === "light" || tab === "protocol" ? data?.onu.warnings : []

  const navItems = [
    { key: "light", label: "光链路趋势", icon: Activity },
    { key: "protocol", label: "ONU 协议", icon: Radio },
    { key: "frames", label: "控制报文抓包", icon: FileCode2 },
    { key: "forward", label: "PPU 硬件转发", icon: Network },
    { key: "ports", label: "网口与链路", icon: EthernetPort },
    { key: "iptv", label: "IPTV 组播", icon: Tv },
    { key: "logs", label: "系统日志", icon: ScrollText },
  ] as const

  const titles: Record<DiagTab, [string, string]> = {
    light: ["光链路趋势", "24 小时内存光功率与温度曲线、FEC 纠错统计与光模块状态。"],
    protocol: ["ONU 协议与事件", "EPON / GPON 协议状态机、认证守护进程与光口事件记录。"],
    frames: ["控制报文抓包", "按需拉取 OAM / OMCI 脱敏控制帧快照用于协议排障。"],
    forward: ["PPU 硬件转发", "D13U 二层直通硬件槽位、FDB 统计与 PPU 硬件自检。"],
    ports: ["网口与链路", "物理网口错误丢包计数与内核网络接口链路状态。"],
    iptv: ["IPTV 组播对照", "NPU 硬件组播引擎、IGMP Snooping 与软硬表项一致性核对。"],
    logs: ["系统日志 (logread)", "按日志级别与关键词实时筛选设备运行日志。"],
  }

  return (
    <div className="ml-pane">
      <aside className="ml-pane-side" aria-label="诊断与日志导航">
        <div className="ml-pane-head">
          <h1>诊断与日志</h1>
          <div className="ml-pane-status">
            <span className={error ? "ml-pane-warn" : "ml-pane-ok"}>
              {error ? "采集异常" : "每 10 秒自动采样"}
            </span>
            <span className="ml-pane-sub">
              {updated
                ? stamp(updated * 1000, true)
                    .split(" ")
                    .at(-1) + " 更新"
                : "等待首次采样"}
            </span>
          </div>
        </div>

        <nav className="ml-pane-nav">
          {navItems.map(({ key, label, icon: Icon }) => (
            <button
              key={key}
              type="button"
              className="ml-pane-item"
              aria-current={tab === key ? "page" : undefined}
              onClick={() => {
                select(key)
                window.scrollTo({ top: 0, behavior: "instant" })
              }}
            >
              <Icon size={16} />
              <span>{label}</span>
            </button>
          ))}
        </nav>

        <div className="ml-pane-ops">
          <span className="ml-pane-ops-label">诊断工具</span>
          <button
            type="button"
            className="ml-pane-op"
            disabled={busy}
            onClick={() => load(iptv ? "iptv" : "diag")}
          >
            <RefreshCw size={14} className={busy ? "animate-spin" : undefined} />
            <span>{busy ? "正在刷新…" : "立即刷新"}</span>
          </button>
        </div>
      </aside>

      <div className="ml-pane-main">
        <div className="ml-pane-content ml-pane-wide diagnostics">
          <header className="ml-pane-title">
            <div>
              <h2>{titles[tab][0]}</h2>
              <small>{titles[tab][1]}</small>
            </div>
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => load(iptv ? "iptv" : "diag")}
            >
              <RefreshCw size={14} className={busy ? "animate-spin" : undefined} />
              刷新
            </Button>
          </header>

          {error && (
            <p role="alert" className="dg-banner-warn">
              读取失败 · {error}
              {updated ? " · 当前显示上次采样数据" : ""}
            </p>
          )}
          {!!warnings?.length && (
            <p className="dg-banner-warn">{warnings.join(" · ")}</p>
          )}
          {(iptv ? !tv : !data) && !error && (
            <div className="dg-empty-card">正在读取诊断数据…</div>
          )}

          {tab === "light" && data && <Optics {...data} />}
          {tab === "protocol" && data && <Protocol onu={data.onu} />}
          {tab === "frames" && (
            <FramesPane
              frames={frames}
              busy={busy}
              read={() => load("frames")}
            />
          )}
          {tab === "forward" && data && (
            <Forward
              data={data}
              selftest={selftest}
              testing={testing}
              runSelftest={runSelftest}
            />
          )}
          {tab === "ports" && data && <PortsPane data={data} />}
          {tab === "iptv" && tv && <IPTV data={tv} />}
          {tab === "logs" && data && <Logs raw={data.log_raw} />}
        </div>
      </div>
    </div>
  )
}
