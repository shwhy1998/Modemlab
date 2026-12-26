(() => {
  "use strict";

  const esc = (v) => String(v ?? "--").replace(/[&<>"']/g, c => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;"
  })[c]);
  const list = v => Array.isArray(v) ? v : [];
  const format = new Intl.NumberFormat("zh-CN");
  const num = v => Number.isFinite(v) ? format.format(v) : "--";
  const yes = (v, on = "已开启", off = "已关闭") => typeof v === "boolean" ? (v ? on : off) : "--";
  const pair = (a, b) => `${num(a)} / ${num(b)}`;
  const eventKinds = new Map([
    ["oam", "OAM"], ["omci", "OMCI"], ["lifecycle", "状态变更"], ["mgmt", "管理"],
    ["ploam", "PLOAM"], ["mpcp", "MPCP"], ["link", "链路"], ["auth", "认证"], ["other", "其他"]
  ]);
  const authStates = new Map([
    ["authenticated", "已认证"], ["authenticated_by_olt", "OLT 已认证"],
    ["not_authenticated", "未认证"], ["unauthenticated", "未认证"], ["pending", "等待中"],
    ["failed", "认证失败"], ["denied", "已拒绝"], ["unknown", "未知"]
  ]);
  const note = text => `<div class="diag-punt-quiet">${esc(text)}</div>`;
  const warnings = report => list(report?.warnings).map(note).join("");
  const dot = tone => `<i class="diag-dot${tone ? ` is-${tone}` : ""}" aria-hidden="true"></i>`;
  const card = (title, body, action = "") => `<article class="card diag-card">
    <div class="card-head"><h2>${esc(title)}</h2>${action}</div>${body}</article>`;
  const metricStrip = items => `<div class="diag-metric-strip">${items.map(([k, v, tone]) =>
    `<div class="diag-metric-cell"><span class="diag-metric-k">${esc(k)}</span><span class="diag-metric-v${tone ? ` is-${tone}` : ""}">${esc(v)}</span></div>`
  ).join("")}</div>`;
  const kvList = (items, single = false) => `<div class="diag-kv-list${single ? " is-single" : ""}">${items.map(([k, v, tone, withDot]) => {
    const valHtml = withDot ? `<span class="diag-status-inline">${dot(tone)}${esc(v)}</span>` : esc(v);
    return `<div class="diag-kv-row"><span class="diag-kv-k">${esc(k)}</span><span class="diag-kv-v${tone ? ` is-${tone}` : ""}">${valHtml}</span></div>`;
  }).join("")}</div>`;
  const flushTable = (headers, rows, numCols = new Set()) => `<div class="diag-table-wrap diag-compact diag-table-flush"><table class="diag-table tabular">
    <thead><tr>${headers.map((k, i) => `<th${numCols.has(i) ? ' class="diag-num"' : ""}>${esc(k)}</th>`).join("")}</tr></thead>
    <tbody>${rows.map(row => `<tr>${row.map((cell, i) => {
      const isObj = cell && typeof cell === "object" && "text" in cell;
      const cls = [numCols.has(i) ? "diag-num" : "", isObj && cell.cls ? cell.cls : ""].filter(Boolean).join(" ");
      return `<td${cls ? ` class="${cls}"` : ""}>${esc(isObj ? cell.text : cell)}</td>`;
    }).join("")}</tr>`).join("")}</tbody></table></div>`;
  const boolTone = (v, offTone = "warn") => typeof v === "boolean" ? (v ? "ok" : offTone) : "";
  const errCell = v => Number.isFinite(v) && v > 0 ? { text: num(v), cls: "diag-warn-text" } : num(v);
  const authTone = v => {
    if (v === "authenticated" || v === "authenticated_by_olt") return "ok";
    if (v === "failed" || v === "denied") return "err";
    if (v === "not_authenticated" || v === "unauthenticated" || v === "pending") return "warn";
    return "";
  };

  function time(ms, seconds = false) {
    if (!Number.isFinite(ms) || ms <= 0) return "--";
    const d = new Date(ms);
    if (!Number.isFinite(d.getTime())) return "--";
    const pad = n => String(n).padStart(2, "0");
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}` +
      (seconds ? `:${pad(d.getSeconds())}` : "");
  }

  // Never synthesize a rate across a reboot, a counter wrap or a sampling gap.
  function delta(points, key, seconds) {
    const end = points[points.length - 1];
    if (!Number.isFinite(end?.[key])) return "--";
    for (let i = points.length - 1; i > 0; i--) {
      const curr = points[i], prev = points[i - 1];
      const span = curr.at - prev.at;
      if (curr.reset || !Number.isFinite(prev[key]) || curr[key] < prev[key] || span <= 0 || span > 90) break;
      const elapsed = end.at - prev.at;
      if (elapsed > seconds + 45) break;
      if (elapsed >= seconds - 45) return num(end[key] - prev[key]);
    }
    return "--";
  }

  function trend(points, key, label, unit, color) {
    const values = points.map(p => p[key]).filter(Number.isFinite);
    const min = Math.min(...values), max = Math.max(...values);
    const first = points[0].at, last = points[points.length - 1];
    const current = Number.isFinite(last[key])
      ? `${last[key].toFixed(2)}<span class="onu-unit">${esc(unit)}</span>`
      : "--";
    let graph = '<div class="diag-k">等待连续样本</div>';
    if (values.length > 1 && last.at > first) {
      const segments = [];
      let cur = [], prev = null;
      for (const p of points) {
        if (!Number.isFinite(p[key])) {
          if (cur.length) segments.push(cur);
          cur = [];
          prev = null;
          continue;
        }
        const x = (p.at - first) / (last.at - first) * 300;
        const y = max === min ? 28 : 48 - (p[key] - min) / (max - min) * 42;
        const join = prev && !p.reset && p.at > prev.at && p.at - prev.at <= 90;
        if (!join && cur.length) {
          segments.push(cur);
          cur = [];
        }
        cur.push({ x, y });
        prev = p;
      }
      if (cur.length) segments.push(cur);
      const validSegs = segments.filter(s => s.length >= 2);
      if (validSegs.length) {
        const linePaths = [];
        const areaPaths = [];
        for (const seg of validSegs) {
          const lp = `M${seg[0].x.toFixed(1)} ${seg[0].y.toFixed(1)}` +
            seg.slice(1).map(pt => `L${pt.x.toFixed(1)} ${pt.y.toFixed(1)}`).join("");
          linePaths.push(lp);
          areaPaths.push(`${lp}L${seg[seg.length - 1].x.toFixed(1)} 56L${seg[0].x.toFixed(1)} 56Z`);
        }
        graph = `<svg viewBox="0 0 300 56" preserveAspectRatio="none" role="img" aria-label="${esc(label)}趋势">
          <defs><linearGradient id="onuGrad-${key}" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="var(--${color})" stop-opacity="0.18"/>
            <stop offset="100%" stop-color="var(--${color})" stop-opacity="0.01"/>
          </linearGradient></defs>
          <g class="chart-grid"><line x1="0" y1="28" x2="300" y2="28"/></g>
          <path d="${areaPaths.join(" ")}" fill="url(#onuGrad-${key})"/>
          <path d="${linePaths.join(" ")}" fill="none" stroke="var(--${color})" stroke-width="1.8" stroke-linejoin="round" vector-effect="non-scaling-stroke"/>
        </svg>`;
      }
    }
    return `<div class="onu-trend-col"><div class="onu-reading"><span class="diag-k">${esc(label)}</span>` +
      `<span class="onu-val">${current}</span></div>${graph}` +
      `<span class="onu-range">${values.length ? `最低 ${min.toFixed(2)} · 最高 ${max.toFixed(2)} ${esc(unit)}` : "暂无有效样本"}</span></div>`;
  }

  function trends(history) {
    const points = list(history).filter(p => Number.isFinite(p?.at));
    if (!points.length) {
      return card("光功率与模块温度 · 24h 趋势", '<div class="diag-empty">等待控制台首次采样</div>');
    }
    const range = `${time(points[0].at * 1000)} 至 ${time(points[points.length - 1].at * 1000)}`;
    return card("光功率与模块温度 · 24h 趋势", `<div class="onu-trends">
      ${trend(points, "rx", "接收光功率", "dBm", "accent")}
      ${trend(points, "tx", "发送光功率", "dBm", "ok")}
      ${trend(points, "temp", "模块温度", "°C", "warn")}
      </div>`, `<span class="diag-k tabular">${esc(range)} · 每分钟采样</span>`);
  }

  function fecCard(onu, history) {
    const points = list(history).filter(p => Number.isFinite(p?.at));
    const e = onu?.epon || {}, d = onu?.driver || {};
    const isEPON = /epon/i.test(onu?.mode || "") || Object.keys(e).length > 0;
    if (isEPON) {
      return card("链路纠错与错误增量", metricStrip([
        ["下行 / 上行 FEC", `${yes(e.fec_rx_en, "开", "关")} / ${yes(e.fec_tx_en, "开", "关")}`],
        ["FEC 正常块", num(e.fec_ok_blocks)],
        ["L1 / L2 恢复", pair(e.l1_recov_cnt, e.l2_recov_cnt)],
        ["硬件中断", num(d.irq_cnt)]
      ]) + flushTable(["错误统计", "当前计数", "近 5 分钟增量", "近 1 小时增量"], [
        ["FEC 已纠正码字", e.fec_corr_cwds, "corr"], ["FEC 不可纠正块", e.fec_uncorr_blks, "uncorr"],
        ["CRC32 错误", e.rx_crc32_errs, "crc"], ["EOP 错误", e.eop_err_cnt, "eop"]
      ].map(([label, value, key]) => [label, errCell(value), delta(points, key, 300), delta(points, key, 3600)]), new Set([1, 2, 3])) +
        '<div class="diag-card-note">增量按最近一次定时采样计算。样本不足、计数重置或采集中断时显示 --。</div>');
    }
    if (Object.keys(d).length) {
      return card("链路纠错与错误增量", metricStrip([
        ["FIFO 恢复", num(d.fifo_recoveries)], ["OMCI FIFO 恢复", num(d.omci_fifo_recoveries)],
        ["O5 停滞恢复", num(d.o5_stall_recoveries)], ["硬件中断", num(d.irq_cnt)]
      ]));
    }
    return card("链路纠错与错误增量", '<div class="diag-empty">暂无链路纠错与恢复统计</div>');
  }

  function protocol(onu, frames) {
    const e = onu?.epon || {}, p = onu?.pond || {}, d = onu?.driver || {};
    const isEPON = /epon/i.test(onu?.mode || "") || Object.keys(e).length > 0;
    const hasDriver = Object.keys(d).length > 0 || Object.keys(p).length > 0;
    let topHtml = "";
    const oamCard = () => card("OAM 认证与守护进程", kvList([
      ["协议发现", yes(p.oam_discovery_complete, "已完成", "等待中"), boolTone(p.oam_discovery_complete), true],
      ["CTC 版本", p.oam_ctc_supported === false ? "不支持" : p.oam_ctc_version],
      ["认证状态", authStates.get(p.authentication_meaning), authTone(p.authentication_meaning), true],
      ["业务就绪", yes(d.service_ready, "是", "否"), boolTone(d.service_ready), true],
      ["OAM 收 / 发", pair(e.rx_oam_cnt, e.tx_oam_cnt)],
      ["守护进程收 / 发", pair(p.rx_messages, p.tx_messages)],
      ["解析错误", num(p.parse_errors), Number.isFinite(p.parse_errors) && p.parse_errors > 0 ? "warn" : ""],
      ["三重搅动", yes(e.churning_active)]
    ]));
    if (isEPON) {
      const mpcpCard = card("MPCP 注册与调度", kvList([
        ["下行同步", yes(e.ds_sync, "已同步", "未同步"), boolTone(e.ds_sync), true],
        ["注册状态", yes(e.registered, "已注册", "未注册"), boolTone(e.registered), true],
        ["LLID", e.registered && Number.isFinite(e.assigned_llid) && e.assigned_llid !== 65535 ? String(e.assigned_llid) : "--"],
        ["发现 / 常规 GATE", pair(e.mpcp_rx_disgate, e.mpcp_rx_norgate)],
        ["注册请求 / 接收", pair(e.mpcp_tx_reg_req, e.mpcp_rx_register)],
        ["注册确认 ACK", num(e.mpcp_tx_reg_ack)],
        ["上行 REPORT", num(e.mpcp_tx_report)],
        ["拒绝 / 注销", pair(e.mpcp_nack_cnt, e.mpcp_dereg_cnt)]
      ]));
      topHtml = `<div class="diag-bento">${mpcpCard}${oamCard()}</div>`;
    } else if (hasDriver) {
      const ploamCard = card("PLOAM 与 OMCI", kvList([
        ["PLOAM 收 / 发", pair(d.ploam_rx_cnt, d.ploam_tx_cnt)],
        ["OMCI 收 / 发", pair(d.omci_rx_cnt, d.omci_tx_cnt)],
        ["去激活 / 禁用 SN", pair(d.deactivate_cnt, d.disable_sn_cnt)],
        ["硬件中断", num(d.irq_cnt)]
      ]));
      topHtml = `<div class="diag-bento">${ploamCard}${oamCard()}</div>`;
    } else {
      topHtml = card("协议与认证状态", '<div class="diag-empty">暂无 ONU 协议与驱动状态数据，请点击「刷新」读取设备状态</div>');
    }

    const events = list(onu?.events);
    const eventsCard = card("光口事件", events.length ? flushTable(["序号", "时间", "类型", "事件摘要"], events.map(ev =>
      [ev.sequence, time(ev.timestamp_ms, true), eventKinds.get(ev.kind) || ev.kind, ev.summary]), new Set([0])) +
      '<div class="diag-card-note">按序号倒序展示，开机校时前的时间可能不准确。</div>' : '<div class="diag-empty">暂无光口事件</div>');

    const rows = list(frames?.frames);
    const capture = '<button type="button" id="diagCapture" class="btn btn-sm btn-ghost">' +
      (frames ? "重新读取" : "读取快照") + "</button>";
    const protoNames = new Map([["epon_oam", "EPON OAM"], ["omci", "OMCI"], ["unknown", "未知"]]);
    const framesCard = card("OAM / OMCI 报文快照", warnings(frames) + (rows.length ?
      `<div class="diag-card-note">累计捕获 ${num(frames.total_captured)} 条 · 本次读取 ${rows.length} 条</div>` +
      flushTable(["启动后（秒）", "方向", "协议", "长度（B）", "报文摘要"], rows.map(f => [
        Number.isFinite(f.mono_ns) ? (f.mono_ns / 1e9).toFixed(3) : "--",
        f.dir, protoNames.get(f.protocol) || f.protocol, num(f.len), f.summary
      ]), new Set([0, 3])) : `<div class="diag-empty">${frames ? "暂无报文" : "按需读取最近 32 条报文，仅显示脱敏摘要。"}</div>`), capture);

    return `${warnings(onu)}${topHtml}<div class="diag-bento">${eventsCard}${framesCard}</div>`;
  }

  function ports(onu) {
    const items = list(onu?.ports);
    return card("物理接口错误与丢弃", items.length ? flushTable(
      ["接口", "接收错误", "发送错误", "接收丢弃", "发送丢弃"],
      items.map(p => [p.name, errCell(p.rx_errors), errCell(p.tx_errors), errCell(p.rx_dropped), errCell(p.tx_dropped)]),
      new Set([1, 2, 3, 4])
    ) : '<div class="diag-empty">未取得接口计数</div>');
  }

  window.onuView = { trends, fecCard, protocol, ports, warnings };
})();
