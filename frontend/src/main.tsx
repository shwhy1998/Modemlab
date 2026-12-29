import { useCallback, useEffect, useRef, useState } from "react"
import { createRoot } from "react-dom/client"
import {
  Cable,
  Gauge,
  Waypoints,
  ShieldCheck,
  ScrollText,
  Settings2,
} from "lucide-react"
import { Shell, hasDraft, type Theme } from "./Shell"
import { Context, api, errorText, scrollMainTop, type Auth, type Decision, invalidateConfig } from "./shared"
import type { OverviewResponse, ApplyResponse } from "./types"
import type { Point } from "./Traffic"
import { Session, Review, Recovery } from "./Session"
import { Home } from "./Home"
import { Pon } from "./Pon"
import { Bridge } from "./Bridge"
import { Security } from "./Settings"
import { Maintenance } from "./Maintenance"
import { Diagnostics } from "./Diagnostics"
import "./style.css"

const pages = [
  ["overview", "总览", Gauge, Home],
  ["pon", "光口认证", Cable, Pon],
  ["bridge", "通道转发", Waypoints, Bridge],
  ["security", "访问与安全", ShieldCheck, Security],
  ["diag", "诊断与日志", ScrollText, Diagnostics],
  ["system", "系统维护", Settings2, Maintenance],
] as const
const activePage = () => {
  if (location.hash === "#bridge/mgmt") history.replaceState(null, "", "#system/mgmt")
  if (location.hash === "#bridge/offload") history.replaceState(null, "", "#bridge/channels")
  const key = location.hash.slice(1).split("/")[0]
  return pages.find((p) => p[0] === key) || pages[0]
}
function pref(key: string, write?: string) {
  try {
    if (write) localStorage.setItem("modemlab_" + key, write)
    return localStorage.getItem("modemlab_" + key)
  } catch {
    return null
  }
}
function point(o: OverviewResponse): Point | null {
  let down = 0
  let up = 0
  let hasDown = false
  let hasUp = false
  for (const v of o.ports || []) {
    if (v.role !== "lan") continue
    if (typeof v.tx_mbps === "number" && Number.isFinite(v.tx_mbps)) {
      down += v.tx_mbps
      hasDown = true
    }
    if (typeof v.rx_mbps === "number" && Number.isFinite(v.rx_mbps)) {
      up += v.rx_mbps
      hasUp = true
    }
  }
  if (!hasDown || !hasUp) return null
  const parsed = o.timestamp ? Date.parse(o.timestamp) : NaN
  const time = Number.isFinite(parsed) ? parsed : Date.now()
  return { time, down, up }
}

const SAMPLES_KEY = "modemlab_traffic_samples"

function loadSamples(): Point[] {
  try {
    const raw = sessionStorage.getItem(SAMPLES_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    const cutoff = Date.now() - 900000
    return parsed.filter(
      (p): p is Point =>
        p &&
        typeof p.time === "number" &&
        Number.isFinite(p.time) &&
        p.time > cutoff &&
        typeof p.down === "number" &&
        Number.isFinite(p.down) &&
        typeof p.up === "number" &&
        Number.isFinite(p.up),
    )
  } catch {
    return []
  }
}

function saveSamples(points: Point[]) {
  try {
    sessionStorage.setItem(SAMPLES_KEY, JSON.stringify(points))
  } catch {
    // Ignore storage quota or privacy-mode errors.
  }
}

function Dashboard({
  auth,
  checkAuth,
  themePref,
  theme,
}: {
  auth: Auth
  checkAuth: () => void
  themePref: Theme
  theme: (t: Theme) => void
}) {
  const [[page, title, , Page], navigate] = useState(activePage)
  const [o, update] = useState<OverviewResponse>()
  const [samples, append] = useState<Point[]>(loadSamples)
  const [paused, pause] = useState(false)
  const [offline, connection] = useState("")
  const [busy, wait] = useState(false),
    locked = useRef(false)
  const [notice, notify] = useState("")
  const [decision, confirm] = useState<Decision>()
  const [epoch, reload] = useState(0)
  const [ip, redirect] = useState("")
  const [refresh, request] = useState(0)
  const pending = !!o?.rollback?.pending
  const token = useRef("")
  const generation = useRef(0)
  const frozen = useRef(false),
    gap = useRef(false)
  function refreshConfig() {
    invalidateConfig()
    reload((v) => v + 1)
    redirect("")
    confirm(undefined)
  }
  useEffect(() => {
    const hash = (event: HashChangeEvent) => {
      const next = activePage()
      const targetHash = location.hash || "#" + next[0]
      // Subtabs use replaceState, so only the browser knows the exact prior URL.
      const previous = new URL(event.oldURL).hash || "#" + page
      const replacesForm = next[0] !== page || page === "security" || page === "system"
      if (replacesForm && previous !== targetHash && hasDraft()) {
        history.replaceState(null, "", previous)
        window.dispatchEvent(new Event("ml-navigation-cancelled"))
        confirm({
          title: "放弃未应用的变更？",
          detail: "当前页面有未应用的变更，离开后将丢失未保存内容。",
          label: "放弃并离开",
          danger: true,
          local: true,
          run: async () => {
            history.replaceState(null, "", targetHash)
            window.dispatchEvent(new Event("ml-route-accepted"))
            navigate(next)
            scrollMainTop()
          },
        })
        return
      }
      window.dispatchEvent(new Event("ml-route-accepted"))
      if (next[0] !== page) {
        navigate(next)
        scrollMainTop()
      }
    }
    const leave = (event: BeforeUnloadEvent) => {
      if (hasDraft()) {
        event.preventDefault()
        event.returnValue = true
      }
    }
    window.addEventListener("hashchange", hash)
    window.addEventListener("beforeunload", leave)
    return () => {
      window.removeEventListener("hashchange", hash)
      window.removeEventListener("beforeunload", leave)
    }
  }, [page])
  useEffect(() => {
    document.title = title + " · Modemlab"
  }, [title])
  useEffect(() => {
    if (!notice) return
    const t = setTimeout(() => notify(""), 5500)
    return () => clearTimeout(t)
  }, [notice])
  useEffect(() => {
    const controller = new AbortController()
    let running = false
    let syncingTraffic = false
    function mergeServerSamples(incoming: Point[]) {
      if (!incoming.length) return
      append((points) => {
        const latest = incoming[incoming.length - 1].time
        const cutoff = latest - 900000
        const byTime = new Map<number, Point>()
        for (const p of points) {
          if (p.time > cutoff && !p.gap) byTime.set(p.time, p)
        }
        for (const p of incoming) {
          if (p.time > cutoff) byTime.set(p.time, { time: p.time, down: p.down, up: p.up })
        }
        const merged = Array.from(byTime.values()).sort((a, b) => a.time - b.time)
        // Drop near-duplicate samples (< 800ms apart) so server history and live polls blend cleanly.
        const deduped: Point[] = []
        for (const p of merged) {
          const prev = deduped[deduped.length - 1]
          if (prev && p.time - prev.time < 800) {
            deduped[deduped.length - 1] = p
          } else {
            deduped.push(p)
          }
        }
        saveSamples(deduped)
        return deduped
      })
    }
    async function syncTraffic() {
      if (syncingTraffic || frozen.current) return
      syncingTraffic = true
      try {
        const res = await api<{ samples?: Point[] }>(
          "traffic",
          undefined,
          AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]),
        )
        if (!controller.signal.aborted && Array.isArray(res.samples)) {
          mergeServerSamples(res.samples)
          gap.current = false
        }
      } catch {
        // Non-fatal: overview polling continues and retries backfill on reconnect.
      } finally {
        syncingTraffic = false
      }
    }
    async function poll() {
      if (running) return
      running = true
      const current = generation.current
      try {
        const data = await api<OverviewResponse>(
          "overview",
          undefined,
          AbortSignal.any([controller.signal, AbortSignal.timeout(8000)]),
        )
        if (controller.signal.aborted || generation.current !== current) return
        connection("")
        const next = data.rollback?.pending ? data.rollback.token : ""
        if (token.current !== next) {
          if (token.current) refreshConfig()
          if (next) confirm(undefined)
          token.current = next
        }
        update(data)
        if (!frozen.current) {
          const next = point(data)
          if (!next) {
            gap.current = true
          } else {
            const hadGap = gap.current
            gap.current = false
            append((points) => {
              const last = points[points.length - 1]
              if (last && next.time <= last.time) return points
              const updated = [
                ...points.filter((p) => p.time > next.time - 900000),
                next,
              ]
              saveSamples(updated)
              return updated
            })
            if (hadGap) void syncTraffic()
          }
        }
      } catch (e) {
        gap.current = true
        if (!controller.signal.aborted)
          connection("设备连接中断，正在重试 · " + errorText(e))
      } finally {
        running = false
      }
    }
    void syncTraffic()
    poll()
    const timer = setInterval(poll, 2000)
    const visibility = () => {
      if (!document.hidden) {
        void syncTraffic()
        poll()
      }
    }
    document.addEventListener("visibilitychange", visibility)
    return () => {
      controller.abort()
      clearInterval(timer)
      document.removeEventListener("visibilitychange", visibility)
    }
  }, [refresh])
  const execute = useCallback(async (fn: () => Promise<void>) => {
    if (locked.current) return
    locked.current = true
    wait(true)
    notify("")
    try {
      await fn()
    } catch (e) {
      notify(errorText(e))
    } finally {
      locked.current = false
      wait(false)
    }
  }, [])
  function saveConfig(path: string, payload: object, title: string) {
    if (pending || busy || o?.readonly || offline || locked.current) return
    const run = async () => {
      const result = await api<ApplyResponse>(path, {
        ...payload,
        dry_run: false,
      })
      notify(result.summary)
      if (!result.applied) return
      generation.current++
      if (result.rollback?.pending) {
        token.current = result.rollback.token
        update((prev) => prev && { ...prev, rollback: result.rollback })
        const addr = result.new_management_ip
        if (addr && addr !== location.hostname && !o?.mock_mode)
          redirect(addr)
      } else refreshConfig()
      request((v) => v + 1)
    }
    if (path === "system/import") {
      confirm({
        title,
        detail: "导入备份将覆盖设备配置，管理地址可能改变。请确认备份来自可信设备。",
        danger: true,
        label: "恢复配置",
        run,
      })
    } else execute(run)
  }
  function retryRestore() {
    if (o?.rollback?.phase !== "failed" || o.readonly) return
    const current = o.rollback.token
    execute(async () => {
      const res = await api<{ message: string }>("apply/retry", {
        token: current,
      })
      generation.current++
      notify(res.message)
      token.current = ""
      update((prev) => prev && { ...prev, rollback: null })
      refreshConfig()
      request((v) => v + 1)
    })
  }
  if (!o)
    return (
      <div role="status" className="grid min-h-dvh place-items-center">
        {offline || "正在读取设备状态…"}
      </div>
    )
  const readonly = o.readonly
  return (
    <Context.Provider
      value={{
        o,
        auth,
        checkAuth,
        offline: !!offline,
        busy,
        pending,
        execute,
        confirm,
        saveConfig,
        notify,
      }}
    >
      <Shell
        page={page}
        title={title}
        pages={pages}
        paused={paused}
        togglePause={() => {
          gap.current = true
          frozen.current = !paused
          pause(!paused)
        }}
        offline={!!offline}
        themePref={themePref}
        theme={theme}
      >
        {offline && (
          <p role="alert" className="warning">
            {offline}
          </p>
        )}
        {auth.empty_password && page !== "security" && (
          <a className="warning" href="#security">
            管理员密码为空，前往设置 →
          </a>
        )}
        {o.rollback?.pending && (
          <Recovery
            status={o.rollback}
            offline={!!offline}
            ip={ip}
            retry={retryRestore}
            busy={busy || readonly || !!offline}
          />
        )}
        <Page key={page + epoch} samples={samples} />
      </Shell>
      {notice && (
        <div
          role="status"
          className="fixed bottom-5 left-1/2 -translate-x-1/2 rounded-xl px-5 py-3 bg-[var(--text)] text-[var(--card)] shadow-lg w-max max-w-[90vw] z-50 break-words"
        >
          {notice}
        </div>
      )}
      {decision && (!pending || decision.local) && (
        <Review
          decision={decision}
          readonly={readonly}
          close={() => confirm(undefined)}
          submit={() => {
            if (
              (!readonly || decision.local) &&
              (!pending || decision.local) &&
              !busy
            ) {
              confirm(undefined)
              execute(decision.run)
            }
          }}
        />
      )}
    </Context.Provider>
  )
}

const system = matchMedia("(prefers-color-scheme: dark)")
function applyTheme(t: Theme) {
  const dark = t === "dark" || (t === "system" && system.matches)
  document.documentElement.classList.toggle("night", dark)
}
function App() {
  const [themePref, set] = useState<Theme>(() => {
    const saved = pref("theme_pref")
    const initial = saved === "dark" || saved === "light" ? saved : "system"
    applyTheme(initial)
    return initial
  })
  useEffect(() => {
    const update = () => applyTheme(themePref)
    system.addEventListener("change", update)
    return () => system.removeEventListener("change", update)
  }, [themePref])
  function theme(next: Theme) {
    applyTheme(next)
    set(next)
    pref("theme_pref", next)
  }
  return (
    <Session>
      {(auth, checkAuth) => (
        <Dashboard
          auth={auth}
          checkAuth={checkAuth}
          themePref={themePref}
          theme={theme}
        />
      )}
    </Session>
  )
}
createRoot(document.getElementById("root")!).render(<App />)
