import { useCallback, useEffect, useRef, useState, type ReactNode } from "react"
import { Check, Copy } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  ApiError,
  Field,
  Modal,
  api,
  errorText,
  type Auth,
  type Decision,
} from "./shared"
import { Mark } from "./Shell"
import type { RollbackStatus } from "./types"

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

export function Review({
  decision: d,
  close,
  submit,
  readonly,
}: {
  decision: Decision
  close: () => void
  submit: () => void
  readonly: boolean
}) {
  const [text, edit] = useState("")
  const [copied, set] = useState("")
  const commands = d.steps?.join("\n")
  return (
    <Modal title={d.title} description={d.detail} close={close}>
      {commands && (
        <pre className="overflow-auto max-h-60 whitespace-pre-wrap break-all text-xs p-3 bg-[var(--bg)] rounded-lg">
          {commands}
        </pre>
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
}: {
  status: RollbackStatus
  ip: string
  finish: (action: "confirm" | "rollback") => void
  busy: boolean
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
  return (
    <section className="ml-recovery grid gap-3" role="status">
      <div className="flex flex-wrap gap-3 items-center justify-between">
        <div>
          <h2>
            {r.scope} · {labels[phase] || phase}
          </h2>
          {ready && (
            <small>{Math.max(0, r.remaining_sec)} 秒内未确认将自动回滚</small>
          )}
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
            disabled={busy || !ready || r.remaining_sec <= 0 || !!ip}
            onClick={() => finish("confirm")}
          >
            确认连接
          </Button>
        </div>
      </div>
      {ip && (
        <p>
          管理地址已变更，请前往{" "}
          <a
            className="ml-mono text-[var(--blue)] underline"
            href={target.href}
          >
            {ip}
          </a>{" "}
          登录并确认连接。
        </p>
      )}
      {ready && (
        <progress
          aria-label="剩余确认时间"
          className="w-full h-1 accent-[var(--blue)]"
          max={60}
          value={r.remaining_sec}
        />
      )}
    </section>
  )
}
