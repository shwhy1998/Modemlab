import { useState } from "react"
import { KeyRound, Lock, LogOut, ShieldCheck, Terminal } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  Actions,
  api,
  Choices,
  Field,
  Resource,
  Toggle,
  useDevice,
  useSubTab,
} from "./shared"
import { hasDraft } from "./Shell"
import type { AccessACLConfig, SSHConfig } from "./types"
import "./settings.css"

const securityTabs = ["account", "ssh", "acl"] as const
type SecurityTab = (typeof securityTabs)[number]

const ifaceChoices = { lan: "仅管理网桥 (lan)", all: "全部接口" }
const idleChoices = {
  "0": "不限时",
  "300": "5 分钟",
  "600": "10 分钟",
  "1800": "30 分钟",
}

function parseKeyMeta(line: string) {
  const parts = line.trim().split(/\s+/)
  if (parts.length < 2) return null
  const algo = parts[0]
  if (!/^(ssh-|ecdsa-|sk-)/.test(algo)) return null
  const keyBody = parts[1]
  const comment = parts.slice(2).join(" ") || "未命名公钥"
  const short =
    keyBody.length > 14
      ? `${keyBody.slice(0, 8)}…${keyBody.slice(-6)}`
      : keyBody
  return { algo, comment, short }
}

function AccountPane() {
  const { auth, o, confirm, checkAuth, notify, busy, pending, execute } =
    useDevice()
  const [current, setCurrent] = useState(""),
    [next, setNext] = useState(""),
    [repeat, setRepeat] = useState("")
  const length = new TextEncoder().encode(next).length
  const valid = length >= 4 && length <= 128
  const dirty = !!(current || next || repeat)

  const change = () =>
    confirm({
      title: "更新管理员密码",
      detail: "控制台和 SSH 将使用新的 root 密码，其他已登录的会话会退出。",
      label: "更新密码",
      run: async () => {
        const res = await api<{ message: string }>("auth/password", {
          current_password: current,
          new_password: next,
          confirm_password: repeat,
        })
        setCurrent("")
        setNext("")
        setRepeat("")
        notify(res.message || "密码已更新")
        checkAuth()
      },
    })

  return (
    <div className="ml-pane-content ml-pane-form" data-ml-dirty={dirty || undefined}>
      <header className="ml-pane-title">
        <div>
          <h2>管理员与会话</h2>
          <small>
            控制台与 Dropbear SSH 共用系统 root 账户（/etc/shadow 校验）。
          </small>
        </div>
        <span className={auth.empty_password ? "ml-pill-warn" : "ml-pill-ok"}>
          {auth.empty_password ? "空密码风险" : "密码已保护"}
        </span>
      </header>

      <section className="ml-pane-group first">
        <h3>修改管理员密码</h3>
        <form
          className="grid gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            if (
              !busy &&
              !pending &&
              !o.readonly &&
              valid &&
              next === repeat &&
              (auth.empty_password || !auth.auth_required || !!current)
            ) {
              change()
            }
          }}
        >
          <input
            className="sr-only"
            type="text"
            name="username"
            value="root"
            autoComplete="username"
            readOnly
            tabIndex={-1}
            aria-label="管理员账户"
          />
          {!auth.empty_password && (
            <Field
              label="当前密码"
              name="current_password"
              secret
              autoComplete="current-password"
              value={current}
              onChange={(e) => setCurrent(e.target.value)}
            />
          )}
          <Field
            label="新密码"
            name="new_password"
            secret
            autoComplete="new-password"
            placeholder="4 至 128 字节"
            value={next}
            onChange={(e) => setNext(e.target.value)}
          />
          <Field
            label="确认新密码"
            name="confirm_password"
            secret
            autoComplete="new-password"
            value={repeat}
            onChange={(e) => setRepeat(e.target.value)}
          />
        </form>
        {repeat && repeat !== next && (
          <small role="alert" className="warning">
            两次输入的密码不一致
          </small>
        )}
        {next && !valid && (
          <small role="alert" className="warning">
            密码长度应在 4 至 128 字节之间
          </small>
        )}
      </section>

      <section className="ml-pane-group">
        <div className="ml-pane-group-head">
          <h3>当前登录会话</h3>
          <small>
            {auth.auth_required ? "已启用会话 Cookie 鉴权与防爆破限流" : "当前为免登录模式"}
          </small>
        </div>
        <div className="ml-pane-action-row">
          <div className="ml-pane-action-copy">
            退出控制台
            <small>立即销毁当前浏览器会话并回到登录页</small>
          </div>
          <Button
            variant="outline"
            size="sm"
            disabled={!auth.auth_required || busy}
            onClick={() =>
              execute(async () => {
                await api("auth/logout", {})
                checkAuth()
              })
            }
          >
            <LogOut size={14} />
            退出当前会话
          </Button>
        </div>
      </section>

      {dirty && (
        <div className="ml-pane-dirty">
          <small>管理员密码尚未更新</small>
          <Button
            variant="ghost"
            onClick={() => {
              setCurrent("")
              setNext("")
              setRepeat("")
            }}
          >
            清空
          </Button>
          <Button
            onClick={change}
            disabled={
              busy ||
              pending ||
              o.readonly ||
              !valid ||
              next !== repeat ||
              (!auth.empty_password && auth.auth_required && !current)
            }
          >
            更新密码
          </Button>
        </div>
      )}
    </div>
  )
}

function SshPane({ initial }: { initial: SSHConfig }) {
  const { plan } = useDevice()
  const [cfg, set] = useState<SSHConfig>({
    ...initial,
    interface: initial.interface || "lan",
    idle_timeout: initial.idle_timeout ?? 0,
    gateway_ports: !!initial.gateway_ports,
  })
  const original = initial.authorized_keys?.join("\n") || ""
  const [raw, edit] = useState(original)
  const keys = raw
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean)
  const parsedKeys = keys.map((line) => ({
    line,
    meta: parseKeyMeta(line),
  }))
  const validKeyCount = parsedKeys.filter((k) => k.meta).length
  const locked = (!cfg.password_auth || !cfg.root_password_auth) && validKeyCount === 0
  const badPort =
    !Number.isInteger(cfg.port) || cfg.port < 1 || cfg.port > 65535
  const dirty =
    raw !== original ||
    cfg.enabled !== initial.enabled ||
    cfg.port !== initial.port ||
    cfg.password_auth !== initial.password_auth ||
    cfg.root_password_auth !== initial.root_password_auth ||
    cfg.interface !== (initial.interface || "lan") ||
    (cfg.idle_timeout ?? 0) !== (initial.idle_timeout ?? 0) ||
    !!cfg.gateway_ports !== !!initial.gateway_ports

  return (
    <div className="ml-pane-content ml-pane-form" data-ml-dirty={dirty || undefined}>
      <header className="ml-pane-title">
        <div>
          <h2>SSH 访问 (Dropbear)</h2>
          <small>
            管理 Dropbear 服务端口、接口绑定、空闲超时与 root 授权公钥。
          </small>
        </div>
        <span className={initial.enabled ? "ml-pill-ok" : "ml-pill-muted"}>
          {initial.enabled ? `运行中 · 端口 ${initial.port}` : "已停用"}
        </span>
      </header>

      <section className="ml-pane-group first">
        <h3>基础策略</h3>
        <Toggle
          label="启用 SSH 服务"
          value={cfg.enabled}
          set={(enabled) => set({ ...cfg, enabled })}
        />
        <Field
          label="监听端口"
          type="number"
          min={1}
          max={65535}
          value={cfg.port || ""}
          onChange={(e) => set({ ...cfg, port: Number(e.target.value) })}
        />
        {badPort && (
          <small className="warning">请输入 1 至 65535 之间的整数</small>
        )}
        <div className="ml-pane-row">
          <div className="ml-pane-label">
            监听接口
            <small>推荐仅绑定管理网桥，避免暴露到光口侧</small>
          </div>
          <Choices
            items={ifaceChoices}
            value={cfg.interface === "all" ? "all" : "lan"}
            set={(v) => set({ ...cfg, interface: v })}
          />
        </div>
        <div className="ml-pane-row">
          <div className="ml-pane-label">
            空闲断开超时
            <small>无输入达到时长后自动断开会话</small>
          </div>
          <Choices
            items={idleChoices}
            value={String(cfg.idle_timeout || 0)}
            set={(v) => set({ ...cfg, idle_timeout: Number(v) })}
          />
        </div>
        <Toggle
          label="允许密码登录"
          hint="同时控制 root 密码登录；关闭前必须至少配置一条有效公钥"
          value={cfg.password_auth && cfg.root_password_auth}
          set={(v) => set({ ...cfg, password_auth: v, root_password_auth: v })}
        />
        <Toggle
          label="允许远程端口转发 (GatewayPorts)"
          hint="默认关闭；仅在需要通过光猫做 SSH 反向隧道时开启"
          value={!!cfg.gateway_ports}
          set={(v) => set({ ...cfg, gateway_ports: v })}
        />
      </section>

      <section className="ml-pane-group">
        <div className="ml-pane-group-head">
          <h3>授权公钥 (/etc/dropbear/authorized_keys)</h3>
          <small>{keys.length} 条记录</small>
        </div>
        <textarea
          rows={4}
          spellCheck={false}
          value={raw}
          placeholder="每行粘贴一个 OpenSSH 公钥（如 ssh-ed25519 AAAA... user@host）"
          onChange={(e) => edit(e.target.value)}
        />
        {parsedKeys.length > 0 && (
          <div className="ml-selftest-list">
            {parsedKeys.map((item, idx) => (
              <div className="ml-selftest-row" key={idx}>
                <KeyRound size={14} className="text-[var(--blue)] shrink-0" />
                {item.meta ? (
                  <>
                    <b>{item.meta.comment}</b>
                    <small className="mono">
                      {item.meta.algo} · {item.meta.short}
                    </small>
                  </>
                ) : (
                  <>
                    <b className="text-[var(--warn)]">第 {idx + 1} 行格式待检查</b>
                    <small>应以 ssh-ed25519 / ssh-rsa / ecdsa- 开头</small>
                  </>
                )}
              </div>
            ))}
          </div>
        )}
        {locked && (
          <small role="alert" className="warning">
            关闭密码登录前，至少需要一条可用公钥。
          </small>
        )}
      </section>

      {dirty && (
        <div className="ml-pane-dirty">
          <small>SSH 访问有未应用的变更</small>
          <Actions
            disabled={locked || badPort}
            reset={() => {
              set({
                ...initial,
                interface: initial.interface || "lan",
                idle_timeout: initial.idle_timeout ?? 0,
                gateway_ports: !!initial.gateway_ports,
              })
              edit(original)
            }}
            preview={() =>
              plan(
                "system/ssh",
                { config: { ...cfg, authorized_keys: keys } },
                "SSH 访问",
              )
            }
          />
        </div>
      )}
    </div>
  )
}

function isValidIPv4OrCIDR(entry: string) {
  const m = entry.match(/^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?:\/(\d{1,2}))?$/)
  if (!m) return false
  for (let i = 1; i <= 4; i++) {
    if (Number(m[i]) > 255) return false
  }
  if (m[5] !== undefined && Number(m[5]) > 32) return false
  return true
}

function ACLPane({ initial }: { initial: AccessACLConfig }) {
  const { plan } = useDevice()
  const [cfg, set] = useState(initial)
  const originalRaw = (initial.allowed_cidrs || []).join("\n")
  const [raw, setRaw] = useState(originalRaw)
  const cidrs = raw
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean)
  const badCIDR = cidrs.find((c) => !isValidIPv4OrCIDR(c))
  const dirty =
    raw !== originalRaw ||
    cfg.enabled !== initial.enabled ||
    cfg.protect_web !== initial.protect_web ||
    cfg.protect_ssh !== initial.protect_ssh
  const invalid =
    !!badCIDR ||
    (cfg.enabled && (cidrs.length === 0 || (!cfg.protect_web && !cfg.protect_ssh)))

  return (
    <div className="ml-pane-content ml-pane-form" data-ml-dirty={dirty || undefined}>
      <header className="ml-pane-title">
        <div>
          <h2>管理访问控制 (nftables)</h2>
          <small>
            按来源 IPv4 / CIDR 限制控制台与 SSH 访问。确认后保存，控制台启动时会重新加载已保存的规则。
          </small>
        </div>
        <span className={initial.enabled ? "ml-pill-ok" : "ml-pill-muted"}>
          {initial.enabled ? "已配置启用" : "未启用"}
        </span>
      </header>

      <section className="ml-pane-group first">
        <h3>白名单规则</h3>
        <Toggle
          label="启用管理面来源白名单"
          hint="开启后仅下方允许的 IP / 网段可连接受保护的管理端口"
          value={cfg.enabled}
          set={(enabled) => set({ ...cfg, enabled })}
        />
        <Toggle
          label="保护 Web 控制台 (80 / 443)"
          value={cfg.protect_web}
          set={(protect_web) => set({ ...cfg, protect_web })}
        />
        <Toggle
          label="保护 SSH 服务"
          value={cfg.protect_ssh}
          set={(protect_ssh) => set({ ...cfg, protect_ssh })}
        />
        <div className="grid gap-2 pt-1">
          <div className="ml-pane-group-head">
            <span className="text-[13px]">允许的 IPv4 地址或 CIDR 网段</span>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                if (!cidrs.includes("192.168.1.0/24")) {
                  setRaw((prev) =>
                    prev.trim() ? prev.trim() + "\n192.168.1.0/24" : "192.168.1.0/24",
                  )
                }
              }}
            >
              填入 192.168.1.0/24
            </Button>
          </div>
          <textarea
            rows={4}
            spellCheck={false}
            value={raw}
            placeholder={"每行一条，例如：\n192.168.1.0/24\n192.168.18.10/32"}
            onChange={(e) => setRaw(e.target.value)}
          />
          <small>
            请确认你当前操作设备的 IP 位于白名单内，避免误锁管理入口。
          </small>
        </div>
        {badCIDR ? (
          <small role="alert" className="warning">
            网段格式无效：{badCIDR}（应为合法 IPv4 或 CIDR，如 192.168.1.0/24）
          </small>
        ) : invalid ? (
          <small role="alert" className="warning">
            启用白名单时请至少填写一条有效网段并勾选一个受保护服务。
          </small>
        ) : null}
      </section>

      {dirty && (
        <div className="ml-pane-dirty">
          <small>管理访问控制有未应用的变更</small>
          <Actions
            disabled={invalid}
            reset={() => {
              set(initial)
              setRaw(originalRaw)
            }}
            preview={() =>
              plan(
                "system/acl",
                { config: { ...cfg, allowed_cidrs: cidrs } },
                "管理访问控制",
              )
            }
          />
        </div>
      )}
    </div>
  )
}

export function Security() {
  const { auth, confirm } = useDevice()
  const [tab, setTab] = useSubTab<SecurityTab>("security", securityTabs, "account")
  function switchTab(next: SecurityTab) {
    if (next === tab) return
    if (hasDraft()) {
      confirm({
        title: "放弃未应用的变更？",
        detail: "当前页签有未应用的变更，切换页签后将丢失未保存内容。",
        label: "放弃并切换",
        danger: true,
        local: true,
        run: async () => {
          setTab(next)
          window.scrollTo({ top: 0, behavior: "instant" })
        },
      })
      return
    }
    setTab(next)
    window.scrollTo({ top: 0, behavior: "instant" })
  }

  return (
    <div className="ml-pane">
      <aside className="ml-pane-side" aria-label="访问与安全导航">
        <div className="ml-pane-head">
          <h1>访问与安全</h1>
          <div className="ml-pane-status">
            <span className={auth.empty_password ? "ml-pane-warn" : "ml-pane-ok"}>
              {auth.empty_password ? "管理员密码为空" : "密码已保护"}
            </span>
            <span className="ml-pane-sub">root · Dropbear · nftables</span>
          </div>
        </div>

        <nav className="ml-pane-nav">
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "account" ? "page" : undefined}
            onClick={() => switchTab("account")}
          >
            <ShieldCheck size={16} />
            <span>管理员与会话</span>
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "ssh" ? "page" : undefined}
            onClick={() => switchTab("ssh")}
          >
            <Terminal size={16} />
            <span>SSH 访问</span>
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "acl" ? "page" : undefined}
            onClick={() => switchTab("acl")}
          >
            <Lock size={16} />
            <span>管理访问控制</span>
          </button>
        </nav>
      </aside>

      <div className="ml-pane-main">
        {tab === "account" && <AccountPane />}
        {tab === "ssh" && (
          <Resource<SSHConfig> path="system/ssh">
            {(cfg) => <SshPane initial={cfg} />}
          </Resource>
        )}
        {tab === "acl" && (
          <Resource<AccessACLConfig> path="system/acl">
            {(cfg) => <ACLPane initial={cfg} />}
          </Resource>
        )}
      </div>
    </div>
  )
}
