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
export function Traffic({ samples }: { samples: Point[] }) {
  const [range, setRange] = useState(5)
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
          {[1, 5, 15].map((r) => (
            <button
              key={r}
              type="button"
              aria-pressed={range === r}
              onClick={() => {
                setRange(r)
                setHover(undefined)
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
          <div key={v} className="traffic-grid" style={{ top: 100 - v + "%" }}>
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
              <linearGradient id={"traffic-" + key} x2="0" y2="1">
                <stop stopColor="currentColor" stopOpacity=".18" />
                <stop offset="1" stopColor="currentColor" stopOpacity=".015" />
              </linearGradient>
              {runs.map((run, index) => {
                const left = x(run[0]) * 1000,
                  right = x(run[run.length - 1]) * 1000
                const path = run
                  .map(
                    (point, i) =>
                      (i ? "L" : "M") +
                      x(point) * 1000 +
                      " " +
                      (200 - (point[key] * 200) / top),
                  )
                  .join(" ")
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
                      strokeWidth="1.55"
                      vectorEffect="non-scaling-stroke"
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
