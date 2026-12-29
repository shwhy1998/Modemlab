import { useState } from "react"
import { ArrowDown, ArrowUp } from "lucide-react"
import "./traffic.css"

const clock = (ms: number) => new Date(ms).toTimeString().slice(0, 8)
export type Point = { time: number; up: number; down: number; gap?: boolean }

// Never draw a line across a missed 2-second poll or a paused stream.
function continuousRuns(points: Point[]) {
  const runs: Point[][] = []
  for (const point of points) {
    const current = runs.at(-1)
    const previous = current?.at(-1)
    if (
      !current ||
      !previous ||
      point.gap ||
      point.time - previous.time > 15000 ||
      point.time <= previous.time
    )
      runs.push([point])
    else current.push(point)
  }
  return runs
}
const RANGE_KEY = "modemlab_traffic_range"
const RANGES = [1, 5, 15] as const
type Range = (typeof RANGES)[number]

function readRange(): Range {
  try {
    const saved = Number(localStorage.getItem(RANGE_KEY))
    if (saved === 1 || saved === 5 || saved === 15) return saved
  } catch {
    // Ignore storage failures in restricted browser modes.
  }
  return 5
}

const clampY = (y: number) => Math.max(0, Math.min(200, y))

// Fritsch-Carlson monotone cubic Hermite spline (curveMonotoneX):
// produces smooth UniFi-like curves without overshooting below 0 or above peak.
function smoothPath(pts: [number, number][]) {
  const n = pts.length
  if (n === 0) return ""
  const fmt = (v: number) => Math.round(v * 100) / 100
  if (n === 1) return `M${fmt(pts[0][0])} ${fmt(pts[0][1])}`
  if (n === 2) {
    const [x0, y0] = pts[0]
    const [x1, y1] = pts[1]
    const mx = (x0 + x1) / 2
    return `M${fmt(x0)} ${fmt(y0)} C${fmt(mx)} ${fmt(y0)} ${fmt(mx)} ${fmt(y1)} ${fmt(x1)} ${fmt(y1)}`
  }

  const dx: number[] = new Array(n - 1)
  const d: number[] = new Array(n - 1)
  for (let i = 0; i < n - 1; i++) {
    dx[i] = pts[i + 1][0] - pts[i][0]
    d[i] = dx[i] > 0 ? (pts[i + 1][1] - pts[i][1]) / dx[i] : 0
  }

  const m: number[] = new Array(n)
  for (let i = 1; i < n - 1; i++) {
    if (d[i - 1] * d[i] <= 0) {
      m[i] = 0
    } else {
      const w1 = 2 * dx[i] + dx[i - 1]
      const w2 = dx[i] + 2 * dx[i - 1]
      m[i] = (w1 + w2) / (w1 / d[i - 1] + w2 / d[i])
    }
  }

  const endSlope = (h0: number, h1: number, s0: number, s1: number) => {
    const s = h0 + h1 > 0 ? ((2 * h0 + h1) * s0 - h0 * s1) / (h0 + h1) : 0
    if (s * s0 <= 0) return 0
    if (s0 * s1 <= 0 && Math.abs(s) > Math.abs(3 * s0)) return 3 * s0
    return s
  }
  m[0] = endSlope(dx[0], dx[1], d[0], d[1])
  m[n - 1] = endSlope(dx[n - 2], dx[n - 3], d[n - 2], d[n - 3])

  let out = `M${fmt(pts[0][0])} ${fmt(pts[0][1])}`
  for (let i = 0; i < n - 1; i++) {
    const step = dx[i] / 3
    const c1x = pts[i][0] + step
    const c1y = clampY(pts[i][1] + m[i] * step)
    const c2x = pts[i + 1][0] - step
    const c2y = clampY(pts[i + 1][1] - m[i + 1] * step)
    out += ` C${fmt(c1x)} ${fmt(c1y)} ${fmt(c2x)} ${fmt(c2y)} ${fmt(pts[i + 1][0])} ${fmt(pts[i + 1][1])}`
  }
  return out
}

export function Traffic({ samples }: { samples: Point[] }) {
  const [range, setRange] = useState<Range>(readRange)
  const [hover, setHover] = useState<number>()
  const live = samples.at(-1)
  if (!live)
    return (
      <div className="home-traffic waiting" role="status">
        正在采样…
      </div>
    )
  const now = live.time
  const points = samples.filter(
    (p) => p.time >= now - range * 60000 && p.time <= now,
  )
  const runs = continuousRuns(points)
  const start = points[0].time
  const duration = now - start
  const x = (p: Point) => (duration ? (p.time - start) / duration : 0.5)
  const max = Math.max(...points.map((p) => Math.max(p.down, p.up)))
  const top =
    [
      1, 4, 10, 20, 40, 80, 100, 160, 200, 400, 800, 1000, 2000, 2500, 5000,
      10000,
    ].find((n) => n >= max) || Math.ceil(max)
  const p = points.reduce((a, b) =>
    Math.abs(x(a) - (hover ?? 1)) < Math.abs(x(b) - (hover ?? 1)) ? a : b,
  )
  const ticks =
    duration < 1000
      ? [0.5]
      : duration < 4000
        ? [0, 1]
        : duration < 10000
          ? [0, 0.5, 1]
          : [0, 1 / 6, 2 / 6, 3 / 6, 4 / 6, 5 / 6, 1]

  const near = hover != null && Math.abs(x(p) - hover) * duration <= 2000
  return (
    <div className="home-traffic" aria-label="网络活动">
      <div className="traffic-toolbar">
        <h2>网络活动</h2>
        <div className="traffic-rates">
          <span className="traffic-down" title="下行">
            <ArrowDown aria-label="下行" />
            {live.down.toFixed(1)} Mbps
          </span>
          <span className="traffic-up" title="上行">
            <ArrowUp aria-label="上行" />
            {live.up.toFixed(1)} Mbps
          </span>
        </div>
        <div className="traffic-range" role="group" aria-label="带宽时间窗">
          {RANGES.map((r) => (
            <button
              key={r}
              type="button"
              aria-pressed={range === r}
              onClick={() => {
                setRange(r)
                setHover(undefined)
                try {
                  localStorage.setItem(RANGE_KEY, String(r))
                } catch {
                  // Ignore storage failures in restricted browser modes.
                }
              }}
            >
              {r} 分钟
            </button>
          ))}
        </div>
      </div>
      <div
        className="traffic-plot"
        onPointerLeave={() => setHover(undefined)}
        onPointerMove={(e) => {
          const box = e.currentTarget.getBoundingClientRect()
          setHover(Math.min(1, Math.max(0, (e.clientX - box.left) / box.width)))
        }}
      >
        {[100, 75, 50, 25, 0].map((v) => (
          <div
            key={v}
            className={v === 0 ? "traffic-grid baseline" : "traffic-grid"}
            style={{ top: 100 - v + "%" }}
          >
            <span>{(top * v) / 100}</span>
          </div>
        ))}
        <svg
          viewBox="0 0 1000 200"
          preserveAspectRatio="none"
          role="img"
          aria-label="上下行带宽趋势，单位 Mbps"
        >
          {(["down", "up"] as const).map((key) => (
            <g key={key} className={"traffic-" + key}>
              <linearGradient id={"traffic-" + key} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="currentColor" stopOpacity=".24" />
                <stop offset="55%" stopColor="currentColor" stopOpacity=".07" />
                <stop offset="100%" stopColor="currentColor" stopOpacity="0" />
              </linearGradient>
              {runs.map((run, index) => {
                const coords: [number, number][] = run.map((point) => [
                  x(point) * 1000,
                  clampY(200 - (point[key] * 200) / top),
                ])
                const left = coords[0][0]
                const right = coords[coords.length - 1][0]
                const path = smoothPath(coords)
                if (run.length === 1)
                  return (
                    <path
                      key={index}
                      d={path + " h0.01"}
                      stroke="currentColor"
                      strokeWidth="6"
                      vectorEffect="non-scaling-stroke"
                      strokeLinecap="round"
                    />
                  )
                return (
                  <g key={index}>
                    <path
                      d={path + " L" + right + " 200 H" + left + " Z"}
                      fill={"url(#traffic-" + key + ")"}
                    />
                    <path
                      d={path}
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="1.9"
                      vectorEffect="non-scaling-stroke"
                      strokeLinecap="round"
                      strokeLinejoin="round"
                    />
                  </g>
                )
              })}
            </g>
          ))}
        </svg>
        {hover != null && (
          <div
            className="traffic-pointer"
            style={{ left: (near ? x(p) : hover) * 100 + "%" }}
          >
            {near &&
              (["down", "up"] as const).map((k) => (
                <i
                  key={k}
                  className={"traffic-" + k}
                  style={{ top: (1 - p[k] / top) * 100 + "%" }}
                />
              ))}
            <div
              style={(near ? x(p) : hover) > 0.5 ? { right: 8 } : { left: 8 }}
            >
              {clock(near ? p.time : start + duration * hover)}
              {near ? (
                <>
                  <p className="traffic-down">↓ {p.down.toFixed(1)} Mbps</p>
                  <p className="traffic-up">↑ {p.up.toFixed(1)} Mbps</p>
                </>
              ) : (
                <p>暂无采样</p>
              )}
            </div>
          </div>
        )}
        <div className={"traffic-axis" + (ticks.length === 7 ? " dense" : "")}>
          {ticks.map((f) => (
            <span
              key={f}
              style={{
                left: f * 100 + "%",
                transform:
                  "translateX(" + (f === 1 ? -100 : f === 0 ? 0 : -50) + "%)",
              }}
            >
              {clock(start + duration * f)}
            </span>
          ))}
        </div>
      </div>
    </div>
  )
}
