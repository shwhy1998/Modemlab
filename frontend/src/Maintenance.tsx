import { useState } from "react"
import {
  Archive,
  Download,
  FileUp,
  Globe,
  HardDrive,
  Power,
  RotateCcw,
  UploadCloud,
} from "lucide-react"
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
import { useBridgeSave } from "./Bridge"
import { validateManagement } from "./bridgeRules"
import type { BridgePageConfig, HardwareStatus, ManagementConfig, NTPConfig } from "./types"
import "./settings.css"

const maintTabs = ["mgmt", "update", "backup", "hardware", "power"] as const
type MaintTab = (typeof maintTabs)[number]

type Validation = {
  valid: boolean
  sha256: string
  output: string
  readonly: boolean
  can_upgrade: boolean
}
type Result = { message: string; restarting?: boolean }

const govLabels: Record<string, string> = {
  schedutil: "schedutil（推荐）",
  ondemand: "ondemand",
  performance: "performance（最高性能）",
  powersave: "powersave（节能）",
  userspace: "userspace（手动）",
  conservative: "conservative（保守）",
}

function fmtMiB(bytes: number) {
  if (!bytes) return "0 MiB"
  return (bytes / (1024 * 1024)).toFixed(bytes >= 10 * 1024 * 1024 ? 0 : 1) + " MiB"
}

function Picker({
  file,
  select,
  accept,
  title,
  limit,
  disabled,
}: {
  file?: File
  select: (file?: File) => void
  accept?: string
  title: string
  limit: number
  disabled?: boolean
}) {
  const { notify } = useDevice()
  function choose(next?: File) {
    if (!next || disabled) return
    if (!next.size || next.size > limit * 1024 * 1024) {
      select(undefined)
      notify("文件为空或超过 " + limit + " MiB 限制")
      return
    }
    select(next)
  }
  return (
    <label
      className="set-picker"
      onDragOver={(e) => e.preventDefault()}
      onDrop={(e) => {
        e.preventDefault()
        choose(e.dataTransfer.files[0])
      }}
    >
      <FileUp size={20} />
      <span>
        {file ? file.name : title}
        <small>
          {file
            ? (file.size / 1048576).toFixed(2) + " MiB · 重新选择"
            : "点击或拖入文件 · 最多 " + limit + " MiB"}
        </small>
      </span>
      <input
        aria-label={title}
        type="file"
        accept={accept}
        disabled={disabled}
        onChange={(e) => {
          choose(e.target.files?.[0])
          e.target.value = ""
        }}
      />
    </label>
  )
}

async function waitForRestart() {
  for (let i = 0; i < 25; i++) {
    await new Promise((r) => setTimeout(r, i === 0 ? 1800 : 1000))
    try {
      const r = await fetch("/api/v1/auth/status", {
        cache: "no-store",
        signal: AbortSignal.timeout(2500),
      })
      if (r.ok) {
        location.reload()
        return
      }
    } catch {
      /* The console is restarting. */
    }
  }
  throw Error("控制台暂未恢复连接，请稍后刷新")
}

function UpdateBlock({ firmware = false }: { firmware?: boolean }) {
  const { o, confirm, execute, busy, pending, notify } = useDevice()
  const [file, select] = useState<File>(),
    [check, verified] = useState<Validation>(),
    [keep, setKeep] = useState(true)
  const disabled = busy || pending
  const upload = () => {
    if (!file) return
    const form = new FormData()
    if (!firmware) {
      form.append("binary", file)
      confirm({
        title: "热更新控制台",
        detail: "确认安装 " + file.name + "？控制台会短暂重启，光猫继续转发。",
        label: "安装并重连",
        run: async () => {
          const res = await api<Result>("system/self-update", form)
          notify(res.message)
          select(undefined)
          if (res.restarting) await waitForRestart()
        },
      })
    } else {
      form.append("firmware", file)
      execute(async () => {
        verified(undefined)
        const result = await api<Validation>("system/firmware/verify", form)
        verified(result)
        notify(result.valid ? "固件校验通过" : "固件校验失败")
      })
    }
  }
  const flash = () => {
    if (!check?.valid || !check.can_upgrade || !check.sha256 || check.readonly)
      return
    confirm({
      title: "刷写光猫固件",
      danger: true,
      label: "确认刷写",
      detail:
        "将刷写 " +
        file?.name +
        " 并重启，期间网络中断，请勿断电。" +
        (keep ? "保留当前配置。" : "清空设备配置，操作不可撤销。"),
      run: async () => {
        const res = await api<Result>("system/firmware/upgrade", {
          sha256: check.sha256,
          keep_config: keep,
        })
        verified(undefined)
        select(undefined)
        notify(res.message)
      },
    })
  }
  return (
    <section className={firmware ? "ml-pane-group" : "ml-pane-group first"}>
      <div className="ml-pane-group-head">
        <h3>{firmware ? "系统固件升级 (sysupgrade)" : "控制台单二进制热更新"}</h3>
        <small className="mono">
          {firmware ? o.system.firmware : "v" + o.system.app_version}
        </small>
      </div>
      <small>
        {firmware
          ? "流式校验通过后刷写闪存并重启，期间网络会短暂中断，请勿断电。"
          : "仅替换并重启 Modemlab Web 控制台，光口与二层桥接业务零中断。"}
      </small>
      <div className="grid gap-3">
        <Picker
          title={
            firmware ? "选择 sysupgrade.bin" : "选择 modemlab-linux-arm64"
          }
          file={file}
          limit={firmware ? 64 : 24}
          accept={firmware ? ".bin" : undefined}
          disabled={disabled || (!firmware && o.readonly)}
          select={(f) => {
            select(f)
            verified(undefined)
          }}
        />
        {file && firmware && (
          <Toggle label="升级时保留现有配置" value={keep} set={setKeep} />
        )}
        {check && (
          <div className="set-result">
            <b className={check.valid ? "set-ok" : "warning"}>
              {check.valid ? "校验通过" : "校验失败"}
            </b>{" "}
            {check.output}
            <small>SHA256 · {check.sha256}</small>
          </div>
        )}
        {file && (
          <div className="actions" data-ml-dirty="true">
            <Button
              variant="ghost"
              disabled={disabled}
              onClick={() => {
                select(undefined)
                verified(undefined)
              }}
            >
              移除文件
            </Button>
            {check?.valid &&
            check.can_upgrade &&
            !check.readonly &&
            !o.readonly ? (
              <Button variant="destructive" disabled={disabled} onClick={flash}>
                刷写固件
              </Button>
            ) : (
              <Button
                onClick={upload}
                disabled={!file || disabled || (!firmware && o.readonly)}
              >
                {firmware ? "校验固件" : "开始热更新"}
              </Button>
            )}
          </div>
        )}
      </div>
    </section>
  )
}

function TimeSyncBlock({ cfg }: { cfg: NTPConfig }) {
  const { o, saveConfig } = useDevice()
  const original = cfg.servers?.join(" ") || ""
  const [text, edit] = useState(original),
    [enabled, toggle] = useState(cfg.enabled)
  const servers = text.split(/[\s,，]+/).filter(Boolean)
  const dirty = text !== original || enabled !== cfg.enabled
  return (
    <section className="ml-pane-group first ml-pane-form" data-ml-dirty={dirty || undefined}>
      <div className="ml-pane-group-head">
        <h3>NTP 时间同步</h3>
        <small className="mono" title={o.system.timezone}>
          {o.system.local_time}
        </small>
      </div>
      <Toggle
        label="启用自动校时 (sysntpd)"
        hint="纯桥接离线场景推荐指向主路由局域网 IP（如 192.168.1.2）"
        value={enabled}
        set={toggle}
      />
      <Field
        label="NTP 服务器"
        value={text}
        disabled={!enabled}
        onChange={(e) => edit(e.target.value)}
        placeholder="局域网 NTP 服务器 IP，多个地址用空格分隔"
      />
      {dirty && (
        <div className="ml-pane-dirty">
          <small>时间同步有未应用的变更</small>
          <Actions
            disabled={enabled && !servers.length}
            save={() =>
              saveConfig("system/ntp", { config: { enabled, servers } }, "时间同步")
            }
          />
        </div>
      )}
    </section>
  )
}

function BackupBlock() {
  const { busy, pending, saveConfig, notify } = useDevice()
  const [file, set] = useState<File>()
  async function save() {
    if (!file) return
    try {
      const bundle = JSON.parse(await file.text())
      if (!bundle?.pon || !bundle?.bridge) throw Error()
      saveConfig("system/import", { bundle }, "恢复设备配置")
    } catch {
      notify("无法读取配置，请选择 Modemlab 导出的 JSON 文件")
    }
  }
  return (
    <section className="ml-pane-group">
      <div className="ml-pane-group-head">
        <h3>配置备份与事务恢复</h3>
        <Button variant="outline" size="sm" asChild>
          <a href="/api/v1/system/export" download="modemlab-config.json">
            <Download size={14} />
            导出 JSON 备份
          </a>
        </Button>
      </div>
      <small>
        备份包含光口认证凭据、桥接与管理地址、NTP 和 SSH 配置，请妥善保管。
        PHY 参数和硬件设置不在备份范围内。
      </small>
      <div className="grid gap-3">
        <Picker
          title="选择 Modemlab JSON 配置备份"
          accept=".json"
          file={file}
          limit={1}
          select={set}
          disabled={busy || pending}
        />
        {file && (
          <div className="actions" data-ml-dirty="true">
            <Button
              variant="ghost"
              disabled={busy || pending}
              onClick={() => set(undefined)}
            >
              移除文件
            </Button>
            <Button onClick={save} disabled={!file || pending || busy}>
              恢复配置
            </Button>
          </div>
        )}
      </div>
    </section>
  )
}

function IndicatorRow({ led }: { led: HardwareStatus["leds"][number] }) {
  const { o, offline } = useDevice()
  const id = led.name.split(":").pop()?.toLowerCase() ?? ""
  const lan = /^lan[1-4]$/.test(id)
  const label = lan ? id.toUpperCase()
    : id === "power" ? "电源"
    : id === "pon" ? "PON"
    : led.label || led.name
  // netdev blinks on traffic, so instantaneous brightness cannot indicate carrier.
  const active = lan
    ? offline ? undefined : o.ports?.find((port) => port.name === id)?.up
    : led.brightness > 0
  const status = active == null ? "未知"
    : lan ? (active ? "已连接" : "未连接")
    : active ? "点亮" : "熄灭"

  return (
    <tr>
      <td>{label}</td>
      <td><code>{led.name}</code></td>
      <td><code>{led.trigger}</code></td>
      <td>
        <span className={active ? "ml-pill-ok" : "ml-pill-muted"}>
          {status}
        </span>
      </td>
    </tr>
  )
}

function HardwarePane({ initial }: { initial: HardwareStatus }) {
  const { saveConfig } = useDevice()
  const [gov, setGov] = useState(initial.cpufreq.governor || "schedutil")
  const [night, setNight] = useState(!!initial.led_night_mode)
  const dirty =
    gov !== (initial.cpufreq.governor || "schedutil") ||
    night !== !!initial.led_night_mode

  const govItems: Record<string, string> = {}
  for (const g of initial.cpufreq.available?.length
    ? initial.cpufreq.available
    : ["schedutil", "ondemand", "performance", "powersave"]) {
    govItems[g] = govLabels[g] || g
  }

  return (
    <div className="ml-pane-content" data-ml-dirty={dirty || undefined}>
      <header className="ml-pane-title">
        <div>
          <h2>硬件与电源</h2>
          <small>
            调节 ZX279133 CPU 调频策略与面板指示灯，巡检 SPI-NAND 原厂校准只读分区与
            UBI 闪存健康度。
          </small>
        </div>
      </header>

      <section className="ml-pane-group first">
        <div className="ml-pane-group-head">
          <h3>CPU 调频策略 (cpufreq)</h3>
          <small className="mono">
            当前 {initial.cpufreq.cur_mhz || "—"} MHz（{initial.cpufreq.min_mhz}–
            {initial.cpufreq.max_mhz} MHz）
          </small>
        </div>
        <div className="ml-pane-row">
          <div className="ml-pane-label">
            调频模式
            <small>硬件直通下推荐使用 schedutil 兼顾低温与突发响应</small>
          </div>
          <Choices items={govItems} value={gov} set={setGov} />
        </div>
      </section>

      <section className="ml-pane-group">
        <div className="ml-pane-group-head">
          <h3>面板指示灯 (/sys/class/leds)</h3>
          <small>{initial.leds?.length || 0} 个物理指示灯</small>
        </div>
        <Toggle
          label="面板熄灯模式"
          hint={initial.leds?.some((led) => /los/i.test(led.name))
            ? "熄灯时跳过名称含 LOS 的指示灯。"
            : "未检测到独立的 LOS 灯节点。熄灯会影响 PON 和电源指示灯，关闭此模式后可能无法自动恢复。"}
          value={night}
          set={setNight}
        />
        {!!initial.leds?.length && (
          <div className="scroll">
            <table>
              <thead>
                <tr>
                  <th>指示灯</th>
                  <th>内核节点</th>
                  <th>触发方式</th>
                  <th>状态</th>
                </tr>
              </thead>
              <tbody>
                {initial.leds.map((led) => (
                  <IndicatorRow key={led.name} led={led} />
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="ml-pane-group">
        <div className="ml-pane-group-head">
          <h3>闪存与原厂校准分区巡检 (MTD / UBI)</h3>
          {initial.ubi.available && (
            <small className="mono">
              {initial.ubi.volume_name} · 已用 {fmtMiB(initial.ubi.used_bytes || 0)} /{" "}
              {fmtMiB(initial.ubi.total_bytes || 0)} · 坏块 {initial.ubi.bad_peb_count} ·
              最大擦写 {initial.ubi.max_erase_cnt} 次
            </small>
          )}
        </div>
        <div className="scroll">
          <table>
            <thead>
              <tr>
                <th>分区</th>
                <th>名称</th>
                <th>容量</th>
                <th>保护属性</th>
              </tr>
            </thead>
            <tbody>
              {(initial.mtd || []).map((p) => (
                <tr key={p.dev}>
                  <td>
                    <code>{p.dev}</code>
                  </td>
                  <td>
                    <code>{p.name}</code>
                  </td>
                  <td>
                    <code>{fmtMiB(p.size_bytes)}</code>
                  </td>
                  <td>
                    {p.read_only ? (
                      <span className="ml-pill-ok">只读保护</span>
                    ) : p.protected ? (
                      <span className="ml-pill-warn">关键引导区</span>
                    ) : (
                      <span className="ml-pill-muted">系统可写</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      {dirty && (
        <div className="ml-pane-dirty">
          <small>硬件与电源配置有未应用的变更</small>
          <Actions
            save={() =>
              saveConfig(
                "system/hardware",
                { config: { governor: gov, led_night_mode: night } },
                "硬件与电源",
              )
            }
          />
        </div>
      )}
    </div>
  )
}

function ManagementNetwork({ initial }: { initial: BridgePageConfig }) {
  const { save, reading } = useBridgeSave()
  const [draft, set] = useState<Partial<ManagementConfig>>({})
  const management = { ...initial.management, ...draft }
  const dirty = Object.entries(draft).some(
    ([key, value]) => (initial.management[key as keyof ManagementConfig] || "") !== value,
  )
  const config = { ...initial, bridges: initial.bridges || [], management }
  const error = validateManagement(config)

  return (
    <div className="ml-pane-content ml-pane-form" data-ml-dirty={dirty || undefined}>
      <header className="ml-pane-title">
        <div>
          <h2>管理网络</h2>
          <small>
            管理地址固定在 br-lan，已禁用 DHCP 和 RA。修改 IP 后请使用新地址访问控制台。
          </small>
        </div>
      </header>
      <section className="ml-pane-group first">
        <h3>静态管理地址</h3>
        <div className="grid gap-3">
          <Field
            label="管理 IP 地址"
            value={management.ip_addr}
            onChange={(e) => set({ ...draft, ip_addr: e.target.value.trim() })}
          />
          <Field
            label="子网掩码"
            value={management.netmask}
            onChange={(e) => set({ ...draft, netmask: e.target.value.trim() })}
          />
          <Field
            label="默认网关（可选）"
            placeholder="同网段管理和 NTP 校时可留空"
            value={management.gateway || ""}
            onChange={(e) => set({ ...draft, gateway: e.target.value.trim() })}
          />
        </div>
      </section>
      {dirty && (
        <div className="ml-pane-dirty">
          {error ? (
            <p role="alert" className="warning mr-auto">{error}</p>
          ) : (
            <small>管理网络有未应用的变更</small>
          )}
          <Actions
            disabled={!!error || reading}
            save={() => save("管理网络", { management })}
          />
        </div>
      )}
    </div>
  )
}

export function Maintenance() {
  const { o, busy, pending, confirm, notify } = useDevice()
  const [tab, setTab] = useSubTab<MaintTab>("system", maintTabs, "mgmt")
  function switchTab(next: MaintTab) {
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
  const power = (reset: boolean) =>
    confirm({
      title: reset ? "恢复出厂设置" : "重启设备",
      danger: true,
      reset,
      label: reset ? "清空并重启" : "确认重启",
      detail: reset
        ? "光猫将清空配置并重启，可能无法重新联网。请先导出备份。"
        : "设备重启时，所有桥接通道都会短暂断开。",
      run: async () =>
        notify(
          (
            await api<Result>(
              reset ? "system/reset" : "system/reboot",
              reset ? { confirm: "RESET" } : {},
            )
          ).message,
        ),
    })
  const disabled = o.readonly || busy || pending

  return (
    <div className="ml-pane">
      <aside className="ml-pane-side" aria-label="系统维护导航">
        <div className="ml-pane-head">
          <h1>系统维护</h1>
          <div className="ml-pane-status">
            <span className="ml-pane-ok">v{o.system.app_version}</span>
            <span className="ml-pane-sub">{o.system.firmware}</span>
          </div>
        </div>

        <nav className="ml-pane-nav">
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "mgmt" ? "page" : undefined}
            onClick={() => switchTab("mgmt")}
          >
            <Globe size={16} />
            <span>管理网络</span>
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "update" ? "page" : undefined}
            onClick={() => switchTab("update")}
          >
            <UploadCloud size={16} />
            <span>固件与热更新</span>
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "backup" ? "page" : undefined}
            onClick={() => switchTab("backup")}
          >
            <Archive size={16} />
            <span>时间与备份</span>
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "hardware" ? "page" : undefined}
            onClick={() => switchTab("hardware")}
          >
            <HardDrive size={16} />
            <span>硬件与电源</span>
          </button>
          <button
            type="button"
            className="ml-pane-item"
            aria-current={tab === "power" ? "page" : undefined}
            onClick={() => switchTab("power")}
          >
            <Power size={16} />
            <span>重启与重置</span>
          </button>
        </nav>

        <div className="ml-pane-ops">
          <span className="ml-pane-ops-label">快捷操作</span>
          <a
            className="ml-pane-op"
            href="/api/v1/system/export"
            download="modemlab-config.json"
          >
            <Download size={14} />
            <span>导出配置备份</span>
          </a>
          <button
            type="button"
            className="ml-pane-op danger"
            disabled={disabled}
            onClick={() => power(false)}
          >
            <Power size={14} />
            <span>重启设备</span>
          </button>
        </div>
      </aside>

      <div className="ml-pane-main">
        {tab === "mgmt" && (
          <Resource<BridgePageConfig> path="bridge">
            {(cfg) => <ManagementNetwork initial={cfg} />}
          </Resource>
        )}

        {tab === "update" && (
          <div className="ml-pane-content">
            <header className="ml-pane-title">
              <div>
                <h2>固件与热更新</h2>
                <small>
                  支持 2 秒无感热更新控制台二进制，或上传 sysupgrade.bin 校验刷写完整固件。
                </small>
              </div>
            </header>
            <UpdateBlock />
            <UpdateBlock firmware />
          </div>
        )}

        {tab === "backup" && (
          <div className="ml-pane-content">
            <header className="ml-pane-title">
              <div>
                <h2>时间与备份</h2>
                <small>配置局域网 NTP 校时服务器，或导出、恢复 JSON 配置。</small>
              </div>
            </header>
            <Resource<NTPConfig> path="system/ntp">
              {(cfg) => <TimeSyncBlock cfg={cfg} />}
            </Resource>
            <BackupBlock />
          </div>
        )}

        {tab === "hardware" && (
          <Resource<HardwareStatus> path="system/hardware">
            {(hw) => <HardwarePane initial={hw} />}
          </Resource>
        )}

        {tab === "power" && (
          <div className="ml-pane-content">
            <header className="ml-pane-title">
              <div>
                <h2>重启与重置</h2>
                <small>执行设备软重启或清空配置恢复出厂状态。</small>
              </div>
            </header>

            <section className="ml-pane-group first">
              <div className="ml-pane-action-row">
                <div className="ml-pane-action-copy">
                  重启设备
                  <small>重新引导光猫内核与 PON 注册流程，期间宽带和 IPTV 将中断约 30 秒</small>
                </div>
                <Button
                  variant="outline"
                  disabled={disabled}
                  onClick={() => power(false)}
                >
                  <Power size={14} />
                  重启设备
                </Button>
              </div>
            </section>

            <section className="ml-pane-group">
              <div className="ml-pane-action-row">
                <div className="ml-pane-action-copy">
                  恢复出厂设置
                  <small>
                    清空覆盖层全部自定义配置（保留原厂只读校准分区），需输入 RESET 二次确认
                  </small>
                </div>
                <Button
                  variant="destructive"
                  disabled={disabled}
                  onClick={() => power(true)}
                >
                  <RotateCcw size={14} />
                  恢复出厂设置
                </Button>
              </div>
            </section>
          </div>
        )}
      </div>
    </div>
  )
}
