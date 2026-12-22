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
const colorScheme = window.matchMedia("(prefers-color-scheme: dark)");
document.documentElement.classList.toggle("dark", colorScheme.matches);
colorScheme.addEventListener("change", (e) => {
  document.documentElement.classList.toggle("dark", e.matches);
});
const esc = (s) =>
  String(s)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
const num = (n) => (n == null ? "—" : n.toLocaleString("zh-CN", { maximumFractionDigits: 8 }));
const money = (n) =>
  n == null ? "—" : "¥" + (n / 100).toLocaleString("zh-CN", { minimumFractionDigits: 2 });
const short = (n) =>
  n >= 1000000
    ? +(n / 1000000).toFixed(1) + "M"
    : n >= 1000
      ? +(n / 1000).toFixed(1) + "k"
      : num(n);
const customers = ["墨川工作室", "弦光科技", "枫叶传媒", "知岸教育", "格点设计"];
const models = ["nova-text-pro", "orbit-chat", "motion-v3", "canvas-image", "motion-fast"];
const keys = ["线上服务", "内容制作", "产品验证"];
const names = ["星桥智能", "映海视频", "原色绘图", ""];
const hosts = [
  "api.orbit.example",
  "media.orbit.example",
  "studio.hue.example",
  "fast.lake.example",
];
const suppliers = () => hosts.map((host, i) => names[i] || host);
const channels = ["文本主线", "对话专线", "视频主线", "绘图专线", "视频快线"];
const paths = ["/v1", "/chat", "/generation", "/images", "/media"];
const providers = ["atlas-pro", "atlas-chat", "vista-3", "draw-xl", "vista-fast"];
const metrics = {
  calls: "调用次数",
  input: "输入 Token",
  output: "输出 Token",
  task: "任务 Token",
  read: "缓存读取 Token",
  images: "计费图片数",
  seconds: "视频时长（秒）",
};
const dates = Array.from({ length: 48 }, (_, i) =>
  new Date(Date.UTC(2026, 10, i + 1)).toISOString().slice(0, 10),
);
const periods = {
  month: "2026 年 12 月",
  last: "2026 年 11 月",
  thirty: "近 30 天",
  week: "近 7 天",
  day: "昨日",
};
const ranges = {
  month: dates.slice(30),
  last: dates.slice(0, 30),
  thirty: dates.slice(-30),
  week: dates.slice(-7),
  day: dates.slice(-1),
};
const callsByClient = [
  [82, 50, 7, 21, 3],
  [43, 31, 20, 12, 6],
  [17, 13, 42, 27, 13],
  [74, 100, 1, 6, 1],
  [14, 13, 2, 58, 5],
];
// 样例中的金额与两侧计量分别给出，未记列保留空值。
const rows = [];
for (const [d, date] of dates.entries()) {
  for (const [customer, counts] of callsByClient.entries()) {
    counts.forEach((base, model) => {
      const volume =
        Math.round(base * ([1, 1.3, 1.12, 0.78, 1.04, 0.54, 0.63][d % 7] + (d % 5) * 0.09)) +
        (d === 42 && model === 0 && customer === 0 ? 265 : 0);
      for (let j = 0; j < volume; j++) {
        const i = rows.length,
          seed = (i * 47) % 101;
        const text = model < 2;
        const paid = [
          [7, 9, 11],
          [2, 4, 6],
          [240, 300, 420],
          [18, 26, 30],
          [85, 110, 136],
        ][model][seed % 3];
        const original = [
          [9, 11, 13],
          [3, 6, 7],
          [300, 390, 510],
          [25, 31, 42],
          [96, 128, 150],
        ][model][seed % 3];
        const usage = {
          calls: 1,
          input: text ? [3420, 920][model] + seed * 9 : null,
          output: text ? 240 + seed * 6 : null,
          read: text ? seed * 5 : null,
          task: model === 4 ? 8300 + seed : null,
          images: model === 3 ? 1 : null,
          seconds: model === 2 ? 5 : null,
        };
        const report = {
          calls: 1,
          input: text ? [3900, 1360][model] + seed * 11 : null,
          output: text ? 300 + seed * 6 : null,
          read: text ? seed * 6 : null,
          task: model === 4 || model === 2 ? 9500 + seed : null,
          images: model === 3 ? 1 : null,
          seconds: model === 2 ? 5 : null,
        };
        const pending = i % 947 === 0;
        rows.push({
          date,
          ref: "R" + String(i + 1).padStart(6, "0"),
          customer,
          model,
          key: seed % 3,
          host: [0, 0, 1, 2, 3][model],
          paid,
          original,
          usage,
          report: pending ? {} : report,
          pending,
        });
      }
    });
  }
}
const defaults = () => ({
  customer: "",
  model: "",
  key: "",
  host: "",
  day: "",
  metric: "calls",
  scene: $("scene").value,
});
let state, route, admin, usage, up, actual, days, missing, data, scoped, groupLabels;
const jobs = [];
const balanceTimes = {};
let toastTimer;
function toast(message) {
  $("notice").textContent = message;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => ($("notice").textContent = ""), 3200);
}
function navigate() {
  $("notice").textContent = "";
  const target = location.hash.slice(1);
  route = Object.hasOwn(titles, target) ? target : "billing";
  up = route === "upstream";
  usage = ["usage", "analytics"].includes(route);
  admin = ["customers", "analytics"].includes(route);
  state = {
    ...defaults(),
    period: usage ? "thirty" : "month",
    group: admin ? "customer" : "model",
  };
  if (up && state.scene === "statement") state.period = "last";
  document.title = titles[route] + " · TokenAI 设计稿";
  document.querySelectorAll("nav a").forEach((a) => {
    if (a.hash === "#" + route) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  });
  $("crumb").innerHTML =
    (admin || up ? "管理后台" : "个人中心") + "　/　<b>" + titles[route] + "</b>";
  $("dialog").close();
  render();
  window.scrollTo(0, 0);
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
  if (key === "date") return id;
  if (key === "customer") return customers[id] + " · #" + (101 + Number(id));
  if (key === "key") return keys[id] + " · #" + (41 + Number(id));
  if (key === "host") return suppliers()[id];
  if (key === "channel") return channels[id];
  return (up ? providers : models)[id];
}
function totals(items) {
  return (
    '<div class="panel totals">' +
    items
      .map(
        ([k, v]) =>
          `<div><small>${k}</small><b class="${String(v).length > 15 ? "text" : ""}">${v}</b></div>`,
      )
      .join("") +
    "</div>"
  );
}
function coverage() {
  return `<details class="cover ${missing ? "warn" : ""}"><summary>已发布 ${actual.length} / ${days.length} 天　·　${days[0]} 至 ${days.at(-1)}　·　北京时间 ${missing ? "　·　" + missing + " 计算中，仅显示已知小计" : ""}</summary>
    <div class="tags">${days.map((d) => `<span class="chip ${d === missing ? "warn" : ""}">${d.slice(5)} ${d === missing ? "计算中" : "已发布"}</span>`).join("")}</div></details>`;
}
function share(value, total) {
  if (value == null || !total) return "—";
  const p = (value / total) * 100;
  return `<div class="share"><em class="track"><i style="width:${p}%"></i></em><span>${p.toFixed(1)}%</span></div>`;
}
function actions() {
  if (usage) return "";
  return (
    '<div class="row">' +
    (up && state.scene !== "denied"
      ? button(
          state.host === "" ? "刷新全部余额" : "刷新本上游余额",
          "refresh",
          state.host,
        )
      : "") +
    button("导出任务", "jobs") +
    button(icon("down") + "导出明细", "export", "", "primary", data.length ? "" : "disabled") +
    "</div>"
  );
}
function supplierFilter() {
  const options = suppliers().map((name, i) => (names[i] ? name + " · " + hosts[i] : name));
  return select("host", "上游", options, "全部上游") + button("搜索上游", "searchHost", "", "link");
}
function searchList(domains) {
  const items = domains
    ? suppliers().map((name, i) => (names[i] ? name + " · " + hosts[i] : name))
    : customers.map((name, i) => name + " · #" + (101 + i));
  const prompt = domains ? "输入上游名称或域名" : "输入客户名称或 ID";
  modal(
    domains ? "搜索上游" : "搜索客户",
    "<label>" +
      prompt +
      '<input id="lookup" type="search" autocomplete="off"></label><div id="matches" class="matches"></div>',
  );
  const input = $("lookup");
  input.oninput = () => {
    const term = input.value.trim().toLowerCase();
    $("matches").innerHTML =
      items
        .map((name, id) =>
          name.toLowerCase().includes(term)
            ? button(esc(name), domains ? "pickHost" : "pickCustomer", id)
            : "",
        )
        .join("") || "<p>没有匹配结果，请更换关键词。</p>";
  };
  input.oninput();
  input.focus();
}
function filters() {
  let f = select("period", "账期", periods);
  if (up) f += supplierFilter();
  if (admin)
    f +=
      select(
        "customer",
        "客户",
        customers.map((v, i) => v + " · #" + (101 + i)),
        "全部客户",
      ) + button("搜索客户", "searchCustomer", "", "link");
  if (!up) {
    f += select("model", "客户模型", models, "全部模型");
    if (!admin || state.customer !== "") f += select("key", "API Key", keys, "全部 API Key");
  }
  if (state.day) f += button(state.day + " ×", "day", state.day);
  if ([state.host, state.customer, state.model, state.key, state.day].some(Boolean))
    f += button("清除筛选", "reset", "", "link");
  return '<div class="tools">' + f + "</div>";
}
function trend() {
  const metric = state.metric;
  const label = metrics[metric];
  const byDay = new Map(group(data, "date"));
  const values = days.map((d) => (d === missing ? null : sum(byDay.get(d) ?? [], metric)));
  const high = Math.max(...values.map((n) => n ?? 0));
  const peak = values.indexOf(high);
  const max = high ? Math.ceil(high / 4) * 4 : 4;
  const chips = ["calls", "input", "output", "task"]
    .map((k) => {
      const value = sum(data, k);
      return button(
        `<small>${metrics[k]}</small><b>${num(value)}</b>`,
        "metric",
        k,
        "",
        `aria-pressed="${k === metric}"`,
      );
    })
    .join("");
  let out = '<section class="panel"><div class="totals">' + chips + "</div>";
  out +=
    '<div class="between panelhead"><div class="row"><h2>用量趋势</h2>' +
    select("metric", "分析指标", metrics) +
    "</div>";
  if (peak >= 0 && high > 0)
    out += `<span class="muted" id="peak">已发布日最高　${days[peak].slice(5)}　<b>${num(high)}</b></span>`;
  out += "</div>";
  if (peak < 0 || !high || days.length === 1) {
    out +=
      '<div class="empty">' +
      label +
      "　" +
      num(sum(data, metric)) +
      (peak < 0 ? "　当前范围未记录该指标" : "") +
      "</div>";
  } else {
    out +=
      '<div class="chart"><div class="axis">' +
      [4, 3, 2, 1, 0].map((x) => "<span>" + short((max * x) / 4) + "</span>").join("") +
      '</div><div class="plot">';
    values.forEach((v, i) => {
      const d = days[i];
      const tick = i % Math.ceil(days.length / 6) === 0;
      const text = d + " · " + label + " " + num(v);
      out += button(
        `<i style="height:${(100 * (v || 0)) / max}%"></i>` +
          (tick ? "<span>" + d.slice(5) + "</span>" : ""),
        "day",
        d,
        v == null ? "missing" : i === peak ? "peak" : "",
        `aria-label="${text}" title="${text}" aria-pressed="${state.day === d}" ${v == null ? "disabled" : ""}`,
      );
    });
    out += "</div></div>";
  }
  return (
    out +
    '<div class="foot">点击日期查看当日排行。各项计量独立统计，— 表示未记录。日用量无法反映分钟峰值。</div></section>'
  );
}
function customerPanel() {
  const all = admin && state.customer === "";
  groupLabels = {};
  if (all) groupLabels.customer = "按客户";
  if (state.model === "" || all) groupLabels.model = "按模型";
  if (!all) groupLabels.key = "按 API Key";
  if (!usage) groupLabels.date = "按日";
  if (!groupLabels[state.group]) state.group = Object.keys(groupLabels)[0];
  const key = state.group;
  const metric = usage ? state.metric : "paid";
  const groups = group(scoped, key);
  if (key !== "date") groups.sort((a, b) => (sum(b[1], metric) ?? -1) - (sum(a[1], metric) ?? -1));
  const first = { customer: "客户", key: "API Key", date: "归属日", model: "客户模型" }[key];
  const other = ["calls", "input", "output", "task"].filter((k) => k !== metric);
  const head = usage
    ? [first, ...other.map((k) => metrics[k]), metrics[metric] + " ↓", "用量占比", "操作"]
    : [
        first,
        "调用次数",
        "折前金额",
        "应付金额" + (key === "date" ? "" : " ↓"),
        "应付占比",
        "操作",
      ];
  const total = sum(scoped, metric);
  const body = groups.map(([id, list]) => {
    const name = formatName(key, id);
    const cells = usage
      ? other.map((k) => num(sum(list, k)))
      : [num(sum(list, "calls")), money(sum(list, "original"))];
    const value = sum(list, metric);
    const canFilter = (key === "customer" || key === "model") && state[key] !== id;
    const action = canFilter
      ? button(
          key === "customer" ? (usage ? "看模型" : "查看账单") : usage ? "分析模型" : "筛选模型",
          "focus",
          id,
          "link",
        )
      : "";
    const detail = usage
      ? button("计量分项", "meters", id, "link")
      : button("明细", "lines", id, "link");
    return [
      "<b>" + esc(name) + "</b>",
      ...cells,
      "<b>" + (usage ? num(value) : money(value)) + "</b>",
      share(value, total),
      action + detail,
    ];
  });
  return `<section class="panel"><div class="panelhead between"><h2>${usage ? "用量排行" : "费用构成"}<small>${state.day || "所选期间"} · ${groups.length} 项</small></h2>${tabs("group", groupLabels)}</div>
    ${table(head, body)}<div class="foot">${usage ? "占比按当前指标的已知合计计算。可点「计量分项」查看缓存、图片和时长。" : "应付按消费完成日汇总。预扣、退款和余额变动请查看资金记录。"}</div></section>`;
}

const balances = [
  [
    ["连接 A · 文本主线", "USD 1,842.30"],
    ["连接 B · 对话专线", "USD 1,842.30"],
  ],
  [["连接 C · 视频主线", "CNY 8,290.00"]],
  [["连接 D · 绘图专线", "18,300 积分"]],
  [["连接 E · 视频快线", null]],
];
const upstreamUsageHeaders = ["报告调用", "输入 Token", "输出 Token", "其他报告量", "待回执"];
function upstreamUsageCells(list) {
  const quantities = [
    ["task", " 任务 Token"],
    ["images", " 张"],
    ["seconds", " 秒"],
  ]
    .map(([key, unit]) => {
      const value = sum(list, key);
      return value == null ? "" : num(value) + unit;
    })
    .filter(Boolean)
    .join("<br>");
  return [
    ...["calls", "input", "output"].map((key) => num(sum(list, key))),
    quantities || "—",
    actual.length ? num(list.filter((r) => r.pending).length) : "—",
  ];
}
function balanceCell(id) {
  const connections = balances[id];
  if (connections.length > 1)
    return button("查看 " + connections.length + " 个连接", "balance", id, "link");
  const [connection, amount] = connections[0];
  return amount == null
    ? "<small>暂不支持</small>"
    : `<span><b>${amount}</b><small>${balanceTimes[connection] ?? "12-19 10:32"}</small></span>`;
}
function showBalances(id) {
  if (state.scene === "denied") return;
  const body = balances[id].map(([connection, amount]) => [
    connection,
    amount ?? "暂不支持",
    amount == null ? "—" : balanceTimes[connection] ?? "12-19 10:32",
    amount == null
      ? ""
      : button("刷新", "refresh", id, "link", `data-connection="${esc(connection)}"`),
  ]);
  modal(
    suppliers()[id] + " · 当前余额",
    table(["关联连接", "上游返回值", "查询时间（北京时间）", "操作"], body) +
      "<p>多个连接可能共用钱包，余额按原单位分列，不相加。</p>",
  );
}
function upstreamPanel() {
  const showBalance = state.scene !== "denied";
  const showInvoice = state.scene === "statement" && state.period === "last";
  const invoices = ["USD 365.42", "CNY 2,817.30"];
  const byHost = new Map(group(data, "host"));
  const head = ["上游名称 / 域名", ...upstreamUsageHeaders];
  if (showInvoice) head.push("整月费用");
  if (showBalance) head.push("当前余额");
  head.push("操作");

  const body = [];
  for (const [id, host] of hosts.entries()) {
    if (state.host !== "" && state.host !== String(id)) continue;
    const list = byHost.get(String(id)) ?? [];
    if (!list.length && !showBalance) continue;
    const name = names[id]
      ? `<b>${esc(names[id])}</b><small>${host}</small>`
      : `<b>${host}</b>`;
    const cells = [name, ...upstreamUsageCells(list)];
    if (showInvoice) cells.push(invoices[id] ?? "未取得");
    if (showBalance) cells.push(balanceCell(id));
    cells.push(
      (list.length && state.host === "" ? button("查看用量", "host", id, "link") : "") +
        button(names[id] ? "改名" : "命名", "rename", id, "link"),
    );
    body.push(cells);
  }

  let note = showBalance ? "<small>余额为当前查询结果，时间为北京时间</small>" : "";
  if (state.scene === "statement")
    note += showInvoice
      ? '<small class="warn">仅展示供应商整月费用，下载文件只包含用量。</small>'
      : '<small class="warn">示例仅提供 2026 年 11 月的供应商月账单。</small>';
  const overview =
    '<section class="panel"><div class="between panelhead"><h2>按上游汇总</h2><div class="row">' +
    note +
    "</div></div>" +
    table(head, body) +
    "</section>";
  if (state.host === "" || !data.length) return overview;

  const dimension = state.group;
  const options = { channel: "按渠道", model: "按上游模型", date: "按日" };
  const details = group(data, dimension === "channel" ? "model" : dimension).map(([id, list]) => [
    `<b>${esc(formatName(dimension, id))}</b>` +
      (dimension === "channel" ? `<small>${paths[id]}</small>` : ""),
    ...upstreamUsageCells(list),
    button("明细", "lines", id, "link"),
  ]);
  return (
    overview +
    '<section class="panel"><div class="between panelhead"><h2>上游用量</h2>' +
    select("group", "用量分组", options) +
    "</div>" +
    table([options[dimension].slice(1), ...upstreamUsageHeaders, "操作"], details) +
    "</section>"
  );
}
function render() {
  days = ranges[state.period];
  missing = state.scene === "gap" ? days.at(-1) : null;
  actual = days.filter((d) => d !== missing);
  const fields = up ? ["host"] : ["customer", "model", "key"];
  const eligible = new Set(actual);
  data =
    state.scene === "empty"
      ? []
      : rows.filter(
          (r) =>
            eligible.has(r.date) &&
            (up || admin || r.customer === 0) &&
            fields.every((k) => state[k] === "" || String(r[k]) === state[k]),
        );
  scoped = state.day ? data.filter((r) => r.date === state.day) : data;
  const description = up
    ? ""
    : usage
      ? "按消费归属日查看计费用量，切换指标可同时更新趋势与排行。"
      : "按消费归属日统计已发布的应付金额，支持按当前范围导出逐笔明细。";
  let page = `<div class="title"><div><h1>${titles[route]}</h1>${description ? `<p>${description}</p>` : ""}</div>${actions()}</div>`;
  page += filters() + coverage();
  if (!actual.length) page += '<div class="panel empty">所选日期正在计算，发布后可查看。</div>';
  if (up) {
    if (actual.length || state.scene !== "denied") page += upstreamPanel();
  } else if (actual.length) {
    if (usage) page += trend();
    else
      page += totals([
        [missing ? "已知应付金额" : "应付金额", money(sum(data, "paid"))],
        ["折前金额", money(sum(data, "original"))],
        ["调用次数", num(sum(data, "calls"))],
        ["待结算", missing ? "—" : "0"],
      ]);
    page += customerPanel();
  }
  $("content").innerHTML = page;
}
const dialog = $("dialog");
function modal(title, body, wide = false) {
  dialog.className = wide ? "wide" : "";
  dialog.innerHTML =
    '<div class="between panelhead"><h2 id="dialog-title">' +
    esc(title) +
    "</h2>" +
    button("关闭", "close", "", "link") +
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
function viewGroup(id, meters) {
  const key = up && state.group === "channel" ? "model" : state.group;
  const list = scoped.filter((r) => String(r[key]) === id);
  const title = formatName(state.group, id);
  if (meters) {
    const entries = Object.entries(metrics).map(([k, label]) => [label, num(sum(list, k))]);
    modal(
      title + " · 计量分项",
      pairs(entries) + "<p>仅展示所选范围的汇总。未记录的计量显示为 —。</p>",
    );
    return;
  }
  const heads = up
    ? ["定位", "归属日", "渠道", "上游模型", "上游报告量", "回执"]
    : ["定位", "归属日", "模型", "API Key", "计费用量", "折前", "应付"];
  const lines = list.slice(0, 8).map((r) => {
    const quantities = up ? r.report : r.usage;
    const measures =
      Object.keys(metrics)
        .filter((k) => k !== "calls" && quantities[k] != null)
        .map((k) => metrics[k] + " " + num(quantities[k]))
        .join("<br>") || "—";
    return up
      ? [
          r.ref,
          r.date,
          channels[r.model],
          providers[r.model],
          measures,
          r.pending ? "待回执" : "已报告",
        ]
      : [r.ref, r.date, models[r.model], keys[r.key], measures, money(r.original), money(r.paid)];
  });
  exportRows = list;
  exportTitle = title;
  modal(
    title + " · 明细",
    "<p>预览 " +
      num(lines.length) +
      " / " +
      num(list.length) +
      " 条示例记录。下载涵盖本组全部记录。</p>" +
      table(heads, lines) +
      '<div class="row actions">' +
      button("导出本组明细", "exportGroup", "", "primary") +
      "</div>",
    true,
  );
}
let exportRows, exportTitle;
function scopeTitle() {
  if (up)
    return state.host === "" ? "全部授权上游" : suppliers()[state.host] + " · " + hosts[state.host];
  const account = admin
    ? state.customer === ""
      ? "全部授权客户"
      : formatName("customer", state.customer)
    : "本人";
  return [account, models[state.model] || "全部模型", keys[state.key] || "全部 API Key"].join(
    " / ",
  );
}
function confirmExport(single) {
  if (!single) {
    exportRows = data;
    exportTitle = "";
  }
  const range = scopeTitle() + (exportTitle ? " / " + exportTitle : "");
  const datesCount = group(exportRows, "date").length;
  modal(
    up ? "导出上游明细" : "导出消费明细",
    pairs([
      ["导出范围", range],
      ["选择期间", days[0] + " 至 " + days.at(-1)],
      ["已发布", actual.length + " / " + days.length + " 天"],
      ["有记录的日期", datesCount + " 天"],
      ["明细行数", num(exportRows.length)],
      ["文件格式", "CSV · UTF-8"],
    ]) +
      '<p class="warn">' +
      (missing ? "计算中的日期不包含在文件中。" : "") +
      '仅演示本地示例下载，不会提交真实任务。</p><div class="row actions">' +
      button("取消", "close") +
      button("生成示例文件", "create", "", "primary") +
      "</div>",
  );
}
function download(job) {
  const head = job.up
    ? [
        "归属日",
        "定位",
        "上游名称",
        "域名",
        "渠道",
        "上游模型",
        "报告调用",
        "输入 Token",
        "输出 Token",
        "任务 Token",
        "缓存读取 Token",
        "报告图片数",
        "视频秒数",
        "回执状态",
        "上游金额",
      ]
    : [
        "归属日",
        "定位",
        "客户",
        "客户模型",
        "API Key 名称",
        "调用次数",
        "输入 Token",
        "输出 Token",
        "任务 Token",
        "缓存读取 Token",
        "计费图片数",
        "视频秒数",
        "折前金额 CNY",
        "应付金额 CNY",
      ];
  const field = (v) => {
    let s = String(v ?? "");
    if (/^[=+@\-\t\r\n]/.test(s)) s = "'" + s;
    return '"' + s.replaceAll('"', '""') + '"';
  };
  const lines = job.rows.map((r) => {
    const quantities = job.up ? r.report : r.usage;
    const cells = Object.keys(metrics).map((k) => quantities[k]);
    return job.up
      ? [
          r.date,
          r.ref,
          job.names[r.host],
          hosts[r.host],
          channels[r.model],
          providers[r.model],
          ...cells,
          r.pending ? "待回执" : "已报告",
          "",
        ]
      : [
          r.date,
          r.ref,
          customers[r.customer],
          models[r.model],
          keys[r.key],
          ...cells,
          (r.original / 100).toFixed(2),
          (r.paid / 100).toFixed(2),
        ];
  });
  const file = new Blob(
    ["\ufeff", [head, ...lines].map((line) => line.map(field).join(",")).join("\r\n")],
    { type: "text/csv;charset=utf-8" },
  );
  const link = document.createElement("a");
  link.download = (job.up ? "上游用量" : "客户消费") + "-示例明细.csv";
  link.href = URL.createObjectURL(file);
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 10000);
}
function showJobs() {
  const body = jobs.flatMap((job, i) =>
    job.route === route
      ? [
          [
            esc(job.title),
            job.period,
            num(job.rows.length),
            '<span class="chip good">已完成</span>',
            button("下载 CSV", "download", i, "link"),
          ],
        ]
      : [],
  );
  modal(
    "导出任务",
    body.length
      ? table(["范围", "时间", "记录数", "状态", "操作"], body)
      : "<p>暂无任务。示例文件只在本次预览中可用。</p>",
    true,
  );
}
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
function change(key, value) {
  if (key === "scene" && up && value === "statement") state.period = "last";
  if (key === "period" || key === "scene") state.day = "";
  if (key === "customer") {
    state.key = "";
    state.group = value === "" ? "customer" : "model";
  }
  if (key === "model") state.group = admin && state.customer === "" ? "customer" : "key";
  if (key === "host") state.group = "channel";
  state[key] = value;
  render();
}
document.addEventListener("change", (e) => {
  if (e.target.tagName !== "SELECT") return;
  const key = e.target.id;
  change(key, e.target.value);
  $(key)?.focus({ preventScroll: true });
});
document.addEventListener("click", (e) => {
  const el = e.target.closest("[data-act]");
  if (!el) return;
  const { act, val } = el.dataset;
  switch (act) {
    case "close":
      dialog.close();
      return;
    case "searchCustomer":
      searchList(false);
      return;
    case "searchHost":
      searchList(true);
      return;
    case "pickHost":
      dialog.close();
      change("host", val);
      return;
    case "pickCustomer":
      dialog.close();
      change("customer", val);
      return;
    case "rename":
      rename(val);
      return;
    case "forget":
      names[val] = "";
      dialog.close();
      render();
      return;
    case "balance":
      showBalances(val);
      return;
    case "refresh": {
      if (state.scene === "denied") return;
      const connection = el.dataset.connection;
      const now = new Date().toLocaleString("zh-CN", {
        timeZone: "Asia/Shanghai",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
      });
      balances.forEach((list, i) => {
        if (val !== "" && val !== String(i)) return;
        for (const [name, amount] of list)
          if (amount != null && (connection === undefined || connection === name))
            balanceTimes[name] = now;
      });
      render();
      if (connection !== undefined) {
        showBalances(val);
        dialog.querySelector(`[data-connection="${CSS.escape(connection)}"]`).focus();
      } else {
        $("content").querySelector('[data-act="refresh"]').focus();
      }
      toast("已刷新支持查询的示例连接");
      return;
    }
    case "jobs":
      showJobs();
      return;
    case "export":
      confirmExport(false);
      return;
    case "exportGroup":
      confirmExport(true);
      return;
    case "create":
      jobs.unshift({
        up,
        route,
        rows: exportRows,
        names: suppliers(),
        title: [scopeTitle(), exportTitle].filter(Boolean).join(" / "),
        period: periods[state.period],
      });
      showJobs();
      return;
    case "download":
      download(jobs[Number(val)]);
      return;
    case "lines":
      viewGroup(val, false);
      return;
    case "meters":
      viewGroup(val, true);
      return;
    case "focus":
      change(state.group, val);
      return;
    case "reset":
      state = { ...state, ...defaults(), group: admin ? "customer" : "model" };
      render();
      return;
    case "day":
      change("day", val === state.day ? "" : val);
      break;
    default:
      change(act, val);
  }
  const selector = act === "day" ? ".plot button" : "button";
  document
    .querySelector(`${selector}[data-act="${act}"][data-val="${val}"]`)
    ?.focus({ preventScroll: true });
});
window.addEventListener("hashchange", navigate);
navigate();
