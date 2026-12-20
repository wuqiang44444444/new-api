const {
  resources,
  categories,
  methods,
  modes,
  metrics,
  measures,
  customers,
  keys,
  names,
  hosts,
  suppliers,
  models,
  channels,
  paths,
  providers,
  dates,
  periods,
  ranges,
  rows,
  billedLabels,
  upstreamKeys,
  scenes,
} = window.v4Samples;
// 独立评审稿。所有字段均为虚构样例，不读取应用、浏览器存储或远端数据。
const $ = (id) => document.getElementById(id);
const titles = {
  billing: "我的账单",
  usage: "我的用量",
  customers: "客户账单",
  analytics: "客户用量",
  upstream: "上游账单",
};
const icons = {
  menu: "M4 3h16a1 1 0 0 1 1 1v16a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1M9 3v18",
  moon: "M21 13a9 9 0 1 1-10-10 8 8 0 0 0 10 10Z",
  sun: "M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1 1m12 12 1 1M5 19l1-1M18 6l1-1M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0",
  refresh: "M3 11a9 9 0 0 1 16-5l2 3m0-6v6h-6M21 13A9 9 0 0 1 5 18l-2-3m0 6v-6h6",
  search: "M17 17l4 4M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0",
  more: "M5 12h.1M12 12h.1M19 12h.1",
  close: "M6 6l12 12M6 18 18 6",
  info: "M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0M12 11v5M12 7h.01",
  bill: "M5 3h14v18l-3-2-4 2-4-2-3 2z M9 8h6M9 13h4",
  graph: "M3 4v16h18M6 15l5-6 4 3 6-8",
  cloud: "M6 18a5 5 0 0 1 0-10 7 7 0 0 1 13 3 3.5 3.5 0 1 1 0 7z",
  users: "M14 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0M3 20a7 6 0 0 1 14 0M17 4a4 4 0 0 1 0 8M19 15q3 1 3 5",
  bars: "M5 19v-6h3v6zM11 19V4h3v15zM17 19V9h3v10z",
  down: "M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5",
};
const icon = (name) =>
  `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${icons[name]}"/></svg>`;
document.querySelectorAll("[data-icon]").forEach((el) => (el.innerHTML = icon(el.dataset.icon)));
const esc = (s) =>
  String(s)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
const num = (n) => (n == null ? "—" : n.toLocaleString("zh-CN", { maximumFractionDigits: 8 }));
const short = (n) =>
  n >= 1000000
    ? +(n / 1000000).toFixed(1) + "M"
    : n >= 1000
      ? +(n / 1000).toFixed(1) + "k"
      : num(n);
let state, route, admin, usage, up, actual, days, missing, data, scoped;
const jobs = [];
const balanceTimes = {};
let toastTimer;
function toast(message) {
  $("notice").textContent = message;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => ($("notice").textContent = ""), 3200);
}
function button(label, action, value = "", style = "", attrs = "") {
  return `<button class="${style}" data-act="${action}" data-val="${esc(value)}" ${attrs}>${label}</button>`;
}
function select(key, label, options, empty) {
  return `<select id="${key}" aria-label="${label}">${empty ? `<option value="">${empty}</option>` : ""}${Object.entries(
    options,
  )
    .map(
      ([k, v]) =>
        `<option value="${k}" ${String(state[key]) === k ? "selected" : ""}>${esc(v)}</option>`,
    )
    .join("")}</select>`;
}
function tabs(key, options) {
  return (
    '<div class="switch">' +
    Object.entries(options)
      .map(([k, v]) => button(v, key, k, "", `aria-pressed="${state[key] === k}"`))
      .join("") +
    "</div>"
  );
}
function table(head, body) {
  if (!body.length) return '<div class="empty">当前范围没有记录，请调整筛选条件。</div>';
  return (
    '<div class="tablebox"><table><thead><tr>' +
    head.map((h) => "<th>" + h + "</th>").join("") +
    "</tr></thead><tbody>" +
    body
      .map(
        (row) =>
          "<tr>" +
          row
            .map(
              (cell, i) =>
                `<td data-label="${esc(
                  head[i]
                    .replace(/<[^>]*>/g, "")
                    .replace(/[↑↓↕]/g, "")
                    .trim(),
                )}">${cell}</td>`,
            )
            .join("") +
          "</tr>",
      )
      .join("") +
    "</tbody></table></div>"
  );
}
function sum(list, key) {
  let total = null;
  for (const r of list) {
    const n = key === "paid" || key === "original" ? r[key] : r[up ? "report" : "usage"][key];
    if (n != null) total = (total ?? 0) + n;
  }
  if (!list.length && !missing && ["calls", "paid", "original"].includes(key)) return 0;
  return total;
}
function groupId(r, key) {
  if (up && key === "channel") return String(r.model);
  if (up && key === "model") return String(providers.indexOf(providers[r.model]));
  return String(r[key]);
}
function group(list, key) {
  const groups = new Map();
  for (const r of list) {
    const name = groupId(r, key);
    if (!groups.has(name)) groups.set(name, []);
    groups.get(name).push(r);
  }
  return [...groups];
}
function formatName(key, id) {
  if (key === "date") return dateLabel(id);
  if (key === "category") return categories[id];
  if (key === "mode") return modes[id] || "独立存储";
  if (key === "method") return methods[id];
  if (key === "customer") return customers[id] + " · #" + (101 + Number(id));
  if (key === "key") return keys[id] + " · #" + (41 + Number(id));
  if (key === "host") return suppliers()[id];
  if (key === "channel") return channels[id];
  return (up ? providers : models)[id];
}
function share(value, total) {
  if (value == null || !total) return "—";
  const p = (value / total) * 100;
  return `<div class="share"><em class="track"><i style="width:${p}%"></i></em><span>${p.toFixed(1)}%</span></div>`;
}
const dialog = $("dialog");
function modal(title, body, wide = false) {
  dialog.className = wide ? "wide" : "";
  dialog.innerHTML =
    '<div class="between panelhead"><h2 id="dialog-title">' +
    esc(title) +
    "</h2>" +
    button(icon("close"), "close", "", "ghost", 'aria-label="关闭"') +
    '</div><div class="body">' +
    body +
    "</div>";
  if (!dialog.open) dialog.showModal();
  dialog.scrollTop = 0;
}
function pairs(items) {
  return (
    "<dl>" +
    items.map(([name, v]) => "<dt>" + name + "</dt><dd>" + esc(v) + "</dd>").join("") +
    "</dl>"
  );
}
const balances = [
  [
    ["连接 A · 文本主线", "USD 1,842.30", "余额"],
    ["连接 B · 对话专线", "USD 1,842.30", "余额"],
  ],
  [["连接 C · 视频主线", "CNY 8,290.00", "余额"]],
  [["连接 D · 绘图专线", "18,300 积分", "积分"]],
  [["连接 E · 视频快线", "—", "暂不支持"]],
  [["连接 F · 备用线路", "USD 820.00", "余额"]],
];
function rename(id) {
  modal(
    "为上游命名",
    pairs([["域名", hosts[id]]]) +
      '<form id="renameForm"><label>上游名称<input name="name" required maxlength="255" placeholder="输入业务人员熟悉的名称" value="' +
      esc(names[id]) +
      '"></label><p>同域名所有路径和渠道共用此名称。仅当前预览有效。</p><br><div class="row actions">' +
      (names[id] ? button("清除名称", "forget", id, "link", 'type="button"') : "") +
      '<button class="primary" type="submit">保存名称</button></div></form>',
  );
  const form = $("renameForm");
  form.elements.name.focus();
  form.onsubmit = (e) => {
    e.preventDefault();
    const input = form.elements.name;
    const value = input.value.trim();
    if (!value) {
      input.value = "";
      input.reportValidity();
      return;
    }
    names[id] = value;
    dialog.close();
    render();
    toast("上游名称已更新");
  };
}
const dateLabel = (d) => `${+d.slice(5, 7)} 月 ${+d.slice(-2)} 日`;
const span = (a) =>
  a.length === 1 ? dateLabel(a[0]) : dateLabel(a[0]) + " – " + dateLabel(a.at(-1));
const money = (n) =>
  n == null
    ? "—"
    : new Intl.NumberFormat("zh-CN", { style: "currency", currency: state.currency }).format(
        n / 100,
      );
const link = (name, act, id = "", attr = "") => button(name, act, id, "link", attr);
const selected = (k) => state[k] !== "";
const allowed = () => state.scene !== "denied";
const allCustomers = () => admin && !selected("customer");
const hostTitle = (i) => (names[i] ? names[i] + " · " + hosts[i] : hosts[i]);
const meter = (k) => metrics[k];
const available = (list) => Object.keys(metrics).filter((k) => sum(list, k) != null);
const sceneNames = {
  normal: "标准演示",
  split: "图文 · 消费与计费",
  kimi: "35 次 · 无计费分项",
  piece: "图片 · 按张计费",
  storage: "仅缓存存储",
  old: "历史 · 仅计费分项",
  call: "纯按次",
  rankError: "排行暂不可用",
  gap: "数据不完整",
  empty: "本期无消费",
  pending: "部分待结算",
  missingDiscount: "历史折扣缺失",
  usd: "美元站点",
  statement: "供应商月账单",
  denied: "无余额权限",
  failed: "余额查询失败",
};
let prior,
  previous,
  compareOK,
  backState,
  exportScope,
  details,
  refreshed = false;
const emptyFields = {
  resource: "",
  mode: "",
  focus: "",
  metric: "calls",
  customer: "",
  model: "",
  key: "",
  host: "",
  day: "",
  pendingOnly: false,
};
function navigate() {
  const [target, view, scene] = location.hash.slice(1).split("/");
  route = Object.hasOwn(titles, target) ? target : "billing";
  up = route === "upstream";
  usage = route === "analytics" || route === "usage";
  admin = route === "customers" || route === "analytics";
  state = {
    ...emptyFields,
    resource: usage && Object.hasOwn(resources, view) ? view : "",
    scene: "normal",
    period: usage ? "thirty" : "month",
    group: admin ? "customer" : up ? "channel" : "model",
    metric: "",
    compare: false,
    desc: true,
    expanded: false,
    currency: "CNY",
    hidden: null,
    order: up ? "calls" : "total",
  };
  backState = null;
  $("notice").textContent = "";
  clearTimeout(toastTimer);
  document.querySelectorAll("nav a").forEach((a) => {
    if (a.hash === "#" + route) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  });
  $("scene").innerHTML = Object.entries(sceneNames)
    .filter(([k]) =>
      [
        "normal",
        "gap",
        "empty",
        ...(!up ? Object.keys(scenes) : []),
        ...(up
          ? ["statement", "denied", "failed"]
          : usage
            ? ["rankError"]
            : ["pending", "missingDiscount", "usd"]),
      ].includes(k),
    )
    .map(([k, v]) => `<option value="${k}">${v}</option>`)
    .join("");
  if (!up && Object.hasOwn(scenes, scene)) {
    state.scene = scene;
    state.period = "day";
    $("scene").value = scene;
  }
  document.title = titles[route] + " · TokenAI V4 演示";
  document.body.classList.remove("opened");
  dialog.close();
  render();
  window.scrollTo(0, 0);
}
let resourceRows, options, showMode;
const mixedModes = (list) =>
  list.some((r) => r.mode === "regular") && list.some((r) => r.mode === "batch");
function choices(list, resource) {
  if (!resource) return [{ metric: "calls", focus: "" }];
  return measures[resource]
    .filter((k) => list.some((r) => r.usage[k] > 0))
    .map((metric) => ({ metric, focus: "" }));
}
// V4 独立的虚构逐笔折扣快照，两个站点使用不同合同。金额沿用 V2，展示时不复算。
const sampleRatios = {
  CNY: [0.8, 0.7, 0.77, 0.85, 0.86, 0.83, 0.8, 0.75, 0.7, 0.8, 0.75, 0.83],
  USD: [0.6, 1, 0.78, 0.8, 0.78, 0.85, 0.7, 0.7, 1, 0.7, 1, 0.83],
};
function sampleCharge(r) {
  if (Object.hasOwn(scenes, state.scene)) return r;
  let contractRatio = sampleRatios[state.currency][r.model];
  if (r.model === 0 && r.key === 1) contractRatio = state.currency === "USD" ? 0.7 : 0.85;
  if (state.scene === "missingDiscount" && (r.model === 2 || (r.model === 1 && r.key === 0)))
    contractRatio = null;
  const amounts = state.currency === "USD" ? { paid: r.usdPaid, original: r.usdOriginal } : {};
  return { ...r, ...amounts, contractRatio };
}
function discountText(ratio) {
  if (ratio == null) return "未记录";
  return ratio === 1 ? "无折扣" : num(ratio * 10) + " 折";
}
function discountCell(list) {
  const ratios = [...new Set(list.map((r) => r.contractRatio))];
  const known = ratios.filter((r) => r != null).sort((a, b) => a - b);
  if (!known.length) return "<small>未记录</small>";
  const value = known.length <= 2 ? known.map(discountText).join("、") : `${known.length} 种折扣`;
  return value + (known.length < ratios.length ? "<small>部分未记录</small>" : "");
}
function dataset() {
  days = ranges[state.period];
  const start = dates.indexOf(days[0]);
  previous = dates.slice(start - days.length, start);
  missing = state.scene === "gap" ? days[Math.max(0, days.length - 2)] : null;
  actual = days.filter((d) => d !== missing);
  const fields = up ? ["host", "mode"] : ["customer", "model", "key", "mode"];
  const matches = (r) =>
    (admin || up || r.customer === 0) &&
    fields.every((k) => !selected(k) || String(r[k]) === state[k]) &&
    (!state.pendingOnly || r.pending);
  const source = scenes[state.scene] || rows;
  data = state.scene === "empty" ? [] : source.filter((r) => actual.includes(r.date) && matches(r));
  if (!up && !usage) data = data.map(sampleCharge);
  if (state.scene === "pending")
    data = data.map((r) =>
      r.key === 0 && +r.ref.slice(1) % 113 === 0 ? { ...r, paid: null, unsettled: true } : r,
    );
  showMode = up && selected("host") && mixedModes(data);
  if (usage) {
    resourceRows = { "": data };
    for (const k of Object.keys(resources)) {
      const options = choices(data, k);
      resourceRows[k] = options.length
        ? data.filter((r) => options.some((m) => r.usage[m.metric] != null))
        : [];
    }
    if (!state.resource && !sum(data, "calls") && sum(data, "hours") > 0) {
      state.resource = "cache";
      state.metric = "hours";
    }
    if (state.resource && !resourceRows[state.resource].length) {
      state.resource = "";
      state.metric = "calls";
    }
    showMode = !!(selected("model") || selected("key")) && mixedModes(data);
    options = choices(data, state.resource);
    if (!options.some((o) => o.metric === state.metric))
      state.metric = options[0]?.metric || "calls";
    const matchMetric = (r) => r.usage[state.metric] != null;
    data = data.filter(matchMetric);
    prior =
      admin && state.compare && !missing && data.length
        ? source.filter((r) => previous.includes(r.date) && matches(r) && matchMetric(r))
        : [];
    compareOK = prior.length > 0;
  }
  scoped = state.day ? data.filter((r) => r.date === state.day) : data;
}
function change(k, v) {
  if (k === "scene") {
    Object.assign(state, emptyFields, {
      compare: false,
      group: admin ? "customer" : up ? "channel" : "model",
    });
    backState = null;
    if (Object.hasOwn(scenes, v)) state.period = "day";
    else if (Object.hasOwn(scenes, state.scene)) state.period = usage ? "thirty" : "month";
    state.currency = v === "usd" ? "USD" : "CNY";
    if (v === "statement") state.period = "last";
    if (v === "denied" && !rows.some((r) => String(r.host) === state.host)) state.host = "";
    refreshed = false;
    state.pendingOnly = false;
  }
  if (k === "period") {
    state.metric = "";
    state.resource = "";
    state.focus = "";
    state.compare = false;
  }
  if (k === "customer") {
    if (allCustomers() && v !== "") backState = { ...state, scroll: scrollY };
    state.key = "";
    state.group = v === "" ? "customer" : selected("model") ? "key" : "model";
  }
  if (k === "model") state.group = v === "" ? "model" : allCustomers() ? "customer" : "key";
  if (k === "key") state.group = v === "" ? "key" : "model";
  if (k === "host") {
    state.group = "channel";
    state.mode = "";
  }
  if (k === "resource") {
    state.metric = "";
    state.focus = "";
  }
  if (k === "indicator") {
    const [method, metric] = v.split(":");
    state.focus = method;
    state.metric = metric;
  } else state[k] = v;
  if (!["group", "day", "compare"].includes(k)) state.day = "";
  state.order = up ? "calls" : "total";
  state.desc = true;
  state.expanded = false;
  render();
}
function resourceNav() {
  const buttons = Object.entries({ "": "全部用量", ...resources })
    .map(([id, label]) => {
      const list = resourceRows[id];
      if (!list.length && id && state.resource !== id) return "";
      if (!id && sum(list, "calls") === 0 && sum(list, "hours") > 0) return "";
      const active = id === state.resource;
      const metric = active
        ? state.metric
        : id
          ? measures[id].find((k) => sum(list, k) > 0)
          : "calls";
      const value = metric && list.length ? sum(active ? data : list, metric) : null;
      const line =
        value == null
          ? "暂无记录"
          : short(value) + " " + (metric === "calls" ? "次调用" : meter(metric));
      return button(
        `<b>${label}</b><small>${line}</small><small aria-hidden="true" class="compactMetric">${line
          .replace(/图片|音频|视频|缓存与存储/g, "")
          .replace("计费（张）", "计费张数")
          .replace("（秒）", "秒")}</small>`,
        "resource",
        id,
        "view",
        `aria-pressed="${id === state.resource}" title="${value == null ? "暂无记录" : meter(metric) + " " + num(value)}"`,
      );
    })
    .join("");
  return `<div class="views" aria-label="按资源查看">${buttons}</div>`;
}
function filters() {
  const controls = [
    scenes[state.scene]
      ? '<span class="fixed-period">2026 年 12 月 18 日</span>'
      : select("period", "统计时间", periods),
  ];
  if ((admin && allCustomers()) || (up && !selected("host")))
    controls.push(button(icon("search") + (up ? "搜索上游" : "搜索客户"), "search"));
  const chips = ["customer", "host", "model", "key", "mode"].filter(selected);
  for (const k of chips) {
    if (route === "customers" && k === "customer") {
      controls.push(link("← 返回客户列表", "back"));
      continue;
    }
    const name = esc(k === "host" ? hostTitle(state.host) : formatName(k, state[k]));
    controls.push(button(name + icon("close"), "remove", k, "chip", `aria-label="移除 ${name}"`));
  }
  if (showMode) controls.push(select("mode", "调用方式", modes, "全部调用方式"));
  if (chips.filter((k) => route !== "customers" || k !== "customer").length > 1)
    controls.push(link("清除全部", "reset"));
  return `<div class="filters row">${controls.join("")}</div>`;
}
function batchInfo(list) {
  if (state.mode !== "batch" || !list.length) return "";
  const batches = list.every((r) => r.batchId)
    ? `${num(new Set(list.map((r) => r.batchId)).size)} 个批次 · `
    : "";
  return `<small>${batches}${num(list.length)} 条请求</small>`;
}
function sortButton(label, id) {
  return button(
    `${label} ${state.order === id ? (state.desc ? "↓" : "↑") : "↕"}`,
    "sort",
    id,
    "sort",
    `aria-label="按${label}排序"`,
  );
}
function sortRows(list, get) {
  return list.sort((a, b) => {
    const x = get(a),
      y = get(b);
    if (x == null || y == null) return Number(x == null) - Number(y == null);
    return state.desc ? y - x : x - y;
  });
}
function search(domains) {
  const entries = domains
    ? hosts.map((_, i) =>
        allowed() || rows.some((r) => r.host === i && actual.includes(r.date)) ? hostTitle(i) : "",
      )
    : customers.map((_, i) => formatName("customer", i));
  const k = domains ? "host" : "customer";
  modal(
    domains ? "选择上游" : "选择客户",
    `<input id="lookup" type="search" aria-label="搜索" placeholder="${domains ? "名称或域名" : "客户名称或 ID"}"><div id="matches"></div>`,
  );
  $("lookup").oninput = () => {
    const q = $("lookup").value.trim().toLowerCase();
    const result = entries
      .map((s, i) => (s && s.toLowerCase().includes(q) ? button(esc(s), k, i, "ghost") : ""))
      .join("");
    $("matches").innerHTML =
      (!q ? button(domains ? "全部上游" : "全部客户", k, "", "ghost") : "") +
      (result || "<p>没有找到匹配结果</p>");
  };
  $("lookup").oninput();
  $("lookup").focus();
}
function statusBar() {
  let label = missing
    ? `<span class="warn">${dateLabel(missing)} 数据尚未完整，仅统计其余日期</span>`
    : `数据截至 ${dateLabel(days.at(-1))}`;
  if (!actual.length) label = `${dateLabel(missing)} 数据整理中`;
  if (usage) label = missing ? span(days) + " · " + label : span(days);
  return `<div class="note">${label}（北京时间）${up ? (allowed() ? " · 余额为当前查询结果" : "") : usage || allCustomers() ? "" : `<span>每日 03:00 起统计前一天的消费</span>${link("今天的使用记录 ↗", "logs")}`}</div>`;
}
function pageActions() {
  if (usage) return "";
  let dl = allCustomers() ? "导出全部客户明细" : "导出明细";
  if (up) dl = "下载用量明细";
  return `<div class="row actions">${up && allowed() ? button(icon("refresh") + "刷新余额", "refresh") : ""}${button(icon("down") + dl, "export", "", "primary", data.length ? "" : "disabled")}${button(icon("more"), "jobs", "", "ghost", 'aria-label="导出记录" title="导出记录"')}</div>`;
}
function render() {
  dataset();
  const single = admin && selected("customer");
  const title = single && !usage ? customers[state.customer] + "的账单" : titles[route];
  let html = "";
  html += `<div class="between title"><h1>${title}${single && !usage ? ` <small>#${101 + Number(state.customer)}</small>` : ""}</h1>${pageActions()}</div>${filters()}${statusBar()}${usage ? resourceNav() : ""}${batchInfo(data)}`;
  if (up) html += upstream();
  else if (!actual.length)
    html += '<div class="panel empty">这一天的统计还未完成，请稍后再看。</div>';
  else if (usage)
    html += data.length
      ? analytics()
      : `<section class="panel empty">当前条件下没有用量记录。${link("清除筛选", "reset")}</section>`;
  else html += billing();
  $("v3").href = "v3.html#" + route + (usage && state.resource ? "/" + state.resource : "");
  $("content").innerHTML = html;
  const bar = document.querySelector(".views");
  if (bar && bar.scrollWidth > bar.clientWidth) {
    const active = bar.querySelector('[aria-pressed="true"]');
    if (active)
      bar.scrollLeft = Math.max(
        0,
        active.offsetLeft - bar.offsetLeft - (bar.clientWidth - active.clientWidth) / 2,
      );
  }
}
function groupAction(text, act, k, id) {
  return link(text, act, k + ":" + id);
}
const consumptionKeys = ["calls", ...Object.values(measures).flat()];
const billedKeys = Object.keys(billedLabels);
const primaryLabels = {
  input: "输入",
  output: "输出",
  imageOutput: "图片输出",
  imageInput: "图片输入",
  task: "视频生成",
  seconds: "计费时长",
  images: "计费图片",
  audioInput: "音频输入",
  audioOutput: "音频输出",
  hours: "缓存存储",
  read: "缓存读取",
  write: "缓存写入",
  delivered: "交付图片",
};
function primary(list, extra = false) {
  const order = extra
    ? [
        "imageOutput",
        "imageInput",
        "images",
        "task",
        "seconds",
        "audioOutput",
        "audioInput",
        "hours",
        "read",
        "write",
        "delivered",
      ]
    : [
        "imageOutput",
        "images",
        "task",
        "seconds",
        "audioOutput",
        "audioInput",
        "input",
        "output",
        "imageInput",
        "hours",
        "read",
        "write",
        "delivered",
      ];
  const items = [];
  for (const k of order) {
    const n = sum(list, k);
    if (n == null) continue;
    const unit =
      { hours: " Token·小时", seconds: " 秒", images: " 张", delivered: " 张" }[k] || " Token";
    items.push(`<span>${primaryLabels[k]} <b>${num(n)}</b>${unit}</span>`);
    if (items.length === 2) break;
  }
  if (items.length) return '<div class="primary-usage">' + items.join("") + "</div>";
  if (extra) return "";
  if (list.every((r) => r.method === "call")) return num(sum(list, "calls")) + " 次调用";
  return "—";
}
function storageSubtotal(list) {
  const storage = list.filter((r) => r.usage.hours != null);
  if (!storage.length) return "";
  return `<div class="storage-sub"><span>其中缓存存储费 <b>${money(sum(storage, "paid"))}</b></span><span>${num(sum(storage, "hours"))} Token·小时</span></div>`;
}
function coverageMessage(list) {
  const counts = consumptionKeys.slice(1).some((k) => sum(list, k) != null);
  if (!counts && list.some((r) => Object.keys(r.billed).length))
    return '<div class="context-note">消费用量未记录。可在用量详情中查看已记录的计费分项。</div>';
  if (!counts && list.every((r) => r.method === "call"))
    return '<div class="context-note">按次计费 · 以调用次数统计。</div>';
  return '<div class="context-note">仅统计已记录用量。输入、输出、媒体和缓存可能重叠，请勿相加。</div>';
}
function usageBlocks(list, receipt = false) {
  const counts = consumptionKeys.filter((k) => sum(list, k) != null);
  const billed = [];
  for (const k of billedKeys) {
    const recorded = list.filter((r) => r.billed[k] != null);
    if (recorded.length)
      billed.push([billedLabels[k], num(recorded.reduce((s, r) => s + r.billed[k], 0))]);
  }
  const isStorage = list.every((r) => r.method === "storage");
  const group = counts
    .filter((k) => !isStorage || k !== "calls")
    .map((k) => [meter(k), num(sum(list, k))]);
  let body = '<section class="numbers"><h3>消费用量</h3>' + pairs(group);
  if (counts.length === 1 && billed.length) body += "<small>消费用量未记录</small>";
  if (counts.some((k) => k.startsWith("audio") || (k.startsWith("image") && k !== "images")))
    body += "<small>图片、音频方向仅统计单独记录该项用量的消费。</small>";
  if (counts.some((k) => k.startsWith("write") && k !== "write"))
    body += "<small>写入总量可能已含分时长写入量，请勿相加。</small>";
  if (isStorage) body += "<small>独立存储不计调用次数。</small>";
  body += "</section>";
  if (!billed.length) return body;
  const content =
    pairs(billed) + "<small>仅统计已记录分项，各项可能重叠或含折算，请勿相加。</small>";
  return (
    body +
    (receipt
      ? '<section class="numbers billed"><h3>计费分项</h3>' + content + "</section>"
      : '<details class="numbers billed"><summary>计费分项 · ' +
        billed.length +
        " 项</summary>" +
        content +
        "</details>")
  );
}
function groupLabels(list) {
  const first = list[0];
  if (!first) return "";
  const method =
    first.method && list.every((r) => r.method === first.method) ? methods[first.method] : "";
  const unit = first.unit && list.every((r) => r.unit === first.unit) ? first.unit : "";
  return method && unit && method.endsWith(unit)
    ? method
    : [method, unit ? "单位 · " + unit : ""].filter(Boolean).join("　");
}
function receiptLine(r) {
  const storage = r.method === "storage";
  const paid = r.unsettled ? "待结算" : money(r.paid);
  const costs = [
    ["折前金额", money(r.original)],
    ["合同折扣", discountText(r.contractRatio)],
    ["应付金额", paid],
  ];
  const facts = [
    ["记录号", r.ref],
    [storage ? "计费小时" : "完成时间", r.date + " " + r.time],
    ["计费方式", methods[r.method] || "未记录"],
    ...(r.unit ? [["计费单位", r.unit]] : []),
    ["调用方式", modes[r.mode] || "缓存存储"],
  ];
  const summary = `<summary><span>${dateLabel(r.date)} <small>${r.time}</small></span><span><b>${models[r.model]}</b><small>${formatName("key", r.key)}</small></span><span>${primary([r])}</span><span>${discountText(r.contractRatio)}</span><strong>${paid}</strong><span class="toggle"></span></summary>`;
  return `<details class="receipt">${summary}<div class="receipt-content">${usageBlocks([r], true)}<section class="numbers"><h3>费用信息</h3>${pairs(costs)}${r.expression ? `<details class="expression"><summary>价格表达式</summary><code>${esc(r.expression)}</code></details>` : ""}</section><div class="metadata">${facts.map(([k, v]) => `<span>${k} · ${v}</span>`).join("")}</div></div></details>`;
}
function receipts(list) {
  return (
    '<div class="receipts"><div class="receipt-head"><span>时间</span><span>模型 / API Key</span><span>主要用量</span><span>合同折扣</span><span>应付金额</span><span></span></div>' +
    list.map(receiptLine).join("") +
    "</div>"
  );
}

function billing() {
  const all = allCustomers(),
    pending = data.filter((r) => r.unsettled).length;
  const amount = sum(data, "paid");
  let label =
    state.period === "month" && !selected("model") && !selected("key") && !state.mode
      ? "本月消费"
      : "消费金额";
  if (all) label = "客户消费合计";
  if (pending || missing) label = "已统计消费金额";
  const context = all
    ? `${group(data, "customer").length} 位消费客户`
    : `折前金额 <b>${money(sum(data, "original"))}</b>`;
  let html = `<section class="panel summary"><div><span>${label}</span><strong>${money(amount)}</strong>${storageSubtotal(data)}</div><div class="subtotals">${context}${sum(data, "calls") == null ? "" : `<span>调用 <b>${num(sum(data, "calls"))}</b> 次</span>`}</div>${all ? "" : link(icon("info") + "为什么与余额变动不一致？", "why")}</section>`;
  if (pending) html += `<p class="warn">${pending} 笔消费尚未完成结算，合计暂未包含这些金额。</p>`;
  const labels = {};
  if (!selected("model")) labels.model = "按模型";
  if (!selected("key")) labels.key = "按 API Key";
  labels.date = "按日";
  if (selected("model") && mixedModes(data)) labels.mode = "按调用方式";
  if (!all && !labels[state.group]) state.group = Object.keys(labels)[0];
  const k = all ? "customer" : state.group;
  const showDiscount = k === "model" || selected("model");
  const groups = group(data, k);
  if (k === "date") groups.sort(([a], [b]) => a.localeCompare(b));
  else groups.sort((a, b) => (sum(b[1], "paid") ?? -1) - (sum(a[1], "paid") ?? -1));
  const body = groups.map(([id, list]) => {
    const val = sum(list, "paid");
    const waiting = list.filter((r) => r.unsettled).length;
    const name = esc(formatName(k, id));
    let first = k === "date" ? name : link(name, k, id, 'title="仅查看此项"');
    if (k === "model") first += `<small>${groupLabels(list)}</small>`;
    const desc = waiting ? `<small class="warn">${waiting} 笔待结算</small>` : "";
    let action = groupAction("查看明细", "lines", k, id);
    if (all) action = link("查看账单", k, id) + "　" + groupAction("导出", "single", k, id);
    return [
      first + desc,
      `<b>${money(val)}</b>${storageSubtotal(list)}`,
      share(val, amount),
      num(sum(list, "calls")),
      money(sum(list, "original")),
      ...(showDiscount ? [discountCell(list)] : []),
      ...(!all ? [primary(list)] : []),
      action,
    ];
  });
  const heads = {
    customer: "客户",
    key: "API Key",
    model: "模型",
    category: "资源类型",
    mode: "调用方式",
    date: "日期",
  };
  return (
    html +
    `<section class="panel"><div class="panelhead between"><h2>${all ? "客户消费汇总" : "费用构成"}</h2>${all || Object.keys(labels).length === 1 ? "" : tabs("group", labels)}</div>${table([heads[k], (pending ? "已统计金额" : "消费金额") + (k === "date" ? "" : " ↓"), "费用占比", "调用次数", "折前金额", ...(showDiscount ? [`<button class="discountHelp" data-act="discountInfo" aria-label="合同折扣说明">合同折扣 ${icon("info")}</button>`] : []), ...(!all ? ["主要用量"] : []), "操作"], body)}${all ? "" : '<div class="context-note foot">仅展示主要消费用量。消费用量与计费数量可能不同，展开逐笔明细可核对。</div>'}</section>`
  );
}
const signed = (n) => (n > 0 ? "+" + num(n) : num(n));
function growth(a, b) {
  if (a == null || b == null) return "—";
  if (b === 0) return a > 0 ? "新增" : "—";
  const pct = ((a - b) / b) * 100;
  return `${pct > 0 ? "+" : ""}${pct.toFixed(1)}%`;
}
function plot(values, before, interactive) {
  const max = Math.max(...values, ...before, 1);
  const step = 100 ** Math.max(0, Math.floor(Math.log10(max) / 2) - 1);
  const cap = Math.ceil(max / 4 / step) * 4 * step;
  const n = values.length,
    x = (i) => ((i + 0.5) * 1000) / n,
    y = (v) => 148 - (138 * v) / cap;
  function curve(series, old) {
    let lines = "",
      pts = [];
    function draw() {
      if (!pts.length) return;
      const first = pts[0],
        last = pts.at(-1);
      const line = "M" + pts.join(" L");
      if (!old)
        lines += `<path fill="url(#area)" d="${line} L${last.split(",")[0]},148 L${first.split(",")[0]},148Z"/>`;
      lines += `<path d="${line}" fill="none" stroke="var(--${old ? "chart-3" : "primary"})" stroke-width="2.3" ${old ? 'stroke-dasharray="5 5"' : ""} vector-effect="non-scaling-stroke" />`;
      pts = [];
    }
    series.forEach((v, i) => {
      if (v == null) draw();
      else pts.push(`${x(i)},${y(v)}`);
    });
    draw();
    return lines;
  }
  if (!values.some((v) => v != null))
    return '<div class="empty">当前范围未记录这项用量，可切换指标或清除筛选。</div>';
  const axis = Array.from(
    { length: 5 },
    (_, i) =>
      `<div class="gridline" style="top:${10 + 34.5 * i}px"><small>${short((cap * (4 - i)) / 4)}</small></div>`,
  ).join("");
  const marks = values
    .map((v, i) => {
      const d = days[i],
        selectedDay = d === state.day;
      const tip =
        dateLabel(d) +
        " · " +
        (v == null ? (d === missing ? "数据不完整" : "未记录") : num(v)) +
        (before.length ? "　上期 " + num(before[i]) : "");
      const dot = v == null ? "" : `<i style="top:${y(v)}px"></i>`;
      const stamp =
        i === 0 || i === n - 1 || (i % Math.ceil(n / 6) === 0 && i < n - 2)
          ? `<small>${+d.slice(5, 7)}/${+d.slice(-2)}</small>`
          : "";
      return button(
        dot + stamp + `<span>${tip}</span>`,
        interactive ? "day" : "readPoint",
        d,
        "point " + (v == null ? "gap" : ""),
        `aria-label="${tip}" ${interactive ? `aria-pressed="${selectedDay}"` : ""} ${v == null ? 'aria-disabled="true"' : ""} style="--align:${i < n * 0.25 ? "0%" : i >= n * 0.75 ? "-100%" : "-50%"}"`,
      );
    })
    .join("");
  return `<div class="chart">${axis}<svg viewBox="0 0 1000 150" preserveAspectRatio="none" aria-hidden="true"><defs><linearGradient id="area" x2="0" y2="1"><stop stop-color="var(--chart-1)" stop-opacity=".25"/><stop offset="1" stop-color="var(--chart-1)" stop-opacity=".02"/></linearGradient></defs>${curve(before, true)}${curve(values, false)}</svg><div class="marks">${marks}</div></div>`;
}
function daily(list, range, k) {
  const map = new Map(group(list, "date"));
  return range.map((d) => (d === missing ? null : sum(map.get(d) || [], k)));
}
function analytics() {
  const k = state.metric,
    total = sum(data, k),
    series = daily(data, days, k);
  const high = Math.max(...series.filter((v) => v != null));
  const peak = series.indexOf(high);
  const enabled = compareOK && admin;
  const canCompare = admin && !missing && data.length > 0 && !scenes[state.scene];
  let stats = [[`本期${meter(k)}`, num(total)]];
  if (enabled) stats.push(["较上期", growth(total, sum(prior, k))]);
  if (admin && !missing)
    stats.push(["日均用量", series.includes(null) ? "—" : num(+(total / days.length).toFixed(1))]);
  if (!missing && peak >= 0 && high > 0)
    stats.push([`最高日 · ${dateLabel(days[peak])}`, num(high)]);
  let selector = "";
  if (options.length > 1) {
    selector = `<select id="indicator" aria-label="分析指标">${options.map(({ metric }) => `<option value=":${metric}" ${k === metric ? "selected" : ""}>${meter(metric)}</option>`).join("")}</select>`;
  }
  const legend = canCompare
    ? button(
        enabled ? `上期 ${span(previous)}` : "对比上期",
        "compare",
        "",
        "compare",
        `aria-pressed="${state.compare}"`,
      )
    : "";
  const label = options.length === 1 && state.resource ? `<small>${meter(k)}</small>` : "";
  let html = `<section class="panel trend"><div class="between trendbar"><div class="row">${selector ? label + selector : "<h2>每日趋势</h2>" + label}</div>${legend}</div><div class="stats">${stats.map(([s, v]) => `<div><small>${s}</small><strong>${v}</strong></div>`).join("")}</div>`;
  if (admin && (missing || (state.compare && !enabled)))
    html += "<small>比较周期缺少数据，暂不展示增幅。</small>";
  if (["imageInput", "imageOutput", "audioInput", "audioOutput"].includes(k))
    html += '<div class="context-note">仅统计单独记录该项用量的消费，占比以已记录用量为准。</div>';
  if (state.resource === "cache")
    html +=
      k === "hours"
        ? '<div class="context-note">按小时记录的缓存存储量不产生调用。存储费已包含在账单应付金额中。</div>'
        : '<div class="context-note">写入总量可能已含各期限的写入量，请勿相加。</div>';
  if (!state.resource) html += coverageMessage(data);
  html += plot(series, enabled ? daily(prior, previous, k) : [], true) + "</section>";
  if (state.day)
    html += `<div class="between day">${dateLabel(state.day)}排行 · ${meter(k)} ${num(sum(scoped, k))}${link("恢复区间排行", "day")}</div>`;
  html +=
    state.scene === "rankError"
      ? '<section class="panel panelhead"><h2>用量排行</h2><p role="status">排行未能加载，以上趋势仍可查看。</p>' +
        button("重新加载排行", "retryRank") +
        "</section>"
      : rank();
  if (admin)
    html +=
      "<details><summary>如何评估资源需求？</summary>按模型查看日用量、增量与主要客户。估算机器数还要结合分钟级请求量、Token 吞吐和响应时间。客户消费用量可能与上游实际报告量不同。</details>";
  return html;
}
const dimNames = { model: "模型", customer: "客户", key: "API Key" };
function rank() {
  const dims = admin ? ["customer", "model"] : ["model", "key"];
  const remaining = dims.filter((d) => !selected(d));
  if (!remaining.length) remaining.push("key");
  if (!remaining.includes(state.group)) state.group = remaining[0];
  const dim = state.group,
    k = state.metric,
    total = sum(scoped, k);
  const compare = compareOK && !state.day;
  const old = new Map(compare ? group(prior, dim) : []);
  const list = group(scoped, dim)
    .filter(([, rs]) => k !== "calls" || sum(rs, "calls") > 0)
    .map(([id, records]) => {
      const value = sum(records, k);
      const before = old.has(id) ? sum(old.get(id), k) : null;
      return { id, records, total: value, before, delta: before == null ? null : value - before };
    });
  const top = list
    .map((r) => r.total)
    .sort((a, b) => b - a)
    .slice(0, 3)
    .reduce((a, b) => a + b, 0);
  sortRows(list, (r) => r[state.order]);
  const summary = !state.resource && !compare;
  const aux = summary ? ["input", "output"].filter((k) => sum(scoped, k) != null) : [];
  const other = summary && scoped.some((r) => primary([r], true) !== "");
  const fields = [
    dimNames[dim],
    sortButton(meter(k), "total"),
    state.resource ? "占已记录用量" : "调用占比",
  ];
  if (compare) fields.push("上期", sortButton("增减量", "delta"), "增长率");
  fields.push(...aux.map(meter));
  if (other) fields.push("其他用量");
  fields.push("操作");
  const body = (state.expanded ? list : list.slice(0, 10)).map(
    ({ id, records, total: value, before, delta }) => {
      const title = esc(formatName(dim, id));
      const canDrill = admin ? dim !== "key" : remaining.length > 1;
      let name = canDrill ? link(title, dim, id) : `<b>${title}</b>`;
      if (dim === "model") name += `<small>${groupLabels(records)}</small>`;
      const cells = [name, `<b>${num(value)}</b>`, share(value, total)];
      if (compare) cells.push(numberCell(before), signed(delta), growth(value, before));
      cells.push(...aux.map((key) => numberCell(sum(records, key))));
      if (other) cells.push(primary(records, true) || "—");
      cells.push(groupAction("用量详情", "meters", dim, id));
      return cells;
    },
  );
  const toggle =
    remaining.length > 1
      ? tabs("group", Object.fromEntries(remaining.map((d) => [d, "按" + dimNames[d]])))
      : "";
  const more =
    list.length > 10
      ? `<div class="expand">${link(state.expanded ? "收起至前 10 项" : `查看全部 ${list.length} 项`, "expand")}</div>`
      : "";
  const concentration =
    dim === "customer" && list.length > 3 && total > 0
      ? `<small>前 3 位占 ${((top / total) * 100).toFixed(1)}%</small>`
      : "";
  return `<section class="panel ranking"><div class="between panelhead"><div class="row"><h2>${state.day ? "当日" : missing ? "已统计" : ""}${dimNames[dim]}排行</h2>${concentration}</div>${toggle}</div>${table(fields, body)}${more}</section>`;
}
function numberCell(n) {
  return n == null
    ? button(
        "—",
        "reason",
        "",
        "dash",
        'aria-label="未记录，查看说明" title="当前范围没有这项记录"',
      )
    : num(n);
}
const invoices = ["USD 365.42", "CNY 2,817.30"];
function balanceCell(i) {
  const entries = balances[i];
  if (entries.length > 1) return link(`查看 ${entries.length} 个连接`, "balance", i);
  const [key, val, status] = entries[0];
  if (status === "暂不支持") return "<small>暂不支持</small>";
  if (i === 1 && state.scene === "failed" && !refreshed)
    return link("查询失败 · 重试", "refresh", i);
  return `<b>${val}</b><small>${balanceTimes[key] || "12 月 19 日 10:32"}</small>`;
}
function connections(i) {
  if (!allowed()) return;
  const body = balances[i].map(([name, v, type]) => [
    name,
    v,
    type === "暂不支持" ? type : balanceTimes[name] || "12 月 19 日 10:32",
  ]);
  modal(
    hostTitle(i) + " · 当前余额",
    table(["关联连接", "当前余额", "查询时间（北京时间）"], body) +
      "<p>多个连接可能使用同一账户，余额分别展示，不相加。</p>" +
      button("刷新余额", "refresh", i),
  );
}

const defaultColumns = ["input", "output", "imageOutput", "task"];
function upstreamMeasures() {
  const keys = upstreamKeys;
  return keys.filter((k) => k !== "calls" && sum(data, k) != null);
}
function upstream() {
  const invoice = state.scene === "statement" && state.period === "last";
  const single = selected("host");
  const pending = data.filter((r) => r.pending).length;
  let msg = invoice
    ? "仅有供应商整月费用，下载文件仅包含用量。"
    : "暂无本期供应商账单金额，可查看用量并下载明细。";
  if (invoice && state.mode) msg = "整月费用覆盖全部调用方式，下载文件仅含选定的用量。";
  if (state.scene === "statement" && !invoice) msg = "供应商仅提供整月费用，选择完整月份后查看。";
  if (state.pendingOnly)
    msg = "仅显示用量待确认的调用。部分请求中断后尚未取得用量，不影响客户已记录的消费。";
  const shown = defaultColumns;
  const ms = upstreamMeasures().filter((k) =>
    state.hidden === null ? shown.includes(k) : !state.hidden.includes(k),
  );
  let html = `<div class="between caption"><span>${msg}</span>${pending || state.pendingOnly ? button(state.pendingOnly ? "取消待确认筛选" : `${pending} 笔用量待确认 ›`, "pending", "", "warning") : ""}</div>`;
  if (!ms.includes(state.order) && state.order !== "calls") state.order = "calls";
  const measuresHead = ["calls", ...ms].map((k) => (single ? meter(k) : sortButton(meter(k), k)));
  const header = ["上游名称 / 域名", ...measuresHead];
  if (invoice) header.push("整月费用");
  if (allowed()) header.push("当前余额");
  header.push("操作");
  const body = [];
  const hostRows = hosts.map((host, i) => ({ i, host, list: data.filter((r) => r.host === i) }));
  sortRows(hostRows, (h) => sum(h.list, state.order));
  for (const { i, host, list } of hostRows) {
    if (single && +state.host !== i) continue;

    if (!list.length && (state.pendingOnly || !allowed() || state.resource || state.mode)) continue;
    const count = list.filter((r) => r.pending).length;
    const name = names[i] ? `<b>${esc(names[i])}</b><small>${host}</small>` : `<b>${host}</b>`;
    const note =
      count && !state.pendingOnly
        ? `<div>${button(`${count} 笔用量待确认`, "pendingHost", i, "warning")}</div>`
        : "";
    const cells = [
      name + note,
      numberCell(actual.length ? sum(list, "calls") : null),
      ...ms.map((k) => numberCell(sum(list, k))),
    ];
    if (invoice) cells.push(invoices[i] || "未取得");
    if (allowed()) cells.push(balanceCell(i));
    const action = single ? "" : link("查看用量", "host", i);
    cells.push(
      (list.length || single ? action : "<small>本期无记录</small>") +
        button(icon("more"), "hostActions", i, "ghost", `aria-label="${esc(host)} 更多操作"`),
    );
    body.push(cells);
  }
  const controls = upstreamMeasures().length ? button("显示列", "columns") : "";
  html += `<section class="panel upstream"><div class="between panelhead"><h2>按上游汇总</h2>${controls}</div>${table(header, body)}</section>`;
  if (!single || !data.length) return html;
  const dim = state.group || "channel";
  const groups = group(data, dim);
  const heads = [
    { date: "日期", model: "上游模型", channel: "渠道" }[dim],
    ...["calls", ...ms].map((k) => sortButton(meter(k), k)),
    "操作",
  ];
  sortRows(groups, (g) => sum(g[1], state.order));
  const lineRows = groups.map(([id, list]) => [
    esc(formatName(dim, id)) + (dim === "channel" ? `<small>${paths[id]}</small>` : ""),
    numberCell(sum(list, "calls")),
    ...ms.map((k) => numberCell(sum(list, k))),
    groupAction("查看明细", "lines", dim, id),
  ]);
  const chartKey = state.order;
  if (!state.pendingOnly && sum(data, chartKey) != null)
    html += `<section class="panel trend"><div class="between"><h2>每日${meter(chartKey)}</h2><small>${span(days)}</small></div>${plot(daily(data, days, chartKey), [], false)}</section>`;
  return (
    html +
    `<section class="panel"><div class="between panelhead"><h2>上游用量</h2>${tabs("group", { channel: "按渠道", model: "按上游模型", date: "按日" })}</div>${table(heads, lineRows)}</section>`
  );
}
function hostActions(i) {
  const has = data.some((r) => r.host === +i);
  const body = [button(names[i] ? "修改名称" : "为上游命名", "rename", i)];
  if (allowed() && balances[i][0][2] !== "暂不支持") body.push(button("刷新余额", "refresh", i));
  if (has) body.push(groupAction("下载用量明细", "single", "host", i));
  modal(hostTitle(i), `<div class="row">${body.join("")}</div>`);
}
function refresh(id) {
  const time = new Date().toLocaleString("zh-CN", {
    timeZone: "Asia/Shanghai",
    month: "long",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
  balances.forEach((entries, i) => {
    if ((id !== "" && +id !== i) || (id === "" && selected("host") && +state.host !== i)) return;
    if (i === 1) refreshed = true;
    for (const [k] of entries) balanceTimes[k] = time;
  });
  dialog.close();
  render();
  toast("已刷新可查询的示例余额");
}
function scope(token) {
  let { customer, host, model, key } = state;
  const [field, id] = (token || "").split(":");
  const which = field === "channel" ? "model" : field;
  const list = field ? scoped.filter((r) => groupId(r, field) === id) : data;
  let range = days;
  if (field === "date") range = [id];
  if (field === "customer") customer = id;
  if (field === "host") host = id;
  if (which === "model") model = id;
  if (field === "key") key = id;
  let labels = [];
  if (up) {
    labels = [host !== "" ? hostTitle(host) : "全部授权上游"];
    if (field === "channel") labels.push(channels[id]);
    else if (model !== "") labels.push(providers[model]);
    if (state.pendingOnly) labels.push("仅用量待确认");
  } else {
    const user = admin
      ? customer === ""
        ? "全部授权客户"
        : formatName("customer", customer)
      : "本人";
    labels = [
      user,
      models[model] || "全部模型",
      key !== "" ? formatName("key", key) : "全部 API Key",
    ];
  }
  const mode = field === "mode" ? id : state.mode;
  if (mode) labels.push(modes[mode]);
  if (field === "mode" && !mode) labels.push("独立存储");
  if (state.resource) labels.push(resources[state.resource]);
  if (usage && state.resource && state.focus) labels.push(methods[state.focus]);
  return {
    list,
    title: labels.join(" / "),
    period: span(range),
    gap: range.includes(missing),
    currency: state.currency,
    names: suppliers(),
    route,
    up,
  };
}
function lines(page = 0) {
  const { list, title, period } = details;
  const total = Math.ceil(list.length / 10);
  const head = ["记录号", "日期", "渠道", "上游模型", "调用方式", "用量"];
  const body = up
    ? list.slice(page * 10, page * 10 + 10).map((r) => [
        r.ref,
        dateLabel(r.date),
        channels[r.model],
        providers[r.model],
        modes[r.mode] || "独立存储",
        r.pending
          ? "用量待确认"
          : Object.keys(metrics)
              .filter((k) => k !== "calls" && r.report[k] != null)
              .map((k) => meter(k) + " " + num(r.report[k]))
              .join("<br>") || "—",
      ])
    : [];
  modal(
    "明细 · " + period,
    `<p>${esc(title)}<br>${up ? "" : "点开一笔查看消费用量、计费分项与应付。"}联系客服时请提供记录号。</p>${up ? table(head, body) : receipts(list.slice(page * 10, page * 10 + 10))}<div class="between panelhead"><div class="row">${button("上一页", "page", page - 1, "", page ? "" : "disabled")}${page + 1} / ${total}${button("下一页", "page", page + 1, "", page + 1 < total ? "" : "disabled")}</div>${button(up ? "下载本组用量明细" : "导出本组明细", "exportGroup", "", "primary")}</div>`,
    true,
  );
}
function confirmExport(job) {
  exportScope = job;
  const info = [
    ["范围", job.title],
    ["日期", job.period],
    ["明细行数", num(job.list.length)],
  ];
  if (state.mode === "batch" && job.list.every((r) => r.batchId))
    info.push(["批次数", num(new Set(job.list.map((r) => r.batchId)).size)]);
  if (up) {
    info.push(
      ["渠道", [...new Set(job.list.map((r) => channels[r.model]))].join("、")],
      ["用量待确认", job.list.filter((r) => r.pending).length + " 笔"],
    );
  } else
    info.push(
      ["金额单位", job.currency],
      ["待结算", job.list.filter((r) => r.unsettled).length + " 笔"],
    );
  modal(
    up ? "下载上游用量明细" : "导出消费明细",
    pairs(info) +
      `<p>${job.gap ? dateLabel(missing) + " 的数据尚未完整，文件不含该日。" : ""}${up ? "文件只含上游用量，不含客户信息、费用和余额。" : ""}仅生成本地示例 CSV。</p><div class="row actions">${button("取消", "close")}${button("确认下载", "create", "", "primary")}</div>`,
  );
}
function csvContent(job) {
  const columns = job.up ? upstreamKeys : consumptionKeys;
  const units = columns.map((k) => metrics[k]);
  const head = job.up
    ? ["日期", "记录号", "上游名称", "域名", "渠道", "上游模型", "调用方式", ...units, "用量状态"]
    : [
        "日期",
        "记录号",
        "客户",
        "模型",
        "API Key",
        "资源类型",
        "调用方式",
        "计费方式",
        "计费单位",
        "计费小时",
        ...units,
        ...Object.values(billedLabels),
        "价格表达式",
        `折前金额 (${job.currency})`,
        "合同倍率",
        "合同折扣",
        `应付金额 (${job.currency})`,
        "结算状态",
      ];
  const csvField = (v) => {
    let s = String(v ?? "");
    if (/^[=+@\-\t\r\n]/.test(s)) s = "'" + s;
    return '"' + s.replaceAll('"', '""') + '"';
  };
  const lines = job.list.map((r) => {
    const q = job.up ? r.report : r.usage;
    const data = columns.map((k) => q[k]);
    return job.up
      ? [
          r.date,
          r.ref,
          job.names[r.host],
          hosts[r.host],
          channels[r.model],
          providers[r.model],
          modes[r.mode] || "独立存储",
          ...data,
          r.pending ? "用量待确认" : "已记录",
        ]
      : [
          r.date,
          r.ref,
          formatName("customer", r.customer),
          models[r.model],
          formatName("key", r.key),
          categories[r.category],
          modes[r.mode] || "独立存储",
          methods[r.method],
          r.unit,
          r.method === "storage" ? r.date + " " + r.time : "",
          ...data,
          ...billedKeys.map((k) => r.billed[k]),
          r.expression,
          r.original == null ? "" : (r.original / 100).toFixed(2),
          r.contractRatio,
          r.contractRatio == null ? "" : discountText(r.contractRatio),
          r.paid == null ? "" : (r.paid / 100).toFixed(2),
          r.unsettled ? "待结算" : "已结算",
        ];
  });
  return "\ufeff" + [head, ...lines].map((row) => row.map(csvField).join(",")).join("\r\n");
}
function download(job) {
  const blob = new Blob([csvContent(job)], { type: "text/csv;charset=utf-8" });
  const a = document.createElement("a");
  a.href = URL.createObjectURL(blob);
  a.download = (job.up ? "上游用量" : "客户消费") + "-示例明细.csv";
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 10000);
}
function showJobs() {
  const body = jobs.flatMap((j, i) =>
    j.route === route
      ? [[esc(j.title), j.period, num(j.list.length), link("下载 CSV", "download", i)]]
      : [],
  );
  modal(
    "导出记录",
    body.length
      ? table(["范围", "日期", "行数", "操作"], body)
      : "<p>暂无导出记录。示例文件仅在本次预览中可用。</p>",
    true,
  );
}
document.addEventListener("change", (e) => {
  const el = e.target;
  if (!el.matches("select")) return;
  change(el.id, el.value);
  $(el.id)?.focus({ preventScroll: true });
});
document.addEventListener("click", (e) => {
  const el = e.target.closest("[data-act]");
  if (!el || el.getAttribute("aria-disabled") === "true") return;
  const { act, val = "" } = el.dataset;
  switch (act) {
    case "retryRank":
      state.scene = "normal";
      $("scene").value = "normal";
      render();
      return;
    case "menu":
      document.body.classList.toggle(innerWidth <= 800 ? "opened" : "collapsed");
      return;
    case "theme":
      el.innerHTML = icon(document.documentElement.classList.toggle("dark") ? "sun" : "moon");
      return;
    case "close":
      dialog.close();
      return;
    case "search":
      search(up);
      return;
    case "balance":
      connections(val);
      return;
    case "hostActions":
      hostActions(val);
      return;
    case "refresh":
      refresh(val);
      return;
    case "rename":
      rename(val);
      return;
    case "forget":
      names[val] = "";
      dialog.close();
      render();
      return;
    case "pending":
      change("pendingOnly", !state.pendingOnly);
      return;
    case "pendingHost":
      state.host = val;
      state.group = "channel";
      change("pendingOnly", true);
      return;
    case "columns": {
      const choices = upstreamMeasures();
      const hidden = state.hidden ?? choices.filter((k) => !defaultColumns.includes(k));
      modal(
        "显示用量列",
        choices
          .map(
            (k) =>
              `<label class="check"><input name="column" type="checkbox" value="${k}" ${hidden.includes(k) ? "" : "checked"}>${meter(k)}</label>`,
          )
          .join("") + button("确定", "applyColumns", "", "primary"),
      );
      return;
    }
    case "applyColumns": {
      const hiddenColumns = new Set(
        state.hidden ?? Object.keys(metrics).filter((k) => !defaultColumns.includes(k)),
      );
      for (const input of document.querySelectorAll("[name=column]")) {
        if (input.checked) hiddenColumns.delete(input.value);
        else hiddenColumns.add(input.value);
      }
      state.hidden = [...hiddenColumns];
      if (state.order !== "calls" && state.hidden.includes(state.order)) {
        state.order = "calls";
        state.desc = true;
      }
      dialog.close();
      render();
      return;
    }
    case "reason":
      modal(
        "未记录",
        "<p>当前范围没有这项用量记录。横线表示缺少数据或该项不适用，已明确记录的零会显示为 0。</p>",
      );
      return;

    case "reset":
      if (route === "customers" && selected("customer")) {
        state.model = "";
        state.key = "";
        state.mode = "";
        state.group = "model";
        render();
        return;
      }
      Object.assign(state, emptyFields, {
        group: admin ? "customer" : up ? "channel" : "model",
        expanded: false,
        desc: true,
        order: up ? "calls" : "total",
      });
      render();
      return;
    case "remove":
      change(val, "");
      return;
    case "back":
      if (backState)
        Object.assign(state, backState, { scene: state.scene, currency: state.currency });
      else change("customer", "");
      render();
      window.scrollTo(0, backState?.scroll || 0);
      return;
    case "compare":
      change("compare", !state.compare);
      break;
    case "sort":
      state.desc = state.order === val ? !state.desc : true;
      state.order = val;
      render();
      break;
    case "expand":
      state.expanded = !state.expanded;
      render();
      break;
    case "day":
      change("day", state.day === val ? "" : val);
      break;
    case "readPoint":
      el.focus();
      return;
    case "resource":
    case "group":
      if (state[act] === val) return;
      change(act, val);
      break;
    case "host":
    case "mode":
    case "model":
    case "key":
    case "customer":
      dialog.close();
      change(act, val);
      window.scrollTo(0, 0);
      return;
    case "discountInfo":
      modal(
        "合同折扣",
        "<p>8 折表示按模型费用的 80% 计收。折扣只适用于模型费用，不适用于工具费等其他费用。</p><p>不同 API Key 可能绑定不同合同，合同也可能在账期内调整。每笔消费沿用当时记录的折扣，可在明细中核对。未记录的折扣不会按原价处理。</p>",
      );
      return;
    case "why":
      modal(
        "为什么与余额变动不一致？",
        `<p>消费按完成时间统计，余额还会受预扣、退款和充值影响。</p><ul><li>视频生成可能先预扣，完成后再结算。</li><li>跨日完成的生成计入完成当天。</li><li>售后退款保留原消费，退款金额记录在资金记录中。</li></ul>${link("查看资金记录 ↗", "funds")}`,
      );
      return;
    case "funds":
      modal(
        "资金记录 · 示例",
        "<p>同一笔跨月视频生成，消费 80 元计入 1 月，预扣和退款按各自的发生时间展示。</p>".replace(
          "80 元",
          money(8000),
        ) +
          table(
            ["时间", "变动", "金额"],
            [
              ["12 月 31 日", "预扣", "−" + money(10000)],
              ["1 月 1 日", "结算退差", "+" + money(2000)],
              ["1 月 4 日", "售后退款", "+" + money(8000)],
            ],
          ),
      );
      return;
    case "logs":
      modal(
        "今天的使用记录 · 示例",
        "<p>今天的调用可先在使用日志中查看。每日北京时间 03:00 起统计前一天的消费，跨天生成按完成日计入。</p>" +
          table(
            ["时间", "模型", "状态"],
            [
              ["10:35", "nova-text-pro", "已完成"],
              ["10:32", "motion-v3", "生成中"],
            ],
          ),
      );
      return;
    case "meters": {
      const job = scope(val);
      modal(
        "用量详情",
        `<p>${esc(job.title)} · ${state.day ? dateLabel(state.day) : job.period}</p>` +
          (state.resource
            ? '<section class="numbers"><h3>所选消费指标</h3>' +
              pairs([[meter(state.metric), num(sum(job.list, state.metric))]]) +
              "<small>仅展示本行已记录的选中指标。</small></section>"
            : usageBlocks(job.list)),
      );
      return;
    }
    case "lines":
      details = scope(val);
      lines();
      return;
    case "page":
      lines(+val);
      return;
    case "jobs":
      showJobs();
      return;
    case "single":
    case "export":
      confirmExport(scope(val));
      return;
    case "exportGroup":
      confirmExport(details);
      return;
    case "create":
      jobs.push(exportScope);
      download(exportScope);
      dialog.close();
      toast("示例文件已生成，可在导出记录中再次下载");
      return;
    case "download":
      download(jobs[+val]);
      return;
  }
  const next = document.querySelector(`[data-act="${act}"][data-val="${val}"]`);
  next?.focus({ preventScroll: true });
  if (act === "resource") next?.scrollIntoView({ block: "nearest", inline: "nearest" });
});
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") document.body.classList.remove("opened");
});
window.addEventListener("hashchange", navigate);
document
  .querySelector("nav")
  .addEventListener("click", () => document.body.classList.remove("opened"));
if (matchMedia("(prefers-color-scheme: dark)").matches)
  document.querySelector('[data-act="theme"]').click();

navigate();
