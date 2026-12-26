(() => {
  const $ = (id) => document.getElementById(id);

  let currentBridgeCfg = null;
  let currentRollbackToken = "";
  let toastTimer = null;
  let diagData = { pon_raw: "", ppu_raw: "", net_raw: "", log_raw: "" };
  let activeDiagTab = "pon";
  let netShowAll = false;
  let logLevel = "all";
  let selectedFwFile = null;
  let verifiedFwSha256 = "";
  let isMockMode = false;
  let overviewInFlight = false;
  let authLocked = false;
  let isEmptyPassword = false;

  // Traffic history for live UniFi SVG chart (last 30 samples)
  const MAX_POINTS = 30;
  let rxHistory = [];
  let txHistory = [];
  let chartSeeded = false;

  const pageTitles = {
    overview: "总览",
    pon: "光口认证",
    bridge: "通道转发",
    security: "访问与安全",
    diag: "诊断与日志",
    system: "系统维护",
  };

  // 3-state Theme: auto (follows OS live) | light | dark
  const themeMQ = window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;
  let themePref = localStorage.getItem("modemlab_theme_pref") || "auto";

  function applyThemePref(pref) {
    themePref = pref;
    localStorage.setItem("modemlab_theme_pref", pref);
    const resolved = pref === "auto" ? (themeMQ && themeMQ.matches ? "dark" : "light") : pref;
    document.documentElement.setAttribute("data-theme", resolved);
    document.documentElement.setAttribute("data-theme-pref", pref);
    document.querySelectorAll("#themeSeg .theme-opt").forEach((btn) => {
      btn.classList.toggle("is-on", btn.dataset.themePref === pref);
    });
    const themeLabels = { auto: "自动", light: "浅色", dark: "深色" };
    const cycleBtn = $("btnThemeCycle");
    if (cycleBtn) {
      const label = themeLabels[pref] || "自动";
      cycleBtn.title = `主题：${label}`;
      cycleBtn.setAttribute("aria-label", `切换主题（当前${label}）`);
    }
  }

  function applySidebarState(collapsed) {
    document.documentElement.setAttribute("data-sidebar", collapsed ? "collapsed" : "expanded");
    try {
      localStorage.setItem("modemlab_sidebar", collapsed ? "collapsed" : "expanded");
    } catch (_) {}
    const btn = $("btnSidebarToggle");
    if (btn) {
      btn.setAttribute("aria-expanded", collapsed ? "false" : "true");
      btn.title = collapsed ? "展开侧边栏" : "收起侧边栏";
    }
  }

  document.querySelectorAll("#themeSeg .theme-opt").forEach((btn) => {
    btn.addEventListener("click", () => applyThemePref(btn.dataset.themePref));
  });

  if ($("btnThemeCycle")) {
    $("btnThemeCycle").addEventListener("click", () => {
      const order = ["auto", "light", "dark"];
      const next = order[(order.indexOf(themePref) + 1) % order.length];
      applyThemePref(next);
    });
  }

  if ($("btnSidebarToggle")) {
    $("btnSidebarToggle").addEventListener("click", () => {
      const cur = document.documentElement.getAttribute("data-sidebar") === "collapsed";
      applySidebarState(!cur);
    });
  }

  if (themeMQ && themeMQ.addEventListener) {
    themeMQ.addEventListener("change", () => {
      if (themePref === "auto") applyThemePref("auto");
    });
  }

  function showToast(msg) {
    const el = $("toast");
    el.textContent = msg;
    el.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { el.hidden = true; }, 3000);
  }

  function showAuthModal(msg) {
    authLocked = true;
    const logoutBtn = $("btnLogout");
    if (logoutBtn) logoutBtn.hidden = true;
    const modal = $("authModal");
    if (modal) modal.hidden = false;
    const errEl = $("authError");
    if (errEl) {
      errEl.textContent = msg || "";
      errEl.hidden = !msg;
    }
    const inp = $("authPassword");
    if (inp) setTimeout(() => inp.focus(), 50);
  }

  function hideAuthModal(showLogout = false) {
    authLocked = false;
    const logoutBtn = $("btnLogout");
    if (logoutBtn) logoutBtn.hidden = !showLogout;
    const modal = $("authModal");
    if (modal) modal.hidden = true;
    const errEl = $("authError");
    if (errEl) errEl.hidden = true;
  }

  function updateEmptyPasswordUI(empty) {
    isEmptyPassword = !!empty;
    const badge = $("emptyPwdBadge");
    if (badge) badge.hidden = !isEmptyPassword;
    const pill = $("pwdStatusPill");
    if (pill) {
      pill.textContent = isEmptyPassword ? "未设密码" : "已设密码";
      pill.className = isEmptyPassword ? "pill warn" : "pill ok";
    }
    const secPill = $("secPwdPill");
    if (secPill) {
      secPill.textContent = isEmptyPassword ? "待设置" : "已保护";
      secPill.className = isEmptyPassword ? "pill warn" : "pill ok";
    }
    const secTitle = $("secPwdTitle");
    if (secTitle) {
      secTitle.textContent = isEmptyPassword ? "未设密码" : "已设密码";
    }
    const note = $("pwdCardNote");
    if (note) {
      note.textContent = isEmptyPassword
        ? "当前未设密码，建议立即设置"
        : "同步更新 Web 与 SSH 密码";
    }
    const cur = $("pwdCurrent");
    const curDesc = $("pwdCurrentDesc");
    if (cur) {
      cur.placeholder = isEmptyPassword ? "空密码可直接设新密" : "输入当前密码";
    }
    if (curDesc) {
      curDesc.textContent = isEmptyPassword ? "空密码可直接设新密" : "验证当前密码";
    }
    const authPwd = $("authPassword");
    if (authPwd) {
      authPwd.placeholder = isEmptyPassword ? "当前密码为空，可直接点击登录" : "输入 root 密码";
    }
  }

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      headers: { "Content-Type": "application/json" },
      ...opts,
    });
    const data = await res.json().catch(() => ({}));
    if (res.status === 401 && !path.startsWith("/api/v1/auth/")) {
      showAuthModal(data.error || "请先登录");
    }
    if (!res.ok) throw new Error(data.error || `请求失败 (${res.status})`);
    return data;
  }

  function fmtUptime(sec) {
    if (!sec) return "--";
    const d = Math.floor(sec / 86400);
    const h = Math.floor((sec % 86400) / 3600);
    const m = Math.floor((sec % 3600) / 60);
    return d > 0 ? `${d}天 ${h}小时 ${m}分` : `${h}小时 ${m}分`;
  }

  function fmtSpeed(mbps) {
    if (!mbps) return "未协商";
    return mbps >= 1000 ? `${(mbps / 1000).toFixed(mbps % 1000 === 0 ? 0 : 1)}G` : `${mbps}M`;
  }

  function esc(s) {
    return String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }

  // Sidebar Navigation with URL hash persistence (refresh stays on current tab)
  function switchTab(target, updateHash = true) {
    if (!pageTitles[target]) target = "overview";
    document.documentElement.setAttribute("data-tab", target);
    document.querySelectorAll(".nav-item").forEach((b) => {
      const active = b.dataset.tab === target;
      b.classList.toggle("is-active", active);
      b.setAttribute("aria-selected", active ? "true" : "false");
    });
    document.querySelectorAll(".panel").forEach((p) => {
      p.classList.toggle("is-active", p.id === `tab-${target}`);
    });
    $("pageTitle").textContent = pageTitles[target] || "Modemlab";
    if (updateHash && location.hash !== `#${target}`) {
      history.replaceState(null, "", `#${target}`);
    }
    if (target === "pon") loadPON();
    if (target === "bridge") loadBridge();
    if (target === "security") loadSSH();
    if (target === "diag") loadDiag(false);
    if (target === "system") loadNTP();
  }

  document.querySelectorAll(".nav-item").forEach((btn) => {
    btn.addEventListener("click", () => switchTab(btn.dataset.tab));
  });
  window.addEventListener("hashchange", () => {
    switchTab(location.hash.replace(/^#/, ""), false);
  });

  // Live SVG Traffic Chart (smooth cubic curves, seeded smoothly on first load)
  function updateChart(rx, tx, isMock) {
    if (!chartSeeded) {
      chartSeeded = true;
      rxHistory = [];
      txHistory = [];
      for (let i = 0; i < MAX_POINTS - 1; i++) {
        const t = i / (MAX_POINTS - 1);
        const taper = 1 - t;
        const waveRx = isMock ? (1 + taper * (0.22 * Math.sin(i * 0.35) + 0.08 * Math.cos(i * 0.7))) : 1;
        const waveTx = isMock ? (1 + taper * (0.18 * Math.cos(i * 0.38))) : 1;
        rxHistory.push(Math.max(0.2, rx * waveRx));
        txHistory.push(Math.max(0.1, tx * waveTx));
      }
    }
    rxHistory.push(rx);
    txHistory.push(tx);
    if (rxHistory.length > MAX_POINTS) rxHistory.shift();
    if (txHistory.length > MAX_POINTS) txHistory.shift();

    const peak = Math.max(10, ...rxHistory, ...txHistory);
    const maxY = Math.ceil((peak * 1.15) / 10) * 10;
    $("chartMax").textContent = `${maxY} Mbps`;
    $("chartMid").textContent = `${Math.round(maxY / 2)} Mbps`;
    $("legRx").textContent = rx.toFixed(1);
    $("legTx").textContent = tx.toFixed(1);

    const W = 600, H = 180, padTop = 16, padBot = 16;
    const plotH = H - padTop - padBot;

    const toPoints = (arr) => arr.map((v, i) => {
      const x = (i / (MAX_POINTS - 1)) * W;
      const y = padTop + plotH * (1 - Math.min(v, maxY) / maxY);
      return [x, y];
    });

    const buildSmoothLine = (pts) => {
      if (pts.length < 2) return "";
      let d = `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)}`;
      for (let i = 0; i < pts.length - 1; i++) {
        const p0 = pts[i === 0 ? 0 : i - 1];
        const p1 = pts[i];
        const p2 = pts[i + 1];
        const p3 = pts[i + 2 < pts.length ? i + 2 : pts.length - 1];
        const cp1x = p1[0] + (p2[0] - p0[0]) / 6;
        const cp1y = Math.max(padTop, Math.min(H - padBot, p1[1] + (p2[1] - p0[1]) / 6));
        const cp2x = p2[0] - (p3[0] - p1[0]) / 6;
        const cp2y = Math.max(padTop, Math.min(H - padBot, p2[1] - (p3[1] - p1[1]) / 6));
        d += ` C${cp1x.toFixed(1)},${cp1y.toFixed(1)} ${cp2x.toFixed(1)},${cp2y.toFixed(1)} ${p2[0].toFixed(1)},${p2[1].toFixed(1)}`;
      }
      return d;
    };
    const buildArea = (pts) => `${buildSmoothLine(pts)} L${W},${H - padBot} L0,${H - padBot} Z`;

    const rxPts = toPoints(rxHistory);
    const txPts = toPoints(txHistory);
    $("chartLineRx").setAttribute("d", buildSmoothLine(rxPts));
    $("chartAreaRx").setAttribute("d", buildArea(rxPts));
    $("chartLineTx").setAttribute("d", buildSmoothLine(txPts));
    $("chartAreaTx").setAttribute("d", buildArea(txPts));
  }

  // Overview polling
  async function refreshOverview() {
    if (overviewInFlight || authLocked) return;
    overviewInFlight = true;
    try {
      const d = await api("/api/v1/overview");
      renderOverview(d);
    } catch (_) {
      $("ponDot").className = "dot loss";
      $("sbPonText").textContent = "连接断开";
      $("headerRx").textContent = "离线";
      $("sbPonMode").textContent = "--";
    } finally {
      overviewInFlight = false;
    }
  }

  function renderOverview(d) {
    isMockMode = Boolean(d.mock_mode);
    const badge = $("envBadge");
    const sysPill = $("sysModePill");
    if (d.mock_mode) {
      badge.textContent = "演示模式";
      badge.hidden = false;
      if (sysPill) { sysPill.textContent = "演示模式"; sysPill.className = "pill warn"; }
    } else if (d.readonly) {
      badge.textContent = "只读旁路";
      badge.hidden = false;
      if (sysPill) { sysPill.textContent = "只读旁路"; sysPill.className = "pill warn"; }
    } else {
      badge.hidden = true;
      if (sysPill) { sysPill.textContent = "完整控制"; sysPill.className = "pill ok"; }
    }

    const rbBar = $("rollbackBar");
    const rbProgWrap = $("rollbackProgWrap");
    if (d.rollback && d.rollback.pending) {
      currentRollbackToken = d.rollback.token;
      const sec = Math.max(0, Number(d.rollback.remaining_sec) || 0);
      const phase = d.rollback.phase || "ready";
      const label = { applying: "正在生效", restoring: "正在回滚", failed: "回滚失败，请重试", ready: "待确认" };
      $("btnConfirmApply").disabled = phase !== "ready";
      $("btnManualRollback").disabled = phase !== "ready" && phase !== "failed";
      $("rollbackSec").textContent = phase === "ready" ? `${sec}s` : "";
      $("rollbackScope").textContent = d.rollback.scope + (label[phase] || "");
      $("rollbackProg").style.width = `${Math.min(100, (sec / 60) * 100)}%`;
      $("headerMeta").hidden = true;
      rbBar.hidden = false;
      rbProgWrap.hidden = phase !== "ready";
    } else {
      currentRollbackToken = "";
      $("headerMeta").hidden = false;
      rbBar.hidden = true;
      rbProgWrap.hidden = true;
    }

    const pon = d.pon;
    const ppu = d.ppu;
    const sys = d.system;
    const ports = d.ports || [];

    const hasRx = typeof pon.rx_power_dbm === "number" && !Number.isNaN(pon.rx_power_dbm);
    const hasTx = typeof pon.tx_power_dbm === "number" && !Number.isNaN(pon.tx_power_dbm);

    // Sidebar status & header meta
    $("ponDot").className = `dot ${pon.optical_grade || "loss"}`;
    $("sbPonText").textContent = pon.online ? "光口在线" : "光口未上线";
    $("headerRx").textContent = hasRx ? `${pon.rx_power_dbm.toFixed(2)} dBm` : "-- dBm";
    $("sbPonMode").textContent = `${pon.mode || "PON"} · ${pon.operator || "CTC"}`;
    const statusCard = document.querySelector(".sb-status-card");
    if (statusCard) {
      statusCard.title = `${pon.online ? "光口在线" : "光口未上线"} · ${hasRx ? `${pon.rx_power_dbm.toFixed(2)} dBm` : "--"}`;
    }
    $("headerMeta").textContent = `${sys.firmware} · 运行 ${fmtUptime(sys.uptime_sec)}`;

    // KPI 1: RX Power
    const gradeEl = $("kpiOptGrade");
    if (pon.optical_grade === "ok") { gradeEl.textContent = "信号健康"; gradeEl.className = "pill ok"; }
    else if (pon.optical_grade === "warn") { gradeEl.textContent = "信号偏弱/过强"; gradeEl.className = "pill warn"; }
    else { gradeEl.textContent = "无光"; gradeEl.className = "pill"; }
    $("rxPowerVal").innerHTML = hasRx
      ? `${pon.rx_power_dbm.toFixed(2)}<span class="kpi-unit">dBm</span>`
      : `--`;
    const clamped = Math.max(-30, Math.min(0, hasRx ? pon.rx_power_dbm : -30));
    $("rxNeedle").style.left = `${((clamped + 30) / 30) * 100}%`;

    // KPI 2: TX & Temp
    $("kpiLlid").textContent = pon.llid ? `LLID ${pon.llid}` : (pon.operator || "--");
    $("txPowerVal").innerHTML = hasTx
      ? `${pon.tx_power_dbm > 0 ? "+" : ""}${pon.tx_power_dbm.toFixed(2)}<span class="kpi-unit">dBm</span>`
      : `--`;
    $("optSubVal").textContent = `温度 ${typeof pon.temp_c === "number" && pon.temp_c !== 0 ? pon.temp_c.toFixed(1) : "--"} °C · CRC ${pon.crc32_err}`;

    // KPI 3: PPU Offload
    const pill = $("ppuPill");
    if (ppu.ppu_armed && ppu.ovf === 0) { pill.textContent = "全硬件转发"; pill.className = "pill ok"; }
    else if (ppu.available) { pill.textContent = ppu.ovf > 0 ? `溢出 ${ppu.ovf}` : "部分卸载"; pill.className = "pill warn"; }
    else { pill.textContent = "未激活"; pill.className = "pill"; }
    $("ppuVal").innerHTML = `${ppu.active_count} / ${ppu.pon_active_count}<span class="kpi-unit">槽位</span>`;
    $("ppuSubVal").textContent = `FDB 硬件 ${ppu.fdb_hw}/${ppu.fdb_cache} · 溢出 ${ppu.ovf}`;

    // KPI 4: Live Throughput (sum physical lan* hardware MAC counters to capture PPU/D13U offloaded traffic)
    const LAN_PORT_OPTIONS = [
      { id: "lan1", label: "LAN1", speed: "2.5G" },
      { id: "lan2", label: "LAN2", speed: "1G" },
      { id: "lan3", label: "LAN3", speed: "1G" },
      { id: "lan4", label: "LAN4", speed: "1G" },
    ];
    const lanPorts = ports.filter((p) => p.role === "lan");
    const lanByName = new Map(lanPorts.map((p) => [p.name, p]));
    const displayLans = LAN_PORT_OPTIONS.map((opt) => lanByName.get(opt.id) || {
      name: opt.id,
      role: "lan",
      up: false,
      speed_mbps: 0,
      duplex: "",
      rx_mbps: 0,
      tx_mbps: 0,
    });
    const upLans = displayLans.filter((p) => p.up);
    const downMbps = lanPorts.reduce((sum, p) => sum + (Number(p.tx_mbps) || 0), 0);
    const upMbps = lanPorts.reduce((sum, p) => sum + (Number(p.rx_mbps) || 0), 0);
    const totalMbps = downMbps + upMbps;
    if (upLans.length === 1) {
      $("lanSpeedTag").textContent = `${upLans[0].name.toUpperCase()} ${fmtSpeed(upLans[0].speed_mbps)}`;
    } else if (upLans.length > 1) {
      $("lanSpeedTag").textContent = `已连 ${upLans.length} 口`;
    } else {
      $("lanSpeedTag").textContent = "网口未连";
    }
    $("rateVal").innerHTML = `${totalMbps.toFixed(1)}<span class="kpi-unit">Mbps</span>`;
    $("rateSubVal").textContent = `下行 ${downMbps.toFixed(1)} / 上行 ${upMbps.toFixed(1)} Mbps`;

    updateChart(downMbps, upMbps, d.mock_mode);

    // Bridge Offload Slots
    $("errSummary").textContent = `CRC ${pon.crc32_err} / EOP ${pon.eop_err}`;
    $("ppuSlots").innerHTML = (ppu.slots || []).length
      ? ppu.slots.map((s) => `
          <div class="slot-row">
            <div><strong class="mono">${esc(s.bridge || `slot[${s.index}]`)}</strong> <span class="pill ok" style="margin-left:6px;">${esc(s.mode)}</span></div>
            <div class="mono muted">${esc(s.pon_dev)}${s.mcast_dev ? ` + ${esc(s.mcast_dev)}` : ""}  →  ${esc(s.lan_dev)}</div>
          </div>
        `).join("")
      : `<div class="muted">当前无活跃硬件卸载槽位</div>`;

    // UniFi Physical Port Bay (PON + LAN1~LAN4)
    const ponMode = pon.mode || "10G-EPON";
    const ponTitle = `PON 光口 · ${pon.online ? `${ponMode} · 在线` : "未注册"}`;
    $("portBay").innerHTML = `
      <div class="phy-port is-pon ${pon.online ? "is-up" : ""}" title="${esc(ponTitle)}">
        <div class="phy-jack">
          <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.8">
            <rect x="4" y="6" width="16" height="12" rx="2"/>
            <circle cx="12" cy="12" r="2.5"/>
          </svg>
        </div>
        <div class="phy-info">
          <div class="phy-name">PON</div>
          <div class="phy-meta mono">${pon.online ? esc(ponMode) : "未注册"}</div>
        </div>
      </div>
      ${displayLans.map((p, idx) => {
        const opt = LAN_PORT_OPTIONS[idx];
        const cap = opt.speed;
        const speedTxt = fmtSpeed(p.speed_mbps);
        const lanTitle = `${opt.label} · ${p.up ? `${speedTxt} ${p.duplex || "full"}` : `${cap} / 未连`}`;
        return `
        <div class="phy-port ${p.up ? "is-up" : ""}" title="${esc(lanTitle)}">
          <div class="phy-jack">
            <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.8">
              <rect x="3" y="5" width="18" height="14" rx="2"/>
              <path d="M7 15v-3m3.3 3v-3m3.4 3v-3m3.3 3v-3"/>
            </svg>
          </div>
          <div class="phy-info">
            <div class="phy-name">${esc(opt.label)}</div>
            <div class="phy-meta mono">${p.up ? esc(speedTxt) : `${esc(cap)} 未连`}</div>
          </div>
        </div>`;
      }).join("")}
    `;

    // Logical bridges list below port bay
    const bridges = ports.filter((p) => p.role === "bridge");
    const isPonSlot = (s) => s && (s.mode || "").toLowerCase() !== "local" && s.pon_dev && s.pon_dev !== "-";
    const ppuSlotByBridge = new Map((ppu.slots || []).filter(isPonSlot).map((s) => [s.bridge, s]));
    $("portList").innerHTML = bridges.map((p) => {
      const slot = ppuSlotByBridge.get(p.name);
      const rateHtml = slot
        ? `<div class="port-rates mono">PPU 直通 · FDB 硬件 ${slot.fdb_hw}/${slot.fdb_sw}</div>`
        : `<div class="port-rates mono">↓ ${p.rx_mbps.toFixed(1)} · ↑ ${p.tx_mbps.toFixed(1)} Mbps</div>`;
      return `
      <div class="port-row">
        <div class="port-name mono"><span class="dot ${p.up ? "ok" : "loss"}"></span>${esc(p.name)}</div>
        <div class="muted">${slot ? "二层硬件桥" : "二层软件桥"}</div>
        ${rateHtml}
      </div>
    `;
    }).join("");

    // System brief with memory bar
    const memUsedMB = sys.mem_total_kb > 0 ? Math.round((sys.mem_total_kb - sys.mem_avail_kb) / 1024) : 0;
    const memTotalMB = Math.max(1, Math.round(sys.mem_total_kb / 1024));
    const memPct = Math.min(100, Math.round((memUsedMB / memTotalMB) * 100));
    $("appVer").textContent = `Modemlab v${sys.app_version}`;
    const clockText = sys.local_time ? `${sys.local_time}${sys.timezone ? ` · ${sys.timezone}` : ""}` : "--";
    if ($("sysClockHint")) {
      $("sysClockHint").textContent = `设备时间：${clockText}`;
    }
    if ($("sysClockPill")) {
      let shortTz = sys.timezone || "";
      const tzMatch = shortTz.match(/\(([^)]+)\)/);
      if (tzMatch) shortTz = tzMatch[1];
      $("sysClockPill").textContent = sys.local_time
        ? `${sys.local_time}${shortTz ? ` · ${shortTz}` : ""}`
        : "--";
      $("sysClockPill").title = clockText;
    }
    $("sysBrief").innerHTML = `
      <div class="sys-row"><span class="k">硬件型号</span><span class="v mono">${esc(sys.model)}</span></div>
      <div class="sys-row"><span class="k">系统内核</span><span class="v mono">Linux ${esc(sys.kernel)}</span></div>
      <div class="sys-row"><span class="k">设备时间</span><span class="v mono">${esc(clockText)}</span></div>
      <div class="sys-row"><span class="k">CPU 负载</span><span class="v mono">${sys.load_1.toFixed(2)} / ${sys.load_5.toFixed(2)} / ${sys.load_15.toFixed(2)}</span></div>
      <div>
        <div class="sys-row"><span class="k">内存使用</span><span class="v mono">${memUsedMB} / ${memTotalMB} MB (${memPct}%)</span></div>
        <div class="mem-bar"><div class="mem-fill" style="width:${memPct}%"></div></div>
      </div>
    `;

    // Tab 2: Unique BOSA Metrics & Actionable OLT Registration Troubleshooting
    if ($("ddmVolt")) {
      $("ddmVolt").textContent = typeof pon.voltage_v === "number" && pon.voltage_v > 0 ? `${pon.voltage_v.toFixed(2)} V` : "--";
      $("ddmBias").textContent = typeof pon.bias_ma === "number" && pon.bias_ma > 0 ? `${pon.bias_ma.toFixed(1)} mA` : "--";

      const hasLight = hasRx && pon.rx_power_dbm > -35 && pon.rx_power_dbm !== 0;
      const lightWarn = hasLight && pon.optical_grade === "warn";
      const linkUp = pon.online || Boolean(pon.link_state && pon.link_state.includes("UP"));
      const authed = pon.online || pon.auth_state === "authenticated";
      const hasLlid = Boolean(pon.llid);

      $("regStep1").classList.toggle("is-done", hasLight && !lightWarn);
      $("regStep2").classList.toggle("is-done", linkUp);
      $("regStep3").classList.toggle("is-done", authed);
      $("regStep4").classList.toggle("is-done", hasLlid);

      $("regSub1").textContent = !hasLight
        ? "无光 · 检查光纤接头"
        : (lightWarn ? "光衰异常 · 检查弯折" : "光功率正常");
      $("regSub2").textContent = linkUp
        ? (pon.link_state || "链路已建立")
        : "未协商 · 核对 PON 制式";
      $("regSub3").textContent = authed
        ? "认证通过"
        : "未通过 · 核对 LOID / SN";
      $("regSub4").textContent = hasLlid
        ? `已分配 · LLID ${pon.llid}`
        : "等待 OLT 下发通道";

      const rb = $("regBadge");
      if (pon.online) { rb.textContent = "已注册在线"; rb.className = "pill ok"; }
      else if (hasLight) { rb.textContent = "注册中"; rb.className = "pill warn"; }
      else { rb.textContent = "无光信号"; rb.className = "pill"; }
    }

    // Tab 3: Live PPU Engine status (non-duplicate hardware flags)
    if ($("brPpuTitle")) {
      const armed = Boolean(ppu.ppu_armed);
      $("brPpuPill").textContent = armed ? "引擎就绪" : "未武装";
      $("brPpuPill").className = armed ? "pill ok" : "pill warn";
      $("brPpuTitle").textContent = ppu.d13u_armed ? "D13U 硬件直通" : (armed ? "PPU 加速" : "软件桥接");
      $("brPpuSub").textContent = `${ppu.vid_key_active ? "VID 键激活" : "VID 未激活"} · 溢出 ${ppu.ovf || 0}`;
    }
  }

  // Tab 2: PON Config
  function setPonMode(mode) {
    $("ponMode").value = mode;
    document.querySelectorAll("#ponModeCards .mode-card").forEach((c) => {
      c.classList.toggle("is-on", c.dataset.mode === mode);
    });
    const isGpon = mode.includes("gpon");
    const inp = $("ponPloam");
    inp.disabled = !isGpon;
    inp.placeholder = isGpon ? "输入 10 位或 20 位十六进制密码（留空不改）" : "当前 EPON 制式无需填写";
  }

  function setPonOp(op) {
    $("ponOperator").value = op;
    document.querySelectorAll("#ponOpSeg .seg-btn").forEach((b) => {
      b.classList.toggle("is-on", b.dataset.op === op);
    });
  }

  function setPonOam(oam) {
    $("ponOam").value = oam;
    document.querySelectorAll("#ponOamSeg .seg-btn").forEach((b) => {
      b.classList.toggle("is-on", b.dataset.oam === oam);
    });
  }

  document.querySelectorAll("#ponModeCards .mode-card").forEach((c) => {
    c.addEventListener("click", () => setPonMode(c.dataset.mode));
  });
  document.querySelectorAll("#ponOpSeg .seg-btn").forEach((b) => {
    b.addEventListener("click", () => setPonOp(b.dataset.op));
  });
  document.querySelectorAll("#ponOamSeg .seg-btn").forEach((b) => {
    b.addEventListener("click", () => setPonOam(b.dataset.oam));
  });

  $("btnToggleLoidPass").addEventListener("click", () => {
    const inp = $("ponLoidPass");
    const show = inp.type === "password";
    inp.type = show ? "text" : "password";
    $("btnToggleLoidPass").textContent = show ? "隐藏" : "显示";
  });

  async function loadPON() {
    try {
      const cfg = await api("/api/v1/pon");
      setPonMode(cfg.mode || "10gepon_asym");
      setPonOp(cfg.operator_id || "CTC");
      setPonOam(cfg.oam_operator || "ctc");
      $("ponLoid").value = cfg.loid || "";
      $("ponLoidPass").value = cfg.loid_password || "";
      $("ponSn").value = cfg.serial_number || "";
      $("ponPloam").value = cfg.ploam_password || "";
      $("ponMac").value = cfg.pon_mac || "";
    } catch (e) {
      showToast(e.message);
    }
  }

  function readPONForm() {
    return {
      mode: $("ponMode").value,
      operator_id: $("ponOperator").value,
      oam_operator: $("ponOam").value,
      loid: $("ponLoid").value.trim(),
      loid_password: $("ponLoidPass").value.trim(),
      serial_number: $("ponSn").value.trim(),
      ploam_password: $("ponPloam").value.trim(),
      pon_mac: $("ponMac").value.trim(),
    };
  }

  let pendingModalApply = null;

  function openPlanModal({ title, summary, steps, applyFn, applyLabel }) {
    $("planModalTitle").textContent = title || "变更预览";
    $("planModalSummary").textContent = summary || "";
    $("planModalCode").textContent = (steps && steps.length) ? steps.join("\n") : "（无底层命令变更）";
    pendingModalApply = applyFn || null;
    const applyBtn = $("btnApplyFromPlan");
    applyBtn.textContent = applyLabel || "确认并应用";
    applyBtn.hidden = !pendingModalApply;
    $("planModal").hidden = false;
  }

  function closePlanModal() {
    $("planModal").hidden = true;
    pendingModalApply = null;
  }

  $("btnClosePlanModal").addEventListener("click", closePlanModal);
  $("btnCancelPlan").addEventListener("click", closePlanModal);
  $("planModal").addEventListener("click", (e) => {
    if (e.target === $("planModal")) closePlanModal();
  });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    if (!$("planModal").hidden) closePlanModal();
    if (!$("bridgeEditModal").hidden) closeBridgeModal();
  });
  $("btnCopyPlan").addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText($("planModalCode").textContent);
      showToast("已复制底层命令");
    } catch {
      showToast("复制失败，请手动选中复制");
    }
  });
  $("btnApplyFromPlan").addEventListener("click", () => {
    const fn = pendingModalApply;
    closePlanModal();
    if (fn) fn();
  });

  async function submitPON(dryRun) {
    try {
      const res = await api("/api/v1/pon", {
        method: "POST",
        body: JSON.stringify({ dry_run: dryRun, config: readPONForm() }),
      });
      if (dryRun) {
        openPlanModal({
          title: "光口认证变更预览",
          summary: res.summary,
          steps: res.planned_steps,
          applyFn: () => submitPON(false),
        });
      } else {
        showToast(res.summary);
        if (res.applied) refreshOverview();
      }
    } catch (e) {
      showToast(e.message);
    }
  }

  $("btnPonPreview").addEventListener("click", () => submitPON(true));
  $("ponForm").addEventListener("submit", (e) => {
    e.preventDefault();
    submitPON(false);
  });

  // Tab 3: Channel Forwarding (通道转发)
  let editingBridgeIdx = -1;
  let editingDraft = null;

  function inferKind(b) {
    if (b.kind) return b.kind;
    if ((b.name || "").includes("iptv") || b.mcast_vlan > 0) return "iptv";
    if (b.name === "br-lan") return "broadband";
    return "custom";
  }

  function kindLabel(kind) {
    if (kind === "broadband") return "宽带";
    if (kind === "iptv") return "IPTV";
    return "自定义";
  }

  function fmtInboundShort(b) {
    if (b.pon_mode === "untagged") return "PON 透传";
    const vid = b.pon_vlan ? `PON VLAN ${b.pon_vlan}` : "PON 未填 VLAN";
    return b.mcast_vlan > 0 ? `${vid} + 组播 ${b.mcast_vlan}` : vid;
  }

  function fmtOutboundShort(b) {
    const port = (b.lan_ports || ["lan1"]).map((p) => p.toUpperCase()).join("+");
    if (b.lan_mode === "untagged") return `${port} 透传`;
    return `${port} VLAN ${b.lan_vlan || "?"}`;
  }

  async function loadBridge() {
    try {
      currentBridgeCfg = await api("/api/v1/bridge");
      currentBridgeCfg.bridges.forEach((b) => { b.kind = inferKind(b); });
      renderBridgeForm();
    } catch (e) {
      showToast(e.message);
    }
  }

  const MGMT_BRIDGE = "br-lan";

  function updateBridgeCardsAndTopo() {
    if (!currentBridgeCfg) return;
    const bridges = currentBridgeCfg.bridges || [];
    const mgmtBr = MGMT_BRIDGE;
    const mgmtIp = $("mgmtIp").value.trim() || "192.168.1.1";
    const mgmtMask = $("mgmtMask").value.trim() || "255.255.255.0";

    const fmtVidList = (arr) => {
      const uniq = Array.from(new Set(arr)).sort((a, b) => a - b);
      if (uniq.length <= 3) return uniq.join("/");
      return `${uniq.slice(0, 3).join("/")} 等 ${uniq.length} 个`;
    };

    const mcastVids = Array.from(new Set(bridges.filter((b) => b.mcast_vlan > 0).map((b) => b.mcast_vlan))).sort((a, b) => a - b);
    if (mcastVids.length) {
      $("brMcastPill").textContent = "已配置";
      $("brMcastPill").className = "pill";
      $("brMcastTitle").textContent = `VLAN ${fmtVidList(mcastVids)}`;
      $("brMcastSub").textContent = "在诊断与日志中核对防回流状态";
    } else {
      $("brMcastPill").textContent = "未配置";
      $("brMcastPill").className = "pill";
      $("brMcastTitle").textContent = "按需启用";
      $("brMcastSub").textContent = "在 IPTV 通道设置独立组播 VLAN 生效";
    }

    // Row 1 Card 4: LAN1 Downlink VLAN Plan & Hardware Offload Hit Summary
    const taggedOut = Array.from(new Set(bridges.filter((b) => b.lan_mode === "vlan" && b.lan_vlan > 0).map((b) => b.lan_vlan))).sort((a, b) => a - b);
    const hasUntaggedOut = bridges.some((b) => b.lan_mode === "untagged");
    const hwHitCount = bridges.filter((b) => b.ppu_hit).length;
    const lanOutText = [
      hasUntaggedOut ? "无标签" : "",
      taggedOut.length ? `VLAN ${fmtVidList(taggedOut)}` : "",
    ].filter(Boolean).join(" + ") || "暂无输出";

    const usedPorts = Array.from(new Set(bridges.flatMap((b) => (b.lan_ports || ["lan1"]).map((p) => p.toLowerCase())))).sort();
    const usedPortsText = usedPorts.length ? usedPorts.map((p) => p.toUpperCase()).join("+") : "LAN1";
    const fmtPortBadge = (p) => (p === "lan1" ? "LAN1 2.5G" : `${p.toUpperCase()} 1G`);

    let topoOutLabel;
    let topoOutName;
    let topoOutSub;
    if (usedPorts.length === 1) {
      topoOutLabel = bridges.length > 1 ? "下联单口复用" : "下联出站网口";
      topoOutName = fmtPortBadge(usedPorts[0]);
      topoOutSub = bridges.length > 1 ? `${bridges.length} 条通道复用` : usedPorts[0].toUpperCase();
    } else if (usedPorts.length > 1) {
      topoOutLabel = "下联出站网口";
      topoOutName = `${usedPorts.length} 口分流`;
      topoOutSub = usedPorts.map(fmtPortBadge).join(" · ");
    } else {
      topoOutLabel = "下联出站网口";
      topoOutName = "LAN1~LAN4";
      topoOutSub = "待配置";
    }

    $("brLanPill").textContent = bridges.length && hwHitCount === bridges.length
      ? "全硬件直通"
      : (usedPorts.length === 1 ? fmtPortBadge(usedPorts[0]) : `已分配 ${usedPorts.length} 口`);
    $("brLanPill").className = bridges.length && hwHitCount === bridges.length ? "pill ok" : "pill";
    $("brLanTitle").textContent = lanOutText;
    $("brLanSub").textContent = bridges.length
      ? `共 ${bridges.length} 条通道 · ${hwHitCount} 条命中 PPU 直通`
      : "请在下方添加宽带或 IPTV 通道";

    $("topoSummaryChips").innerHTML = `
      <span class="ddm-chip">活跃通道 <b>${bridges.length} 条</b></span>
      <span class="ddm-chip">出站网口 <b>${esc(usedPortsText)}</b></span>
      <span class="ddm-chip">VLAN 规划 <b>${esc(lanOutText)}</b></span>
    `;

    const lanesHtml = bridges.length ? bridges.map((b) => {
      const kind = inferKind(b);
      const isMgmt = b.name === mgmtBr;
      const hwTag = b.ppu_hit ? "PPU 硬件直通" : "二层桥接";
      const wireLabel = b.mcast_vlan > 0
        ? `${hwTag} · 组播防回流`
        : (isMgmt ? `${hwTag} · 含管理口 ${mgmtIp}` : hwTag);
      return `
        <div class="topo-lane">
          <div class="ch-head">
            <span class="kind-tag ${kind}">${kindLabel(kind)}</span>
            <span class="mono">${esc(b.name)}</span>
          </div>
          <div class="topo-lane-wire ${b.ppu_hit ? "is-hw" : ""}">
            <span class="mono">${esc(fmtInboundShort(b))} · ${esc(wireLabel)}</span>
          </div>
          <div class="mono">${esc(fmtOutboundShort(b))}</div>
        </div>
      `;
    }).join("") : `<div class="muted">暂无转发通道，请在上方添加宽带或 IPTV 通道</div>`;

    $("bridgeTopology").innerHTML = `
      <div class="topo-node">
        <span class="topo-node-label">上联入站</span>
        <span class="topo-node-name">PON 光口</span>
        <span class="topo-node-sub mono">BOSA 双模</span>
      </div>
      <div class="topo-lanes">${lanesHtml}</div>
      <div class="topo-node">
        <span class="topo-node-label">${topoOutLabel}</span>
        <span class="topo-node-name">${esc(topoOutName)}</span>
        <span class="topo-node-sub mono">${esc(topoOutSub)}</span>
      </div>
    `;
  }

  function renderBridgeForm() {
    const cfg = currentBridgeCfg;
    const list = $("bridgeList");
    if (!cfg.bridges.length) {
      list.innerHTML = `<div class="muted">暂无业务通道，点击右上角「+ 宽带」或「+ IPTV」创建。</div>`;
    } else {
      list.innerHTML = cfg.bridges.map((b, idx) => {
        const kind = inferKind(b);
        return `
          <div class="ch-row" data-idx="${idx}">
            <div class="ch-main">
              <div class="ch-head">
                <span class="kind-tag ${kind}">${kindLabel(kind)}</span>
                <strong class="mono">${esc(b.name)}</strong>
                <span class="ch-path-tag ${b.ppu_hit ? "is-hw" : ""}">${b.ppu_hit ? "PPU 直通" : "软件桥接"}</span>
                ${b.mcast_vlan > 0 ? `<span class="ch-path-tag">组播防回流</span>` : ""}
              </div>
              <div class="ch-path mono">
                <span>${esc(fmtInboundShort(b))}</span>
                <span class="ch-path-arrow">→</span>
                <span>${esc(fmtOutboundShort(b))}</span>
              </div>
            </div>
            <div class="ch-actions">
              <button type="button" class="btn btn-ghost btn-sm btn-edit-br" data-idx="${idx}">编辑</button>
              <button type="button" class="btn btn-ghost btn-sm btn-del-br" data-idx="${idx}"${b.name === MGMT_BRIDGE ? " disabled title=\"管理网桥不可删除\"" : ""}>删除</button>
            </div>
          </div>
        `;
      }).join("");
    }

    list.querySelectorAll(".btn-edit-br").forEach((btn) => {
      btn.addEventListener("click", () => openBridgeModal(Number(btn.dataset.idx)));
    });
    list.querySelectorAll(".btn-del-br").forEach((btn) => {
      btn.addEventListener("click", () => {
        const idx = Number(btn.dataset.idx);
        const target = currentBridgeCfg && currentBridgeCfg.bridges[idx];
        if (target && target.name === MGMT_BRIDGE) {
          showToast(`管理网桥 ${MGMT_BRIDGE} 不可删除`);
          return;
        }
        currentBridgeCfg.bridges.splice(idx, 1);
        renderBridgeForm();
      });
    });

    $("optEponUntagged").checked = !!cfg.offload.epon_untagged;
    $("optGponUntagged").checked = !!cfg.offload.gpon_untagged;
    $("mgmtIp").value = cfg.management.ip_addr || "192.168.1.1";
    $("mgmtMask").value = cfg.management.netmask || "255.255.255.0";
    updateBridgeCardsAndTopo();
  }

  const MODAL_LAN_PORTS = [
    { id: "lan1", label: "LAN1", speed: "2.5G" },
    { id: "lan2", label: "LAN2", speed: "1G" },
    { id: "lan3", label: "LAN3", speed: "1G" },
    { id: "lan4", label: "LAN4", speed: "1G" },
  ];

  function bridgeLanEndpoints(br) {
    const ports = Array.isArray(br && br.lan_ports) && br.lan_ports.length ? br.lan_ports : ["lan1"];
    if (br && br.lan_mode === "vlan" && Number(br.lan_vlan) > 0) {
      return ports.map((p) => ({ port: p, ep: `${p}.${Number(br.lan_vlan)}`, desc: `${p.toUpperCase()} VLAN ${Number(br.lan_vlan)}` }));
    }
    return ports.map((p) => ({ port: p, ep: p, desc: `${p.toUpperCase()}（无标签）` }));
  }

  function findLanConflicts(draft, excludeIdx) {
    if (!currentBridgeCfg || !Array.isArray(currentBridgeCfg.bridges)) return [];
    const draftEps = bridgeLanEndpoints(draft);
    const ownerByEp = new Map();
    currentBridgeCfg.bridges.forEach((other, idx) => {
      if (idx === excludeIdx) return;
      bridgeLanEndpoints(other).forEach((item) => {
        if (!ownerByEp.has(item.ep)) ownerByEp.set(item.ep, other.name);
      });
    });
    const conflicts = [];
    draftEps.forEach((item) => {
      if (ownerByEp.has(item.ep)) {
        conflicts.push({ ...item, owner: ownerByEp.get(item.ep) });
      }
    });
    return conflicts;
  }

  function findPonConflict(draft, excludeIdx) {
    if (!currentBridgeCfg || !Array.isArray(currentBridgeCfg.bridges)) return null;
    const endpoints = (br) => {
      const primary = br.pon_mode === "vlan" && Number(br.pon_vlan) > 0 ? `pon.${Number(br.pon_vlan)}` : "pon";
      return br.mcast_vlan > 0 ? [primary, `pon.${Number(br.mcast_vlan)}`] : [primary];
    };
    const targets = endpoints(draft);
    if (targets[0] === targets[1]) return { ep: targets[0], owner: "本通道的单播业务" };
    for (let i = 0; i < currentBridgeCfg.bridges.length; i++) {
      if (i === excludeIdx) continue;
      const other = currentBridgeCfg.bridges[i];
      const clash = endpoints(other).find((ep) => targets.includes(ep));
      if (clash) return { ep: clash, owner: other.name };
    }
    return null;
  }

  function renderBridgeModalBody() {
    const b = editingDraft;
    if (!b) return;
    if (!Array.isArray(b.lan_ports) || !b.lan_ports.length) b.lan_ports = ["lan1"];
    const selectedPorts = new Set(b.lan_ports);
    const lanConflicts = findLanConflicts(b, editingBridgeIdx);
    const conflictPortSet = new Set(lanConflicts.map((c) => c.port));
    const kind = inferKind(b);
    const hasMcast = b.mcast_vlan > 0;
    const lockMgmtName = editingBridgeIdx >= 0 && currentBridgeCfg && currentBridgeCfg.bridges[editingBridgeIdx] && currentBridgeCfg.bridges[editingBridgeIdx].name === MGMT_BRIDGE;
    $("bridgeModalBody").innerHTML = `
      <div class="editor-step">
        <div class="step-title">通道用途与网桥名</div>
        <div class="step-row">
          <div class="seg-group">
            <button type="button" class="seg-btn ${kind === "broadband" ? "is-on" : ""}" data-act="kind" data-val="broadband">宽带</button>
            <button type="button" class="seg-btn ${kind === "iptv" ? "is-on" : ""}" data-act="kind" data-val="iptv">IPTV</button>
            <button type="button" class="seg-btn ${kind === "custom" ? "is-on" : ""}" data-act="kind" data-val="custom">自定义</button>
          </div>
          <label class="inline-input">
            <span>网桥名</span>
            <input type="text" class="mono ed-name" value="${esc(b.name)}" placeholder="br-lan"${lockMgmtName ? " disabled title=\"管理网桥不可改名\"" : ""}>
          </label>
        </div>
      </div>

      <div class="editor-step">
        <div class="step-title">1. 光纤入站（PON）</div>
        <div class="step-row">
          <div class="seg-group">
            <button type="button" class="seg-btn ${b.pon_mode === "untagged" ? "is-on" : ""}" data-act="pon-mode" data-val="untagged">无标签透传</button>
            <button type="button" class="seg-btn ${b.pon_mode === "vlan" ? "is-on" : ""}" data-act="pon-mode" data-val="vlan">指定 VLAN</button>
          </div>
          ${b.pon_mode === "vlan" ? `
            <label class="inline-input">
              <span>光纤 VLAN</span>
              <input type="number" class="mono ed-pon-vlan" value="${b.pon_vlan || ""}" placeholder="如 41 / 85">
            </label>
          ` : ""}
        </div>
        ${kind !== "broadband" ? `
          <div class="mcast-box">
            <label class="inline-switch-label">
              <span class="switch">
                <input type="checkbox" class="ed-has-mcast" ${hasMcast ? "checked" : ""}>
                <span class="switch-track"></span>
              </span>
              <span>独立组播 VLAN（自动开启防回流）</span>
            </label>
            ${hasMcast ? `
              <label class="inline-input">
                <span>组播 VLAN</span>
                <input type="number" class="mono ed-mcast-vlan" value="${b.mcast_vlan || ""}" placeholder="如 51">
              </label>
            ` : ""}
          </div>
        ` : ""}
      </div>

      <div class="editor-step">
        <div class="step-title">2. 网口出站（LAN1 2.5G + LAN2~LAN4 1G）</div>
        <div class="port-chips" style="margin-bottom:9px;">
          ${MODAL_LAN_PORTS.map((opt) => {
            const on = selectedPorts.has(opt.id);
            const bad = on && conflictPortSet.has(opt.id);
            return `<button type="button" class="port-chip ${on ? "is-on" : ""} ${bad ? "is-conflict" : ""}" data-act="lan-port" data-val="${opt.id}">${opt.label}<span class="port-chip-meta mono">${opt.speed}</span></button>`;
          }).join("")}
        </div>
        <div class="step-row">
          <div class="seg-group">
            <button type="button" class="seg-btn ${b.lan_mode === "untagged" ? "is-on" : ""}" data-act="lan-mode" data-val="untagged">无标签输出</button>
            <button type="button" class="seg-btn ${b.lan_mode === "vlan" ? "is-on" : ""}" data-act="lan-mode" data-val="vlan">带 VLAN 输出</button>
          </div>
          ${b.lan_mode === "vlan" ? `
            <label class="inline-input">
              <span>网口 VLAN</span>
              <input type="number" class="mono ed-lan-vlan" value="${b.lan_vlan || ""}" placeholder="如 85">
            </label>
          ` : ""}
        </div>
        ${lanConflicts.length ? `
          <div class="port-conflict-note">${lanConflicts.map((c) => `${esc(c.desc)} 已被 <strong class="mono">${esc(c.owner)}</strong> 占用`).join("；")}，请换选其他网口或使用不同 VLAN。</div>
        ` : ""}
      </div>

      <div class="editor-step">
        <div class="step-title">IGMP Snooping 配置</div>
        <div class="seg-group">
          <button type="button" class="seg-btn ${!b.igmp_snooping ? "is-on" : ""}" data-act="igmp" data-val="false">关闭</button>
          <button type="button" class="seg-btn ${b.igmp_snooping ? "is-on" : ""}" data-act="igmp" data-val="true">开启</button>
        </div>
        <p class="sub-note">固件可能自动开启监听。实际状态见「诊断与日志 → IPTV 组播」。</p>
      </div>
    `;

    const body = $("bridgeModalBody");
    body.querySelectorAll("[data-act]").forEach((el) => {
      el.addEventListener("click", () => {
        const act = el.dataset.act;
        const val = el.dataset.val;
        if (act === "kind") {
          b.kind = val;
          if (val === "broadband") b.mcast_vlan = 0;
        } else if (act === "pon-mode") {
          b.pon_mode = val;
          if (val === "untagged") b.pon_vlan = 0;
        } else if (act === "lan-port") {
          const cur = new Set(Array.isArray(b.lan_ports) ? b.lan_ports : []);
          if (cur.has(val)) {
            if (cur.size <= 1) {
              showToast("至少保留一个出站网口");
              return;
            }
            cur.delete(val);
          } else {
            cur.add(val);
          }
          b.lan_ports = MODAL_LAN_PORTS.map((o) => o.id).filter((id) => cur.has(id));
        } else if (act === "lan-mode") {
          b.lan_mode = val;
          if (val === "untagged") b.lan_vlan = 0;
          else if (!b.lan_vlan && b.pon_vlan) b.lan_vlan = b.pon_vlan;
        } else if (act === "igmp") {
          b.igmp_snooping = val === "true";
        }
        renderBridgeModalBody();
      });
    });

    const nameInp = body.querySelector(".ed-name");
    if (nameInp) nameInp.addEventListener("input", () => { b.name = nameInp.value.trim(); });
    const ponVlanInp = body.querySelector(".ed-pon-vlan");
    if (ponVlanInp) ponVlanInp.addEventListener("input", () => { b.pon_vlan = Number(ponVlanInp.value) || 0; });
    const hasMcastChk = body.querySelector(".ed-has-mcast");
    if (hasMcastChk) {
      hasMcastChk.addEventListener("change", () => {
        b.mcast_vlan = hasMcastChk.checked ? (b.mcast_vlan || 51) : 0;
        renderBridgeModalBody();
      });
    }
    const mcastInp = body.querySelector(".ed-mcast-vlan");
    if (mcastInp) mcastInp.addEventListener("input", () => { b.mcast_vlan = Number(mcastInp.value) || 0; });
    const lanVlanInp = body.querySelector(".ed-lan-vlan");
    if (lanVlanInp) {
      lanVlanInp.addEventListener("input", () => {
        b.lan_vlan = Number(lanVlanInp.value) || 0;
        const nextConflicts = findLanConflicts(b, editingBridgeIdx);
        const badPorts = new Set(nextConflicts.map((c) => c.port));
        body.querySelectorAll("[data-act='lan-port']").forEach((btn) => {
          btn.classList.toggle("is-conflict", selectedPorts.has(btn.dataset.val) && badPorts.has(btn.dataset.val));
        });
        const oldNote = body.querySelector(".port-conflict-note");
        if (nextConflicts.length) {
          const msg = `${nextConflicts.map((c) => `${esc(c.desc)} 已被 <strong class="mono">${esc(c.owner)}</strong> 占用`).join("；")}，请换选其他网口或使用不同 VLAN。`;
          if (oldNote) oldNote.innerHTML = msg;
          else {
            const div = document.createElement("div");
            div.className = "port-conflict-note";
            div.innerHTML = msg;
            lanVlanInp.closest(".editor-step").appendChild(div);
          }
        } else if (oldNote) {
          oldNote.remove();
        }
      });
    }
  }

  function openBridgeModal(idx, newObj) {
    if (!newObj && !currentBridgeCfg) return;
    editingBridgeIdx = idx;
    editingDraft = JSON.parse(JSON.stringify(newObj || currentBridgeCfg.bridges[idx]));
    $("bridgeModalTitle").textContent = idx < 0 ? "新建业务通道" : `编辑通道 · ${editingDraft.name}`;
    renderBridgeModalBody();
    $("bridgeEditModal").hidden = false;
  }

  function closeBridgeModal() {
    $("bridgeEditModal").hidden = true;
    editingBridgeIdx = -1;
    editingDraft = null;
  }

  $("btnCloseBridgeModal").addEventListener("click", closeBridgeModal);
  $("btnCancelBridgeModal").addEventListener("click", closeBridgeModal);
  $("bridgeEditModal").addEventListener("click", (e) => {
    if (e.target === $("bridgeEditModal")) closeBridgeModal();
  });
  $("btnSaveBridgeModal").addEventListener("click", () => {
    if (!editingDraft || !currentBridgeCfg) return;
    if (!editingDraft.name || !editingDraft.name.startsWith("br-")) {
      showToast("底层网桥名须以 br- 开头");
      return;
    }
    const dupName = currentBridgeCfg.bridges.some((x, i) => i !== editingBridgeIdx && x.name === editingDraft.name);
    if (dupName) {
      showToast(`网桥名 ${editingDraft.name} 已存在，请换一个名称`);
      return;
    }
    if (!Array.isArray(editingDraft.lan_ports) || !editingDraft.lan_ports.length) {
      showToast("至少保留一个出站网口");
      return;
    }
    const ponConflict = findPonConflict(editingDraft, editingBridgeIdx);
    if (ponConflict) {
      showToast(`光口入站冲突：${ponConflict.ep} 已被 ${ponConflict.owner} 占用`);
      return;
    }
    const lanConflicts = findLanConflicts(editingDraft, editingBridgeIdx);
    if (lanConflicts.length) {
      showToast(`网口冲突：${lanConflicts[0].desc} 已被 ${lanConflicts[0].owner} 占用`);
      return;
    }
    if (editingBridgeIdx < 0) currentBridgeCfg.bridges.push(editingDraft);
    else currentBridgeCfg.bridges[editingBridgeIdx] = editingDraft;
    closeBridgeModal();
    renderBridgeForm();
  });

  $("mgmtIp").addEventListener("input", updateBridgeCardsAndTopo);
  $("mgmtMask").addEventListener("input", updateBridgeCardsAndTopo);

  function collectBridgeDOM() {
    if (!currentBridgeCfg) return null;
    currentBridgeCfg.offload = {
      epon_untagged: $("optEponUntagged").checked,
      gpon_untagged: $("optGponUntagged").checked,
    };
    currentBridgeCfg.management = {
      bridge_name: MGMT_BRIDGE,
      ip_addr: $("mgmtIp").value.trim(),
      netmask: $("mgmtMask").value.trim(),
      gateway: (currentBridgeCfg.management && currentBridgeCfg.management.gateway) || "",
    };
    return currentBridgeCfg;
  }

  function promptNewManagementIP(newIP, summary) {
    const portPart = location.port ? `:${location.port}` : "";
    const targetUrl = `${location.protocol}//${newIP}${portPart}/${location.hash || "#overview"}`;
    openPlanModal({
      title: "管理 IP 已变更，请在 60 秒内确认",
      summary: summary || `请访问新地址确认连通，超时将自动回滚至原 IP。`,
      steps: [`新管理地址：${targetUrl}`, "确认后请在页面顶部点击「确认生效」锁定变更。"],
      applyLabel: "前往新地址确认",
      applyFn: () => { location.href = targetUrl; },
    });
  }

  $("btnAddBroadband").addEventListener("click", () => {
    if (!currentBridgeCfg) {
      showToast("通道配置尚未加载完成，请稍后重试");
      return;
    }
    const idx = currentBridgeCfg.bridges.length + 1;
    openBridgeModal(-1, {
      name: idx === 1 ? "br-lan" : `br-wan${idx}`,
      kind: "broadband",
      enabled: true,
      pon_mode: "untagged",
      pon_vlan: 0,
      mcast_vlan: 0,
      lan_ports: ["lan1"],
      lan_mode: "untagged",
      lan_vlan: 0,
      igmp_snooping: false,
    });
  });

  $("btnAddIptv").addEventListener("click", () => {
    if (!currentBridgeCfg) {
      showToast("通道配置尚未加载完成，请稍后重试");
      return;
    }
    const idx = currentBridgeCfg.bridges.length + 1;
    const hasIptv = currentBridgeCfg.bridges.some((b) => b.name === "br-iptv");
    openBridgeModal(-1, {
      name: hasIptv ? `br-iptv${idx}` : "br-iptv",
      kind: "iptv",
      enabled: true,
      pon_mode: "vlan",
      pon_vlan: 85,
      mcast_vlan: 51,
      lan_ports: ["lan1"],
      lan_mode: "vlan",
      lan_vlan: 85,
      igmp_snooping: false,
    });
  });

  async function submitBridge(dryRun) {
    if (!currentBridgeCfg) {
      showToast("通道配置尚未加载完成，请稍后重试");
      return;
    }
    try {
      const cfg = collectBridgeDOM();
      const res = await api("/api/v1/bridge", {
        method: "POST",
        body: JSON.stringify({ dry_run: dryRun, config: cfg }),
      });
      if (dryRun) {
        openPlanModal({
          title: "通道转发变更预览",
          summary: res.summary,
          steps: res.planned_steps,
          applyFn: () => submitBridge(false),
        });
      } else {
        showToast(res.summary);
        if (res.applied) {
          if (res.new_management_ip) {
            promptNewManagementIP(res.new_management_ip, res.summary);
          } else {
            refreshOverview();
          }
        }
      }
    } catch (e) {
      showToast(e.message);
    }
  }

  $("btnBridgePreview").addEventListener("click", () => submitBridge(true));
  $("btnBridgeApply").addEventListener("click", () => submitBridge(false));

  // Rollback buttons
  $("btnConfirmApply").addEventListener("click", async () => {
    try {
      const res = await api("/api/v1/apply/confirm", {
        method: "POST",
        body: JSON.stringify({ token: currentRollbackToken }),
      });
      showToast(res.message);
      refreshOverview();
    } catch (e) {
      showToast(e.message);
    }
  });

  $("btnManualRollback").addEventListener("click", async () => {
    try {
      const res = await api("/api/v1/apply/rollback", {
        method: "POST",
        body: JSON.stringify({ token: currentRollbackToken }),
      });
      showToast(res.message);
      refreshOverview();
      loadPON();
      loadBridge();
      loadNTP();
      loadSSH();
    } catch (e) {
      showToast(e.message);
    }
  });

  // Tab 4: System Maintenance
  function handleFwSelect(file) {
    if (!file) return;
    selectedFwFile = file;
    verifiedFwSha256 = "";
    const upBtn = $("btnFwUpgrade");
    if (upBtn) upBtn.hidden = true;
    const mb = (file.size / 1024 / 1024).toFixed(2);
    $("fwFileTitle").textContent = file.name;
    $("fwFileSub").textContent = `${mb} MB · 已就绪，点击「校验固件」执行 sysupgrade -T`;
    $("btnFwCheck").disabled = false;
  }

  $("fwFile").addEventListener("change", (e) => handleFwSelect(e.target.files[0]));
  const dz = $("fwDropzone");
  dz.addEventListener("dragover", (e) => { e.preventDefault(); dz.classList.add("is-drag"); });
  dz.addEventListener("dragleave", () => { dz.classList.remove("is-drag"); });
  dz.addEventListener("drop", (e) => {
    e.preventDefault();
    dz.classList.remove("is-drag");
    if (e.dataTransfer.files && e.dataTransfer.files[0]) handleFwSelect(e.dataTransfer.files[0]);
  });

  $("btnFwCheck").addEventListener("click", async () => {
    if (!selectedFwFile) return;
    const btn = $("btnFwCheck");
    const upBtn = $("btnFwUpgrade");
    btn.disabled = true;
    if (upBtn) upBtn.hidden = true;
    verifiedFwSha256 = "";
    $("fwFileSub").textContent = "正在上传并执行 sysupgrade -T 校验...";
    try {
      const fd = new FormData();
      fd.append("firmware", selectedFwFile);
      const res = await fetch("/api/v1/system/firmware/verify", { method: "POST", body: fd });
      const data = await res.json().catch(() => ({}));
      if (res.status === 401) {
        showAuthModal(data.error || "请先登录");
        return;
      }
      if (!res.ok) throw new Error(data.error || `校验失败 (${res.status})`);
      const shortSha = (data.sha256 || "").slice(0, 16);
      if (data.valid) {
        verifiedFwSha256 = data.sha256 || "";
        $("fwFileSub").textContent = `校验通过 · SHA256 ${shortSha}… · ${data.output || "OK"}`;
        if (upBtn && data.can_upgrade && !data.readonly) {
          upBtn.hidden = false;
        }
        showToast(data.readonly ? "镜像校验通过（只读旁路模式禁止刷写）" : "固件校验通过，可点击「确认刷写」");
      } else {
        $("fwFileSub").textContent = `校验未通过 · ${data.output || "镜像无效"}`;
        showToast("固件校验失败，请检查板型或镜像完整性");
      }
    } catch (e) {
      $("fwFileSub").textContent = `校验异常：${e.message}`;
      showToast(e.message);
    } finally {
      btn.disabled = false;
    }
  });

  if ($("btnFwUpgrade")) {
    $("btnFwUpgrade").addEventListener("click", async () => {
      if (!verifiedFwSha256) return;
      const keep = $("fwKeepConfig").checked;
      if (!confirm(`确认刷写固件（${keep ? "保留配置" : "不保留配置"}）？刷写期间切勿断电，设备完成后将自动重启。`)) return;
      try {
        const res = await api("/api/v1/system/firmware/upgrade", {
          method: "POST",
          body: JSON.stringify({ sha256: verifiedFwSha256, keep_config: keep }),
        });
        showToast(res.message || "固件刷写已启动");
        $("btnFwUpgrade").hidden = true;
      } catch (e) {
        showToast(e.message);
      }
    });
  }

  $("importFile").addEventListener("change", async (e) => {
    const file = e.target.files[0];
    if (!file) return;
    try {
      const text = await file.text();
      const bundle = JSON.parse(text);
      const res = await api("/api/v1/system/import", {
        method: "POST",
        body: JSON.stringify({ dry_run: true, bundle }),
      });
      openPlanModal({
        title: "配置导入校验结果",
        summary: res.summary,
        steps: res.planned_steps,
        applyLabel: "确认并一键恢复",
        applyFn: async () => {
          try {
            const applyRes = await api("/api/v1/system/import", {
              method: "POST",
              body: JSON.stringify({ dry_run: false, bundle }),
            });
            showToast(applyRes.summary);
            if (applyRes.applied) {
              if (applyRes.new_management_ip) {
                promptNewManagementIP(applyRes.new_management_ip, applyRes.summary);
              } else {
                refreshOverview();
                loadPON();
                loadBridge();
                loadNTP();
                loadSSH();
              }
            }
          } catch (applyErr) {
            showToast(applyErr.message);
          }
        },
      });
    } catch (err) {
      showToast(err.message);
    } finally {
      e.target.value = "";
    }
  });

  $("btnReboot").addEventListener("click", async () => {
    if (!confirm("确认重启光猫？重启期间宽带与 IPTV 将中断约 30 秒。")) return;
    try {
      const res = await api("/api/v1/system/reboot", { method: "POST" });
      showToast(res.message);
    } catch (e) {
      showToast(e.message);
    }
  });

  if ($("btnFactoryReset")) {
    $("btnFactoryReset").addEventListener("click", async () => {
      const input = prompt("危险操作：将清空全部配置并恢复出厂设置。\n如确认执行，请输入大写 RESET：");
      if (input === null) return;
      if (input.trim() !== "RESET") {
        showToast("口令不匹配，已取消恢复出厂设置");
        return;
      }
      try {
        const res = await api("/api/v1/system/reset", {
          method: "POST",
          body: JSON.stringify({ confirm: "RESET" }),
        });
        showToast(res.message || "已触发恢复出厂设置");
      } catch (e) {
        showToast(e.message);
      }
    });
  }

  const DEMO_SYSLOG = [
    "Thu Dec 24 21:50:02 2026 daemon.info sysntpd: time synchronized with 192.168.1.2 (offset +0.001s)",
    "Thu Dec 24 21:52:14 2026 kern.info npu_pon: 10gepon_asym EPON_LINK_UP LLID=0x000c CTC authenticated",
    "Thu Dec 24 21:52:15 2026 kern.info zx279133-l2br: slot[0] br-iptv pon.85+pon.51 -> lan1.85 PPU armed",
    "Thu Dec 24 21:52:15 2026 kern.info zx279133-l2br: slot[1] br-lan pon -> lan1 (pon-untagged) D13U armed",
    "Thu Dec 24 21:52:16 2026 user.notice iptv-mcast-iso: nftables bridge mcast anti-loopback active on VLAN 51",
    "Thu Dec 24 21:58:40 2026 daemon.info modemlab: HTTP console listening on :8080 (F7005TV3 pure-bridge mode)",
  ].join("\n");

  async function loadNTP() {
    try {
      const cfg = await api("/api/v1/system/ntp");
      if (Array.isArray(cfg.servers) && cfg.servers.length) {
        const inp = $("ntpServer");
        inp.value = cfg.servers.join(" ");
        inp.title = inp.value;
      }
    } catch (_) {
      // Keep existing input value if endpoint unavailable
    }
  }

  if ($("ntpServer")) {
    $("ntpServer").title = $("ntpServer").value || "";
    $("ntpServer").addEventListener("input", () => {
      $("ntpServer").title = $("ntpServer").value || "";
    });
  }

  async function submitNTP(dryRun) {
    const raw = ($("ntpServer").value || "").trim();
    const servers = raw.split(/[,\s]+/).map((s) => s.trim()).filter(Boolean);
    if (!servers.length) {
      showToast("请至少填写一个 NTP 服务器地址");
      return;
    }
    try {
      const res = await api("/api/v1/system/ntp", {
        method: "POST",
        body: JSON.stringify({ dry_run: dryRun, enabled: true, servers }),
      });
      if (dryRun) {
        openPlanModal({
          title: "NTP 时间同步配置预览",
          summary: res.summary || `已配置 ${servers.length} 个 NTP 服务器`,
          steps: res.planned_steps || [],
          applyFn: () => submitNTP(false),
        });
      } else {
        showToast(res.summary);
        if (res.applied) refreshOverview();
      }
    } catch (e) {
      showToast(e.message);
    }
  }

  $("btnSaveNtp").addEventListener("click", () => submitNTP(true));

  function updateSSHKeyCountUI() {
    const raw = ($("sshKeys")?.value || "").split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
    const count = raw.length;
    const pwAuth = !!$("sshPasswordAuth")?.checked;
    const countText = `${count} 条`;
    if ($("secKeysTitle")) $("secKeysTitle").textContent = countText;
    if ($("sshKeysCountPill")) $("sshKeysCountPill").textContent = countText;
    const keysPill = $("secKeysPill");
    if (keysPill) {
      if (count > 0 && !pwAuth) {
        keysPill.textContent = "仅公钥";
        keysPill.className = "pill ok";
      } else if (count > 0 && pwAuth) {
        keysPill.textContent = "公钥+密码";
        keysPill.className = "pill ok";
      } else {
        keysPill.textContent = "密码可用";
        keysPill.className = "pill";
      }
    }
  }

  async function loadSSH() {
    try {
      const cfg = await api("/api/v1/system/ssh");
      if ($("sshEnabled")) $("sshEnabled").checked = cfg.enabled !== false;
      if ($("sshPort")) $("sshPort").value = String(cfg.port || 22);
      if ($("sshPasswordAuth")) $("sshPasswordAuth").checked = cfg.password_auth !== false && cfg.root_password_auth !== false;
      if ($("sshKeys")) $("sshKeys").value = Array.isArray(cfg.authorized_keys) ? cfg.authorized_keys.join("\n") : "";
      const pill = $("sshStatusPill");
      if (pill) {
        pill.textContent = cfg.enabled === false ? "已停用" : `端口 ${cfg.port || 22}`;
        pill.className = cfg.enabled === false ? "pill warn" : "pill ok";
      }
      const secSshPill = $("secSshPill");
      if (secSshPill) {
        secSshPill.textContent = cfg.enabled === false ? "已停用" : "运行中";
        secSshPill.className = cfg.enabled === false ? "pill warn" : "pill ok";
      }
      if ($("secSshTitle")) $("secSshTitle").textContent = `端口 ${cfg.port || 22}`;
      updateSSHKeyCountUI();
    } catch (_) {
      // Keep existing values if endpoint unavailable
    }
  }

  function collectSSHForm() {
    const port = parseInt(($("sshPort")?.value || "22").trim(), 10);
    const enabled = !!$("sshEnabled")?.checked;
    const pwAuth = !!$("sshPasswordAuth")?.checked;
    const rawKeys = ($("sshKeys")?.value || "").split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
    return {
      enabled,
      port,
      password_auth: pwAuth,
      root_password_auth: pwAuth,
      interface: "lan",
      authorized_keys: rawKeys,
    };
  }

  async function submitSSH(dryRun) {
    const cfg = collectSSHForm();
    if (!Number.isInteger(cfg.port) || cfg.port < 1 || cfg.port > 65535) {
      showToast("SSH 监听端口必须在 1 ~ 65535 范围内");
      return;
    }
    if (cfg.authorized_keys.length === 0 && !cfg.password_auth) {
      showToast("防锁死保护：未配置任何 SSH 公钥时，禁止关闭密码登录");
      return;
    }
    try {
      const res = await api("/api/v1/system/ssh", {
        method: "POST",
        body: JSON.stringify({ dry_run: dryRun, config: cfg }),
      });
      if (dryRun) {
        openPlanModal({
          title: "SSH 访问与公钥（Dropbear）变更预览",
          summary: res.summary || `端口 ${cfg.port} · 公钥 ${cfg.authorized_keys.length} 条`,
          steps: res.planned_steps || [],
          applyFn: () => submitSSH(false),
        });
      } else {
        showToast(res.summary || "SSH 配置已更新");
        if (res.applied) refreshOverview();
        loadSSH();
      }
    } catch (e) {
      showToast(e.message);
    }
  }

  if ($("btnSshPreview")) {
    $("btnSshPreview").addEventListener("click", () => submitSSH(true));
  }
  if ($("btnSshKeysPreview")) {
    $("btnSshKeysPreview").addEventListener("click", () => submitSSH(true));
  }
  if ($("btnSshKeysSave")) {
    $("btnSshKeysSave").addEventListener("click", () => submitSSH(true));
  }
  if ($("sshKeys")) {
    $("sshKeys").addEventListener("input", updateSSHKeyCountUI);
  }
  if ($("sshPasswordAuth")) {
    $("sshPasswordAuth").addEventListener("change", updateSSHKeyCountUI);
  }
  if ($("sshForm")) {
    $("sshForm").addEventListener("submit", (e) => {
      e.preventDefault();
      submitSSH(true);
    });
  }

  function parsePonJson(raw) {
    if (!raw || !String(raw).trim()) return { obj: null, pretty: "" };
    try {
      const obj = JSON.parse(raw);
      return { obj, pretty: JSON.stringify(obj, null, 2) };
    } catch (_) {
      return { obj: null, pretty: String(raw) };
    }
  }

  function getDiagPath(obj, path) {
    if (!obj || typeof obj !== "object") return undefined;
    const parts = path.split(".");
    let cur = obj;
    for (const p of parts) {
      if (cur == null || typeof cur !== "object" || !(p in cur)) return undefined;
      cur = cur[p];
    }
    return cur;
  }

  function pickDiagVal(obj, paths) {
    for (const p of paths) {
      const v = getDiagPath(obj, p);
      if (v !== undefined && v !== null && v !== "") return v;
    }
    return undefined;
  }

  function fmtDiagVal(v, opts = {}) {
    if (v === undefined || v === null || v === "") return "--";
    if (typeof v === "boolean") return v ? "是" : "否";
    if (typeof v === "number") {
      const numStr = opts.digits !== undefined ? v.toFixed(opts.digits) : String(v);
      return opts.unit ? `${numStr} ${opts.unit}` : numStr;
    }
    const s = String(v);
    return opts.unit ? `${s} ${opts.unit}` : s;
  }

  function diagDot(tone) {
    return `<i class="diag-dot${tone ? ` is-${tone}` : ""}" aria-hidden="true"></i>`;
  }

  function diagMetricStrip(items, extraCls = "") {
    const stripCls = extraCls ? `diag-metric-strip ${extraCls}` : "diag-metric-strip";
    return `<div class="${stripCls}">${items.map((it) => {
      const [k, v, tone, withDot] = Array.isArray(it) ? it : [it.k, it.v, it.tone, it.dot];
      const cls = tone ? ` is-${tone}` : "";
      return `<div class="diag-metric-cell"><span class="diag-metric-k">${esc(k)}</span><span class="diag-metric-v${cls}">${withDot ? diagDot(tone) : ""}${esc(v)}</span></div>`;
    }).join("")}</div>`;
  }

  function diagKvList(items, single = false) {
    return `<div class="diag-kv-list${single ? " is-single" : ""}">${items.map((it) => {
      const [k, v, tone, withDot] = Array.isArray(it) ? it : [it.k, it.v, it.tone, it.dot];
      const cls = tone ? ` is-${tone}` : "";
      const valHtml = withDot ? `<span class="diag-status-inline">${diagDot(tone)}${esc(v)}</span>` : esc(v);
      return `<div class="diag-kv-row"><span class="diag-kv-k">${esc(k)}</span><span class="diag-kv-v${cls}">${valHtml}</span></div>`;
    }).join("")}</div>`;
  }

  function renderDiagCard(title, body, opts = {}) {
    const cls = opts.cls ? ` ${opts.cls}` : "";
    const right = opts.right || "";
    const headLeft = opts.sub ? `<div><h2>${esc(title)}</h2><p class="sub-note">${esc(opts.sub)}</p></div>` : `<h2>${esc(title)}</h2>`;
    return `<article class="card diag-card${cls}"><div class="card-head">${headLeft}${right}</div>${body}</article>`;
  }

  function renderDiagPonDetail(raw) {
    const { obj } = parsePonJson(raw);
    if (!obj || typeof obj !== "object") {
      return renderDiagCard("光模块 DDM 与链路状态", `<div class="diag-empty">${raw ? "光口驱动输出不是有效的 JSON。" : "暂无光口驱动输出"}</div>`);
    }
    const onuStateRaw = pickDiagVal(obj, ["driver.onu_state", "link_state"]);
    const onuStateStr = String(onuStateRaw || "");
    const onuUp = onuStateStr.includes("UP") || onuStateStr.includes("O5");
    const txEnabled = pickDiagVal(obj, ["driver.tx_enabled", "tx_enabled"]);
    const rxLos = pickDiagVal(obj, ["driver.rx_los", "rx_los"]);
    const ddmValid = pickDiagVal(obj, ["optical.ddm_valid", "ddm_valid"]);
    const vccV = pickDiagVal(obj, ["optical.vcc_v", "voltage_v"]);
    const biasMa = pickDiagVal(obj, ["optical.tx_bias_ma", "bias_ma"]);
    const calibChip = pickDiagVal(obj, ["optical.calib_chip"]);
    const calibStatusRaw = pickDiagVal(obj, ["optical.calib_status"]);
    const calibStatus = calibStatusRaw === "already_calibrated" ? "已校准" : fmtDiagVal(calibStatusRaw);
    const hwModel = pickDiagVal(obj, ["factory.model", "mtd.model"]);
    const hwVer = pickDiagVal(obj, ["factory.hw_ver", "mtd.hw_ver"]);
    const modelStr = hwModel ? (hwVer ? `${hwModel} (${hwVer})` : String(hwModel)) : (hwVer ? String(hwVer) : "");
    const paramPart = pickDiagVal(obj, ["factory.param_partition", "mtd.param_partition"]);

    const ddmTone = ddmValid === true ? "ok" : (ddmValid === false ? "warn" : "");
    const ddmLabel = ddmValid === true ? "DDM 有效" : (ddmValid === false ? "DDM 无效" : "DDM 未知");
    const ddmStatus = `<span class="diag-status-inline">${diagDot(ddmTone)}${esc(ddmLabel)}</span>`;

    const stripHtml = diagMetricStrip([
      { k: "制式", v: fmtDiagVal(pickDiagVal(obj, ["driver.mode", "mode"])) },
      { k: "供电电压", v: fmtDiagVal(vccV, { unit: "V", digits: 3 }) },
      { k: "激光偏置", v: fmtDiagVal(biasMa, { unit: "mA", digits: 2 }) },
      { k: "校准状态", v: calibStatus },
    ]);

    const items = [
      { k: "ONU 状态", v: fmtDiagVal(onuStateRaw), tone: onuUp ? "ok" : "", dot: true },
      { k: "初始化阶段", v: fmtDiagVal(pickDiagVal(obj, ["driver.init_stage", "init_stage"])) },
      { k: "TX 使能", v: fmtDiagVal(txEnabled) },
      { k: "RX LOS", v: fmtDiagVal(rxLos), tone: (rxLos === true || rxLos === 1) ? "err" : ((rxLos === false || rxLos === 0) ? "ok" : ""), dot: true },
    ];
    if (calibChip !== undefined && String(calibChip).trim() !== "" && String(calibChip).trim() !== "--") {
      items.push({ k: "校准芯片", v: fmtDiagVal(calibChip) });
    }
    if (modelStr && modelStr.trim() !== "--") {
      items.push({ k: "硬件型号", v: modelStr });
    }
    if (paramPart !== undefined && String(paramPart).trim() !== "" && String(paramPart).trim() !== "--") {
      items.push({ k: "参数分区", v: fmtDiagVal(paramPart) });
    }

    const noteHtml = '<div class="diag-card-note">DDM 数据由光模块实时上报，供电或偏置异常时优先排查光模块与光纤接头。</div>';
    return renderDiagCard("光模块 DDM 与链路状态", stripHtml + diagKvList(items, true) + noteHtml, { right: ddmStatus });
  }

  function extractDevVid(dev) {
    if (!dev || dev === "-") return "-";
    const m = String(dev).match(/\.(\d+)$/);
    return m ? m[1] : "-";
  }

  function parsePPURaw(raw) {
    const summary = {};
    const slots = [];
    const puntEntries = [];
    let sawPunt = false;
    if (!raw || !String(raw).trim()) return { summary, slots, puntEntries, sawPunt };

    String(raw).split(/\r?\n/).forEach((lineRaw) => {
      const line = lineRaw.trim();
      if (!line) return;
      const sm = line.match(/^slot\[(\d+)\]:?\s*(.*)$/);
      if (sm) {
        const body = sm[2] || "";
        const toks = body.split(/\s+/).filter(Boolean);
        const slot = { idx: sm[1], br: "", mode: "", pon: "", mcast: "-", lan: "", fdbHw: "0", fdbSw: "0", uniVid: "", mcVid: "", lanVid: "" };
        if (toks.length && !toks[0].includes("=")) slot.br = toks[0];
        body.replace(/([a-zA-Z0-9_]+)=([^\s]+)/g, (_, k, v) => {
          if (k === "br" || k === "bridge") slot.br = v;
          else if (k === "mode") slot.mode = v;
          else if (k === "pon") slot.pon = v;
          else if (k === "mcast") slot.mcast = v || "-";
          else if (k === "lan" || k === "ports") slot.lan = v;
          else if (k === "fdb_hw") slot.fdbHw = v;
          else if (k === "fdb_sw") slot.fdbSw = v;
          else if (k === "uni" || k === "uni_vid") slot.uniVid = v;
          else if (k === "mc_vid") slot.mcVid = v;
          else if (k === "lan_vid") slot.lanVid = v;
        });
        slots.push(slot);
        return;
      }
      const pm = line.match(/^(punt\[\d+\])[:=]?\s*(.*)$/i);
      if (pm) {
        sawPunt = true;
        const label = pm[1];
        const body = pm[2] || "";
        let foundKv = false;
        body.replace(/([a-zA-Z0-9_]+)=([^\s]+)/g, (_, k, v) => {
          foundKv = true;
          const n = Number(v);
          if (!Number.isNaN(n) && n !== 0) puntEntries.push(`${label} ${k}=${v}`);
        });
        if (!foundKv) {
          body.split(/\s+/).forEach((tok, i) => {
            if (/^\d+$/.test(tok) && Number(tok) !== 0) puntEntries.push(`${label}[${i}]=${tok}`);
          });
        }
        return;
      }
      line.replace(/([a-zA-Z0-9_]+)=([^\s]+)/g, (_, k, v) => {
        summary[k] = v;
      });
    });

    return { summary, slots, puntEntries, sawPunt };
  }

  function renderDiagPPU(raw) {
    if (!raw || !String(raw).trim()) return renderDiagCard("PPU 硬件卸载表", '<div class="diag-empty">暂无 PPU 卸载表输出</div>');
    const { summary, slots, puntEntries, sawPunt } = parsePPURaw(raw);

    const boolFlag = (v) => v === "1" || v === "true" || v === "Y";
    const hasPpuArmed = summary.ppu_armed !== undefined;
    const ppuArmed = hasPpuArmed && boolFlag(summary.ppu_armed);
    const ppuTone = !hasPpuArmed ? "" : (ppuArmed ? "ok" : "warn");
    const ppuLabel = !hasPpuArmed ? "状态未知" : (ppuArmed ? "硬件加速就绪" : "未就绪");
    const ppuRight = `<span class="diag-status-inline">${diagDot(ppuTone)}${ppuLabel}</span>`;

    const flagDefs = [
      ["PPU", summary.ppu_armed],
      ["D13U", summary.d13u_armed],
      ["VID", summary.vid_key_active],
    ];
    const hasAnyFlag = flagDefs.some(([, v]) => v !== undefined);
    const enabledFlags = flagDefs.filter(([, v]) => boolFlag(v)).map(([k]) => k);
    const engineStr = !hasAnyFlag ? "--" : (enabledFlags.length ? enabledFlags.join(" · ") : "未启用");

    const ovfVal = summary.ovf ?? "0";
    const ovfWarn = Number(summary.ovf) > 0 || Number(summary.ut_slots_full) > 0 || Number(summary.tag_slots_full) > 0 || Number(summary.ovf_pc) > 0;
    const stripHtml = diagMetricStrip([
      { k: "引擎特性", v: engineStr },
      { k: "活跃槽位", v: `${summary.active_count ?? slots.length}（PON ${summary.pon_active_count ?? "--"}）` },
      { k: "FDB 硬件 / 缓存", v: `${summary.fdb_hw ?? "--"} / ${summary.fdb_cache ?? "--"}` },
      { k: "溢出 / ovf_pc", v: `${ovfVal} / ${summary.ovf_pc ?? "0"}`, tone: ovfWarn ? "warn" : "" },
    ]);

    const cleanVid = (v) => (!v || v === "-" || v === "0") ? "" : String(v);
    const mutedCls = (v) => (!v || v === "-") ? " diag-muted-cell" : "";
    const rowsHtml = slots.length ? slots.map((s) => {
      const uniV = cleanVid(s.uniVid) || cleanVid(extractDevVid(s.pon));
      const mcV = cleanVid(s.mcVid) || cleanVid(extractDevVid(s.mcast));
      const lanV = cleanVid(s.lanVid) || cleanVid(extractDevVid(s.lan));
      let vlanText = "无标签";
      if (uniV || mcV || lanV) {
        const left = mcV ? `${uniV || "无标签"} / 组播 ${mcV}` : (uniV || "无标签");
        vlanText = `${left} → ${lanV || "无标签"}`;
      }
      const brCell = (!s.br || s.br === "-")
        ? '<td class="mono diag-muted-cell">-</td>'
        : `<td class="mono"><strong>${esc(s.br)}</strong></td>`;
      const modeHtml = `<span class="diag-status-inline${s.mode ? "" : " diag-muted-cell"}">${diagDot(s.mode ? "ok" : "")}${esc(s.mode || "-")}</span>`;
      return `<tr>
        <td class="mono">slot[${esc(s.idx)}]</td>
        ${brCell}
        <td>${modeHtml}</td>
        <td class="mono${mutedCls(s.pon)}">${esc(s.pon || "-")}</td>
        <td class="mono${mutedCls(s.mcast)}">${esc(s.mcast || "-")}</td>
        <td class="mono${mutedCls(s.lan)}">${esc(s.lan || "-")}</td>
        <td class="mono">${esc(vlanText)}</td>
        <td class="mono diag-num">${esc(`${s.fdbHw}/${s.fdbSw}`)}</td>
      </tr>`;
    }).join("") : `<tr><td colspan="8" class="diag-empty-cell">暂无活跃槽位</td></tr>`;

    let puntHtml = "";
    if (sawPunt) {
      puntHtml = puntEntries.length
        ? `<div class="diag-card-note diag-warn-text">软路径上送（非零）：${esc(puntEntries.join(" · "))}</div>`
        : `<div class="diag-card-note">软路径上送 punt[0..3] 均为 0</div>`;
    }

    return renderDiagCard("PPU 硬件卸载表", `${stripHtml}<div class="diag-table-wrap diag-compact diag-table-flush"><table class="diag-table tabular"><thead><tr><th>槽位</th><th>网桥</th><th>模式</th><th>PON 入站</th><th>组播口</th><th>LAN 出站</th><th>VLAN (uni/mc/lan)</th><th class="diag-num">FDB 硬件/软件</th></tr></thead><tbody>${rowsHtml}</tbody></table></div>${puntHtml}`, { right: ppuRight });
  }

  const NET_NOISE_IFACES = new Set(["ip6tnl0", "tunl0", "sit0", "gre0", "gretap0", "erspan0", "ip6gre0"]);

  function netSortRank(name) {
    const base = String(name || "").split("@")[0];
    if (base === "pon") return 0;
    if (base === "lan1") return 1;
    if (base.startsWith("br-")) return 2;
    if (base.startsWith("pon.") || base.startsWith("lan1.")) return 3;
    return 4;
  }

  function renderDiagNet(raw) {
    const toggleHtml = `<label class="diag-chk"><input type="checkbox" id="netShowAll"${netShowAll ? " checked" : ""}> 显示全部内核接口</label>`;
    if (!raw || !String(raw).trim()) {
      return renderDiagCard("内核网口链路", '<div class="diag-empty">暂无网口链路输出</div>', { right: toggleHtml });
    }
    const rows = [];
    String(raw).split(/\r?\n/).forEach((lineRaw) => {
      const line = lineRaw.trim();
      if (!line) return;
      const parts = line.split(/\s+/);
      let name = parts[0] || "";
      let state = parts[1] || "UNKNOWN";
      let addr = "-";
      let flags = "-";
      if (name.endsWith(":")) {
        name = name.slice(0, -1);
        flags = parts.slice(2).join(" ") || "-";
      } else {
        const rest = parts.slice(2);
        if (rest.length && !rest[0].startsWith("<")) {
          addr = rest[0];
          flags = rest.slice(1).join(" ") || "-";
        } else {
          flags = rest.join(" ") || "-";
        }
      }
      const base = name.split("@")[0];
      if (!netShowAll && NET_NOISE_IFACES.has(base)) return;
      rows.push({ name, state: state.toUpperCase(), addr, flags });
    });

    rows.sort((a, b) => {
      const ra = netSortRank(a.name);
      const rb = netSortRank(b.name);
      if (ra !== rb) return ra - rb;
      return a.name.localeCompare(b.name);
    });

    if (!rows.length) {
      return renderDiagCard("内核网口链路", '<div class="diag-empty">没有符合当前筛选条件的接口</div>', { right: toggleHtml });
    }

    const bodyHtml = rows.map((r) => {
      const dotTone = r.state === "UP" ? "ok" : (r.state === "DOWN" ? "" : "warn");
      const stateCls = r.state === "DOWN" ? " diag-muted-cell" : "";
      const addrCls = (!r.addr || r.addr === "-") ? " diag-muted-cell" : "";
      return `<tr>
        <td class="mono"><strong>${esc(r.name)}</strong></td>
        <td><span class="diag-status-inline${stateCls}">${diagDot(dotTone)}${esc(r.state)}</span></td>
        <td class="mono${addrCls}">${esc(r.addr)}</td>
        <td class="mono diag-muted-cell">${esc(r.flags)}</td>
      </tr>`;
    }).join("");

    return renderDiagCard("内核网口链路", `<div class="diag-table-wrap diag-compact diag-table-flush"><table class="diag-table tabular"><thead><tr><th>接口</th><th>状态</th><th>MAC / 地址</th><th>链路标志</th></tr></thead><tbody>${bodyHtml}</tbody></table></div>`, { right: toggleHtml });
  }

  const LOG_MONTHS = { Jan: "01", Feb: "02", Mar: "03", Apr: "04", May: "05", Jun: "06", Jul: "07", Aug: "08", Sep: "09", Oct: "10", Nov: "11", Dec: "12" };

  function logLevelMeta(lvl) {
    const l = String(lvl || "").toLowerCase();
    if (["emerg", "alert", "crit", "err", "error"].includes(l)) return { rank: 3, cls: "is-err", label: l || "err" };
    if (["warn", "warning"].includes(l)) return { rank: 2, cls: "is-warn", label: l || "warn" };
    if (l === "notice") return { rank: 1, cls: "is-notice", label: "notice" };
    return { rank: 0, cls: "is-info", label: l || "info" };
  }

  function renderDiagLog(raw) {
    const bodyEl = $("diagLogBody");
    const countEl = $("diagLogCount");
    if (!bodyEl || !countEl) return;
    if (!raw || !String(raw).trim()) {
      countEl.textContent = "显示 0 / 0 条";
      bodyEl.innerHTML = '<tr><td colspan="4" class="diag-empty-cell">(无日志输出)</td></tr>';
      return;
    }
    const minRank = logLevel === "err" ? 3 : (logLevel === "warn" ? 2 : 0);
    const q = ($("logSearch")?.value || "").trim().toLowerCase();
    const rev = $("logReverse") ? !!$("logReverse").checked : true;

    const lines = String(raw).split(/\r?\n/).filter((l) => l.trim().length > 0);
    const entries = lines.map((line) => {
      const m = line.match(/^(?:[A-Z][a-z]{2})\s+([A-Z][a-z]{2})\s+(\d{1,2})\s+(\d{2}:\d{2}:\d{2})\s+\d{4}\s+([a-z0-9_]+)\.([a-z0-9_]+)\s+([^:]+):\s*(.*)$/i);
      if (!m) {
        return { parsed: false, time: "--", facility: "", level: "info", rank: 0, cls: "is-info", mod: "-", msg: line, raw: line };
      }
      const monKey = m[1][0].toUpperCase() + m[1].slice(1, 3).toLowerCase();
      const mon = LOG_MONTHS[monKey] || m[1];
      const day = String(m[2]).padStart(2, "0");
      const meta = logLevelMeta(m[5]);
      return {
        parsed: true,
        time: `${mon}-${day} ${m[3]}`,
        facility: m[4],
        level: meta.label,
        rank: meta.rank,
        cls: meta.cls,
        mod: m[6].trim(),
        msg: m[7],
        raw: line,
      };
    });

    let filtered = entries.filter((e) => {
      if (e.parsed && e.rank < minRank) return false;
      if (!e.parsed && minRank > 0) return false;
      if (q && !e.raw.toLowerCase().includes(q)) return false;
      return true;
    });
    if (rev) filtered = filtered.reverse();

    countEl.textContent = `显示 ${filtered.length} / ${entries.length} 条`;
    if (!filtered.length) {
      bodyEl.innerHTML = '<tr><td colspan="4" class="diag-empty-cell">没有符合当前筛选条件的日志</td></tr>';
      return;
    }

    bodyEl.innerHTML = filtered.map((e) => {
      if (!e.parsed) {
        return `<tr><td class="mono diag-muted-cell">--</td><td><span class="log-lvl-tag is-info"><i class="diag-dot" aria-hidden="true"></i>raw</span></td><td class="mono diag-muted-cell">-</td><td class="mono log-msg">${esc(e.raw)}</td></tr>`;
      }
      return `<tr>
        <td class="mono log-time">${esc(e.time)}</td>
        <td><span class="log-lvl-tag ${e.cls}"><i class="diag-dot" aria-hidden="true"></i>${esc(e.level)}</span></td>
        <td class="mono log-mod">${esc(e.mod)}</td>
        <td class="mono log-msg">${esc(e.msg)}</td>
      </tr>`;
    }).join("");
  }

  let frameSnapshot = null;
  let diagBusy = false;
  let frameBusy = false;

  function diagTable(headers, rows, numCols = new Set()) {
    const ths = headers.map((h, i) => `<th${numCols.has(i) ? ' class="diag-num"' : ""}>${esc(h)}</th>`).join("");
    const trs = rows.map((row) => `<tr>${row.map((cell, i) => {
      const isObj = cell && typeof cell === "object";
      const cls = [numCols.has(i) ? "diag-num" : "", isObj && cell.cls ? cell.cls : ""].filter(Boolean).join(" ");
      const content = isObj && "html" in cell ? cell.html : esc(isObj && "text" in cell ? cell.text : (cell ?? "—"));
      return `<td${cls ? ` class="${cls}"` : ""}>${content}</td>`;
    }).join("")}</tr>`).join("");
    return `<div class="diag-table-wrap diag-compact diag-table-flush"><table class="diag-table tabular"><thead><tr>${ths}</tr></thead><tbody>${trs}</tbody></table></div>`;
  }

  function renderIPTV(data) {
    if (!data) return renderDiagCard("IPTV 组播诊断", '<div class="diag-empty">暂未读取到组播诊断</div>');
    const toggle = v => v == null ? "未知" : v ? "开启" : "关闭";
    const n = data.npu;
    const npuTone = n ? (n.enabled == null ? "" : (n.enabled ? "ok" : "warn")) : "";
    const npuLabel = n ? (n.enabled == null ? "硬件组播未知" : (n.enabled ? "硬件组播已开启" : "硬件组播已关闭")) : "";
    const npuRight = n ? `<span class="diag-status-inline">${diagDot(npuTone)}${npuLabel}</span>` : "";
    const npuSubstats = n
      ? `<div class="diag-substats"><span>同步 <b>${esc(n.syncs ?? "--")}</b></span><span>安装 <b>${esc(n.installs ?? "--")}</b></span><span>更新 <b>${esc(n.updates ?? "--")}</b></span><span>移除 <b>${esc(n.removals ?? "--")}</b></span></div>`
      : "";
    const npuCard = n
      ? renderDiagCard("NPU 硬件组播", diagMetricStrip([
          { k: "活跃组", v: n.active_groups ?? "--" },
          { k: "活跃 ACL", v: n.active_acls ?? "--" },
          { k: "累计错误", v: n.errors ?? "--", tone: n.errors > 0 ? "warn" : "" },
        ], "is-3") + npuSubstats, { right: npuRight })
      : renderDiagCard("NPU 硬件组播", '<div class="diag-empty">未读取到 NPU 组播表，无法确认硬件安装状态。</div>');

    const snoop = data.snooping_bridges || [];
    const snoopTone = data.auto_snooping === true ? "ok" : (data.auto_snooping === false ? "warn" : "");
    const snoopStatus = `<span class="diag-status-inline">${diagDot(snoopTone)}自动管理：${esc(toggle(data.auto_snooping))}</span>`;
    const snoopBody = (snoop.length ? diagTable(
      ["网桥", "配置值", "运行值", "本机查询器", "对照"],
      snoop.map(b => [b.name, toggle(b.snooping_config), toggle(b.snooping), toggle(b.querier),
        b.snooping == null || b.snooping_config == null ? "未知" : b.snooping === b.snooping_config ? "一致" : "值不同"])
    ) : '<div class="diag-empty">暂无网桥 Snooping 状态</div>') +
      '<div class="diag-card-note">固件自动管理可能在启动或接口变化后开启监听。运行值以当前内核为准。</div>';
    const snoopCard = renderDiagCard("IGMP Snooping 对照", snoopBody, { right: snoopStatus });

    let html = `<div class="diag-bento diag-bento-iptv">${npuCard}${snoopCard}</div>`;
    if (!data.bridges?.length) {
      return html + renderDiagCard("IPTV 业务通道", '<div class="diag-empty">未发现可检查的 IPTV 通道</div>');
    }
    const states = {
      matched: { text: "组与 VLAN 匹配", tone: "ok" },
      mdb_only: { text: "仅软件订阅", tone: "warn" },
      npu_only: { text: "仅硬件表项", tone: "warn" },
      unknown: { text: "未确认", tone: "" },
    };
    const fmtVid = v => v == null ? "—" : v === 0 ? "无标签" : String(v);
    const checkBool = (k, v, yes = "通过", no = "未通过") => ({
      k, v: v == null ? "未确认" : v ? yes : no, tone: v == null ? "" : v ? "ok" : "warn", raw: v,
    });
    for (const b of data.bridges) {
      const vlanSummary = b.mcast_vlan
        ? `${b.pon_vlan ? `单播 VLAN ${b.pon_vlan}` : "无独立单播 VLAN"} · 组播 VLAN ${b.mcast_vlan} → 出口 ${b.lan_vlan ? `VLAN ${b.lan_vlan}` : "无标签"}`
        : `${b.pon_vlan ? `VLAN ${b.pon_vlan}` : "无标签"} → 出口 ${b.lan_vlan ? `VLAN ${b.lan_vlan}` : "无标签"}`;

      const checks = [
        { k: "实际成员", v: b.members?.join(" · ") || "—" },
        checkBool("网桥成员", b.members_ok, "与配置一致", "与配置不符"),
        checkBool("PPU 槽位", b.ppu, "已匹配", "未匹配"),
        { k: "路由端口", v: b.router_ports?.join(" · ") || "—" },
      ];
      if (b.mcast_vlan) {
        checks.push(
          checkBool("MAC 学习", b.learning_off, "已关闭", "已开启"),
          checkBool("未知单播泛洪", b.flood_off, "已关闭", "已开启"),
          b.pon_vlan
            ? checkBool("双向防回流", b.isolation, "已加载", "规则不完整")
            : { k: "双向防回流", v: "无独立单播 VLAN，不适用" }
        );
      }

      const boolVals = checks.filter((c) => "raw" in c).map((c) => c.raw);
      let brTone = "ok", brLabel = "通道正常";
      if (boolVals.some((v) => v === false)) {
        brTone = "warn";
        brLabel = "需关注";
      } else if (boolVals.some((v) => v == null) || !b.mdb_ok) {
        brTone = "";
        brLabel = "部分未确认";
      }
      const brStatus = `<span class="diag-status-inline">${diagDot(brTone)}${esc(brLabel)}</span>`;

      const stripHtml = `<div class="diag-check-strip">${checks.map((c) =>
        `<span class="diag-check-item">${"raw" in c ? diagDot(c.tone) : ""}<span>${esc(c.k)}</span><b>${esc(c.v)}</b></span>`
      ).join("")}</div>`;

      const muteDash = (v, text = v) => (v == null || v === "" || v === "—")
        ? { text: "—", cls: "diag-muted-cell" }
        : text;
      const rows = (b.groups || []).map((g) => {
        const st = states[g.state] || states.unknown;
        return [
          g.address,
          muteDash(g.port),
          g.ttl_seconds == null ? { text: "—", cls: "diag-muted-cell" } : `${Math.ceil(g.ttl_seconds)} 秒`,
          muteDash(g.gid),
          g.in_vid == null ? { text: "—", cls: "diag-muted-cell" } : `${fmtVid(g.in_vid)} → ${fmtVid(g.out_vid)}`,
          { html: `${diagDot(st.tone)}${esc(st.text)}` },
        ];
      });

      const body = stripHtml +
        `${!b.mdb_ok ? '<div class="diag-card-note">未能读取网桥 MDB，订阅状态未知。</div>' : ""}` +
        `${rows.length ? diagTable(["组播地址", "订阅端口", "剩余时间", "硬件组 ID", "VLAN 入 → 出", "对照"], rows, new Set([2, 3]))
          : b.mdb_ok ? '<div class="diag-empty">当前没有组播订阅</div>' : ""}` +
        '<div class="diag-card-note">按组地址和 VLAN 对照。表项不能证明正在播放，也不能推算码率或观看人数。</div>';

      html += renderDiagCard(b.name, body, { sub: vlanSummary, right: brStatus });
    }
    return html;
  }

  function renderDiagViewer(preserveScroll = false) {
    const rich = $("diagRich");
    const logCard = $("diagLogCard");
    const showLog = activeDiagTab === "log";

    if (showLog) {
      if (rich) rich.hidden = true;
      if (logCard) logCard.hidden = false;
      renderDiagLog(diagData.log_raw || (isMockMode ? DEMO_SYSLOG : ""));
      const logWrap = logCard?.querySelector(".diag-table-wrap");
      if (logWrap && !preserveScroll) logWrap.scrollTop = 0;
      return;
    }

    if (logCard) logCard.hidden = true;
    if (!rich) return;
    rich.hidden = false;
    const prevTop = preserveScroll ? rich.scrollTop : 0;
    if (activeDiagTab === "pon") {
      rich.innerHTML =
        window.onuView.warnings(diagData.onu) +
        window.onuView.trends(diagData.history) +
        '<div class="diag-bento diag-bento-pon">' +
        window.onuView.fecCard(diagData.onu, diagData.history) +
        renderDiagPonDetail(diagData.pon_raw) +
        "</div>";
    } else if (activeDiagTab === "protocol") {
      rich.innerHTML = window.onuView.protocol(diagData.onu, frameSnapshot);
      if ($("diagCapture")) $("diagCapture").disabled = frameBusy || diagBusy;
    } else if (activeDiagTab === "forward") {
      rich.innerHTML =
        renderDiagPPU(diagData.ppu_raw) +
        '<div class="diag-bento diag-bento-net">' +
        window.onuView.ports(diagData.onu) +
        renderDiagNet(diagData.net_raw) +
        "</div>";
    } else if (activeDiagTab === "iptv") {
      rich.innerHTML = renderIPTV(diagData.iptv);
    }
    rich.scrollTop = preserveScroll ? prevTop : 0;
  }

  async function loadDiag(notify) {
    if (diagBusy || frameBusy) return;
    diagBusy = true;
    $("btnRefreshDiag").disabled = true;
    if ($("diagCapture")) $("diagCapture").disabled = true;
    try {
      diagData = await api("/api/v1/system/diag");
      frameSnapshot = null;
      if (notify) showToast("诊断与日志已更新");
    } catch (e) {
      showToast("读取失败，未刷新数据：" + e.message);
    } finally {
      diagBusy = false;
      $("btnRefreshDiag").disabled = false;
      renderDiagViewer(true);
    }
  }

  $("diagRich").addEventListener("click", async e => {
    if (!e.target.closest("#diagCapture") || frameBusy || diagBusy) return;
    frameBusy = true;
    $("diagCapture").disabled = true;
    $("btnRefreshDiag").disabled = true;
    try {
      frameSnapshot = await api("/api/v1/system/diag/frames");
    } catch (err) {
      showToast(err.message);
    } finally {
      frameBusy = false;
      $("btnRefreshDiag").disabled = false;
      if (activeDiagTab === "protocol") renderDiagViewer(true);
    }
  });

  $("diagRich").addEventListener("change", (e) => {
    if (e.target && e.target.id === "netShowAll") {
      netShowAll = !!e.target.checked;
      if (activeDiagTab === "forward") renderDiagViewer(true);
    }
  });

  setInterval(async () => {
    if (document.hidden || authLocked || document.documentElement.dataset.tab !== "diag" ||
        frameBusy || diagBusy || !diagData.at) return;
    const reqTab = activeDiagTab;
    diagBusy = true;
    $("btnRefreshDiag").disabled = true;
    if ($("diagCapture")) $("diagCapture").disabled = true;
    try {
      if (reqTab === "iptv") {
        const { at: _at, ...report } = await api("/api/v1/system/diag/iptv");
        diagData.iptv = report;
      } else {
        diagData = await api("/api/v1/system/diag");
      }
    } catch (_) {
      return;
    } finally {
      diagBusy = false;
      const busy = diagBusy || frameBusy;
      $("btnRefreshDiag").disabled = busy;
      if ($("diagCapture")) $("diagCapture").disabled = busy;
    }
    if (document.documentElement.dataset.tab === "diag") {
      renderDiagViewer(true);
    }
  }, 10000);

  function setDiagTab(target) {
    if (!target) return;
    activeDiagTab = target;
    document.querySelectorAll("#diagTabs .diag-tab").forEach((b) => {
      const on = b.dataset.diag === target;
      b.classList.toggle("is-on", on);
      b.setAttribute("aria-selected", on ? "true" : "false");
    });
    renderDiagViewer(false);
  }

  document.querySelectorAll("#diagTabs .diag-tab").forEach((btn) => {
    btn.addEventListener("click", () => setDiagTab(btn.dataset.diag));
  });

  document.querySelectorAll("#logLevelSeg .seg-btn").forEach((btn) => {
    btn.addEventListener("click", () => {
      logLevel = btn.dataset.lvl || "all";
      document.querySelectorAll("#logLevelSeg .seg-btn").forEach((b) => {
        b.classList.toggle("is-on", b === btn);
      });
      renderDiagLog(diagData.log_raw || (isMockMode ? DEMO_SYSLOG : ""));
    });
  });
  if ($("logSearch")) $("logSearch").addEventListener("input", () => renderDiagViewer());
  if ($("logReverse")) $("logReverse").addEventListener("change", () => renderDiagViewer());

  $("btnRefreshDiag").addEventListener("click", () => loadDiag(true));

  // Top-bar empty password prompt shortcut
  if ($("emptyPwdBadge")) {
    $("emptyPwdBadge").addEventListener("click", () => {
      switchTab("security");
      const el = $("pwdNew");
      if (el) setTimeout(() => el.focus(), 50);
    });
  }

  // Admin password update form handler
  if ($("pwdForm")) {
    $("pwdForm").addEventListener("submit", async (e) => {
      e.preventDefault();
      const cur = $("pwdCurrent").value;
      const next = $("pwdNew").value;
      const confirmPass = $("pwdConfirm").value;
      if (next.length < 4 || next.length > 128) {
        showToast("新密码长度需在 4 ~ 128 个字符之间");
        return;
      }
      if (/[\x00-\x1f\x7f]/.test(next)) {
        showToast("新密码不能包含换行或控制字符");
        return;
      }
      if (next !== confirmPass) {
        showToast("两次输入的新密码不一致");
        return;
      }
      const btn = $("btnSavePwd");
      if (btn) btn.disabled = true;
      try {
        const res = await api("/api/v1/auth/password", {
          method: "POST",
          body: JSON.stringify({
            current_password: cur,
            new_password: next,
            confirm_password: confirmPass,
          }),
        });
        $("pwdCurrent").value = "";
        $("pwdNew").value = "";
        $("pwdConfirm").value = "";
        updateEmptyPasswordUI(!!res.empty_password);
        showToast(res.message || "管理员密码已更新");
      } catch (err) {
        showToast(err.message);
      } finally {
        if (btn) btn.disabled = false;
      }
    });
  }

  // Auth login form handler
  if ($("authForm")) {
    $("authForm").addEventListener("submit", async (e) => {
      e.preventDefault();
      const pwd = $("authPassword").value;
      const errEl = $("authError");
      if (errEl) errEl.hidden = true;
      try {
        const res = await api("/api/v1/auth/login", {
          method: "POST",
          body: JSON.stringify({ username: "root", password: pwd }),
        });
        $("authPassword").value = "";
        updateEmptyPasswordUI(!!res.empty_password);
        hideAuthModal(true);
        const tab = document.documentElement.getAttribute("data-tab") || "overview";
        switchTab(tab, false);
        refreshOverview();
      } catch (err) {
        if (errEl) {
          errEl.textContent = err.message;
          errEl.hidden = false;
        }
      }
    });
  }

  if ($("btnLogout")) {
    $("btnLogout").addEventListener("click", async () => {
      try {
        await api("/api/v1/auth/logout", { method: "POST" });
      } catch (_) {}
      showAuthModal("");
    });
  }

  // Console single-binary hot update (no modem reboot)
  const selfUpdateFile = $("selfUpdateFile");
  const selfUpdateInfo = $("selfUpdateInfo");
  const btnSelfUpdate = $("btnSelfUpdate");
  if (selfUpdateFile && btnSelfUpdate) {
    selfUpdateFile.addEventListener("change", () => {
      const f = selfUpdateFile.files && selfUpdateFile.files[0];
      if (!f) {
        btnSelfUpdate.disabled = true;
        if (selfUpdateInfo) selfUpdateInfo.textContent = "选择交叉编译或 CI 产出的 modemlab-linux-arm64（自动校验 ARM64 ELF 与版本试跑）";
        return;
      }
      btnSelfUpdate.disabled = false;
      if (selfUpdateInfo) selfUpdateInfo.textContent = `已选：${f.name}（${(f.size / (1024 * 1024)).toFixed(2)} MB）`;
    });

    btnSelfUpdate.addEventListener("click", async () => {
      const f = selfUpdateFile.files && selfUpdateFile.files[0];
      if (!f) return;
      const origLabel = btnSelfUpdate.textContent;
      btnSelfUpdate.disabled = true;
      btnSelfUpdate.textContent = "上传校验中…";
      try {
        const fd = new FormData();
        fd.append("binary", f);
        const resp = await fetch("/api/v1/system/self-update", {
          method: "POST",
          body: fd,
        });
        let data = {};
        try { data = await resp.json(); } catch (_) {}
        if (!resp.ok) {
          throw new Error(data.error || `热更新失败（HTTP ${resp.status}）`);
        }
        showToast(data.message || `热更新成功（${data.version || ""}）`);
        if (selfUpdateInfo) selfUpdateInfo.textContent = data.message || `已更新：${data.version || ""}`;
        if (data.restarting) {
          btnSelfUpdate.textContent = "等待重启…";
          setTimeout(() => {
            const started = Date.now();
            const timer = setInterval(async () => {
              if (Date.now() - started > 20000) {
                clearInterval(timer);
                btnSelfUpdate.disabled = false;
                btnSelfUpdate.textContent = origLabel;
                showToast("面板重启超时，请手动刷新页面");
                return;
              }
              try {
                const ping = await fetch("/api/v1/auth/status", { cache: "no-store" });
                if (ping.ok) {
                  clearInterval(timer);
                  location.reload();
                }
              } catch (_) {}
            }, 800);
          }, 900);
        } else {
          btnSelfUpdate.disabled = false;
          btnSelfUpdate.textContent = origLabel;
        }
      } catch (err) {
        showToast(err.message);
        btnSelfUpdate.disabled = false;
        btnSelfUpdate.textContent = origLabel;
      }
    });
  }

  // Boot (preserve active tab across refreshes, zero-flash first paint)
  applyThemePref(themePref);
  let initCollapsed = false;
  try {
    initCollapsed = localStorage.getItem("modemlab_sidebar") === "collapsed";
  } catch (_) {}
  applySidebarState(initCollapsed);
  const initialTab = location.hash.replace(/^#/, "");
  const startTab = initialTab && pageTitles[initialTab] ? initialTab : "overview";
  requestAnimationFrame(() => requestAnimationFrame(() => {
    document.documentElement.classList.remove("is-booting");
  }));
  (async () => {
    try {
      const st = await api("/api/v1/auth/status");
      updateEmptyPasswordUI(!!st.empty_password);
      if (st.auth_required && !st.authenticated) {
        showAuthModal("");
      } else {
        hideAuthModal(!!st.auth_required && !!st.authenticated);
        switchTab(startTab, false);
        refreshOverview();
      }
    } catch (_) {
      switchTab(startTab, false);
      refreshOverview();
    }
    setInterval(refreshOverview, 2000);
  })();
})();
