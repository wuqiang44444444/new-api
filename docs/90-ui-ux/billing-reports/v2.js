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
} = window.demoSamples;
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
          row.map((cell, i) => `<td data-label="${head[i]}">${cell}</td>`).join("") +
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
function group(list, key) {
  const groups = new Map();
  for (const r of list) {
    const name = String(r[key]);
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
  gap: "数据不完整",
  empty: "本期无消费",
  pending: "部分待结算",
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
  category: "",
  method: "",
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
  const [target, view] = location.hash.slice(1).split("/");
  route = Object.hasOwn(titles, target) ? target : "billing";
  up = route === "upstream";
  usage = route === "analytics" || route === "usage";
  admin = route === "customers" || route === "analytics";
  state = {
    ...emptyFields,
    resource: (usage || up) && Object.hasOwn(resources, view) ? view : "",
    scene: "normal",
    period: usage ? "thirty" : "month",
    group: "model",
    metric: "",
    compare: admin,
    sort: "total",
    currency: "CNY",
    extra: false,
    hidden: null,
    order: "",
  };
  backState = null;
  $("notice").textContent = "";
  clearTimeout(toastTimer);
  document.querySelectorAll("nav a").forEach((a) => {
    if (a.hash === "#" + route) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  });
  $("v1").href = "index.html#" + route;
  $("scene").innerHTML = Object.entries(sceneNames)
    .filter(([k]) =>
      [
        "normal",
        "gap",
        "empty",
        ...(up ? ["statement", "denied", "failed"] : usage ? [] : ["pending", "usd"]),
      ].includes(k),
    )
    .map(([k, v]) => `<option value="${k}">${v}</option>`)
    .join("");
  document.title = titles[route] + " · TokenAI 演示";
  document.body.classList.remove("opened");
  dialog.close();
  render();
  window.scrollTo(0, 0);
}
function dataset() {
  days = ranges[state.period];
  const start = dates.indexOf(days[0]);
  previous = dates.slice(start - days.length, start);
  missing = state.scene === "gap" ? days[Math.max(0, days.length - 2)] : null;
  actual = days.filter((d) => d !== missing);
  const fields = up ? ["host", "mode"] : ["customer", "model", "key", "mode", "category", "method"];
  const list = rows.filter(
    (r) =>
      (admin || up || r.customer === 0) &&
      fields.every((k) => !selected(k) || String(r[k]) === state[k]) &&
      (!selected("resource") || r.views.includes(state.resource)) &&
      (!state.pendingOnly || r.pending),
  );
  data = state.scene === "empty" ? [] : list.filter((r) => actual.includes(r.date));
  if (state.scene === "usd")
    data = data.map((r) => ({ ...r, paid: r.usdPaid, original: r.usdOriginal }));
  if (state.scene === "pending")
    data = data.map((r) =>
      r.key === 0 && +r.ref.slice(1) % 113 === 0 ? { ...r, paid: null, unsettled: true } : r,
    );
  prior = usage && !missing ? list.filter((r) => previous.includes(r.date)) : [];
  if (usage) prepareUsage();
  compareOK =
    state.compare &&
    !missing &&
    data.length > 0 &&
    sum(prior, state.metric) != null &&
    sum(data, state.metric) != null;
  scoped = state.day ? data.filter((r) => r.date === state.day) : data;
}
function change(k, v) {
  if (k === "scene") {
    state.currency = v === "usd" ? "USD" : "CNY";
    if (v === "statement") state.period = "last";
    if (v === "denied" && !rows.some((r) => String(r.host) === state.host)) state.host = "";
    refreshed = false;
    state.pendingOnly = false;
  }
  if (k === "customer") {
    if (allCustomers() && v !== "") backState = { ...state, scroll: scrollY };
    state.key = "";
    state.group = "model";
  }
  if (k === "model") state.group = v === "" ? "model" : "key";
  if (k === "host") {
    state.pendingOnly = false;
    state.group = "channel";
    state.order = "";
  }
  if (
    [
      "mode",
      "resource",
      "focus",
      "model",
      "customer",
      "key",
      "category",
      "method",
      "host",
    ].includes(k)
  ) {
    if (k === "resource" || k === "focus" || k === "mode" || (k === "model" && !state.resource))
      state.metric = "";
    state.order = "";
    state.day = "";
    state.sort = "total";
    if (k === "resource") {
      state.focus = "";
      state.hidden = null;
    }
    if (k === "category") state.method = "";
  }
  if (["period", "metric", "customer", "model", "key", "scene"].includes(k)) state.day = "";
  if (["period", "metric", "customer", "model", "key", "compare", "scene", "day"].includes(k))
    state.sort = "total";
  state[k] = v;
  render();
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
let sections = [],
  activeKeys = [];
const focusNames = {
  token: "按 Token 计费",
  piece: "按张计费",
  second: "按时长计费",
  call: "按次计费",
  storage: "缓存存储",
};
function prepareUsage() {
  const view = state.resource;
  const viewKeys = view ? measures[view] : Object.keys(metrics);
  sections = [];
  if (view) {
    for (const method of Object.keys(methods)) {
      const list = data.filter((r) => r.method === method);
      if (!list.length) continue;
      const keys = viewKeys.filter((k) => sum(list, k) != null);
      if (keys.length) sections.push({ method, keys, list });
    }
    const section = sections.find((g) => g.method === state.focus) || sections[0];
    if (section) {
      if (state.focus !== section.method) state.metric = "";
      state.focus = section.method;
      data = section.list;
      prior = prior.filter((r) => r.method === state.focus);
    }
  }
  activeKeys = viewKeys.filter((k) => sum(data, k) != null);
  if (state.metric && !activeKeys.includes(state.metric) && activeKeys.length && data.length)
    state.metric = "";
  if (!state.metric) state.metric = activeKeys[0] || viewKeys[0];
  if (!state.metric) state.metric = "calls";
  if (!activeKeys.includes(state.metric)) activeKeys.push(state.metric);
}
function resourceNav() {
  const labels = { "": "全部用量", ...resources };
  const links = Object.entries(labels)
    .map(([id, name]) =>
      button(name, "resource", id, "view", `aria-pressed="${state.resource === id}"`),
    )
    .join("");
  return `<div aria-label="资源视图" class="views">${links}</div>`;
}
function overview() {
  const cards = [];
  for (const [id, name] of Object.entries(resources)) {
    const list = data.filter((r) => r.views.includes(id));
    if (!list.length) continue;
    const preferred = {
      image: ["imageOutput", "imageInput", "images"],
      text: ["input", "output"],
      audio: ["audioOutput", "audioInTime"],
      video: ["task", "seconds"],
      cache: ["read", "hours"],
    }[id];
    const lines = preferred.filter((k) => sum(list, k) != null);
    if (!lines.length) lines.push(measures[id].find((k) => sum(list, k) != null));
    const content = lines
      .filter(Boolean)
      .map((k) => `<span>${meter(k)}<b>${num(sum(list, k))}</b></span>`)
      .join("");
    if (content)
      cards.push(
        button(`<strong>${name}<i>↗</i></strong>${content}`, "resource", id, "overviewItem"),
      );
  }
  return cards.length ? `<section class="overview">${cards.join("")}</section>` : "";
}
function usageControls() {
  const items = sections.map(({ method, keys, list }) => {
    const top = keys.filter((k) => k !== "calls" && k !== "delivered").slice(0, 2);
    if (!top.length) top.push(keys[0]);
    if (top.length === 1 && keys.includes("calls") && top[0] !== "calls") top.push("calls");
    const text = top.map((k) => `<span>${meter(k)} <b>${num(sum(list, k))}</b></span>`).join("");
    return button(
      `<strong>${focusNames[method]}</strong>${text}`,
      "focus",
      method,
      "method",
      `aria-pressed="${state.focus === method}"`,
    );
  });
  let group = state.resource ? "" : overview();
  if (state.resource && items.length > 1) group = `<div class="methodGrid">${items.join("")}</div>`;
  const metric = select(
    "metric",
    "分析指标",
    Object.fromEntries(activeKeys.map((k) => [k, meter(k)])),
  );
  const title = sections.length ? focusNames[state.focus] + " · 用量趋势" : "用量趋势";
  return `${group}<div class="between trendTitle"><h2>${title}</h2><label>分析指标 ${metric}</label></div>`;
}
function filterInfo() {
  let text = "";
  if (state.mode === "batch") {
    const ids = new Set(data.map((r) => r.batchId));
    text = `批量调用 · 涉及 ${num(ids.size)} 个批次 · 计入 ${num(data.length)} 条请求`;
    if (usage && state.resource && sections.length) text += " · " + focusNames[state.focus];
  } else if (state.mode) text = modes[state.mode];
  if (usage && state.resource === "image" && state.focus === "piece")
    text += " · 按计费张数统计，生成张数单独展示。";
  if (state.mode === "batch" && !up && data.some((r) => r.category === "text"))
    text += " · 部分文本请求仅记录输出量，未补算输入。";
  if (usage && state.resource === "cache") text += " · 读取与写入是调用分项，存储单独计量。";
  return text ? `<div class="note scopeNote">${text.replace(/^ · /, "")}</div>` : "";
}
function filters() {
  let inner = "";
  if (up || admin) {
    const k = up ? "host" : "customer";
    let text = up ? "搜索上游名称或域名" : "搜索客户名称或 ID";
    if (selected(k)) text = up ? hostTitle(state.host) : formatName(k, state.customer);
    inner += button(icon("search") + esc(text), "search", "", "picker");
  }
  if (!up) {
    inner += select("model", "模型", models, "全部模型");
    if (!allCustomers()) inner += select("key", "API Key", keys, "全部 API Key");
  }
  inner += select("mode", "调用方式", modes, "全部调用方式");
  if (up) inner += select("resource", "用量视图", resources, "全部资源");
  if (!usage && !up) {
    const options = Object.fromEntries(
      Object.entries(methods).filter(([id]) =>
        rows.some((r) => r.method === id && (!state.category || r.category === state.category)),
      ),
    );
    inner +=
      select("category", "资源类型", categories, "全部资源") +
      select("method", "计费方式", options, "全部计费方式");
  }
  const count =
    ["customer", "key", "model", "host", "mode", "category", "method"].filter(selected).length +
    Number(state.pendingOnly) +
    Number(up && selected("resource"));
  if (count) inner += link("清除筛选", "reset");
  const period = select(
    "period",
    "统计时间",
    usage
      ? periods
      : { month: periods.month, last: periods.last, week: periods.week, day: periods.day },
  );
  const more = button(
    "筛选" + (count ? " (" + count + ")" : ""),
    "filter",
    "",
    "mobile",
    `aria-expanded="${state.extra}"`,
  );
  return `<div class="row filters">${period}${more}<div class="row secondary ${state.extra ? "visible" : ""}">${inner}</div></div>`;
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
  let html = single && !usage ? link("← 返回客户列表", "back") : "";
  html += `<div class="between title"><h1>${title}${single && !usage ? ` <small>#${101 + Number(state.customer)}</small>` : ""}</h1>${pageActions()}</div>${usage ? resourceNav() : ""}${filters()}${statusBar()}${filterInfo()}`;
  if (up) html += upstream();
  else if (!actual.length)
    html += '<div class="panel empty">这一天的统计还未完成，请稍后再看。</div>';
  else if (usage)
    html += data.length
      ? usageControls() + analytics()
      : `<section class="panel empty">当前条件下没有用量记录。${link("清除筛选", "reset")}</section>`;
  else html += billing();
  $("content").innerHTML = html;
}
function groupAction(text, act, k, id) {
  return link(text, act, k + ":" + id);
}
function billing() {
  const all = allCustomers(),
    pending = data.filter((r) => r.unsettled).length;
  const amount = sum(data, "paid");
  let label = state.period === "month" ? "本月消费" : "消费金额";
  if (all) label = "客户消费合计";
  if (pending || missing) label = "已统计消费金额";
  const context = all
    ? `${group(data, "customer").length} 位消费客户`
    : `折前金额 <b>${money(sum(data, "original"))}</b>`;
  let html = `<section class="panel summary"><div><span>${label}</span><strong>${money(amount)}</strong></div><div class="subtotals">${context}${sum(data, "calls") == null ? "" : `<span>调用 <b>${num(sum(data, "calls"))}</b> 次</span>`}</div>${all ? "" : link(icon("info") + "为什么与余额变动不一致？", "why")}</section>`;
  if (pending) html += `<p class="warn">${pending} 笔消费尚未完成结算，合计暂未包含这些金额。</p>`;
  const labels = {
    model: "按模型",
    key: "按 API Key",
    category: "按资源类型",
    mode: "按调用方式",
    date: "按日",
  };
  const k = all ? "customer" : state.group;
  const groups = group(data, k);
  if (k === "date") groups.sort(([a], [b]) => a.localeCompare(b));
  else groups.sort((a, b) => (sum(b[1], "paid") ?? -1) - (sum(a[1], "paid") ?? -1));
  const body = groups.map(([id, list]) => {
    const val = sum(list, "paid");
    const waiting = list.filter((r) => r.unsettled).length;
    const name = esc(formatName(k, id));
    let first = k === "date" ? name : `<b>${name}</b>`;
    if (k === "model")
      first += `<small>${[...new Set(list.map((r) => methods[r.method]))].join("、")}</small>`;
    const desc = waiting ? `<small class="warn">${waiting} 笔待结算</small>` : "";
    let action = groupAction("查看明细", "lines", k, id);
    if (all) action = link("查看账单", "customer", id) + groupAction("导出", "single", k, id);
    else if (k === "model" && !selected("model")) action = link("筛选模型", "model", id) + action;
    return [
      first + desc,
      `<b>${money(val)}</b>`,
      share(val, amount),
      num(sum(list, "calls")),
      money(sum(list, "original")),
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
    `<section class="panel"><div class="panelhead between"><h2>${all ? "客户消费汇总" : "费用构成"}</h2>${all ? "" : tabs("group", labels)}</div>${table([heads[k], (pending ? "已统计金额" : "消费金额") + (k === "date" ? "" : " ↓"), "费用占比", "调用次数", "折前金额", "操作"], body)}</section>`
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
  const canCompare = admin && !missing && data.length > 0;
  let stats = [[`本期${meter(k)}`, num(total)]];
  if (enabled) stats.push(["较上期", growth(total, sum(prior, k))]);
  if (admin)
    stats.push(["日均用量", series.includes(null) ? "—" : num(+(total / days.length).toFixed(1))]);
  if (peak >= 0 && high > 0) stats.push([`最高日 · ${dateLabel(days[peak])}`, num(high)]);
  const toggle = canCompare
    ? `<label class="check"><input type="checkbox" id="compare" ${state.compare ? "checked" : ""}>对比上一周期</label>`
    : "";
  let html = `<section class="panel trend"><div class="between"><div class="stats">${stats.map(([s, v]) => `<div><small>${s}</small><strong>${v}</strong></div>`).join("")}</div>${toggle}</div>`;
  if (enabled)
    html += `<div class="legend"><span>本期 ${span(days)}</span><span>上期 ${span(previous)}</span></div>`;
  else if (admin && (missing || (state.compare && data.length && total != null)))
    html += "<small>比较周期缺少数据，暂不展示增幅。</small>";
  html += plot(series, enabled ? daily(prior, previous, k) : [], true) + "</section>";
  if (state.day)
    html += `<div class="between day">${dateLabel(state.day)}排行 · ${meter(k)} ${num(sum(scoped, k))}${link("恢复区间排行", "day", "")}</div>`;
  if (admin) {
    const dims = [];
    if (!selected("customer")) dims.push("customer");
    if (!selected("model")) dims.push("model");
    if (!dims.length) dims.push("key");
    html += `<div class="${dims.length === 2 ? "split" : ""}">${dims.map((d) => rank(d, dims.length === 2)).join("")}</div>`;
    if (enabled && !state.day) html += changes(dims[0], dims);
    html +=
      "<details><summary>如何用这些数据评估资源需求？</summary>按模型比较每日用量和客户占比，定位增长来源。评估并发与机器数还需查看分钟级请求量、Token 吞吐和响应时间。客户计费用量与供应商实际用量可能不同。</details>";
  } else html += rank(state.group, false);
  return html;
}
const dimNames = { model: "模型", customer: "客户", key: "API Key" };
function ranking(dim) {
  return group(scoped, dim)
    .map(([id, list]) => ({ id, list, v: sum(list, state.metric) }))
    .filter((x) => x.v != null)
    .sort((a, b) => b.v - a.v);
}
function rank(dim, compact) {
  const k = state.metric,
    list = ranking(dim),
    total = sum(scoped, k);
  const summary = !compact && !state.resource && dim === "model" && k === "calls";
  const extra =
    compact || summary
      ? []
      : activeKeys.filter((m) => m !== k && (state.resource || m === "calls")).slice(0, 4);
  const fields = [dimNames[dim], meter(k) + " ↓", "占比", ...extra.map(meter)];
  if (summary) fields.push("计费方式", "主要用量");
  if (!compact) fields.push("操作");
  const rows = list.map(({ id, list, v }) => {
    const title = esc(formatName(dim, id));
    const go = dim === "customer" || (dim === "model" && !selected("model"));
    const name = go ? link(title, dim, id) : "<b>" + title + "</b>";
    const cells = [
      name,
      `<b>${num(v)}</b>`,
      share(v, total),
      ...extra.map((m) => numberCell(sum(list, m))),
    ];
    if (summary) {
      const row = list[0];
      const candidates = measures[row.category] || ["imageInput", "output"];
      const primary = candidates.find((m) => m !== "calls" && sum(list, m) != null);
      cells.push(
        [...new Set(list.map((r) => methods[r.method]))].join("、"),
        primary ? meter(primary) + " · " + num(sum(list, primary)) : "按调用次数",
      );
    }
    if (!compact) cells.push(groupAction("用量详情", "meters", dim, id));
    return cells;
  });
  const mode = admin ? "" : tabs("group", { model: "按模型", key: "按 API Key" });
  let hint = "";
  if (dim === "customer" && total > 0) {
    const top = list.slice(0, 3).reduce((a, x) => a + x.v, 0);
    hint = `<small>前 ${Math.min(3, list.length)} 位占 ${((top / total) * 100).toFixed(1)}%</small>`;
  }
  let note = missing ? "已统计" : "";
  if (state.day) note = "当日";
  return `<section class="panel"><div class="panelhead between"><h2>${note}${dimNames[dim]}排行</h2>${mode}${hint}</div>${table(fields, rows)}</section>`;
}
function changes(first, dims) {
  const dim = dims.includes(state.changeDim) ? state.changeDim : first;
  const k = state.metric;
  const now = new Map(group(data, dim)),
    then = new Map(group(prior, dim));
  const body = [];
  for (const id of new Set([...now.keys(), ...then.keys()])) {
    const a = sum(now.get(id) || [], k),
      b = sum(then.get(id) || [], k);
    if (a == null && b == null) continue;
    const delta = a != null && b != null ? a - b : null;
    body.push({
      delta,
      v: a,
      fields: [esc(formatName(dim, id)), num(a), num(b), signed(delta), growth(a, b)],
    });
  }
  const col = state.sort === "total" ? "v" : "delta";
  body.sort((a, b) => (b[col] ?? -Infinity) - (a[col] ?? -Infinity));
  const controls =
    dims.length > 1
      ? select(
          "changeDim",
          "比较对象",
          Object.fromEntries(dims.map((d) => [d, "按" + dimNames[d]])),
        )
      : "";
  return `<section class="panel"><div class="panelhead between"><h2>用量变化 · ${meter(k)}</h2><div class="row">${controls}${tabs("sort", { total: "按用量", gain: "按增量" })}</div></div>${table(
    [
      dimNames[dim],
      "本期" + (col === "v" ? " ↓" : ""),
      "上期",
      "增减量" + (col === "delta" ? " ↓" : ""),
      "增长率",
    ],
    body.map((x) => x.fields),
  )}</section>`;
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

function upstreamMeasures() {
  const keys = state.resource ? measures[state.resource] : Object.keys(metrics);
  return keys.filter((k) => k !== "calls" && sum(data, k) != null);
}
function upstream() {
  const invoice =
    state.scene === "statement" &&
    state.period === "last" &&
    !state.resource &&
    !state.mode &&
    !state.pendingOnly;
  const single = selected("host");
  const pending = data.filter((r) => r.pending).length;
  let msg = invoice
    ? "仅有供应商整月费用，下载文件仅包含用量。"
    : "暂无本期供应商账单金额，可查看用量并下载明细。";
  if (state.scene === "statement" && !invoice)
    msg = "供应商仅提供整月费用，选择完整月份并清除资源与调用方式筛选后查看。";
  if (state.pendingOnly)
    msg = "仅显示用量待确认的调用。部分请求中断后尚未取得用量，不影响客户已记录的消费。";
  const shown = state.resource ? upstreamMeasures() : ["input", "output", "imageOutput"];
  const ms = upstreamMeasures().filter((k) =>
    state.hidden === null ? shown.includes(k) : !state.hidden.includes(k),
  );
  let html = `<div class="between caption"><span>${msg}</span>${pending || state.pendingOnly ? button(state.pendingOnly ? "返回全部用量" : `${pending} 笔用量待确认 ›`, "pending", "", "warning") : ""}</div>`;
  const header = ["上游名称 / 域名", "调用次数", ...ms.map(meter)];
  if (invoice) header.push("本期费用");
  if (allowed()) header.push("当前余额");
  header.push("操作");
  const body = [];
  const hostRows = hosts.map((host, i) => ({ i, host, list: data.filter((r) => r.host === i) }));
  const order = ms.includes(state.order) ? state.order : "calls";
  if (state.order) hostRows.sort((a, b) => (sum(b.list, order) ?? -1) - (sum(a.list, order) ?? -1));
  for (const { i, host, list } of hostRows) {
    if (single && +state.host !== i) continue;

    if (!list.length && (state.pendingOnly || !allowed() || state.resource || state.mode)) continue;
    const count = list.filter((r) => r.pending).length;
    const name = names[i] ? `<b>${esc(names[i])}</b><small>${host}</small>` : `<b>${host}</b>`;
    const note = count
      ? `<div>${button(`${count} 笔用量待确认`, "pendingHost", i, "warning")}</div>`
      : "";
    const cells = [
      name + note,
      numberCell(actual.length ? sum(list, "calls") : null),
      ...ms.map((k) => numberCell(sum(list, k))),
    ];
    if (invoice) cells.push(invoices[i] || "未取得");
    if (allowed()) cells.push(balanceCell(i));
    const action = single ? link("返回列表", "host", "") : link("查看用量", "host", i);
    cells.push(
      (list.length || single ? action : "<small>本期无记录</small>") +
        button(icon("more"), "hostActions", i, "ghost", `aria-label="${esc(host)} 更多操作"`),
    );
    body.push(cells);
  }
  const controls = data.length
    ? '<div class="row">' +
      select(
        "order",
        "上游排序",
        Object.fromEntries(["calls", ...ms].map((k) => [k, "按" + meter(k) + " ↓"])),
        "默认排序",
      ) +
      (upstreamMeasures().length ? button("显示列", "columns") : "") +
      "</div>"
    : "";
  html += `<section class="panel upstream"><div class="between panelhead"><h2>按上游汇总</h2>${controls}</div>${table(header, body)}</section>`;
  if (!single || !data.length) return html;
  const dim = state.group || "channel";
  const daysView = dim === "date";
  const groups = group(data, daysView ? "date" : "model");
  const heads = [
    { date: "日期", model: "上游模型", channel: "渠道" }[dim],
    "调用次数",
    ...ms.map(meter),
    "操作",
  ];
  const lineRows = groups.map(([id, list]) => [
    esc(formatName(dim, id)) + (dim === "channel" ? `<small>${paths[id]}</small>` : ""),
    numberCell(sum(list, "calls")),
    ...ms.map((k) => numberCell(sum(list, k))),
    groupAction("查看明细", "lines", dim, id),
  ]);
  const chartKey =
    state.order && ms.includes(state.order) ? state.order : (state.resource && ms[0]) || "calls";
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
  const list = field ? scoped.filter((r) => String(r[which]) === id) : data;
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
  const category = field === "category" ? id : state.category;
  if (category) labels.push(categories[category]);
  if (mode) labels.push(modes[mode]);
  if (field === "mode" && !mode) labels.push("独立存储");
  if (state.method) labels.push(methods[state.method]);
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
  const head = up
    ? ["记录号", "日期", "渠道", "上游模型", "调用方式", "用量"]
    : ["记录号", "日期", "模型", "API Key", "调用方式", "计费方式", "用量", "折前金额", "应付金额"];
  const body = list.slice(page * 10, page * 10 + 10).map((r) => {
    const q = up ? r.report : r.usage;
    const detail =
      Object.keys(metrics)
        .filter((k) => k !== "calls" && q[k] != null)
        .map((k) => meter(k) + " " + num(q[k]))
        .join("<br>") || "—";
    return up
      ? [
          r.ref,
          dateLabel(r.date),
          channels[r.model],
          providers[r.model],
          modes[r.mode] || "独立存储",
          r.pending ? "用量待确认" : detail,
        ]
      : [
          r.ref,
          dateLabel(r.date),
          models[r.model],
          formatName("key", r.key),
          modes[r.mode] || "独立存储",
          methods[r.method],
          detail,
          money(r.original),
          r.unsettled ? "待结算" : money(r.paid),
        ];
  });
  modal(
    "明细 · " + period,
    `<p>${esc(title)}<br>联系客服时请提供记录号。</p>${table(head, body)}<div class="between panelhead"><div class="row">${button("上一页", "page", page - 1, "", page ? "" : "disabled")}${page + 1} / ${total}${button("下一页", "page", page + 1, "", page + 1 < total ? "" : "disabled")}</div>${button(up ? "下载本组用量明细" : "导出本组明细", "exportGroup", "", "primary")}</div>`,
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
function download(job) {
  const columns = Object.keys(metrics).filter((k) => !job.up || k !== "images");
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
        ...units,
        `折前金额 (${job.currency})`,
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
          ...data,
          (r.original / 100).toFixed(2),
          r.paid == null ? "" : (r.paid / 100).toFixed(2),
          r.unsettled ? "待结算" : "已结算",
        ];
  });
  const blob = new Blob(
    ["\ufeff", [head, ...lines].map((row) => row.map(csvField).join(",")).join("\r\n")],
    { type: "text/csv;charset=utf-8" },
  );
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
  if (!el.matches("select,#compare")) return;
  change(el.id, el.type === "checkbox" ? el.checked : el.value);
  $(el.id)?.focus({ preventScroll: true });
});
document.addEventListener("click", (e) => {
  const el = e.target.closest("[data-act]");
  if (!el || el.getAttribute("aria-disabled") === "true") return;
  const { act, val = "" } = el.dataset;
  switch (act) {
    case "menu":
      document.body.classList.toggle(innerWidth <= 800 ? "opened" : "collapsed");
      return;
    case "theme":
      el.innerHTML = icon(document.documentElement.classList.toggle("dark") ? "sun" : "moon");
      return;
    case "filter":
      change("extra", !state.extra);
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
      const hidden =
        state.hidden ??
        (state.resource
          ? []
          : choices.filter((k) => !["input", "output", "imageOutput"].includes(k)));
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
    case "applyColumns":
      state.hidden = [...document.querySelectorAll("[name=column]:not(:checked)")].map(
        (el) => el.value,
      );
      if (state.hidden.includes(state.order)) state.order = "";
      dialog.close();
      render();
      return;
    case "reason":
      modal(
        "未记录",
        "<p>当前范围没有这项用量记录。横线表示缺少数据或该项不适用，已明确记录的零会显示为 0。</p>",
      );
      return;
    case "reset":
      Object.assign(state, emptyFields, {
        group: "model",
        order: "",
        hidden: null,
        resource: usage ? state.resource : "",
        metric: "",
      });
      render();
      return;
    case "back": {
      const old = backState;
      if (old)
        Object.assign(state, {
          customer: "",
          model: old.model,
          key: "",
          period: old.period,
          category: old.category,
          method: old.method,
          mode: old.mode,
          group: "model",
        });
      else Object.assign(state, emptyFields, { group: "model" });
      render();
      window.scrollTo(0, old?.scroll || 0);
      return;
    }
    case "day":
      change("day", state.day === val ? "" : val);
      document.querySelector(`[data-act="day"][data-val="${val}"]`)?.focus({ preventScroll: true });
      return;
    case "readPoint":
      el.focus();
      return;
    case "resource":
    case "focus":
      change(act, val);
      document
        .querySelector(`[data-act="${act}"][data-val="${val}"]`)
        ?.focus({ preventScroll: true });
      return;
    case "host":
    case "model":
    case "customer":
    case "group":
    case "sort":
      dialog.close();
      change(act, val);
      if ((route === "customers" && act === "customer") || act === "host") window.scrollTo(0, 0);
      if ((act === "customer" || act === "model") && usage) window.scrollTo(0, 0);
      if (act === "model" && !usage) window.scrollTo(0, 0);
      break;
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
          pairs(available(job.list).map((k) => [meter(k), num(sum(job.list, k))])),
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
