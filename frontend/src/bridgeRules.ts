import type { BridgePageConfig, BridgeRule } from "./types"

export const lanPorts = ["lan1", "lan2", "lan3", "lan4"]
const validVid = (v = 0) => Number.isInteger(v) && v > 0 && v <= 4094
const validIp = (ip: string) =>
  ip.split(".").length === 4 &&
  ip.split(".").every((v) => /^(0|[1-9]\d{0,2})$/.test(v) && +v < 256)

const validMac = (mac: string) =>
  /^([0-9a-fA-F]{2}[:-]){5}[0-9a-fA-F]{2}$/.test(mac.trim())

export function validateManagement({
  management: m,
  bridges,
}: BridgePageConfig) {
  if (m.bridge_name !== "br-lan" || !bridges.some((b) => b.name === "br-lan"))
    return "须保留管理网桥 br-lan"
  if (!validIp(m.ip_addr)) return "请填写有效的 IPv4 管理地址"
  if (
    !validIp(m.netmask) ||
    !/^1+0*$/.test(
      m.netmask
        .split(".")
        .map((v) => (+v).toString(2).padStart(8, "0"))
        .join(""),
    )
  )
    return "子网掩码应为连续的 /1 至 /32"
  if (m.gateway?.trim() && !validIp(m.gateway.trim()))
    return "管理网关须为有效的 IPv4 地址"
  return ""
}

export function validateRoutes(bridges: BridgeRule[]) {
  const routes = new Map<string, string>()
  const sections = new Map<string, string>()
  for (const b of bridges) {
    if (!/^br-[a-zA-Z0-9_-]{1,12}$/.test(b.name))
      return "名称须以 br- 开头，仅用字母、数字、下划线或连字符，总长不超过 15 位"
    const section = b.name.replaceAll("-", "_")
    const previous = sections.get(section)
    if (previous === b.name) return "网桥名称重复 · " + b.name
    if (previous)
      return `网桥 ${previous} 与 ${b.name} 的配置段名称冲突，连字符会转为下划线`
    sections.set(section, b.name)
    if (b.mac_addr?.trim() && !validMac(b.mac_addr))
      return "自定义网桥 MAC 格式无效 · " + b.name
    if (!b.lan_ports?.length) return "请为 " + b.name + " 选择至少一个网口"
    if (!b.lan_ports.every((p) => lanPorts.includes(p)))
      return "仅支持 LAN1 至 LAN4"
    if (b.mcast_vlan && b.pon_mode !== "vlan")
      return "仅在光口 VLAN 模式下支持组播 VLAN · " + b.name
    if (
      (b.pon_mode === "vlan" && !validVid(b.pon_vlan)) ||
      (b.lan_mode === "vlan" && !validVid(b.lan_vlan)) ||
      (b.mcast_vlan != null && b.mcast_vlan !== 0 && !validVid(b.mcast_vlan))
    )
      return "VLAN ID 须为 1 至 4094 的整数"
    const endpoints = [
      b.pon_mode === "vlan" ? "PON." + b.pon_vlan : "PON",
      ...(b.mcast_vlan ? ["PON." + b.mcast_vlan] : []),
      ...b.lan_ports.map(
        (p) =>
          p.toUpperCase() + (b.lan_mode === "vlan" ? "." + b.lan_vlan : ""),
      ),
    ]
    for (const ep of endpoints) {
      const other = routes.get(ep)
      if (other)
        return (
          (ep.startsWith("PON") ? "光口入站冲突" : "网口冲突") +
          " · " +
          ep +
          " 重复分配给 " +
          other +
          (other === b.name ? "" : " 和 " + b.name)
        )
      routes.set(ep, b.name)
    }
  }
  return ""
}
