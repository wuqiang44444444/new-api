// 离线样例沿用 V3 数据集，客户消费量、计费分项和上游报告量分开保存。
window.v4Samples = (() => {
  const base = window.demoSamples;
  const resources = { ...base.resources, text: "输入与输出" };
  const metrics = {
    ...base.metrics,
    delivered: "交付图片（张）",
    write30m: "30 分钟缓存写入 Token",
    write12h: "12 小时缓存写入 Token",
  };
  const measures = {
    text: ["input", "output"],
    image: ["imageOutput", "imageInput", "images", "delivered"],
    video: ["task", "seconds"],
    audio: ["audioInput", "audioOutput"],
    cache: ["read", "write", "write5m", "write30m", "write1h", "write12h", "hours"],
  };
  const billedLabels = {
    input: "计费输入 Token",
    output: "计费输出 Token",
    read: "计费缓存读取",
    write: "计费缓存写入",
    write1h: "计费缓存写入 · 1 小时",
    write12h: "计费缓存写入 · 12 小时",
    imageInput: "计费图片输入",
    imageRead: "计费图片缓存读取",
    imageOutput: "计费图片输出",
    audioInput: "计费音频输入",
    audioRead: "计费音频缓存读取",
    audioOutput: "计费音频输出",
  };
  // 示例中随消费单独记录的单位，缺项不从计费方式反推。
  const units = [
    "Token",
    "Token",
    "秒",
    "Token",
    "Token",
    "张",
    "Token",
    null,
    "Token·小时",
    "Token",
    "次",
    "Token",
  ];
  const rows = base.rows.map((source, i) => {
    const r = {
      ...source,
      unit: units[source.model],
      usage: { ...source.usage },
      billed: {},
      time: String(i % 24).padStart(2, "0") + ":00:00",
    };
    delete r.usage.imageRead;
    delete r.usage.audioRead;
    delete r.usage.reasoning;
    delete r.usage.audioInTime;
    if (r.method === "storage") r.usage.calls = 0;
    if (r.model === 0 && r.mode === "regular" && i % 4 !== 0) {
      r.billed = { input: 2412, output: 246, read: 0, write: 1.6, write1h: 1 };
      r.expression = "p * 2 + c * 8";
    }
    if (r.model === 3 && i % 2 === 0) r.billed = { imageInput: 420, imageOutput: 5200 };
    if (r.model === 6 && i % 2 === 1)
      r.billed = { audioInput: 320, audioOutput: 1888, audioRead: 0 };
    return r;
  });
  const models = [...base.models, "Kimi · 示例"];
  const sample = (id, fields) => ({
    ...rows[0],
    customer: 0,
    key: 0,
    model: 0,
    mode: "regular",
    method: "token",
    unit: "Token",
    category: "text",
    date: "2026-12-18",
    time: "23:30:53",
    ref: "D" + String(id).padStart(6, "0"),
    batchId: "",
    billed: {},
    expression: "",
    paid: 8,
    original: 10,
    contractRatio: 0.8,
    usage: { calls: 1 },
    pending: false,
    ...fields,
  });
  const scenes = {
    kimi: Array.from({ length: 35 }, (_, i) =>
      sample(i + 1, {
        model: 12,
        time: "10:" + String(i).padStart(2, "0") + ":00",
        usage: {
          calls: 1,
          input: i === 34 ? 411 : 383,
          output: i === 34 ? 480 : 464,
          ...(i < 5 ? { read: 1024 } : {}),
          ...(i < 2 ? { write: 1024 } : {}),
        },
      }),
    ),
    split: [
      sample(36, {
        model: 9,
        category: "mixed",
        paid: 32,
        original: 40,
        usage: { calls: 1, input: 1547, output: 2223, imageInput: 768, imageOutput: 2223 },
        billed: { input: 779, output: 2223, imageInput: 768, imageOutput: 2223 },
        expression: "p * 2 + c * 8",
      }),
    ],
    old: [sample(37, { billed: { input: 100, output: 0, write: 1.6 } })],
    storage: [
      sample(38, {
        model: 8,
        category: "cache",
        time: "09:00:00",
        mode: "",
        method: "storage",
        unit: "Token·小时",
        usage: { calls: 0, hours: 20 },
        paid: 14,
        original: null,
        contractRatio: null,
      }),
      sample(39, {
        model: 8,
        category: "cache",
        time: "10:00:00",
        mode: "",
        method: "storage",
        unit: "Token·小时",
        usage: { calls: 0, hours: 20 },
        paid: 0,
        original: null,
        contractRatio: null,
      }),
    ],
    call: [sample(40, { model: 10, method: "call", unit: "次" })],
    piece: [
      sample(41, {
        model: 5,
        category: "image",
        method: "piece",
        unit: "张",
        usage: { calls: 1, images: 1, delivered: 1 },
      }),
    ],
  };
  return {
    ...base,
    upstreamKeys: Object.keys(base.metrics).filter((k) => k !== "images"),
    resources,
    metrics,
    models,
    measures,
    rows,
    billedLabels,
    scenes,
  };
})();
