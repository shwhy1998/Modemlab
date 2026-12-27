import { useCallback, useEffect, useRef, useState, type ReactNode } from "react"
import { Check, Copy } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  ApiError,
  Field,
  Modal,
  api,
  errorText,
  modes,
  type Auth,
  type Decision,
} from "./shared"
import { Mark } from "./Shell"
import type {
  AccessACLConfig, BridgePageConfig, ConfigBundle, HardwareConfig,
  NTPConfig, PONConfig, PortPHYConfig, RollbackStatus, SSHConfig,
} from "./types"

export function Session({
  children,
}: {
  children: (auth: Auth, checkAuth: () => void) => ReactNode
}) {
  const [auth, set] = useState<Auth>()
  const [password, edit] = useState("")
  const [error, fail] = useState("")
  const [busy, wait] = useState(false)
  const [remaining, setRemaining] = useState(0)
  const deadline = useRef(0)
  const locked = remaining > 0
  useEffect(() => {
    if (!locked) return
    const tick = () =>
      setRemaining(
        Math.max(0, Math.ceil((deadline.current - Date.now()) / 1000)),
      )
    const timer = setInterval(tick, 1000)
    document.addEventListener("visibilitychange", tick)
    return () => {
      clearInterval(timer)
      document.removeEventListener("visibilitychange", tick)
    }
  }, [locked])
  const query = useRef(0)
  const checkAuth = useCallback(async () => {
    const id = ++query.current
    try {
      const status = await api<Auth>(
        "auth/status",
        undefined,
        AbortSignal.timeout(10000),
      )
      if (query.current === id) {
        set(status)
        fail("")
      }
    } catch (e) {
      if (query.current === id) fail(errorText(e))
    }
  }, [])
  useEffect(() => {
    checkAuth()
    function expired() {
      query.current++
      set((current) => current && { ...current, authenticated: false })
      edit("")
      fail("会话已过期，请重新登录")
    }
    window.addEventListener("expired", expired)
    return () => window.removeEventListener("expired", expired)
  }, [checkAuth])
  if (auth?.authenticated) return children(auth, checkAuth)
  async function login() {
    if (busy || locked) return
    wait(true)
    fail("")
    try {
      await api("auth/login", { username: "root", password })
      edit("")
      await checkAuth()
    } catch (e) {
      if (e instanceof ApiError && e.status === 429 && e.retryAfter > 0) {
        deadline.current = Date.now() + e.retryAfter * 1000
        setRemaining(e.retryAfter)
      } else {
        fail(errorText(e))
      }
    } finally {
      wait(false)
    }
  }
  return (
    <div className="ml-login">
      <section>
        <div className="ml-login-brand">
          <span>
            <Mark />
          </span>
          <strong>Modemlab</strong>
        </div>
        {auth ? (
          <form
            className="grid gap-4"
            aria-busy={busy}
            onSubmit={(e) => {
              e.preventDefault()
              login()
            }}
          >
            <h1>登录设备</h1>
            <Field
              label="管理员"
              name="username"
              value="root"
              readOnly
              autoComplete="username"
            />
            <Field
              label="密码"
              name="password"
              secret
              value={password}
              onChange={(e) => edit(e.target.value)}
              autoComplete="current-password"
              placeholder={
                auth.empty_password ? "密码为空，可直接登录" : "输入 root 密码"
              }
            />
            <Button type="submit" disabled={busy || locked}>
              {locked ? remaining + " 秒后重试" : busy ? "正在登录…" : "登录"}
            </Button>
          </form>
        ) : error ? (
          <Button onClick={checkAuth}>重新连接</Button>
        ) : (
          <small role="status">正在连接设备…</small>
        )}
        {(error || locked) && (
          <p role="alert" className="warning mt-4">
            {locked ? "登录失败次数过多，请稍后重试。" : error}
          </p>
        )}
      </section>
    </div>
  )
}

export type ReviewDecision = Decision & { rows?: Record<string, string> }

// Only surface known display fields. Never render the full request, which
// may contain PON passwords, SSH keys, or an entire configuration backup.
export function previewRows(path: string, payload: object, steps: string[] = []): Record<string, string> {
  const { config, bundle } = payload as { config?: unknown; bundle?: ConfigBundle }
  const state = (enabled: boolean) => enabled ? "开启" : "关闭"
  switch (path) {
    case "ports/phy": {
      const p = config as PortPHYConfig
      const rows: Record<string, string> = { 网口: p.name.toUpperCase() }
      // On real hardware the plan only includes changed parameters. A false
      // value in the form can also mean unsupported or unreadable.
      const commands = steps.filter((line) => line.startsWith("ethtool "))
      const changes = (flag: string) =>
        !commands.length || commands.some((line) => line.startsWith(`ethtool ${flag} `))
      if (changes("-s")) rows["速率"] = p.autoneg ? "自动协商" : `固定 ${p.speed_mbps} Mbps · 全双工`
      if (changes("--set-eee")) rows["EEE 节能"] = state(p.eee)
      if (changes("-A")) rows["接收与发送流控"] = state(p.pause)
      return rows
    }
    case "system/acl": {
      const a = config as AccessACLConfig
      const services = [a.protect_web && "控制台", a.protect_ssh && "SSH"].filter(Boolean)
      return {
        管理白名单: state(a.enabled),
        受限服务: a.enabled ? services.join("、") : "不再按白名单限制访问",
        [a.enabled ? "允许的来源" : "保存的来源"]: a.allowed_cidrs.join("、") || "无",
      }
    }
    case "system/ssh": {
      const s = config as SSHConfig
      return {
        SSH: `${state(s.enabled)} · 端口 ${s.port}`,
        监听接口: s.interface === "lan" ? "仅管理网桥 (lan)" : "全部接口",
        空闲断开超时: s.idle_timeout ? `${s.idle_timeout} 秒` : "不限时",
        远程端口转发: state(!!s.gateway_ports),
        密码登录: state(s.password_auth),
        "root 密码登录": state(s.root_password_auth),
        授权公钥: `${s.authorized_keys?.length ?? 0} 条`,
      }
    }
    case "system/ntp": {
      const n = config as NTPConfig
      return { 时间同步: state(n.enabled), 时间服务器: n.servers.join("、") || "无" }
    }
    case "system/hardware": {
      const h = config as HardwareConfig
      return { CPU调频: h.governor, 面板熄灯: state(h.led_night_mode) }
    }
    case "pon": {
      const p = config as PONConfig
      const rows: Record<string, string> = { 光口制式: modes[p.mode] || "其他" }
      if (p.operator_id) rows["运营商"] = p.operator_id
      if (p.epon_auth_mode) rows["认证模式"] = p.epon_auth_mode
      if (p.omcc_version) rows["OMCC 版本"] = p.omcc_version
      if (p.ddm_rx_offset) rows["接收光功率偏移"] = p.ddm_rx_offset
      if (p.ddm_tx_offset) rows["发射光功率偏移"] = p.ddm_tx_offset
      const identity = [
        p.loid && "LOID", p.serial_number && "序列号", p.pon_mac && "MAC",
        (p.loid_password || p.ploam_password) && "认证密码",
      ].filter(Boolean)
      if (identity.length) rows["提交的认证项"] = identity.join("、")
      return rows
    }
    case "bridge":
    case "system/import": {
      const b = bundle?.bridge ?? (config as BridgePageConfig)
      const rows: Record<string, string> = {}
      if (bundle) {
        rows["恢复项目"] = [
          "光口认证", "通道转发", bundle.ssh && "SSH",
          (bundle.ntp?.enabled || !!bundle.ntp?.servers?.length) && "时间同步",
        ].filter(Boolean).join("、")
      }
      rows["管理地址"] = b.management?.ip_addr || "未设置"
      rows["EPON / GPON 硬件直通"] = `${state(!!b.offload?.epon_untagged)} / ${state(!!b.offload?.gpon_untagged)}`
      for (const item of b.bridges ?? []) {
        if (!item?.name) continue
        const pon = item.pon_mode === "vlan" ? `VLAN ${item.pon_vlan}` : "光口"
        const ports = item.lan_ports?.join("、").toUpperCase() || "未绑定"
        const vlan = item.lan_mode === "vlan" ? ` · VLAN ${item.lan_vlan}` : ""
        rows[item.name] = item.enabled ? `${pon} → ${ports}${vlan}` : "停用"
      }
      return rows
    }
    default:
      return {}
  }
}

export function Review({
  decision: d,
  close,
  submit,
  readonly,
}: {
  decision: ReviewDecision
  close: () => void
  submit: () => void
  readonly: boolean
}) {
  const [text, edit] = useState("")
  const [copied, set] = useState("")
  const details = useRef<HTMLDetailsElement>(null)
  const commands = d.steps?.map((step) =>
    step.replace(/((?:pon\.main\.(?:loid|loid_password|ploam_password|serial_number)|network\.\S+\.macaddr)=).*/i, "$1'***'"),
  ).join("\n")
  return (
    <Modal title={d.title} description={d.detail} close={close}>
      {d.rows && Object.keys(d.rows).length > 0 && (
        <dl className="ml-preview-values">
          {Object.entries(d.rows).map(([label, value]) => (
            <div key={label}><dt>{label}</dt><dd>{value}</dd></div>
          ))}
        </dl>
      )}
      {commands && (
        <details ref={details} className="ml-preview-steps">
          <summary>核对完整执行计划（{d.steps?.length} 步）</summary>
          <pre tabIndex={0}>{commands}</pre>
        </details>
      )}
      {d.reset && (
        <Field
          label="输入 RESET 确认恢复出厂设置"
          value={text}
          onChange={(e) => edit(e.target.value)}
        />
      )}
      {readonly && !d.local && <p className="warning">当前为只读模式，仅可预览。</p>}
      <div className="flex flex-wrap items-center justify-end gap-2">
        {commands && (
          <Button
            variant="ghost"
            size="sm"
            className="mr-auto"
            onClick={async () => {
              try {
                await navigator.clipboard.writeText(commands)
                set("已复制")
                setTimeout(() => set(""), 1800)
              } catch {
                if (details.current) details.current.open = true
                set("请手动复制")
              }
            }}
          >
            {copied === "已复制" ? <Check size={14} /> : <Copy size={14} />}
            {copied || "复制计划"}
          </Button>
        )}
        <Button variant="outline" onClick={close}>
          {readonly && !d.local ? "关闭" : "取消"}
        </Button>
        {(!readonly || d.local) && (
          <Button
            variant={d.danger ? "destructive" : "default"}
            disabled={d.reset && text !== "RESET"}
            onClick={submit}
          >
            {d.label || "确认并应用"}
          </Button>
        )}
      </div>
    </Modal>
  )
}

export function Recovery({
  status: r,
  ip,
  finish,
  busy,
  offline,
}: {
  status: RollbackStatus
  ip: string
  finish: (action: "confirm" | "rollback") => void
  busy: boolean
  offline: boolean
}) {
  const phase = r.phase || "ready"
  const ready = phase === "ready"
  const labels: Record<string, string> = {
    applying: "正在应用",
    restoring: "正在回滚",
    failed: "回滚失败，请重试",
    ready: "请确认连接",
  }
  const target = new URL(location.href)
  if (ip) target.hostname = ip
  // Interpolate the last device sample between polls. The device, not the
  // browser clock, determines whether a change was committed or rolled back.
  const [tick, setTick] = useState<{ sample: RollbackStatus; age: number }>()
  useEffect(() => {
    if (!ready || offline) return
    const start = performance.now()
    const timer = setInterval(() => {
      const age = Math.floor((performance.now() - start) / 1000)
      setTick({ sample: r, age })
      if (age >= 5) clearInterval(timer)
    }, 1000)
    return () => clearInterval(timer)
  }, [r, ready, offline])
  const age = tick?.sample === r ? tick.age : 0
  const seconds = Math.max(0, r.remaining_sec - age)
  const counting = ready && !offline && age < 5 && seconds > 0
  const message = offline
    ? "连接中断，等待核实变更状态"
    : ready && !counting
      ? "正在向设备核实变更状态"
      : labels[phase] || phase
  return (
    <section className="ml-recovery" aria-label="配置确认">
      <div className="ml-recovery-row">
        <div className="ml-recovery-status">
          <h2 role="status">{r.scope} · {message}</h2>
          {counting && <small><strong>{seconds} 秒</strong>内未确认将自动回滚</small>}
        </div>
        <div className="flex gap-2">
          <Button
            variant="outline"
            disabled={busy || (!ready && phase !== "failed")}
            onClick={() => finish("rollback")}
          >
            {phase === "failed" ? "重试回滚" : "立即回滚"}
          </Button>
          <Button
            disabled={busy || !counting || !!ip}
            onClick={() => finish("confirm")}
          >
            确认连接
          </Button>
        </div>
      </div>
      {ip && phase !== "restoring" && phase !== "failed" && (
        <p>
          管理地址变更后，请前往{" "}
          <a
            className="ml-mono text-[var(--blue)] underline"
            href={target.href}
          >
            {ip}
          </a>{" "}
          登录并确认连接。
        </p>
      )}
      {counting && (
        <progress
          aria-label="剩余确认时间"
          className="w-full h-1 accent-[var(--blue)]"
          max={60}
          value={seconds}
        />
      )}
    </section>
  )
}
