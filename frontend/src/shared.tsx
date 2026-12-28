import {
  createContext,
  useContext,
  useId,
  useEffect,
  useState,
  type ReactNode,
  type ComponentProps,
} from "react"
import { Eye, EyeOff } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Label } from "@/components/ui/label"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import {
  Dialog,
  DialogContent,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog"
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs"
import type { OverviewResponse } from "./types"

export const modes: Record<string, string> = {
  "10gepon_asym": "10G-EPON",
  xgpon: "XG-PON",
  epon: "EPON",
  gpon: "GPON",
}
export const errorText = (e: unknown) =>
  e instanceof Error ? e.message : String(e)

export function scrollMainTop() {
  for (const el of document.querySelectorAll(
    "main, .pon-main, .ml-pane-main, .home-ports-scroll",
  )) {
    el.scrollTo({ top: 0, behavior: "instant" })
  }
  window.scrollTo(0, 0)
}

export async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      /* Fall back to execCommand on restricted or plain-HTTP origins. */
    }
  }
  const ta = document.createElement("textarea")
  ta.value = text
  ta.setAttribute("readonly", "")
  ta.style.position = "fixed"
  ta.style.top = "-9999px"
  ta.style.opacity = "0"
  document.body.appendChild(ta)
  ta.select()
  let ok = false
  try {
    ok = document.execCommand("copy")
  } catch {
    ok = false
  }
  document.body.removeChild(ta)
  return ok
}

export function useSubTab<T extends string>(
  page: string,
  valid: readonly T[],
  fallback: T,
): [T, (next: T) => void] {
  const read = (): T => {
    const [p, sub] = location.hash.slice(1).split("/")
    if (p === page && sub && (valid as readonly string[]).includes(sub)) {
      return sub as T
    }
    return fallback
  }
  const [tab, setState] = useState<T>(read)
  useEffect(() => {
    const sync = () => {
      const [p, sub] = location.hash.slice(1).split("/")
      if (p !== page) return
      if (sub && (valid as readonly string[]).includes(sub)) {
        setState(sub as T)
      } else if (!sub) {
        setState(fallback)
      }
    }
    // A raw hash change may still be rejected by the dashboard's draft guard.
    window.addEventListener("ml-route-accepted", sync)
    return () => window.removeEventListener("ml-route-accepted", sync)
  }, [page, fallback, valid])
  const setTab = (next: T) => {
    setState(next)
    const target = "#" + page + "/" + next
    if (location.hash !== target) {
      history.replaceState(null, "", target)
    }
  }
  return [tab, setTab]
}

export class ApiError extends Error {
  readonly status: number
  readonly retryAfter: number

  constructor(message: string, response: Response) {
    super(message)
    this.status = response.status
    const seconds = Number(response.headers.get("Retry-After"))
    this.retryAfter =
      Number.isSafeInteger(seconds) && seconds > 0
        ? seconds
        : Number(message.match(/(?:请在|已锁定)\s*(\d+)\s*秒/)?.[1] || 0)
  }
}

export async function api<T>(
  path: string,
  data?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const form = data instanceof FormData
  const response = await fetch("/api/v1/" + path, {
    signal,
    cache: "no-store",
    method: data === undefined ? "GET" : "POST",
    headers: form ? {} : { "Content-Type": "application/json" },
    body: form ? data : JSON.stringify(data),
  })
  if (response.status === 401 && !path.startsWith("auth/"))
    window.dispatchEvent(new Event("expired"))
  const result = await response.json().catch(() => {
    throw Error("设备响应异常，请检查连接")
  })
  if (!response.ok)
    throw new ApiError(
      String(result.error || "请求失败 " + response.status),
      response,
    )
  return result
}
export type Decision = {
  title: string
  detail: string
  danger?: boolean
  reset?: boolean
  local?: boolean
  label?: string
  run: () => Promise<void>
}
export type Auth = {
  authenticated: boolean
  auth_required: boolean
  empty_password: boolean
}
type Controls = {
  o: OverviewResponse
  offline: boolean
  auth: Auth
  pending: boolean
  busy: boolean
  notify: (s: string) => void
  confirm: (d: Decision) => void
  saveConfig: (path: string, payload: object, title: string) => void
  checkAuth: () => void
  execute: (fn: () => Promise<void>) => void
}
export const Context = createContext<Controls | null>(null)
export const useDevice = () => useContext(Context)!
const resourceCache = new Map<string, unknown>()
export function invalidateConfig() {
  resourceCache.clear()
}
if (typeof window !== "undefined") {
  window.addEventListener("expired", () => resourceCache.clear())
}

export function Resource<T>({
  path,
  children,
}: {
  path: string
  children: (v: T) => ReactNode
}) {
  const { pending } = useDevice()
  const [data, set] = useState<T | undefined>(() =>
    resourceCache.get(path) as T | undefined,
  ),
    [error, fail] = useState(""),
    [retry, again] = useState(0),
    [showWait, setShowWait] = useState(false)
  useEffect(() => {
    const c = new AbortController()
    const cached = resourceCache.get(path) as T | undefined
    if (cached !== undefined) set(cached)
    fail("")
    setShowWait(false)
    const timer =
      cached === undefined
        ? window.setTimeout(() => setShowWait(true), 140)
        : 0
    api<T>(path, undefined, c.signal)
      .then((next) => {
        resourceCache.set(path, next)
        set(next)
      })
      .catch((e) => {
        if (!c.signal.aborted && cached === undefined) fail(errorText(e))
      })
      .finally(() => {
        if (timer) window.clearTimeout(timer)
      })
    return () => {
      c.abort()
      if (timer) window.clearTimeout(timer)
    }
  }, [path, retry, pending])
  if (data) return children(data)
  if (error) {
    return (
      <div className="ml-pane-content">
        <Button variant="outline" onClick={() => again(retry + 1)}>
          {error} · 重试
        </Button>
      </div>
    )
  }
  return showWait ? (
    <div className="ml-pane-content">
      <p className="text-[var(--muted)] py-4">正在读取设备配置…</p>
    </div>
  ) : (
    <div className="ml-pane-content" aria-busy="true" />
  )
}
export function Modal({
  title,
  description,
  close,
  children,
}: {
  title: string
  description: string
  close: () => void
  children: ReactNode
}) {
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v) close()
      }}
    >
      <DialogContent className="modal">
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
        {children}
      </DialogContent>
    </Dialog>
  )
}
export function Field({
  label,
  secret,
  ...props
}: ComponentProps<typeof Input> & { label: string; secret?: boolean }) {
  const [show, toggle] = useState(false)
  const fieldId = useId()
  const id = props.id ?? fieldId
  return (
    <div className="field">
      <label htmlFor={id}>
        {label}
        <Input
          {...props}
          id={id}
          type={secret ? (show ? "text" : "password") : props.type}
          autoComplete={props.autoComplete || "off"}
        />
      </label>
      {secret && (
        <Button
          type="button"
          variant="ghost"
          size="icon"
          aria-pressed={show}
          aria-label={(show ? "隐藏" : "显示") + label}
          onClick={() => toggle(!show)}
        >
          {show ? <EyeOff /> : <Eye />}
        </Button>
      )}
    </div>
  )
}
export function Toggle({
  label,
  value,
  set,
  hint,
}: {
  label: string
  value: boolean
  set: (v: boolean) => void
  hint?: string
}) {
  return (
    <Label className="toggle">
      <span>
        {label}
        {hint && <small>{hint}</small>}
      </span>
      <Switch checked={value} onCheckedChange={set} />
    </Label>
  )
}
export function Choices({
  items,
  value,
  set,
}: {
  items: Record<string, string>
  value: string
  set: (v: string) => void
}) {
  return (
    <Tabs value={value} onValueChange={set}>
      <TabsList>
        {Object.entries(items).map(([k, v]) => (
          <TabsTrigger value={k} key={k}>
            {v}
          </TabsTrigger>
        ))}
      </TabsList>
    </Tabs>
  )
}
export function Actions({ save, disabled }: {
  save: () => void
  disabled?: boolean
}) {
  const { busy, pending, o, offline } = useDevice()
  return (
    <div className="actions" data-ml-dirty="true">
      <Button disabled={disabled || busy || pending || o.readonly || offline} onClick={save}>
        保存并应用
      </Button>
    </div>
  )
}
export function Rows({ items }: { items: Record<string, ReactNode> }) {
  return (
    <dl>
      {Object.entries(items).map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v ?? "—"}</dd>
        </div>
      ))}
    </dl>
  )
}
export function Stats({ items }: { items: Record<string, ReactNode> }) {
  return (
    <div className="stats">
      {Object.entries(items).map(([k, v]) => (
        <div key={k}>
          <small>{k}</small>
          <strong>{v ?? "—"}</strong>
        </div>
      ))}
    </div>
  )
}
