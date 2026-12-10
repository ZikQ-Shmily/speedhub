(function () {
  'use strict';

  const state = {
    authenticated: false,
    username: '',
    activeTab: 'overview',
    stats: { total_nodes: 0, online_nodes: 0, avg_download: 0, avg_upload: 0, avg_ping: 0, total_results: 0 },
    nodes: [],
    activeTasks: [],
    activeUpdates: [],
    serverVersion: '',
    results: [],
    enrollmentToken: null,
    publicUrl: window.location.origin,
    chartMetric: 'download',
    chartNodeFilter: 'all',
    nodeSearch: '',
    nodeGroupFilter: 'all',
    nodeOSFilter: 'all',
    nodeISPFilter: 'all',
    resultNodeFilter: '',
    selectedNodeIds: new Set(),
    modalSelectedIds: new Set(),
    deploy: {
      nodeName: 'Linux-Node-01',
      groupName: '默认分组',
      withOokla: true,
      useSudo: false
    },
    sse: null,
    lastRawJson: ''
  };

  const navItems = [
    { id: 'overview', label: '总览大盘', subtitle: '实时监控已接入的 Linux / OpenWrt 节点状态、出口归属与带宽测速', icon: '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>' },
    { id: 'nodes', label: '节点管理', subtitle: '自动探测公网单/双出口 IP、地区与运营商，支持单台与批量测速', icon: '<rect x="2" y="4" width="20" height="6" rx="2"/><rect x="2" y="14" width="20" height="6" rx="2"/><line x1="6" y1="7" x2="6.01" y2="7"/><line x1="6" y1="17" x2="6.01" y2="17"/>' },
    { id: 'results', label: '测速记录', subtitle: '查看所有节点回传的历史测速结果及原始 Ookla JSON 报文', icon: '<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/><line x1="8" y1="13" x2="16" y2="13"/><line x1="8" y1="17" x2="14" y2="17"/>' },
    { id: 'deploy', label: '节点接入', subtitle: '一键生成通用接入脚本（自动适配 Linux systemd/OpenRC 与 OpenWrt procd，并安装 Ookla CLI）', icon: '<polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/>' }
  ];

  const assetPrefixMeta = document.querySelector('meta[name="speedhub-asset-prefix"]');
  const rawAssetPrefix = assetPrefixMeta ? assetPrefixMeta.getAttribute('content') : '';
  const assetPrefix = (rawAssetPrefix && rawAssetPrefix !== '__ASSET_PREFIX__') ? rawAssetPrefix.replace(/\/+$/, '') : '';

  const carrierMeta = {
    ct: { name: '中国电信', icon: `${assetPrefix}/icons/isp-ct.png`, cls: 'isp-ct', activeCls: 'active-ct' },
    cm: { name: '中国移动', icon: `${assetPrefix}/icons/isp-cm.png`, cls: 'isp-cm', activeCls: 'active-cm' },
    cu: { name: '中国联通', icon: `${assetPrefix}/icons/isp-cu.png`, cls: 'isp-cu', activeCls: 'active-cu' },
    os: { name: '海外 / 云商', icon: `${assetPrefix}/icons/isp-os.svg`, cls: 'isp-os', activeCls: 'active-os' }
  };

  const carrierBrandIcons = {
    cht:     { icon: `${assetPrefix}/icons/isp-cht.png`,     cls: 'isp-cht',     imgCls: 'isp-icon isp-icon-lift',          w: 15, h: 15 },
    singtel: { icon: `${assetPrefix}/icons/isp-singtel.png`, cls: 'isp-singtel', imgCls: 'isp-icon-wide isp-icon-darkchip', w: 25, h: 15 },
    verizon: { icon: `${assetPrefix}/icons/isp-verizon.png`, cls: 'isp-verizon', imgCls: 'isp-icon-wide isp-icon-darkchip', w: 54, h: 14 },
    orange:  { icon: `${assetPrefix}/icons/isp-orange.png`,  cls: 'isp-orange',  imgCls: 'isp-icon',                        w: 15, h: 15 },
    telstra: { icon: `${assetPrefix}/icons/isp-telstra.png`, cls: 'isp-telstra', imgCls: 'isp-icon isp-icon-lift',          w: 15, h: 15 },
    att:     { icon: `${assetPrefix}/icons/isp-att.png`,     cls: 'isp-att',     imgCls: 'isp-icon',                        w: 15, h: 15 },
    ntt:     { icon: `${assetPrefix}/icons/isp-ntt.png`,     cls: 'isp-ntt',     imgCls: 'isp-icon isp-icon-lift',          w: 15, h: 15 },
    aliyun:  { icon: `${assetPrefix}/icons/isp-aliyun.png`,  cls: 'isp-aliyun',  imgCls: 'isp-icon-wide',                   w: 22, h: 14 },
    dmit:    { icon: `${assetPrefix}/icons/isp-dmit.png`,    cls: 'isp-dmit',    imgCls: 'isp-icon',                        w: 15, h: 15 },
    oracle:  { icon: `${assetPrefix}/icons/isp-oracle.png`,  cls: 'isp-oracle',  imgCls: 'isp-icon-wide',                   w: 22, h: 14 },
    netlab:  { icon: `${assetPrefix}/icons/isp-netlab.png`,  cls: 'isp-netlab',  imgCls: 'isp-icon-wide isp-icon-invert',   w: 42, h: 13 }
  };

  const chartColors = ['var(--chart-1)', 'var(--chart-2)', 'var(--chart-3)', 'var(--chart-4)', 'var(--chart-5)', 'var(--chart-6)'];

  // ========================
  // Helpers
  // ========================
  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  function fmtNum(v, digits) {
    const n = Number(v || 0);
    return isFinite(n) ? n.toFixed(digits == null ? 1 : digits) : '0.0';
  }

  function fmtTime(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return iso;
    const pad = x => String(x).padStart(2, '0');
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  }

  function fmtCompactTime(iso) {
    if (!iso) return '-';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return iso;
    const pad = x => String(x).padStart(2, '0');
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
  }

  function fmtShortTime(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '';
    const pad = x => String(x).padStart(2, '0');
    return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  }

  function fmtUptime(sec) {
    if (!sec || sec <= 0) return '-';
    const days = Math.floor(sec / 86400);
    const hours = Math.floor((sec % 86400) / 3600);
    const mins = Math.floor((sec % 3600) / 60);
    if (days > 0) return `${days}天 ${hours}时`;
    if (hours > 0) return `${hours}时 ${mins}分`;
    return `${mins}分钟`;
  }

  // Strip verbose OpenWrt build hash suffixes (e.g. "OpenWrt 24.10.4 r28959-29397011cc" -> "OpenWrt 24.10.4")
  function cleanOSLabel(osInfo, osType) {
    const raw = (osInfo || '').trim();
    if (!raw) return osType === 'openwrt' ? 'OpenWrt' : 'Linux';
    return raw.replace(/\s+r\d+-[0-9a-fA-F]+.*$/, '').trim();
  }

  function inferISPCode(ispName, code) {
    if (code && carrierMeta[code]) return code;
    const s = (ispName || '').toLowerCase();
    if (s.includes('chunghwa') || s.includes('hinet') || s.includes('中华电信') || s.includes('台湾') || s.includes('香港')) return 'os';
    if (s.includes('中国电信') || s.includes('china telecom') || s.includes('chinatelecom') || s.includes('chinanet')) return 'ct';
    if (s.includes('中国移动') || s.includes('china mobile') || s.includes('chinamobile') || s.includes('cmcc') || s.includes('cmnet')) return 'cm';
    if (s.includes('中国联通') || s.includes('china unicom') || s.includes('chinaunicom') || s.includes('cncgroup') || s.includes('china169')) return 'cu';
    return 'os';
  }

  function resolveISPVisual(ispName, ispCode) {
    const s = (ispName || '').toLowerCase();
    if (s.includes('中华电信') || s.includes('chunghwa') || s.includes('hinet')) return carrierBrandIcons.cht;
    if (s.includes('singtel') || s.includes('singapore telecom')) return carrierBrandIcons.singtel;
    if (s.includes('verizon')) return carrierBrandIcons.verizon;
    if (/\borange\b/.test(s) || s.includes('france telecom')) return carrierBrandIcons.orange;
    if (s.includes('telstra')) return carrierBrandIcons.telstra;
    if (s.includes('at&t') || s.includes('att services') || s.includes('att mobility')) return carrierBrandIcons.att;
    if (/\bntt\b/.test(s) || s.includes('nippon telegraph')) return carrierBrandIcons.ntt;
    if (s.includes('阿里云') || s.includes('alibaba') || s.includes('aliyun') || s.includes('alicloud')) return carrierBrandIcons.aliyun;
    if (/\bdmit\b/.test(s)) return carrierBrandIcons.dmit;
    if (/\boracle\b/.test(s) || s.includes('甲骨文')) return carrierBrandIcons.oracle;
    if (s.includes('netlab')) return carrierBrandIcons.netlab;
    const code = inferISPCode(ispName, ispCode);
    const meta = carrierMeta[code] || carrierMeta.os;
    return { icon: meta.icon, cls: meta.cls, imgCls: 'isp-icon', w: 15, h: 15 };
  }

  function ispBadgeHtml(ispName, ispCode) {
    const code = inferISPCode(ispName, ispCode);
    const meta = carrierMeta[code] || carrierMeta.os;
    const vis = resolveISPVisual(ispName, ispCode);
    const label = (ispName || '').trim() || meta.name;
    return `<span class="isp-badge ${vis.cls}"><img src="${vis.icon}" alt="${esc(label)}" class="${vis.imgCls}" width="${vis.w}" height="${vis.h}" /><span>${esc(label)}</span></span>`;
  }

  function findIfaceByPublicIP(node, ip) {
    if (!ip || !node || !Array.isArray(node.interfaces)) return '';
    const hit = node.interfaces.find(i => i.public_ip && i.public_ip === ip);
    return hit ? hit.name : '';
  }

  function renderEgressBlockHtml(node, tableMode) {
    const hasPub = Boolean(node.public_ip);
    const hasProxy = Boolean(node.proxy_ip && node.proxy_ip !== node.public_ip);
    if (!hasPub) {
      return '<span class="muted">上线后自动探测公网出口...</span>';
    }
    const pubIface = findIfaceByPublicIP(node, node.public_ip);
    const proxyIface = findIfaceByPublicIP(node, node.proxy_ip);
    const directLabel = pubIface || '直连';
    const proxyLabel = proxyIface || '代理';
    const rowCls = tableMode ? 'egress-row-grid' : 'egress-row';
    const showDirectTag = tableMode || hasProxy || Boolean(pubIface);

    const directRow = `
      <div class="${rowCls}">
        ${showDirectTag ? `<span class="tag mono egress-iface" title="${esc(directLabel)}">${esc(directLabel)}</span>` : ''}
        <button type="button" class="ip-btn mono egress-ip" data-copy-ip="${esc(node.public_ip)}" title="点击复制出口 IP">${esc(node.public_ip)}</button>
        <span class="muted egress-region" title="${esc(node.public_region || '')}">${esc(node.public_region || '-')}</span>
        <span class="egress-isp">${node.public_isp || node.public_isp_code ? ispBadgeHtml(node.public_isp, node.public_isp_code) : ''}</span>
      </div>
    `;
    if (!hasProxy) return `<div class="egress-stack">${directRow}</div>`;
    const proxyRow = `
      <div class="${rowCls} egress-row-proxy">
        <span class="tag-warn mono egress-iface" title="${esc(proxyLabel)}">${esc(proxyLabel)}</span>
        <button type="button" class="ip-btn mono egress-ip" data-copy-ip="${esc(node.proxy_ip)}" title="点击复制代理出口 IP">${esc(node.proxy_ip)}</button>
        <span class="muted egress-region" title="${esc(node.proxy_region || '')}">${esc(node.proxy_region || '-')}</span>
        <span class="egress-isp">${node.proxy_isp || node.proxy_isp_code ? ispBadgeHtml(node.proxy_isp, node.proxy_isp_code) : ''}</span>
      </div>
    `;
    return `<div class="egress-stack">${directRow}${proxyRow}</div>`;
  }

  function renderInterfacesCellHtml(node) {
    const ifaces = (node.interfaces || []).slice(0, 4);
    if (ifaces.length === 0) {
      return `<div class="mono muted">${esc(node.wan_ip || '-')}</div>`;
    }
    return `
      <div class="iface-list">
        ${ifaces.map(i => `
          <div class="iface-row">
            <span class="tag mono egress-iface" title="${esc(i.name)}">${esc(i.name)}</span>
            <span class="mono muted">${esc(i.ip || '-')}</span>
          </div>
        `).join('')}
      </div>
    `;
  }

  function engineName(e) {
    return e === 'http_direct' ? 'VPS 直连' : 'Ookla';
  }

  function phaseLabel(p) {
    const map = { init: '初始化连接', ping: '延迟探测', download: '下行测速', upload: '上行测速' };
    return map[p] || p || '执行中';
  }

  // Strip Ookla CLI EULA/GDPR license notice banner from legacy or verbose error messages.
  function summarizeErrorMsg(raw, status) {
    let s = String(raw || '').trim();
    if (!s) return status === 'timeout' ? '测速超时' : (status || '测速失败');
    // Remove "====...====" Ookla license/GDPR block when present
    s = s.replace(/={10,}[\s\S]*?(?:accept-(?:license|gdpr)|speedtest\.net\/about\/privacy)[\s\S]*?(?:={10,}|(?=\[error\]|\[warning\]|Error:|$))/gi, ' ');
    s = s.replace(/={5,}/g, ' ').replace(/\s+/g, ' ').trim();
    // Prefer explicit [error] segment if present
    const errMatch = s.match(/\[error\]\s*(.+)$/i);
    if (errMatch && errMatch[1]) {
      s = errMatch[1].trim();
    }
    if (!s) return status === 'timeout' ? 'Ookla 测速超时' : 'Ookla 测速失败（点击查看详情）';
    return s;
  }

  function toast(msg, kind) {
    const el = document.createElement('div');
    el.className = 'toast';
    const color = kind === 'ok' ? 'var(--success)' : kind === 'err' ? 'var(--error)' : kind === 'warn' ? 'var(--warning)' : 'var(--primary)';
    el.innerHTML = `<span class="dot" style="color:${color}"></span><span>${esc(msg)}</span>`;
    document.getElementById('toast-stack').appendChild(el);
    setTimeout(() => {
      el.style.opacity = '0';
      el.style.transition = 'opacity 0.25s';
      setTimeout(() => el.remove(), 260);
    }, 3400);
  }

  async function copyText(text, successMsg) {
    try {
      await navigator.clipboard.writeText(text);
      toast(successMsg || '已复制到剪贴板', 'ok');
    } catch (_) {
      const ta = document.createElement('textarea');
      ta.value = text;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
      toast(successMsg || '已复制到剪贴板', 'ok');
    }
  }

  async function api(path, opts) {
    const res = await fetch(path, Object.assign({
      headers: { 'Content-Type': 'application/json' },
      credentials: 'same-origin'
    }, opts || {}));
    const data = await res.json().catch(() => ({}));
    if (res.status === 401 && path !== '/api/v1/auth/login') {
      showLogin();
      throw new Error('登录已失效，请重新登录');
    }
    if (!res.ok) {
      throw new Error(data.error || `请求失败 (${res.status})`);
    }
    return data;
  }

  // ========================
  // Theme (Default White Light) & Auth
  // ========================
  const sunIconSvg = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/></svg>';
  const moonIconSvg = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg>';

  function applyTheme(theme) {
    document.documentElement.setAttribute('data-theme', theme);
    const isDark = theme === 'dark';
    const lbl = document.getElementById('theme-toggle-label');
    if (lbl) lbl.textContent = isDark ? 'Light' : 'Dark';
    const icon = document.getElementById('theme-toggle-icon');
    if (icon) icon.innerHTML = isDark ? sunIconSvg : moonIconSvg;
    const btn = document.getElementById('theme-toggle-btn');
    if (btn) btn.title = isDark ? 'Switch to Light theme' : 'Switch to Dark theme';
  }

  function initTheme() {
    const saved = localStorage.getItem('speedhub_theme') || 'light';
    applyTheme(saved);
  }

  function toggleTheme() {
    const cur = document.documentElement.getAttribute('data-theme') || 'light';
    const next = cur === 'dark' ? 'light' : 'dark';
    applyTheme(next);
    localStorage.setItem('speedhub_theme', next);
  }

  function showLogin() {
    state.authenticated = false;
    closeSSE();
    document.getElementById('app-view').classList.add('hidden');
    document.getElementById('login-view').classList.remove('hidden');
  }

  async function showApp() {
    state.authenticated = true;
    document.getElementById('login-view').classList.add('hidden');
    document.getElementById('app-view').classList.remove('hidden');
    await loadOverview();
    connectSSE();
  }

  async function checkAuth() {
    try {
      const me = await api('/api/v1/auth/me');
      if (me.authenticated) {
        state.username = me.username;
        await showApp();
        return;
      }
    } catch (_) {}
    showLogin();
  }

  // ========================
  // Data Loading & SSE
  // ========================
  async function loadOverview() {
    try {
      const data = await api('/api/v1/overview');
      state.stats = data.stats || state.stats;
      state.nodes = data.nodes || [];
      state.activeTasks = data.active_tasks || [];
      state.activeUpdates = data.active_updates || [];
      state.serverVersion = data.server_version || '';
      state.results = data.results || [];
      state.enrollmentToken = data.enrollment_token || null;
      if (data.public_url) state.publicUrl = data.public_url;
      renderAll();
    } catch (err) {
      toast(err.message, 'err');
    }
  }

  function closeSSE() {
    if (state.sse) {
      state.sse.close();
      state.sse = null;
    }
  }

  function setSSEIndicator(ok) {
    const el = document.getElementById('sse-indicator');
    if (!el) return;
    el.className = `status-inline ${ok ? 'ok' : 'err'}`;
    el.innerHTML = `<span class="dot ${ok ? 'pulse' : ''}"></span>${ok ? 'SSE 已连接' : 'SSE 重连中'}`;
  }

  function connectSSE() {
    closeSSE();
    const es = new EventSource('/api/v1/events');
    state.sse = es;
    es.onopen = () => setSSEIndicator(true);
    es.onerror = () => setSSEIndicator(false);
    es.onmessage = ev => {
      try {
        const msg = JSON.parse(ev.data);
        handleSSEEvent(msg.event, msg.data);
      } catch (_) {}
    };
  }

  function handleSSEEvent(event, data) {
    if (event === 'init') {
      state.activeTasks = (data && data.active_tasks) || [];
      state.activeUpdates = (data && data.active_updates) || [];
      renderLiveRunner();
      return;
    }
    if (event === 'node.registered') {
      toast(`新节点已接入：${data.name || data.node_id}`, 'ok');
      loadOverview();
      return;
    }
    if (event === 'node.status') {
      const node = state.nodes.find(n => n.id === data.node_id);
      if (node) {
        node.status = data.status;
        recomputeStats();
        renderAll();
      } else {
        loadOverview();
      }
      return;
    }
    if (event === 'node.egress') {
      const node = state.nodes.find(n => n.id === data.node_id);
      if (node) {
        node.public_ip = data.public_ip || '';
        node.public_region = data.public_region || '';
        node.public_isp = data.public_isp || '';
        node.public_isp_code = data.public_isp_code || '';
        node.proxy_ip = data.proxy_ip || '';
        node.proxy_region = data.proxy_region || '';
        node.proxy_isp = data.proxy_isp || '';
        node.proxy_isp_code = data.proxy_isp_code || '';
        node.egress_updated_at = data.egress_updated_at || '';
        if (state.activeTab === 'nodes') {
          updateCarrierCardsDom();
          updateNodesTableBody();
        } else if (state.activeTab === 'overview') {
          renderMain();
        }
      }
      return;
    }
    if (event === 'node.heartbeat') {
      const node = state.nodes.find(n => n.id === data.node_id);
      if (node) {
        node.status = 'online';
        if (data.os_type) node.os_type = data.os_type;
        if (data.os_info) node.os_info = data.os_info;
        if (data.agent_version) node.agent_version = data.agent_version;
        if (data.agent_sha256) node.agent_sha256 = data.agent_sha256;
        if (data.latest_sha256) node.latest_sha256 = data.latest_sha256;
        if (typeof data.update_available === 'boolean') node.update_available = data.update_available;
        node.cpu_pct = data.cpu_pct;
        node.mem_pct = data.mem_pct;
        node.uptime_sec = data.uptime_sec;
        node.has_ookla = data.has_ookla;
        if (data.wan_ip) node.wan_ip = data.wan_ip;
        if (data.interfaces) node.interfaces = data.interfaces;
        if (state.activeTab === 'nodes') updateNodesTableBody();
      }
      return;
    }
    if (event === 'speedtest.started' || event === 'speedtest.progress') {
      const idx = state.activeTasks.findIndex(t => t.node_id === data.node_id);
      if (idx >= 0) state.activeTasks[idx] = data;
      else state.activeTasks.push(data);
      renderLiveRunner();
      if (event === 'speedtest.started') renderMain();
      return;
    }
    if (event === 'speedtest.result') {
      state.activeTasks = state.activeTasks.filter(t => t.node_id !== data.node_id);
      if (data.status === 'success') {
        toast(`${data.node_name} 测速完成：↓ ${fmtNum(data.download_mbps)}M / ↑ ${fmtNum(data.upload_mbps)}M (${fmtNum(data.ping_ms)}ms)`, 'ok');
      } else {
        toast(`${data.node_name} 测速失败：${data.error_msg || data.status}`, 'err');
      }
      loadOverview();
      return;
    }
    if (event === 'speedtest.failed') {
      state.activeTasks = state.activeTasks.filter(t => t.node_id !== data.node_id);
      toast(data.error || '测速任务异常终止', 'err');
      loadOverview();
      return;
    }
    if (event === 'agent.update_progress') {
      const idx = state.activeUpdates.findIndex(u => u.node_id === data.node_id);
      if (idx >= 0) state.activeUpdates[idx] = data;
      else state.activeUpdates.push(data);
      renderLiveRunner();
      if (state.activeTab === 'nodes') updateNodesTableBody();
      return;
    }
    if (event === 'agent.update_done') {
      state.activeUpdates = state.activeUpdates.filter(u => u.node_id !== data.node_id);
      toast(`${data.node_name || data.node_id} Agent 已更新至最新版本并重连上线`, 'ok');
      loadOverview();
      return;
    }
    if (event === 'agent.update_failed') {
      state.activeUpdates = state.activeUpdates.filter(u => u.node_id !== data.node_id);
      toast(`${data.node_name || data.node_id} 更新失败：${data.error || '未知错误'}`, 'err');
      renderLiveRunner();
      renderMain();
    }
  }

  function recomputeStats() {
    let online = 0, measured = 0, sDown = 0, sUp = 0, sPing = 0;
    state.nodes.forEach(n => {
      if (n.status === 'online') {
        online++;
        if (n.latest_result && n.latest_result.status === 'success') {
          sDown += n.latest_result.download_mbps;
          sUp += n.latest_result.upload_mbps;
          sPing += n.latest_result.ping_ms;
          measured++;
        }
      }
    });
    state.stats.total_nodes = state.nodes.length;
    state.stats.online_nodes = online;
    state.stats.avg_download = measured ? sDown / measured : 0;
    state.stats.avg_upload = measured ? sUp / measured : 0;
    state.stats.avg_ping = measured ? sPing / measured : 0;
  }

  // ========================
  // Render Core
  // ========================
  function isNodeTesting(nodeId) {
    return state.activeTasks.some(t => t.node_id === nodeId);
  }

  function getNodeUpdate(nodeId) {
    return state.activeUpdates.find(u => u.node_id === nodeId) || null;
  }

  function versionTagHtml(node) {
    const upd = getNodeUpdate(node.id);
    if (upd) {
      return `<span class="tag-primary mono">更新中 ${Math.round(upd.progress_pct || 0)}%</span>`;
    }
    if (!node.latest_sha256) {
      return '';
    }
    if (!node.update_available) {
      return '<span class="tag-ok mono">latest</span>';
    }
    if (node.status === 'online') {
      return `<button type="button" class="tag-update" data-update-node="${esc(node.id)}" title="点击远程更新该节点 Agent">↑ 可更新</button>`;
    }
    return '<span class="tag">待更新</span>';
  }

  function osBadgeHtml(node) {
    if (node.os_type === 'openwrt') {
      return '<span class="tag mono" style="color:var(--chart-6);border-color:color-mix(in srgb, var(--chart-6) 35%, transparent)">OpenWrt</span>';
    }
    return '<span class="tag mono" style="color:var(--chart-4);border-color:color-mix(in srgb, var(--chart-4) 35%, transparent)">Linux</span>';
  }

  function statusBadgeHtml(node) {
    if (isNodeTesting(node.id)) {
      return '<span class="pill pill-primary"><span class="dot pulse"></span>测速中</span>';
    }
    if (node.status === 'online') {
      return '<span class="pill pill-ok"><span class="dot"></span>在线</span>';
    }
    return '<span class="pill pill-err"><span class="dot"></span>离线</span>';
  }

  function renderNav() {
    const dNav = document.getElementById('desktop-nav');
    const mNav = document.getElementById('mobile-nav');
    const onlineCount = state.nodes.filter(n => n.status === 'online').length;
    document.getElementById('sidebar-online-count').textContent = `${onlineCount} / ${state.nodes.length}`;

    dNav.innerHTML = navItems.map(item => `
      <button type="button" class="nav-btn ${state.activeTab === item.id ? 'active' : ''}" data-tab="${item.id}">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${item.icon}</svg>
        <span>${item.label}</span>
        ${item.id === 'nodes' ? `<span class="nav-count mono">${onlineCount}/${state.nodes.length}</span>` : ''}
      </button>
    `).join('');

    mNav.innerHTML = navItems.map(item => `
      <button type="button" class="nav-btn ${state.activeTab === item.id ? 'active' : ''}" style="width:auto;padding:6px 11px;gap:6px" data-tab="${item.id}">
        <span>${item.label}</span>
        ${item.id === 'nodes' ? `<span class="nav-count mono" style="margin-left:0">${onlineCount}/${state.nodes.length}</span>` : ''}
      </button>
    `).join('');

    const active = navItems.find(i => i.id === state.activeTab) || navItems[0];
    document.getElementById('page-title').textContent = active.label;
    document.getElementById('page-subtitle').textContent = active.subtitle;
  }

  function renderLiveRunner() {
    const container = document.getElementById('live-runner');
    if (state.activeTasks.length === 0 && state.activeUpdates.length === 0) {
      container.classList.add('hidden');
      container.innerHTML = '';
      return;
    }
    container.classList.remove('hidden');
    let html = '';

    if (state.activeUpdates.length > 0) {
      html += `
        <div class="live-box" style="margin-bottom:${state.activeTasks.length > 0 ? '12px' : '0'}">
          <div class="sidebar-card-row">
            <div class="status-inline" style="color:var(--primary)">
              <span class="dot pulse"></span>
              <span>正在远程更新 Agent（${state.activeUpdates.length} 台进行中）</span>
            </div>
            <span class="muted mono" style="font-size:12px">SHA-256 校验 · 热替换重连</span>
          </div>
          <div class="live-grid">
            ${state.activeUpdates.map(u => `
              <div class="live-item">
                <div class="sidebar-card-row">
                  <strong>${esc(u.node_name)} <span class="muted mono" style="font-weight:400">(${esc(u.arch || '')})</span></strong>
                  <span class="mono" style="color:var(--primary);font-weight:700">${Math.round(u.progress_pct || 0)}%</span>
                </div>
                <div class="progress-track">
                  <div class="progress-fill" style="width:${Math.min(100, Math.max(5, Number(u.progress_pct || 0)))}%"></div>
                </div>
                <div class="sidebar-card-row muted">
                  <span>${esc(u.message || u.phase || '更新中...')}</span>
                </div>
              </div>
            `).join('')}
          </div>
        </div>
      `;
    }

    if (state.activeTasks.length > 0) {
      html += `
        <div class="live-box">
          <div class="sidebar-card-row">
            <div class="status-inline" style="color:var(--primary)">
              <span class="dot pulse"></span>
              <span>正在执行测速指令（${state.activeTasks.length} 台节点进行中）</span>
            </div>
            <span class="muted mono" style="font-size:12px">WSS 实时进度流</span>
          </div>
          <div class="live-grid">
            ${state.activeTasks.map(t => {
              const readout = t.phase === 'download'
                ? `↓ ${fmtNum(t.current_mbps)} Mbps`
                : t.phase === 'upload'
                  ? `↑ ${fmtNum(t.current_mbps)} Mbps`
                  : t.ping_ms > 0
                    ? `${fmtNum(t.ping_ms)} ms`
                    : phaseLabel(t.phase);
              return `
                <div class="live-item">
                  <div class="sidebar-card-row">
                    <strong>${esc(t.node_name)} <span class="muted" style="font-weight:400">(${engineName(t.engine)}${t.interface ? ' · ' + esc(t.interface) : ''})</span></strong>
                    <span class="mono" style="color:var(--primary);font-weight:700">${esc(readout)}</span>
                  </div>
                  <div class="progress-track">
                    <div class="progress-fill" style="width:${Math.min(100, Math.max(3, Number(t.progress_pct || 0)))}%"></div>
                  </div>
                  <div class="sidebar-card-row muted">
                    <span>${esc(t.message || phaseLabel(t.phase))}</span>
                    <span class="mono">${Math.round(t.progress_pct || 0)}%</span>
                  </div>
                </div>
              `;
            }).join('')}
          </div>
        </div>
      `;
    }

    container.innerHTML = html;
  }

  function buildTrendChartHtml() {
    const nodesWithData = state.nodes.filter(n => n.history && n.history.length > 0);
    const target = state.chartNodeFilter === 'all'
      ? nodesWithData
      : nodesWithData.filter(n => n.id === state.chartNodeFilter);

    if (target.length === 0) {
      return '<div class="empty-state"><div>暂无历史测速趋势数据</div><div style="font-size:12px">接入 Linux / OpenWrt 节点并完成首次测速后将自动绘制曲线</div></div>';
    }

    const pickVal = p => state.chartMetric === 'download' ? p.download_mbps : state.chartMetric === 'upload' ? p.upload_mbps : p.ping_ms;
    const unit = state.chartMetric === 'ping' ? 'ms' : 'Mbps';
    const allVals = target.flatMap(n => n.history.map(pickVal));
    const maxVal = Math.max(...allVals, 10) * 1.15;

    const W = 720, H = 220, padL = 50, padR = 20, padT = 18, padB = 30;
    const plotW = W - padL - padR;
    const plotH = H - padT - padB;
    const yPos = v => padT + plotH - (v / maxVal) * plotH;

    let grid = '';
    for (let i = 0; i <= 4; i++) {
      const v = (maxVal / 4) * i;
      const y = yPos(v);
      grid += `<line x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}" stroke="var(--border)" stroke-dasharray="3 3" stroke-width="1"/>`;
      grid += `<text x="${padL - 8}" y="${y + 4}" text-anchor="end" fill="var(--muted)" font-size="12" font-family="monospace">${Math.round(v)}</text>`;
    }

    let series = '';
    const sampleLabels = target[0].history;
    let xLabels = '';
    sampleLabels.forEach((pt, i) => {
      const denom = Math.max(sampleLabels.length - 1, 1);
      const x = padL + (i / denom) * plotW;
      if (sampleLabels.length <= 6 || i === 0 || i === sampleLabels.length - 1 || i % 2 === 0) {
        xLabels += `<text x="${x.toFixed(1)}" y="${H - 6}" text-anchor="middle" fill="var(--muted)" font-size="12">${esc(fmtShortTime(pt.tested_at) || '#' + (i + 1))}</text>`;
      }
    });

    target.forEach(node => {
      const cIdx = state.nodes.findIndex(x => x.id === node.id) % chartColors.length;
      const color = chartColors[Math.max(0, cIdx)];
      const pts = node.history;
      const denom = Math.max(pts.length - 1, 1);
      const coords = pts.map((p, idx) => {
        const x = pts.length === 1 ? padL + plotW / 2 : padL + (idx / denom) * plotW;
        const y = yPos(pickVal(p));
        return { x, y, p };
      });
      if (coords.length > 1) {
        const d = coords.map((c, idx) => `${idx === 0 ? 'M' : 'L'} ${c.x.toFixed(1)} ${c.y.toFixed(1)}`).join(' ');
        series += `<path d="${d}" fill="none" stroke="${color}" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/>`;
      }
      coords.forEach(c => {
        series += `<circle cx="${c.x.toFixed(1)}" cy="${c.y.toFixed(1)}" r="3.6" fill="var(--card)" stroke="${color}" stroke-width="2"><title>${esc(node.name)} (${fmtTime(c.p.tested_at)}): ${fmtNum(pickVal(c.p))} ${unit}</title></circle>`;
      });
    });

    const legend = target.map(node => {
      const cIdx = state.nodes.findIndex(x => x.id === node.id) % chartColors.length;
      return `<span class="legend-item"><span class="legend-dot" style="background:${chartColors[Math.max(0, cIdx)]}"></span>${esc(node.name)}</span>`;
    }).join('');

    return `
      <div class="chart-wrap">
        <svg viewBox="0 0 ${W} ${H}" class="chart-svg" role="img" aria-label="历史测速趋势">
          ${grid}${xLabels}${series}
        </svg>
      </div>
      <div class="chart-legend">
        ${legend}
        <span style="margin-left:auto">单位：${unit}（悬停节点圆点查看精确值）</span>
      </div>
    `;
  }

  function renderOverview() {
    const s = state.stats;
    const nodesWithHist = state.nodes.filter(n => n.history && n.history.length > 0);

    const cardsHtml = state.nodes.length === 0
      ? `<div class="card empty-state">
           <div>还没有已接入的节点</div>
           <div style="font-size:12px">前往「节点接入」复制一键安装命令到 Linux 或 OpenWrt 终端运行，几秒内即可上线</div>
           <button type="button" class="btn btn-primary" data-tab="deploy">去接入第一个节点</button>
         </div>`
      : `<div class="node-cards-grid">${state.nodes.map(n => {
          const r = n.latest_result;
          const busy = isNodeTesting(n.id);
          const disabled = n.status !== 'online' || busy;
          const ifaces = (n.interfaces || []).map(i => i.name).slice(0, 3).join(' / ');
          return `
            <div class="card" style="display:flex;flex-direction:column;justify-content:space-between;gap:12px">
              <div style="display:flex;justify-content:space-between;align-items:flex-start;gap:8px">
                <div class="min-w-0">
                  <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">
                    <button type="button" class="link-btn" style="color:var(--fg);font-size:14px;font-weight:700" data-detail-node="${esc(n.id)}">${esc(n.name)}</button>
                    ${osBadgeHtml(n)}
                    <span class="tag">${esc(n.group_name || '默认分组')}</span>
                    ${versionTagHtml(n)}
                  </div>
                  <div class="muted" style="font-size:12px;margin-top:3px">${esc(cleanOSLabel(n.os_info, n.os_type))} · <span class="mono">${esc(n.arch || '-')}</span></div>
                </div>
                ${statusBadgeHtml(n)}
              </div>

              <div class="egress-box">
                ${renderEgressBlockHtml(n)}
                <div class="sidebar-card-row muted" style="padding-top:6px;border-top:1px solid var(--border)">
                  <span class="mono">内网 ${esc(n.wan_ip || '-')}${ifaces ? ' · ' + esc(ifaces) : ''}</span>
                  <span>${n.egress_updated_at ? fmtShortTime(n.egress_updated_at) + ' 更新' : ''}</span>
                </div>
              </div>

              <div class="metrics-strip">
                <div>
                  <div class="m-lbl">下行</div>
                  <div class="m-val mono" style="color:var(--chart-1)">${r && r.status === 'success' ? fmtNum(r.download_mbps) : '-'}</div>
                  <div class="m-lbl">Mbps</div>
                </div>
                <div>
                  <div class="m-lbl">上行</div>
                  <div class="m-val mono" style="color:var(--chart-2)">${r && r.status === 'success' ? fmtNum(r.upload_mbps) : '-'}</div>
                  <div class="m-lbl">Mbps</div>
                </div>
                <div>
                  <div class="m-lbl">延迟</div>
                  <div class="m-val mono">${r && r.status === 'success' ? fmtNum(r.ping_ms) : '-'}</div>
                  <div class="m-lbl">ms</div>
                </div>
              </div>

              <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:12px">
                <div style="display:flex;align-items:center;gap:6px;min-width:0;overflow:hidden">
                  <span class="tag mono">${n.has_ookla ? 'Ookla 就绪' : '仅直连'}</span>
                  ${r && r.cpu_peak_pct >= 90 ? `<span class="pill pill-warn">CPU ${Math.round(r.cpu_peak_pct)}%</span>` : `<span class="muted">${r ? fmtTime(r.tested_at) : '尚未测速'}</span>`}
                </div>
                <div style="display:flex;gap:6px">
                  <button type="button" class="btn btn-secondary btn-sm" data-detail-node="${esc(n.id)}">管理</button>
                  <button type="button" class="btn btn-primary btn-sm" ${disabled ? 'disabled' : ''} data-quick-test="${esc(n.id)}">
                    ${busy ? '测速中...' : '立即测速'}
                  </button>
                </div>
              </div>
            </div>
          `;
        }).join('')}</div>`;

    return `
      <section class="kpi-grid">
        <div class="kpi-card">
          <div class="kpi-label"><span>在线测速节点</span><span class="pill pill-ok">WSS</span></div>
          <div class="kpi-value mono">${s.online_nodes} <span class="kpi-unit">/ ${s.total_nodes}</span></div>
          <div class="kpi-sub">${s.total_nodes - s.online_nodes} 台离线</div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>在线平均下行</span><span style="color:var(--chart-1);font-weight:700">↓ DL</span></div>
          <div class="kpi-value mono">${fmtNum(s.avg_download)} <span class="kpi-unit">Mbps</span></div>
          <div class="kpi-sub">基于各在线节点最近一次有效测速</div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>在线平均上行</span><span style="color:var(--chart-2);font-weight:700">↑ UL</span></div>
          <div class="kpi-value mono">${fmtNum(s.avg_upload)} <span class="kpi-unit">Mbps</span></div>
          <div class="kpi-sub">支持 Ookla 与 VPS 直连</div>
        </div>
        <div class="kpi-card">
          <div class="kpi-label"><span>平均空载延迟</span><span style="color:var(--chart-3);font-weight:700">RTT</span></div>
          <div class="kpi-value mono">${fmtNum(s.avg_ping)} <span class="kpi-unit">ms</span></div>
          <div class="kpi-sub">累计回传 ${state.results.length} 条记录</div>
        </div>
      </section>

      <section class="card">
        <div class="card-head">
          <div>
            <h2 class="card-title">多节点历史测速趋势</h2>
            <p class="card-desc">展示各 Linux / OpenWrt 节点最近 12 次成功回传的带宽与延迟变化</p>
          </div>
          <div style="display:flex;flex-wrap:wrap;gap:8px;align-items:center">
            <div class="segmented">
              <button type="button" class="${state.chartMetric === 'download' ? 'active' : ''}" data-chart-metric="download">下行</button>
              <button type="button" class="${state.chartMetric === 'upload' ? 'active' : ''}" data-chart-metric="upload">上行</button>
              <button type="button" class="${state.chartMetric === 'ping' ? 'active' : ''}" data-chart-metric="ping">延迟</button>
            </div>
            <select id="chart-node-select" style="width:auto;padding:5px 10px;font-size:12px">
              <option value="all" ${state.chartNodeFilter === 'all' ? 'selected' : ''}>全部节点</option>
              ${nodesWithHist.map(n => `<option value="${esc(n.id)}" ${state.chartNodeFilter === n.id ? 'selected' : ''}>${esc(n.name)}</option>`).join('')}
            </select>
          </div>
        </div>
        ${buildTrendChartHtml()}
      </section>

      <section style="display:flex;flex-direction:column;gap:12px">
        <div class="sidebar-card-row">
          <h2 class="card-title">快速测速面板</h2>
          <button type="button" class="link-btn" data-tab="nodes">查看节点管理 &rarr;</button>
        </div>
        ${cardsHtml}
      </section>
    `;
  }

  function buildCarrierCardsHtml() {
    const counts = { ct: 0, cm: 0, cu: 0, os: 0 };
    state.nodes.forEach(n => {
      if (!n.public_ip && !n.public_isp && !n.public_isp_code) return;
      const code = inferISPCode(n.public_isp, n.public_isp_code);
      if (counts[code] !== undefined) counts[code]++;
    });
    return ['ct', 'cm', 'cu', 'os'].map(code => {
      const m = carrierMeta[code];
      const active = state.nodeISPFilter === code;
      return `
        <button type="button" class="carrier-card ${active ? m.activeCls : ''}" data-isp-filter="${code}">
          <span class="carrier-card-left">
            <img src="${m.icon}" alt="${m.name}" class="isp-icon-lg" width="18" height="18" />
            <span>${m.name}</span>
          </span>
          <span class="carrier-card-count">${counts[code]} 个节点</span>
        </button>
      `;
    }).join('');
  }

  function updateCarrierCardsDom() {
    const el = document.getElementById('carrier-cards-wrap');
    if (el) el.innerHTML = buildCarrierCardsHtml();
  }

  function getFilteredNodes() {
    const q = state.nodeSearch.trim().toLowerCase();
    return state.nodes.filter(n => {
      const okGroup = state.nodeGroupFilter === 'all' || n.group_name === state.nodeGroupFilter;
      const okOS = state.nodeOSFilter === 'all' || (n.os_type || 'linux') === state.nodeOSFilter;
      const nodeISPCode = (n.public_ip || n.public_isp || n.public_isp_code) ? inferISPCode(n.public_isp, n.public_isp_code) : '';
      const okISP = state.nodeISPFilter === 'all' || nodeISPCode === state.nodeISPFilter;
      const ifacesHay = (n.interfaces || []).map(i => `${i.name || ''} ${i.ip || ''} ${i.public_ip || ''}`).join(' ');
      const hay = `${n.name || ''} ${n.os_info || ''} ${n.group_name || ''} ${n.public_ip || ''} ${n.public_region || ''} ${n.public_isp || ''} ${n.proxy_ip || ''} ${n.proxy_region || ''} ${n.proxy_isp || ''} ${n.wan_ip || ''} ${ifacesHay}`.toLowerCase();
      const okSearch = !q || hay.includes(q);
      return okGroup && okOS && okISP && okSearch;
    });
  }

  function syncSelectAllCheckbox() {
    const onlineVisible = getFilteredNodes().filter(n => n.status === 'online');
    const selectedVisible = onlineVisible.filter(n => state.selectedNodeIds.has(n.id)).length;
    ['nodes-select-all', 'nodes-select-all-mobile'].forEach(id => {
      const cb = document.getElementById(id);
      if (!cb) return;
      if (onlineVisible.length === 0) {
        cb.checked = false;
        cb.indeterminate = false;
        cb.disabled = true;
        return;
      }
      cb.disabled = false;
      cb.checked = selectedVisible === onlineVisible.length;
      cb.indeterminate = selectedVisible > 0 && selectedVisible < onlineVisible.length;
    });
  }

  function buildNodesRowsHtml() {
    const list = getFilteredNodes();

    if (list.length === 0) {
      return '<tr><td colspan="7" style="text-align:center;padding:34px;color:var(--muted)">暂无匹配的节点</td></tr>';
    }

    return list.map(n => {
      const busy = isNodeTesting(n.id);
      const checked = n.status === 'online' && state.selectedNodeIds.has(n.id);
      const r = n.latest_result;
      return `
        <tr class="${checked ? 'row-selected' : ''}">
          <td class="col-check"><input type="checkbox" ${checked ? 'checked' : ''} ${n.status !== 'online' ? 'disabled' : ''} data-select-node="${esc(n.id)}" aria-label="选择节点 ${esc(n.name)}" /></td>
          <td class="col-node">
            <div class="node-title-row">
              <button type="button" class="link-btn node-name-btn" data-detail-node="${esc(n.id)}">${esc(n.name)}</button>
              ${osBadgeHtml(n)}
              <span class="tag">${esc(n.group_name || '默认分组')}</span>
              ${versionTagHtml(n)}
            </div>
            <div class="muted node-meta-line">${esc(cleanOSLabel(n.os_info, n.os_type))} · <span class="mono">${esc(n.arch || '-')}</span></div>
          </td>
          <td>
            ${renderEgressBlockHtml(n, true)}
          </td>
          <td>
            ${renderInterfacesCellHtml(n)}
          </td>
          <td class="mono col-speed">
            ${r && r.status === 'success'
              ? `<div>↓ <strong style="color:var(--chart-1)">${fmtNum(r.download_mbps)}M</strong> &nbsp; ↑ <strong style="color:var(--chart-2)">${fmtNum(r.upload_mbps)}M</strong></div><div class="muted" style="margin-top:3px">Ping ${fmtNum(r.ping_ms)}ms · ${fmtCompactTime(r.tested_at)}</div>`
              : '<span class="muted">暂无成功记录</span>'}
          </td>
          <td class="mono col-status">
            <div>${statusBadgeHtml(n)}</div>
            ${n.status === 'online'
              ? `<div class="muted" style="margin-top:4px">CPU ${fmtNum(n.cpu_pct)}% · RAM ${fmtNum(n.mem_pct)}%</div><div class="muted" style="margin-top:2px">运行 ${fmtUptime(n.uptime_sec)}</div>`
              : `<div class="muted" style="margin-top:4px">离线 ${fmtCompactTime(n.last_seen_at)}</div>`}
          </td>
          <td class="text-right col-actions">
            <button type="button" class="btn btn-secondary btn-sm" data-detail-node="${esc(n.id)}">管理</button>
            <button type="button" class="btn btn-primary btn-sm" ${n.status !== 'online' || busy ? 'disabled' : ''} data-quick-test="${esc(n.id)}">${busy ? '测速中' : '测速'}</button>
          </td>
        </tr>
      `;
    }).join('');
  }

  function renderMobileNodeEgressHtml(node) {
    const hasPub = Boolean(node.public_ip);
    const hasProxy = Boolean(node.proxy_ip && node.proxy_ip !== node.public_ip);
    const ifaces = (node.interfaces || []).slice(0, 4);
    const pubIface = findIfaceByPublicIP(node, node.public_ip) || '直连';
    const proxyIface = findIfaceByPublicIP(node, node.proxy_ip) || '代理';

    const exitsHtml = !hasPub
      ? '<span class="muted">上线后自动探测公网出口...</span>'
      : `
        <div class="mobile-egress-item">
          <div class="mobile-egress-top">
            <span class="tag mono">${esc(pubIface)}</span>
            <button type="button" class="ip-btn mono" data-copy-ip="${esc(node.public_ip)}">${esc(node.public_ip)}</button>
          </div>
          <div class="mobile-egress-sub">
            <span class="muted">${esc(node.public_region || '-')}</span>
            ${node.public_isp || node.public_isp_code ? ispBadgeHtml(node.public_isp, node.public_isp_code) : ''}
          </div>
        </div>
        ${hasProxy ? `
          <div class="mobile-egress-item">
            <div class="mobile-egress-top">
              <span class="tag-warn mono">${esc(proxyIface)}</span>
              <button type="button" class="ip-btn mono" data-copy-ip="${esc(node.proxy_ip)}">${esc(node.proxy_ip)}</button>
            </div>
            <div class="mobile-egress-sub">
              <span class="muted">${esc(node.proxy_region || '-')}</span>
              ${node.proxy_isp || node.proxy_isp_code ? ispBadgeHtml(node.proxy_isp, node.proxy_isp_code) : ''}
            </div>
          </div>
        ` : ''}
      `;

    const ifacesHtml = ifaces.length > 0
      ? `<div class="mobile-ifaces-strip muted mono">${ifaces.map(i => `<span>${esc(i.name)} ${esc(i.ip || '-')}</span>`).join('<span>·</span>')}</div>`
      : (node.wan_ip ? `<div class="mobile-ifaces-strip muted mono">内网 ${esc(node.wan_ip)}</div>` : '');

    return `<div class="mobile-egress-box">${exitsHtml}${ifacesHtml}</div>`;
  }

  function buildNodesMobileHtml() {
    const list = getFilteredNodes();
    if (list.length === 0) {
      return '<div class="empty-state" style="padding:28px 14px">暂无匹配的节点</div>';
    }
    return list.map(n => {
      const busy = isNodeTesting(n.id);
      const checked = n.status === 'online' && state.selectedNodeIds.has(n.id);
      const r = n.latest_result;
      return `
        <article class="mobile-node-card ${checked ? 'card-selected' : ''}">
          <div class="mobile-card-head">
            <div class="min-w-0">
              <div class="mobile-card-title-row">
                <input type="checkbox" class="mobile-check-input" ${checked ? 'checked' : ''} ${n.status !== 'online' ? 'disabled' : ''} data-select-node="${esc(n.id)}" aria-label="选择节点 ${esc(n.name)}" />
                <button type="button" class="link-btn node-name-btn" data-detail-node="${esc(n.id)}">${esc(n.name)}</button>
              </div>
              <div class="mobile-card-tags">
                ${osBadgeHtml(n)}
                <span class="tag">${esc(n.group_name || '默认分组')}</span>
                ${versionTagHtml(n)}
              </div>
            </div>
            ${statusBadgeHtml(n)}
          </div>

          <div class="mobile-card-meta mono">
            <span>${esc(cleanOSLabel(n.os_info, n.os_type))} · ${esc(n.arch || '-')}</span>
            ${n.status === 'online'
              ? `<span>CPU ${fmtNum(n.cpu_pct)}% · RAM ${fmtNum(n.mem_pct)}% · ${fmtUptime(n.uptime_sec)}</span>`
              : `<span>离线 ${fmtCompactTime(n.last_seen_at)}</span>`}
          </div>

          ${renderMobileNodeEgressHtml(n)}

          <div class="mobile-card-footer">
            <div class="mono min-w-0">
              ${r && r.status === 'success'
                ? `<div>↓ <strong style="color:var(--chart-1)">${fmtNum(r.download_mbps)}M</strong> &nbsp; ↑ <strong style="color:var(--chart-2)">${fmtNum(r.upload_mbps)}M</strong></div><div class="muted" style="margin-top:2px">Ping ${fmtNum(r.ping_ms)}ms · ${fmtCompactTime(r.tested_at)}</div>`
                : '<span class="muted">暂无成功记录</span>'}
            </div>
            <div class="mobile-card-actions">
              <button type="button" class="btn btn-secondary btn-sm" data-detail-node="${esc(n.id)}">管理</button>
              <button type="button" class="btn btn-primary btn-sm" ${n.status !== 'online' || busy ? 'disabled' : ''} data-quick-test="${esc(n.id)}">${busy ? '测速中' : '测速'}</button>
            </div>
          </div>
        </article>
      `;
    }).join('');
  }

  function updateNodesTableBody() {
    const tb = document.getElementById('nodes-tbody');
    if (tb) tb.innerHTML = buildNodesRowsHtml();
    const ml = document.getElementById('nodes-mobile-list');
    if (ml) ml.innerHTML = buildNodesMobileHtml();
    const selEl = document.getElementById('nodes-selected-count');
    const clearBtn = document.getElementById('btn-clear-selected');
    const batchBtn = document.getElementById('btn-batch-selected');
    const batchUpdBtn = document.getElementById('btn-batch-update');
    const cnt = [...state.selectedNodeIds].filter(id => state.nodes.some(n => n.id === id && n.status === 'online')).length;
    if (selEl) selEl.textContent = String(cnt);
    if (clearBtn) clearBtn.classList.toggle('hidden', cnt === 0);
    if (batchBtn) batchBtn.disabled = cnt === 0;
    if (batchUpdBtn) batchUpdBtn.disabled = cnt === 0;
    syncSelectAllCheckbox();
  }

  function renderNodes() {
    const groups = ['all', ...new Set(state.nodes.map(n => n.group_name || '默认分组'))];
    const selCount = [...state.selectedNodeIds].filter(id => state.nodes.some(n => n.id === id && n.status === 'online')).length;
    const outdatedOnline = state.nodes.filter(n => n.status === 'online' && n.update_available && !getNodeUpdate(n.id));

    return `
      ${outdatedOnline.length > 0 ? `
        <section class="update-banner">
          <div style="font-size:12px">
            <div style="font-size:13px;font-weight:700">检测到 ${outdatedOnline.length} 台在线节点有新版 Agent 可更新</div>
            <div class="muted" style="margin-top:2px">点击单个节点旁的「↑ 可更新」标签，或一键全部远程热更新（保留配置与历史）</div>
          </div>
          <button type="button" class="btn btn-primary" data-update-all-outdated>一键更新全部 (${outdatedOnline.length} 台)</button>
        </section>
      ` : ''}

      <section id="carrier-cards-wrap" class="carrier-cards-grid">
        ${buildCarrierCardsHtml()}
      </section>

      <section class="card-flush">
        <div class="toolbar">
          <div class="toolbar-left">
            <input id="node-search-input" type="text" class="search-input" value="${esc(state.nodeSearch)}" placeholder="搜索节点 / 出口 IP / 城市 / 运营商..." />
            <div class="filter-pills">
              <button type="button" class="btn btn-sm ${state.nodeOSFilter === 'all' ? 'btn-primary' : 'btn-secondary'}" data-os-filter="all">全部系统</button>
              <button type="button" class="btn btn-sm ${state.nodeOSFilter === 'linux' ? 'btn-primary' : 'btn-secondary'}" data-os-filter="linux">Linux</button>
              <button type="button" class="btn btn-sm ${state.nodeOSFilter === 'openwrt' ? 'btn-primary' : 'btn-secondary'}" data-os-filter="openwrt">OpenWrt</button>
            </div>
            <div class="filter-pills">
              ${groups.map(g => `
                <button type="button" class="btn btn-sm ${state.nodeGroupFilter === g ? 'btn-primary' : 'btn-secondary'}" data-group-filter="${esc(g)}">
                  ${g === 'all' ? '全部分组' : esc(g)}
                </button>
              `).join('')}
            </div>
            ${state.nodeISPFilter !== 'all' ? '<button type="button" class="btn btn-sm btn-ghost" data-isp-filter="all">清除运营商筛选</button>' : ''}
          </div>
          <div class="toolbar-right">
            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
              <label class="th-check-all mobile-select-bar" title="全选 / 取消全选当前列表在线节点">
                <input id="nodes-select-all-mobile" class="mobile-check-input" type="checkbox" />
                <span>全选</span>
              </label>
              <span class="muted">已选 <strong id="nodes-selected-count" style="color:var(--fg)">${selCount}</strong> 台在线节点</span>
              <button id="btn-clear-selected" type="button" class="link-btn ${selCount === 0 ? 'hidden' : ''}">清空</button>
            </div>
            <div style="display:flex;align-items:center;gap:6px">
              <button id="btn-batch-update" type="button" class="btn btn-secondary btn-sm" ${selCount === 0 ? 'disabled' : ''}>批量更新</button>
              <button id="btn-batch-selected" type="button" class="btn btn-primary btn-sm" ${selCount === 0 ? 'disabled' : ''}>批量测速</button>
            </div>
          </div>
        </div>
        <div class="table-wrap desktop-table-view">
          <table class="nodes-table">
            <thead>
              <tr>
                <th class="col-check">
                  <label class="th-check-all" title="全选 / 取消全选当前列表在线节点">
                    <input id="nodes-select-all" type="checkbox" />
                    <span>全选</span>
                  </label>
                </th>
                <th class="col-node">节点名称 / 系统</th>
                <th>
                  <div class="egress-header-grid">
                    <span>出口网卡</span>
                    <span>公网出口 IP</span>
                    <span>归属地区</span>
                    <span>运营商</span>
                  </div>
                </th>
                <th>
                  <div class="iface-header-grid">
                    <span>网卡</span>
                    <span>内网 IP</span>
                  </div>
                </th>
                <th>最近测速 (↓ / ↑ / Ping)</th>
                <th>状态 / 负载</th>
                <th class="text-right">操作</th>
              </tr>
            </thead>
            <tbody id="nodes-tbody">${buildNodesRowsHtml()}</tbody>
          </table>
        </div>
        <div id="nodes-mobile-list" class="mobile-card-view">
          ${buildNodesMobileHtml()}
        </div>
      </section>
    `;
  }

  function renderResults() {
    const filtered = state.resultNodeFilter
      ? state.results.filter(r => r.node_id === state.resultNodeFilter)
      : state.results;

    return `
      <section class="card-flush">
        <div class="toolbar">
          <div>
            <h2 class="card-title">节点测速回传记录</h2>
            <p class="card-desc">所有由 Linux / OpenWrt Agent 测速完成后自动回传并入库的原始数据</p>
          </div>
          <div style="display:flex;align-items:center;gap:8px">
            <select id="result-node-select" style="width:auto;padding:6px 10px;font-size:12px">
              <option value="">全部节点</option>
              ${state.nodes.map(n => `<option value="${esc(n.id)}" ${state.resultNodeFilter === n.id ? 'selected' : ''}>${esc(n.name)}</option>`).join('')}
            </select>
            <span class="tag mono">${filtered.length} 条</span>
          </div>
        </div>

        <div class="table-wrap desktop-table-view">
          <table>
            <thead>
              <tr>
                <th>回传时间 / 耗时</th>
                <th>节点名称</th>
                <th>引擎 / 出口</th>
                <th>下行 (Mbps)</th>
                <th>上行 (Mbps)</th>
                <th>延迟 / 抖动</th>
                <th>测速点 & CPU 峰值</th>
                <th class="text-right">原始报文</th>
              </tr>
            </thead>
            <tbody>
              ${filtered.length === 0
                ? '<tr><td colspan="8" style="text-align:center;padding:36px;color:var(--muted)">暂无测速回传记录</td></tr>'
                : filtered.map(r => `
                  <tr>
                    <td class="mono" style="white-space:nowrap">
                      <div>${fmtTime(r.tested_at)}</div>
                      <div class="muted">${r.duration_ms ? fmtNum(r.duration_ms / 1000) + 's' : '-'} · ${esc(r.task_id)}</div>
                    </td>
                    <td>
                      <div style="font-weight:600;white-space:nowrap">${esc(r.node_name)}</div>
                      <div class="muted">${esc(r.isp || r.external_ip || '')}</div>
                    </td>
                    <td>
                      <span class="pill ${r.status === 'success' ? 'pill-primary' : 'pill-err'}">${engineName(r.engine)}</span>
                      <div class="muted mono" style="margin-top:3px">${esc(r.interface || '默认出口')}</div>
                    </td>
                    <td class="mono" style="font-size:14px;font-weight:700;color:var(--chart-1)">${r.status === 'success' ? fmtNum(r.download_mbps) : '-'}</td>
                    <td class="mono" style="font-size:14px;font-weight:700;color:var(--chart-2)">${r.status === 'success' ? fmtNum(r.upload_mbps) : '-'}</td>
                    <td class="col-result-latency">
                      ${r.status === 'success'
                        ? `<div class="mono" style="white-space:nowrap">${fmtNum(r.ping_ms)} ms</div><div class="muted mono" style="white-space:nowrap">±${fmtNum(r.jitter_ms)}ms · 丢包 ${fmtNum(r.packet_loss)}%</div>`
                        : `<button type="button" class="result-err-btn" data-raw-result="${esc(r.id)}" title="${esc(r.error_msg || r.status)}">${esc(summarizeErrorMsg(r.error_msg, r.status))}</button>`}
                    </td>
                    <td>
                      <div>${esc(r.server_name || '-')} ${r.result_url ? `<a href="${esc(r.result_url)}" target="_blank" rel="noopener" style="color:var(--primary)">↗</a>` : ''}</div>
                      <div style="margin-top:3px">
                        ${r.cpu_peak_pct >= 90
                          ? `<span class="pill pill-warn mono">CPU 峰值 ${Math.round(r.cpu_peak_pct)}% 瓶颈</span>`
                          : `<span class="muted mono">CPU 峰值 ${fmtNum(r.cpu_peak_pct)}%</span>`}
                      </div>
                    </td>
                    <td class="text-right">
                      <button type="button" class="btn btn-secondary btn-sm mono" data-raw-result="${esc(r.id)}">JSON</button>
                    </td>
                  </tr>
                `).join('')}
            </tbody>
          </table>
        </div>

        <div class="mobile-card-view">
          ${filtered.length === 0
            ? '<div class="empty-state" style="padding:28px 14px">暂无测速回传记录</div>'
            : filtered.map(r => `
              <article class="mobile-result-card">
                <div class="sidebar-card-row">
                  <div class="min-w-0">
                    <div style="font-weight:700;font-size:13px">${esc(r.node_name)}</div>
                    <div class="muted mono" style="font-size:11px;margin-top:2px">${fmtTime(r.tested_at)} · ${esc(r.interface || '默认出口')}</div>
                  </div>
                  <span class="pill ${r.status === 'success' ? 'pill-primary' : 'pill-err'}">${engineName(r.engine)}</span>
                </div>
                ${r.status === 'success' ? `
                  <div class="metrics-strip mono">
                    <div>
                      <div class="m-val" style="color:var(--chart-1)">${fmtNum(r.download_mbps)}</div>
                      <div class="m-lbl">下行 Mbps</div>
                    </div>
                    <div>
                      <div class="m-val" style="color:var(--chart-2)">${fmtNum(r.upload_mbps)}</div>
                      <div class="m-lbl">上行 Mbps</div>
                    </div>
                    <div>
                      <div class="m-val">${fmtNum(r.ping_ms)}</div>
                      <div class="m-lbl">Ping ms</div>
                    </div>
                  </div>
                ` : `<div class="error-banner">${esc(summarizeErrorMsg(r.error_msg, r.status))}</div>`}
                <div class="sidebar-card-row muted">
                  <span class="min-w-0" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(r.server_name || r.isp || '-')} · CPU ${fmtNum(r.cpu_peak_pct)}%</span>
                  <button type="button" class="btn btn-secondary btn-sm mono" data-raw-result="${esc(r.id)}">JSON</button>
                </div>
              </article>
            `).join('')}
        </div>
      </section>
    `;
  }

  function buildInstallCommand() {
    const base = (state.publicUrl || window.location.origin).replace(/\/+$/, '');
    const tok = (state.enrollmentToken && state.enrollmentToken.token) || '<TOKEN>';
    const name = state.deploy.nodeName.trim() || 'Linux-Node-01';
    const group = state.deploy.groupName.trim() || '默认分组';
    const ooklaFlag = state.deploy.withOokla ? '--with-ookla' : '--no-ookla';
    const shellRunner = state.deploy.useSudo ? 'sudo sh' : 'sh';
    return `curl -fsSL ${base}/install.sh | ${shellRunner} -s -- \\\n  --server "${base}" \\\n  --token "${tok}" \\\n  --name "${name}" \\\n  --group "${group}" \\\n  ${ooklaFlag}`;
  }

  function renderDeploy() {
    const tok = (state.enrollmentToken && state.enrollmentToken.token) || '';
    const cmd = buildInstallCommand();
    return `
      <div class="grid-2">
        <section class="card" style="display:flex;flex-direction:column;gap:14px">
          <div>
            <h2 class="card-title">Linux / OpenWrt 通用一键接入命令</h2>
            <p class="card-desc">自动识别 x86_64 / ARM64 / ARMv7 与服务管理器（systemd / OpenWrt procd / Alpine OpenRC），直接从管理端下载 Agent 与缓存的 Ookla CLI</p>
          </div>

          <div class="grid-2">
            <div class="field">
              <label for="dep-name">节点名称</label>
              <input id="dep-name" type="text" value="${esc(state.deploy.nodeName)}" />
            </div>
            <div class="field">
              <label for="dep-group">归属分组</label>
              <input id="dep-group" type="text" value="${esc(state.deploy.groupName)}" />
            </div>
          </div>

          <div class="field">
            <label for="dep-token">当前接入令牌 (Enrollment Token)</label>
            <div class="input-group">
              <input id="dep-token" type="text" class="mono" readonly value="${esc(tok)}" />
              <button id="btn-rotate-token" type="button" class="btn btn-secondary">轮换令牌</button>
            </div>
          </div>

          <label class="check-label">
            <input id="dep-ookla" type="checkbox" ${state.deploy.withOokla ? 'checked' : ''} />
            <span>自动通过管理端 VPS 缓存安装官方 Ookla Speedtest CLI（推荐开启）</span>
          </label>

          <label class="check-label">
            <input id="dep-sudo" type="checkbox" ${state.deploy.useSudo ? 'checked' : ''} />
            <span>非 root 账号使用 sudo 执行（Ubuntu/Debian 普通用户开启；OpenWrt 默认 root 无需勾选）</span>
          </label>

          <div class="field">
            <div class="field-row">
              <label>在目标 Linux 或 OpenWrt 终端执行以下命令</label>
              <button id="btn-copy-install" type="button" class="link-btn">复制安装命令</button>
            </div>
            <pre id="deploy-cmd-pre" class="code-block">${esc(cmd)}</pre>
          </div>
        </section>

        <section class="card" style="display:flex;flex-direction:column;gap:14px">
          <div>
            <h2 class="card-title">Linux 与 OpenWrt 运维命令参考</h2>
            <p class="card-desc">Agent 严格遵循白名单安全策略，不接受管理端下发的任意 Shell 指令</p>
          </div>
          <div class="field">
            <label>主流 Linux (Ubuntu / Debian / CentOS / Armbian — systemd)</label>
            <pre class="code-block">systemctl status speedhub-agent
journalctl -u speedhub-agent -f
cat /etc/speedhub/agent.conf</pre>
          </div>
          <div class="field">
            <label>OpenWrt 软路由 (procd + UCI)</label>
            <pre class="code-block">/etc/init.d/speedhub-agent status
logread -e speedhub-agent
cat /etc/config/speedhub-agent</pre>
          </div>
          <div class="field">
            <label>卸载 Agent</label>
            <pre class="code-block"># Linux (systemd)
systemctl disable --now speedhub-agent
rm -rf /etc/systemd/system/speedhub-agent.service /usr/local/bin/speedhub-agent /etc/speedhub

# OpenWrt (procd)
/etc/init.d/speedhub-agent stop && /etc/init.d/speedhub-agent disable
rm -f /etc/init.d/speedhub-agent /usr/bin/speedhub-agent /etc/config/speedhub-agent</pre>
          </div>
        </section>
      </div>
    `;
  }

  function renderMain() {
    const el = document.getElementById('main-content');
    if (state.activeTab === 'overview') el.innerHTML = renderOverview();
    else if (state.activeTab === 'nodes') {
      el.innerHTML = renderNodes();
      syncSelectAllCheckbox();
    }
    else if (state.activeTab === 'results') el.innerHTML = renderResults();
    else if (state.activeTab === 'deploy') el.innerHTML = renderDeploy();
  }

  function renderAll() {
    renderNav();
    renderLiveRunner();
    renderMain();
  }

  // ========================
  // Modals & Actions
  // ========================
  function openDispatchModal(preselectIds) {
    const online = state.nodes.filter(n => n.status === 'online');
    if (online.length === 0) {
      toast('当前没有在线的节点，请先接入节点', 'warn');
      return;
    }
    if (preselectIds && preselectIds.length > 0) {
      state.modalSelectedIds = new Set(preselectIds.filter(id => online.some(n => n.id === id)));
    } else {
      state.modalSelectedIds = new Set(online.map(n => n.id));
    }
    renderModalNodeList();
    document.getElementById('dispatch-modal').classList.remove('hidden');
  }

  function renderModalNodeList() {
    const online = state.nodes.filter(n => n.status === 'online');
    const el = document.getElementById('modal-node-list');
    el.innerHTML = online.map(n => {
      const picked = state.modalSelectedIds.has(n.id);
      return `
        <label class="node-pick-item ${picked ? 'picked' : ''}">
          <input type="checkbox" ${picked ? 'checked' : ''} data-modal-node="${esc(n.id)}" />
          <div class="min-w-0">
            <div style="font-weight:600">${esc(n.name)}</div>
            <div class="muted">${esc(n.public_region || n.public_ip || '在线')} · ${n.has_ookla ? 'Ookla' : '直连'}</div>
          </div>
        </label>
      `;
    }).join('');
  }

  async function dispatchSpeedtest(nodeIDs, opts) {
    try {
      const resp = await api('/api/v1/speedtests', {
        method: 'POST',
        body: JSON.stringify({
          node_ids: nodeIDs,
          engine: opts.engine || 'ookla',
          interface: opts.interface || '',
          server_id: opts.server_id || '',
          strategy: opts.strategy || 'parallel',
          timeout_sec: 120
        })
      });
      const started = (resp.outcomes || []).filter(o => o.status === 'started' || o.status === 'queued').length;
      const skipped = (resp.outcomes || []).filter(o => o.status === 'skipped');
      if (started > 0) {
        toast(`已向 ${started} 台节点下发测速指令`, 'ok');
      }
      if (skipped.length > 0) {
        toast(`跳过 ${skipped.length} 台节点：${skipped[0].message}`, 'warn');
      }
    } catch (err) {
      toast(err.message, 'err');
    }
  }

  async function dispatchAgentUpdate(nodeIDs, allOutdated) {
    try {
      const resp = await api('/api/v1/agents/update', {
        method: 'POST',
        body: JSON.stringify({
          node_ids: nodeIDs || [],
          all_outdated: Boolean(allOutdated)
        })
      });
      const outcomes = resp.outcomes || [];
      const started = outcomes.filter(o => o.status === 'started').length;
      const skipped = outcomes.filter(o => o.status === 'skipped');
      if (started > 0) {
        toast(`已向 ${started} 台节点下发 Agent 远程更新指令`, 'ok');
      } else if (skipped.length === 0) {
        toast('没有需要更新的在线节点', 'ok');
      }
      if (skipped.length > 0) {
        toast(`跳过 ${skipped.length} 台节点：${skipped[0].message}`, 'warn');
      }
    } catch (err) {
      toast(err.message, 'err');
    }
  }

  function openNodeDetailModal(nodeId) {
    const n = state.nodes.find(x => x.id === nodeId);
    if (!n) return;
    document.getElementById('detail-modal-title').textContent = `节点管理 · ${n.name}`;
    const body = document.getElementById('detail-modal-body');
    const ifaces = n.interfaces || [];
    const hasProxy = Boolean(n.proxy_ip && n.proxy_ip !== n.public_ip);

    body.innerHTML = `
      <div class="grid-2">
        <div class="card" style="padding:12px">
          <div class="muted" style="font-size:12px">系统与架构</div>
          <div style="font-weight:700;margin-top:4px;display:flex;align-items:center;gap:6px">${esc(cleanOSLabel(n.os_info, n.os_type))} ${osBadgeHtml(n)}</div>
          <div class="muted mono" style="font-size:12px;margin-top:3px">${esc(n.arch || '-')} · 运行 ${fmtUptime(n.uptime_sec)}</div>
        </div>
        <div class="card" style="padding:12px">
          <div class="muted" style="font-size:12px">连接与 Agent 版本</div>
          <div style="margin-top:4px;display:flex;gap:6px;align-items:center;flex-wrap:wrap">
            ${statusBadgeHtml(n)}
            <span class="tag mono">${n.has_ookla ? 'Ookla CLI' : '未装 Ookla'}</span>
            ${n.latest_sha256 ? (n.update_available ? '<span class="tag-warn">有可用更新</span>' : '<span class="tag-ok mono">latest</span>') : ''}
          </div>
          <div style="margin-top:6px;display:flex;align-items:center;justify-content:space-between;gap:8px">
            <span class="muted mono" style="font-size:12px">${esc(n.agent_version || '-')}${n.agent_sha256 ? ' · ' + esc(n.agent_sha256.slice(0, 7)) : ''}</span>
            ${n.status === 'online' && n.latest_sha256 ? `<button type="button" class="link-btn" id="btn-modal-update-agent">${n.update_available ? '立即远程更新' : '重新下发更新'}</button>` : ''}
          </div>
        </div>
      </div>

      <div class="field">
        <label>公网出口信息（节点重连与测速后自动更新）</label>
        ${n.public_ip ? `
          <div class="${hasProxy ? 'grid-2' : ''}">
            <div class="egress-box">
              <div class="sidebar-card-row">
                <span class="muted">${hasProxy ? '直连出口 IP' : '公网出口 IP'}</span>
                <button type="button" class="link-btn" data-modal-copy="${esc(n.public_ip)}">复制</button>
              </div>
              <div class="mono" style="font-size:14px;font-weight:700">${esc(n.public_ip)}</div>
              <div class="egress-row">
                <span>${esc(n.public_region || '-')}</span>
                ${n.public_isp || n.public_isp_code ? ispBadgeHtml(n.public_isp, n.public_isp_code) : ''}
              </div>
            </div>
            ${hasProxy ? `
              <div class="egress-box">
                <div class="sidebar-card-row">
                  <span class="tag-warn">代理 / 连接出口 IP</span>
                  <button type="button" class="link-btn" data-modal-copy="${esc(n.proxy_ip)}">复制</button>
                </div>
                <div class="mono" style="font-size:14px;font-weight:700">${esc(n.proxy_ip)}</div>
                <div class="egress-row">
                  <span>${esc(n.proxy_region || '-')}</span>
                  ${n.proxy_isp || n.proxy_isp_code ? ispBadgeHtml(n.proxy_isp, n.proxy_isp_code) : ''}
                </div>
              </div>
            ` : ''}
          </div>
        ` : '<div class="egress-box muted">暂未探测到公网出口（节点上线重连后将自动获取）</div>'}
      </div>

      <div class="field">
        <label>本地内网网卡接口（点击可指定单条线路测速）</label>
        <div style="display:flex;flex-wrap:wrap;gap:8px">
          ${ifaces.length === 0 ? '<span class="muted">暂无接口信息</span>' : ifaces.map(i => `
            <div class="tag" style="padding:5px 9px;display:inline-flex;align-items:center;gap:8px">
              <span class="mono" style="color:var(--fg);font-weight:600">${esc(i.name)}</span>
              <span class="mono">${esc(i.ip)}</span>
              ${i.public_ip ? `<span class="mono" style="color:var(--primary)">→ ${esc(i.public_ip)}</span>` : ''}
              ${n.status === 'online' ? `<button type="button" class="link-btn" data-iface-test="${esc(n.id)}|${esc(i.name)}">测此线路</button>` : ''}
            </div>
          `).join('')}
        </div>
      </div>

      <form id="edit-node-form" class="form-stack" style="padding-top:8px;border-top:1px solid var(--border)">
        <div class="grid-2">
          <div class="field">
            <label for="edit-node-name">修改节点名称</label>
            <input id="edit-node-name" type="text" value="${esc(n.name)}" required />
          </div>
          <div class="field">
            <label for="edit-node-group">修改归属分组</label>
            <input id="edit-node-group" type="text" value="${esc(n.group_name || '默认分组')}" required />
          </div>
        </div>
        <div style="display:flex;justify-content:space-between;align-items:center;gap:10px">
          <button id="btn-delete-node" type="button" class="btn btn-danger">删除此节点</button>
          <button type="submit" class="btn btn-primary">保存修改</button>
        </div>
      </form>
    `;

    document.getElementById('detail-modal').classList.remove('hidden');

    body.querySelectorAll('[data-modal-copy]').forEach(btn => {
      btn.addEventListener('click', () => copyText(btn.getAttribute('data-modal-copy'), '出口 IP 已复制'));
    });

    const modalUpdBtn = document.getElementById('btn-modal-update-agent');
    if (modalUpdBtn) {
      modalUpdBtn.addEventListener('click', () => {
        document.getElementById('detail-modal').classList.add('hidden');
        dispatchAgentUpdate([n.id], false);
      });
    }

    body.querySelectorAll('[data-iface-test]').forEach(btn => {
      btn.addEventListener('click', () => {
        const parts = btn.getAttribute('data-iface-test').split('|');
        document.getElementById('detail-modal').classList.add('hidden');
        dispatchSpeedtest([parts[0]], { engine: n.has_ookla ? 'ookla' : 'http_direct', interface: parts[1] });
      });
    });

    document.getElementById('edit-node-form').addEventListener('submit', async e => {
      e.preventDefault();
      try {
        await api(`/api/v1/nodes/${encodeURIComponent(n.id)}`, {
          method: 'PATCH',
          body: JSON.stringify({
            name: document.getElementById('edit-node-name').value.trim(),
            group_name: document.getElementById('edit-node-group').value.trim()
          })
        });
        document.getElementById('detail-modal').classList.add('hidden');
        toast('节点信息已更新', 'ok');
        await loadOverview();
      } catch (err) {
        toast(err.message, 'err');
      }
    });

    document.getElementById('btn-delete-node').addEventListener('click', async () => {
      if (!window.confirm(`确定删除节点「${n.name}」及其所有测速记录吗？`)) return;
      try {
        await api(`/api/v1/nodes/${encodeURIComponent(n.id)}`, { method: 'DELETE' });
        document.getElementById('detail-modal').classList.add('hidden');
        state.selectedNodeIds.delete(n.id);
        toast('节点已删除并断开连接', 'ok');
        await loadOverview();
      } catch (err) {
        toast(err.message, 'err');
      }
    });
  }

  async function openRawResultModal(resultId) {
    try {
      const rec = await api(`/api/v1/results/${encodeURIComponent(resultId)}`);
      let pretty = rec.raw_json || '';
      if (pretty) {
        try { pretty = JSON.stringify(JSON.parse(pretty), null, 2); } catch (_) {}
      } else {
        pretty = JSON.stringify(rec, null, 2);
      }
      state.lastRawJson = pretty;
      document.getElementById('detail-modal-title').textContent = `原始回传报文 · ${rec.task_id}`;
      document.getElementById('detail-modal-body').innerHTML = `
        <div class="muted" style="font-size:12px">节点：${esc(rec.node_name)} · 引擎：${engineName(rec.engine)} · 回传时间：${fmtTime(rec.tested_at)}</div>
        ${rec.error_msg ? `<div class="error-banner" style="white-space:pre-wrap">${esc(rec.error_msg)}</div>` : ''}
        <pre class="code-block">${esc(pretty)}</pre>
        <div style="display:flex;justify-content:flex-end">
          <button id="btn-copy-raw" type="button" class="btn btn-primary">复制 JSON</button>
        </div>
      `;
      document.getElementById('detail-modal').classList.remove('hidden');
      document.getElementById('btn-copy-raw').addEventListener('click', () => copyText(state.lastRawJson, 'JSON 已复制'));
    } catch (err) {
      toast(err.message, 'err');
    }
  }

  // ========================
  // Event Delegation (resilient to SSE / partial DOM re-renders)
  // ========================
  function initMainEventDelegation() {
    const main = document.getElementById('main-content');

    const updateDeployPre = () => {
      const pre = document.getElementById('deploy-cmd-pre');
      if (pre) pre.textContent = buildInstallCommand();
    };

    main.addEventListener('click', async e => {
      const copyIpBtn = e.target.closest('[data-copy-ip]');
      if (copyIpBtn) {
        copyText(copyIpBtn.getAttribute('data-copy-ip'), '已复制出口 IP');
        return;
      }

      const tabBtn = e.target.closest('[data-tab]');
      if (tabBtn) {
        state.activeTab = tabBtn.getAttribute('data-tab');
        renderNav();
        renderMain();
        return;
      }

      const metricBtn = e.target.closest('[data-chart-metric]');
      if (metricBtn) {
        state.chartMetric = metricBtn.getAttribute('data-chart-metric');
        renderMain();
        return;
      }

      const quickBtn = e.target.closest('[data-quick-test]');
      if (quickBtn && !quickBtn.disabled) {
        const id = quickBtn.getAttribute('data-quick-test');
        const n = state.nodes.find(x => x.id === id);
        dispatchSpeedtest([id], { engine: n && !n.has_ookla ? 'http_direct' : 'ookla' });
        return;
      }

      const detailBtn = e.target.closest('[data-detail-node]');
      if (detailBtn) {
        openNodeDetailModal(detailBtn.getAttribute('data-detail-node'));
        return;
      }

      const updNodeBtn = e.target.closest('[data-update-node]');
      if (updNodeBtn) {
        dispatchAgentUpdate([updNodeBtn.getAttribute('data-update-node')], false);
        return;
      }

      if (e.target.closest('[data-update-all-outdated]')) {
        dispatchAgentUpdate([], true);
        return;
      }

      const batchUpdBtn = e.target.closest('#btn-batch-update');
      if (batchUpdBtn && !batchUpdBtn.disabled) {
        dispatchAgentUpdate([...state.selectedNodeIds], false);
        return;
      }

      const ispBtn = e.target.closest('[data-isp-filter]');
      if (ispBtn) {
        const val = ispBtn.getAttribute('data-isp-filter');
        state.nodeISPFilter = (val === 'all' || state.nodeISPFilter === val) ? 'all' : val;
        renderMain();
        return;
      }

      const osBtn = e.target.closest('[data-os-filter]');
      if (osBtn) {
        state.nodeOSFilter = osBtn.getAttribute('data-os-filter');
        renderMain();
        return;
      }

      const groupBtn = e.target.closest('[data-group-filter]');
      if (groupBtn) {
        state.nodeGroupFilter = groupBtn.getAttribute('data-group-filter');
        renderMain();
        return;
      }

      if (e.target.closest('#btn-clear-selected')) {
        state.selectedNodeIds.clear();
        updateNodesTableBody();
        return;
      }

      const batchBtn = e.target.closest('#btn-batch-selected');
      if (batchBtn && !batchBtn.disabled) {
        openDispatchModal([...state.selectedNodeIds]);
        return;
      }

      const rawBtn = e.target.closest('[data-raw-result]');
      if (rawBtn) {
        openRawResultModal(rawBtn.getAttribute('data-raw-result'));
        return;
      }

      if (e.target.closest('#btn-copy-install')) {
        copyText(buildInstallCommand(), '一键安装命令已复制');
        return;
      }

      if (e.target.closest('#btn-rotate-token')) {
        if (!window.confirm('轮换令牌后旧令牌将立即失效（已接入节点不受影响），确认继续？')) return;
        try {
          const resp = await api('/api/v1/enrollment-token/rotate', {
            method: 'POST',
            body: JSON.stringify({ default_group: state.deploy.groupName })
          });
          state.enrollmentToken = resp.enrollment_token;
          renderMain();
          toast('已生成新的接入令牌', 'ok');
        } catch (err) {
          toast(err.message, 'err');
        }
      }
    });

    main.addEventListener('change', e => {
      const target = e.target;
      if (target.id === 'chart-node-select') {
        state.chartNodeFilter = target.value;
        renderMain();
        return;
      }
      if (target.id === 'result-node-select') {
        state.resultNodeFilter = target.value;
        renderMain();
        return;
      }
      if (target.id === 'nodes-select-all' || target.id === 'nodes-select-all-mobile') {
        const onlineVisible = getFilteredNodes().filter(n => n.status === 'online');
        if (target.checked) {
          onlineVisible.forEach(n => state.selectedNodeIds.add(n.id));
        } else {
          onlineVisible.forEach(n => state.selectedNodeIds.delete(n.id));
        }
        updateNodesTableBody();
        return;
      }
      if (target.matches('[data-select-node]')) {
        const id = target.getAttribute('data-select-node');
        if (target.checked) state.selectedNodeIds.add(id);
        else state.selectedNodeIds.delete(id);
        updateNodesTableBody();
        return;
      }
      if (target.id === 'dep-ookla') {
        state.deploy.withOokla = target.checked;
        updateDeployPre();
        return;
      }
      if (target.id === 'dep-sudo') {
        state.deploy.useSudo = target.checked;
        updateDeployPre();
      }
    });

    main.addEventListener('input', e => {
      const target = e.target;
      if (target.id === 'node-search-input') {
        state.nodeSearch = target.value;
        updateNodesTableBody();
        return;
      }
      if (target.id === 'dep-name') {
        state.deploy.nodeName = target.value;
        updateDeployPre();
        return;
      }
      if (target.id === 'dep-group') {
        state.deploy.groupName = target.value;
        updateDeployPre();
      }
    });
  }

  document.addEventListener('keydown', e => {
    if (e.key === 'Escape') {
      document.getElementById('dispatch-modal').classList.add('hidden');
      document.getElementById('detail-modal').classList.add('hidden');
    }
  });

  // Global Listeners
  document.addEventListener('click', e => {
    const tabBtn = e.target.closest('#desktop-nav [data-tab], #mobile-nav [data-tab]');
    if (tabBtn) {
      state.activeTab = tabBtn.getAttribute('data-tab');
      renderNav();
      renderMain();
      return;
    }
    const closeBtn = e.target.closest('[data-close]');
    if (closeBtn) {
      document.getElementById(closeBtn.getAttribute('data-close')).classList.add('hidden');
      return;
    }
    if (e.target.classList.contains('modal-backdrop')) {
      e.target.classList.add('hidden');
    }
  });

  document.getElementById('modal-node-list').addEventListener('change', e => {
    const id = e.target.getAttribute('data-modal-node');
    if (!id) return;
    if (e.target.checked) state.modalSelectedIds.add(id);
    else state.modalSelectedIds.delete(id);
    renderModalNodeList();
  });

  document.getElementById('btn-modal-toggle-all').addEventListener('click', () => {
    const online = state.nodes.filter(n => n.status === 'online').map(n => n.id);
    if (state.modalSelectedIds.size === online.length) state.modalSelectedIds.clear();
    else state.modalSelectedIds = new Set(online);
    renderModalNodeList();
  });

  document.getElementById('btn-open-dispatch').addEventListener('click', () => openDispatchModal());
  document.getElementById('btn-refresh').addEventListener('click', () => loadOverview());
  document.getElementById('theme-toggle-btn').addEventListener('click', toggleTheme);

  document.getElementById('btn-confirm-dispatch').addEventListener('click', () => {
    const ids = [...state.modalSelectedIds];
    if (ids.length === 0) {
      toast('请至少选择一个在线节点', 'warn');
      return;
    }
    document.getElementById('dispatch-modal').classList.add('hidden');
    dispatchSpeedtest(ids, {
      engine: document.getElementById('modal-engine').value,
      strategy: document.getElementById('modal-strategy').value,
      interface: document.getElementById('modal-interface').value.trim(),
      server_id: document.getElementById('modal-server-id').value.trim()
    });
  });

  async function doLogout() {
    await api('/api/v1/auth/logout', { method: 'POST' }).catch(() => {});
    showLogin();
  }
  document.getElementById('logout-btn').addEventListener('click', doLogout);
  document.getElementById('mobile-logout-btn').addEventListener('click', doLogout);

  document.getElementById('login-form').addEventListener('submit', async e => {
    e.preventDefault();
    const errBox = document.getElementById('login-error');
    const submitBtn = document.getElementById('login-submit');
    errBox.classList.add('hidden');
    submitBtn.disabled = true;
    try {
      await api('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({
          username: document.getElementById('login-user').value.trim(),
          password: document.getElementById('login-pass').value
        })
      });
      document.getElementById('login-pass').value = '';
      await showApp();
    } catch (err) {
      errBox.textContent = err.message;
      errBox.classList.remove('hidden');
    } finally {
      submitBtn.disabled = false;
    }
  });

  initMainEventDelegation();
  initTheme();
  checkAuth();
})();
