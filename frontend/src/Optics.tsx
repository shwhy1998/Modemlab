import { useMemo, useState } from "react"
import type { OpticalSample, ONUReport } from "./types"
import { Rows } from "./shared"

type Counter = "corr" | "uncorr" | "crc" | "eop"
type Reading = "tx" | "rx" | "temp"

export const pair = (a: unknown, b: unknown) =>
  [a, b].map((v) => v ?? "—").join(" / ")
function flag(v: unknown): boolean | undefined {
  if (v === true || v === 1) return true
  if (v === false || v === 0) return false
  if (typeof v === "string") {
    const s = v.trim().toLowerCase()
    if (s === "1" || s === "true") return true
    if (s === "0" || s === "false") return false
  }
  return undefined
}
export function state(v: unknown, on = "开启", off = "关闭") {
  const b = flag(v)
  return b === true ? on : b === false ? off : "—"
}
export function stamp(ms: number, seconds = false) {
  const date = new Date(ms)
  if (!ms || !Number.isFinite(date.valueOf())) return "—"
  const pad = (n: number) => String(n).padStart(2, "0")
  return (
    date.getMonth() +
    1 +
    "月" +
    date.getDate() +
    "日 " +
    pad(date.getHours()) +
    ":" +
    pad(date.getMinutes()) +
    (seconds ? ":" + pad(date.getSeconds()) : "")
  )
}

function continuous(a: OpticalSample, b: OpticalSample) {
  return !b.reset && b.at > a.at && b.at - a.at <= 90
}
// Never count across a reset, missing sample, clock jump or counter wrap.
function delta(points: OpticalSample[], key: Counter, windowSec: number) {
  const last = points.at(-1),
    total = last?.[key]
  if (!last || total == null) return "—"
  for (let i = points.length - 1; i > 0; i--) {
    const a = points[i - 1],
      b = points[i],
      from = a[key],
      to = b[key]
    const span = last.at - a.at
    if (
      !continuous(a, b) ||
      from == null ||
      to == null ||
      from > to ||
      span > windowSec + 45
    )
      break
    if (span >= windowSec - 45) return total - from
  }
  return "—"
}

function Trend({
  points,
  metric,
  label,
  highlight,
  select,
}: {
  points: OpticalSample[]
  metric: Reading
  label: string
  highlight?: number
  select: (at?: number) => void
}) {
  const values = points
    .map((p) => p[metric])
    .filter((v): v is number => typeof v === "number" && Number.isFinite(v))
  const low = Math.min(...values),
    high = Math.max(...values),
    unit = metric === "temp" ? "°C" : "dBm"
  const last = points.at(-1)!,
    start = points[0].at
  const point = points.find((p) => p.at === highlight)
  const value = point ?? last
  const { strokePath, areaPaths } = useMemo(() => {
    const runs: Array<Array<[number, number]>> = []
    for (let i = 0; i < points.length; i++) {
      const p = points[i]
      const v = p[metric]
      if (v == null) continue
      const x = ((p.at - start) / Math.max(1, last.at - start)) * 300
      const y = low === high ? 32 : 56 - (48 * (v - low)) / (high - low)
      const prev = points[i - 1]
      const cont = prev && prev[metric] != null && continuous(prev, p)
      if (!cont || !runs.length) runs.push([[x, y]])
      else runs[runs.length - 1].push([x, y])
    }
    const stroke = runs
      .map((run) =>
        run
          .map(
            ([x, y], idx) => (idx ? "L" : "M") + x.toFixed(1) + " " + y.toFixed(1),
          )
          .join(" "),
      )
      .join(" ")
    const areas = runs
      .filter((r) => r.length > 1)
      .map((run) => {
        const line = run
          .map(
            ([x, y], idx) => (idx ? "L" : "M") + x.toFixed(1) + " " + y.toFixed(1),
          )
          .join(" ")
        const x0 = run[0][0].toFixed(1)
        const x1 = run[run.length - 1][0].toFixed(1)
        return `${line} L${x1} 64 L${x0} 64 Z`
      })
    return { strokePath: stroke, areaPaths: areas }
  }, [points, metric, start, last.at, low, high])

  const gradId = "dg-grad-" + metric
  return (
    <div className={"dg-trend-card " + metric}>
      <div className="dg-trend-top">
        <span className="dg-trend-label">{label}</span>
        <strong className="dg-trend-val">
          {value[metric]?.toFixed(2) ?? "—"}
          <span>{unit}</span>
        </strong>
      </div>
      {strokePath.includes("L") ? (
        <div
          className="dg-plot"
          onPointerLeave={() => select()}
          onPointerCancel={() => select()}
          onPointerMove={(e) => {
            const box = e.currentTarget.getBoundingClientRect()
            const target =
              start + ((e.clientX - box.left) / box.width) * (last.at - start)
            const nearest = points.reduce((a, b) =>
              Math.abs(a.at - target) < Math.abs(b.at - target) ? a : b,
            )
            select(Math.abs(target - nearest.at) <= 45 ? nearest.at : undefined)
          }}
        >
          <svg
            role="img"
            aria-label={label + "趋势"}
            viewBox="0 0 300 64"
            preserveAspectRatio="none"
          >
            <defs>
              <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="currentColor" stopOpacity="0.18" />
                <stop offset="100%" stopColor="currentColor" stopOpacity="0.01" />
              </linearGradient>
            </defs>
            <path
              d="M0 8H300 M0 32H300 M0 56H300"
              stroke="var(--line)"
              strokeDasharray="3 3"
            />
            {areaPaths.map((d, i) => (
              <path key={i} d={d} fill={`url(#${gradId})`} />
            ))}
            <path
              d={strokePath}
              stroke="currentColor"
              fill="none"
              strokeWidth="1.8"
              vectorEffect="non-scaling-stroke"
              strokeLinejoin="round"
            />
          </svg>
          {point && (
            <span
              className="dg-guide"
              style={{
                left: ((point.at - start) / Math.max(1, last.at - start)) * 100 + "%",
              }}
            />
          )}
        </div>
      ) : (
        <div className="dg-empty">等待连续样本</div>
      )}
      <div className="dg-trend-foot">
        {point ? (
          <span>{stamp(point.at * 1000)}</span>
        ) : values.length ? (
          <>
            <span>最低 {low.toFixed(2)} {unit}</span>
            <span>最高 {high.toFixed(2)} {unit}</span>
          </>
        ) : (
          <span>暂无有效样本</span>
        )}
      </div>
    </div>
  )
}

type Fields = Record<string, string | number | boolean | undefined>
function moduleInfo(raw: string) {
  try {
    const data = JSON.parse(raw)
    if (!data || typeof data !== "object") return
    const fields = (obj: unknown): Fields =>
      Object.fromEntries(
        Object.entries(obj ?? {}).filter(([, v]) =>
          ["string", "number", "boolean"].includes(typeof v),
        ),
      )
    return {
      base: fields(data),
      driver: fields(data.driver),
      optical: fields(data.optical),
      hw: fields(data.factory || data.mtd),
    }
  } catch {
    return
  }
}

function Module({ raw }: { raw: string }) {
  const info = moduleInfo(raw)
  if (!info)
    return (
      <section className="dg-block">
        <div className="dg-block-head">
          <h3>光模块与链路状态</h3>
        </div>
        <small>未取得有效的光模块数据</small>
      </section>
    )
  const { base, driver: d, optical: o, hw } = info
  const unit = (v: unknown, digits: number, suffix: string) =>
    typeof v === "number" ? v.toFixed(digits) + " " + suffix : "—"
  const los = flag(d.rx_los ?? base.rx_los)
  const ddmOk = flag(o.ddm_valid ?? base.ddm_valid)
  return (
    <section className="dg-block">
      <div className="dg-block-head">
        <h3>光模块与链路状态</h3>
        <span className={ddmOk ? "ml-pill-ok" : "ml-pill-muted"}>
          DDM {state(ddmOk, "有效", "无效")}
        </span>
      </div>
      <div className="dg-kpis">
        <div className="dg-kpi">
          <small>工作制式</small>
          <strong>{String(d.mode ?? base.mode ?? "—").toUpperCase()}</strong>
        </div>
        <div className="dg-kpi">
          <small>供电电压</small>
          <strong>{unit(o.vcc_v ?? base.voltage_v, 3, "V")}</strong>
        </div>
        <div className="dg-kpi">
          <small>激光偏置</small>
          <strong>{unit(o.tx_bias_ma ?? base.bias_ma, 2, "mA")}</strong>
        </div>
        <div className="dg-kpi">
          <small>光口校准</small>
          <strong>
            {o.calib_status === "already_calibrated"
              ? "已校准"
              : String(o.calib_status || "—")}
          </strong>
        </div>
      </div>
      <div className="dg-kv-card">
        <Rows
          items={{
            "ONU 状态": d.onu_state ?? base.link_state,
            初始化阶段: d.init_stage ?? base.init_stage,
            发送使能: state(d.tx_enabled ?? base.tx_enabled),
            光信号丢失: (
              <span className={los ? "dg-warn" : "dg-good"}>
                {state(los, "是", "否")}
              </span>
            ),
            ...(o.calib_chip || hw.model || hw.param_partition
              ? {
                  硬件与校准源: [
                    o.calib_chip,
                    hw.model,
                    hw.hw_ver,
                    hw.param_partition,
                  ]
                    .filter(Boolean)
                    .join(" · "),
                }
              : {}),
          }}
        />
      </div>
    </section>
  )
}

const counters: [string, Counter, string][] = [
  ["FEC 已纠正码字", "corr", "fec_corr_cwds"],
  ["FEC 不可纠正块", "uncorr", "fec_uncorr_blks"],
  ["CRC32 错误", "crc", "rx_crc32_errs"],
  ["EOP 错误", "eop", "eop_err_cnt"],
]
export function Optics({
  history,
  onu,
  pon_raw,
}: {
  history: OpticalSample[]
  onu: ONUReport
  pon_raw: string
}) {
  const points = useMemo(
    () => (history ?? []).filter((p) => Number.isFinite(p.at)),
    [history],
  )
  const [highlight, select] = useState<number>()
  const e = onu.epon ?? {},
    d = onu.driver ?? {}
  const epon = /epon/i.test(onu.mode) || Object.keys(e).length > 0
  return (
    <div className="dg-stack">
      <section className="dg-block">
        <div className="dg-block-head">
          <h3>24 小时趋势曲线</h3>
          <small className="mono">
            {points.length
              ? stamp(points[0].at * 1000) +
                " — " +
                stamp(points.at(-1)!.at * 1000)
              : "等待首次采样"}
          </small>
        </div>
        {points.length ? (
          <div className="dg-trends">
            <Trend
              label="接收光功率"
              metric="rx"
              points={points}
              highlight={highlight}
              select={select}
            />
            <Trend
              label="发送光功率"
              metric="tx"
              points={points}
              highlight={highlight}
              select={select}
            />
            <Trend
              label="光模块温度"
              metric="temp"
              points={points}
              highlight={highlight}
              select={select}
            />
          </div>
        ) : (
          <div className="dg-empty-card">正在等待首次光功率采样…</div>
        )}
      </section>

      <section className="dg-block">
        <div className="dg-block-head">
          <h3>链路纠错与恢复 (FEC)</h3>
        </div>
        {epon ? (
          <>
            <div className="dg-kpis">
              <div className="dg-kpi">
                <small>下行 / 上行 FEC</small>
                <strong>
                  {pair(
                    state(e.fec_rx_en, "开", "关"),
                    state(e.fec_tx_en, "开", "关"),
                  )}
                </strong>
              </div>
              <div className="dg-kpi">
                <small>正常 FEC 块</small>
                <strong>{e.fec_ok_blocks ?? "—"}</strong>
              </div>
              <div className="dg-kpi">
                <small>L1 / L2 恢复</small>
                <strong>{pair(e.l1_recov_cnt, e.l2_recov_cnt)}</strong>
              </div>
              <div className="dg-kpi">
                <small>硬件中断</small>
                <strong>{d.irq_cnt ?? "—"}</strong>
              </div>
            </div>
            <div className="dg-table-wrap">
              <table className="dg-numeric">
                <thead>
                  <tr>
                    <th>错误类型</th>
                    <th>累计</th>
                    <th>5 分钟增量</th>
                    <th>1 小时增量</th>
                  </tr>
                </thead>
                <tbody>
                  {counters.map(([label, key, field]) => (
                    <tr key={key}>
                      <td>{label}</td>
                      <td>{e[field] ?? "—"}</td>
                      <td>{delta(points, key, 300)}</td>
                      <td>{delta(points, key, 3600)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        ) : (
          <div className="dg-kv-card">
            <Rows
              items={{
                "FIFO / OMCI 恢复": pair(
                  d.fifo_recoveries,
                  d.omci_fifo_recoveries,
                ),
                "O5 停滞恢复": d.o5_stall_recoveries,
                硬件中断: d.irq_cnt,
              }}
            />
          </div>
        )}
      </section>

      <Module raw={pon_raw} />
    </div>
  )
}
