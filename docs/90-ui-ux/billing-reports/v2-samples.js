window.demoSamples = (() => {
  // 离线设计样例。金额、客户计量、供应商用量均为独立虚构记录。
  const resources = {
    text: "文本与推理",
    image: "图片",
    video: "视频",
    audio: "音频",
    cache: "缓存与存储",
  };
  const categories = { ...resources, mixed: "多模态" };
  const methods = {
    token: "按 Token",
    piece: "按张",
    second: "按时长",
    call: "按次",
    storage: "按存储量",
  };
  const modes = { regular: "普通调用", batch: "批量调用" };
  const metrics = {
    calls: "调用次数",
    input: "输入 Token",
    output: "输出 Token",
    reasoning: "推理 Token",
    imageOutput: "图片输出 Token",
    imageInput: "图片输入 Token",
    imageRead: "图片缓存读取 Token",
    images: "计费图片（张）",
    delivered: "已生成图片（张）",
    task: "视频生成 Token",
    seconds: "视频生成时长（秒）",
    audioInput: "音频输入 Token",
    audioOutput: "音频输出 Token",
    audioRead: "音频缓存读取 Token",
    audioInTime: "音频输入时长（秒）",
    audioOutTime: "音频输出时长（秒）",
    read: "缓存读取 Token",
    write: "缓存写入 Token",
    write5m: "5 分钟缓存写入 Token",
    write1h: "1 小时缓存写入 Token",
    hours: "缓存存储量（Token·小时）",
  };
  // 每种视图的首选顺序。只在实际有该项记录时提供指标。
  const measures = {
    text: ["input", "output", "reasoning", "read", "write", "calls"],
    image: ["imageOutput", "imageInput", "imageRead", "images", "delivered", "calls"],
    video: ["task", "seconds", "calls"],
    audio: ["audioInput", "audioOutput", "audioRead", "audioInTime", "audioOutTime", "calls"],
    cache: ["read", "write", "write5m", "write1h", "imageRead", "audioRead", "hours"],
  };
  const customers = ["墨川工作室", "弦光科技", "枫叶传媒", "知岸教育", "格点设计"];
  const keys = ["线上服务", "内容制作", "产品验证"];
  const names = ["星桥智能", "映海视频", "原色绘图", "", "云端备用"];
  const hosts = [
    "api.orbit.example",
    "media.orbit.example",
    "studio.hue.example",
    "fast.lake.example",
    "api.cloud.example",
  ];
  const suppliers = () => hosts.map((host, i) => names[i] || host);
  // 以下组合只描述示例。正式界面不依据模型名或单价判断计费方式。
  const examples = [
    ["nova-text-pro", "文本主线", "/v1", "atlas-pro", 0, "text", "token", 9, 11, 1, 2],
    ["orbit-chat", "对话专线", "/chat", "atlas-chat", 0, "text", "token", 4, 6, 1, 1],
    ["motion-v3", "视频主线", "/generation", "vista-3", 1, "video", "second", 300, 390, 45, 58],
    ["canvas-image", "绘图专线", "/images", "draw-xl", 2, "image", "token", 26, 31, 4, 5],
    ["motion-fast", "视频快线", "/media", "vista-fast", 3, "video", "token", 110, 128, 18, 22],
    ["canvas-basic", "基础绘图", "/light", "draw-lite", 2, "image", "piece", 30, 36, 5, 6],
    ["sonata-voice", "语音合成", "/voice", "echo-tts", 0, "audio", "token", 11, 14, 2, 3],
    ["sonata-asr", "录音转写", "/speech", "echo-asr", 0, "audio", "second", 15, 20, 2, 3],
    ["nova-cache", "缓存存储", "/cache", "atlas-pro", 0, "cache", "storage", 2, 3, 1, 1],
    ["prism-vision", "图文理解", "/vision", "atlas-vision", 0, "mixed", "token", 12, 15, 2, 3],
    ["orbit-mini", "轻量对话", "/quick", "atlas-mini", 0, "text", "call", 3, 4, 1, 1],
    ["canvas-edit", "图片编辑", "/edit", "draw-edit", 2, "image", "token", 35, 42, 5, 7],
  ];
  const models = examples.map((row) => row[0]);
  const channels = examples.map((row) => row[1]);
  const paths = examples.map((row) => row[2]);
  const providers = examples.map((row) => row[3]);
  const dates = Array.from({ length: 79 }, (_, i) =>
    new Date(Date.UTC(2026, 9, i + 1)).toISOString().slice(0, 10),
  );
  const periods = {
    month: "2026 年 12 月",
    last: "2026 年 11 月",
    thirty: "近 30 天",
    week: "近 7 天",
    day: "昨日",
  };
  const ranges = {
    month: dates.slice(-18),
    last: dates.slice(-48, -18),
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
  const rows = [];
  for (const [d, date] of dates.entries()) {
    for (const [customer, counts] of callsByClient.entries()) {
      const bases = [...counts, 0, 7 + customer, 5, 2, 4, 6, 0];
      bases.forEach((base, source) => {
        const volume =
          Math.round(
            base *
              (d < 49 && customer === 2 ? 0.56 : 1) *
              ([1, 1.3, 1.12, 0.78, 1.04, 0.54, 0.63][(d + 4) % 7] + ((d + 4) % 5) * 0.09),
          ) + (d === 73 && source === 0 && customer === 0 ? 265 : 0);
        for (let j = 0; j < volume; j++) {
          const i = rows.length,
            seed = (i * 47) % 101;
          // 图片生成与编辑示例约九成按 Token，一成按张。另有多模态图文理解。
          let model = source;
          if (source === 3) {
            if ((j + d + customer) % 10 === 0) model = 5;
            else if ((j + d) % 3 === 0) model = 11;
          }
          const [, , , , host, category, method, paid, original, usdPaid, usdOriginal] =
            examples[model];
          const batch = [0, 3, 5, 11].includes(model) && (j + customer + 2 * d) % 4 === 0;
          const mode = model === 8 ? "" : batch ? "batch" : "regular";
          const batchId = batch ? `B${d}-${customer}-${model}-${Math.floor(j / 32)}` : "";
          const usage = { calls: 1 },
            report = { calls: 1 };
          let views = [category];
          switch (model) {
            case 0:
            case 1:
              views = ["text", "cache"];
              Object.assign(usage, { output: 240 + seed * 6 });
              if (!batch)
                Object.assign(usage, {
                  input: 3420 + seed * 9,
                  read: seed * 5,
                  write: seed * 2,
                  write1h: seed,
                  reasoning: seed * 2,
                });
              Object.assign(report, {
                input: 3900 + seed * 11,
                output: 300 + seed * 6,
                read: seed * 6,
                write: seed * 3,
                write5m: seed * 2,
                write1h: seed,
              });
              break;
            case 2:
              usage.seconds = 5;
              Object.assign(report, { task: 9500 + seed, seconds: 5 });
              break;
            case 3:
            case 11:
              views = ["image", "cache"];
              Object.assign(usage, {
                imageInput: 120 + seed * 7,
                imageOutput: 4600 + seed * 23,
                imageRead: seed * 2,
                delivered: 1,
              });
              Object.assign(report, {
                imageInput: 150 + seed * 8,
                imageOutput: 4760 + seed * 27,
                imageRead: seed * 3,
                delivered: 1,
              });
              break;
            case 4:
              usage.task = 8300 + seed;
              report.task = 9500 + seed;
              break;
            case 5:
              // 客户只按张结算。供应商独立报告图片 Token。
              Object.assign(usage, { images: 1, delivered: 1 });
              Object.assign(report, {
                imageInput: 182 + seed,
                imageOutput: 3780 + seed * 11,
                delivered: 1,
              });
              break;
            case 6:
              views = ["audio", "cache"];
              Object.assign(usage, {
                audioInput: 265 + seed,
                audioOutput: 1780 + seed * 6,
                audioRead: seed,
              });
              Object.assign(report, {
                audioInput: 310 + seed,
                audioOutput: 1870 + seed * 5,
                audioRead: seed,
              });
              break;
            case 7:
              usage.audioInTime = 12 + seed;
              report.audioInTime = 12 + seed;
              break;
            case 8:
              delete usage.calls;
              delete report.calls;
              usage.hours = 5500 + seed;
              report.hours = 5900 + seed;
              break;
            case 9:
              views = ["text", "image"];
              Object.assign(usage, {
                imageInput: 640 + seed,
                input: 95 + seed,
                output: 120 + seed,
              });
              Object.assign(report, {
                imageInput: 690 + seed,
                input: 105 + seed,
                output: 140 + seed,
              });
              break;
            case 10:
              Object.assign(report, { input: 180 + seed, output: 90 + seed });
              break;
          }
          const pending = model < 4 && i % 419 === 0;
          rows.push({
            date,
            ref: "R" + String(i + 1).padStart(6, "0"),
            customer,
            model,
            key: seed % 3,
            host,
            category,
            views,
            method,
            mode,
            batchId,
            paid,
            original,
            usdPaid,
            usdOriginal,
            usage,
            report: pending ? {} : report,
            pending,
          });
        }
      });
    }
  }
  return {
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
  };
})();
