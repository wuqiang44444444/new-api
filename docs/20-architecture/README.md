---
status: current
owner: Dev Team
last-reviewed: 2026-12-12
---

# 20-architecture — 架构索引

本目录是当前架构事实和已接受目标设计的入口。代码、数据库和已验证的 Provider 证据优先；文档不替代
代码，也不把“已接入”误写成“已生产发布”。

## 目标

让维护者从代码事实出发，快速定位系统边界、组件职责、接口与状态流、持久化事实、Provider 对接合同和
关键架构取舍。

## 放什么

- 当前系统架构、组件职责和依赖方向；
- 稳定的接口、数据、状态与安全边界；
- 专题架构及其与实际代码、真实 Provider 验证的对应关系；
- 已接受和已被取代的架构决策记录（ADR）。

## 不放什么

- 产品需求与验收流程，放入 `10-product/`；
- 编码命令和本地搭建，放入 `30-engineering/`；
- 部署、监控、灰度和处置步骤，放入 `40-operations/`；
- 未完成计划和一次性实施/排障过程，分别放入 `50-planning/`、`80-dev/`；只有通过归档闸门的历史文档
  才进入 `99-archive/`。

## 命名格式

- 专题架构使用稳定的中文业务名称，例如 `Seedance专用渠道与Link架构.md`；不使用日期前缀。
- Provider 子目录使用可识别的 Provider 名称。每个 Provider 目录固定四份文档：原始技术文档整理、
  模型与素材库对接设计、模型价格与计费、模型与素材能力元数据；不再使用 README 作为第二套事实入口。
- ADR 固定使用 `decisions/NNNN-中文短标题.md`；编号创建后不改名、不复用、不回填缺号。

## 内容格式

专题架构按范围与边界、职责与事实源、数据/控制流、接口或状态、约束与取舍组织。ADR 只写
Context、Decision、Consequences 和 Alternatives；实施步骤、验证流水和剩余事项不进入架构正文。

## 阅读顺序

1. 从[架构概览](架构概览.md)了解请求路径、管理面和事实源。
2. 涉及调用，从下表选择对应的分发、模型合同或履约方式。
3. 排查扣款先查合同、表达式和资金结算。排查历史金额先查客户账单或上游对账，再按版本查日报。
   评审写入改造先读[解耦目标](账单计费-日志与事后账单解耦架构.md)，索引和历史数据查[存储治理](数据库-存储与索引治理架构.md)。
4. 涉及部署或排障，查看证据、错误日志与通知专题，并按[运维索引](../40-operations/README.md)执行。
5. 需要追溯取舍时查阅[架构决策索引](decisions/README.md)。

## 当前架构文档

| 专题 | 文档 | 负责回答 | 主要代码事实 |
| --- | --- | --- | --- |
| 全局 | [架构概览](架构概览.md) | 系统组成、边界和事实源 | `router/`、`controller/`、`service/`、`model/`、`relay/` |
| 渠道分发 | [渠道亲和架构](渠道亲和架构.md) | 显式会话规则与默认 API Key 亲和、绑定键、成功写入语义与缓存边界 | `service/channel_affinity*`、`service/default_channel_affinity*` |
| 合同定价 | [账单计费-用户模型合同定价架构](账单计费-用户模型合同定价架构.md) | 模型授权、渠道组、缓存围栏和冻结计费事实 | `customer_contract` model/service/middleware |
| 公开元数据 | [公开模型元数据投影架构](公开模型元数据投影架构.md) | 模型目录 `api` 投影的入口、一致性与脱敏规则 | `channel_seedance_public_catalog.go`、`public_image_model_api.go`、`pkg/publicmodel/` |
| Link 视频总览 | [Seedance 专用渠道与 Link 架构](Seedance专用渠道与Link架构.md) | 如何选渠、映射、提交视频并冻结任务 | `ChannelTypeSeedanceLink`、ModelArk V3 Router、Task |
| Link 素材库管理 | [素材库管理架构](Link素材库管理架构.md) | 素材和组的公开操作矩阵、存储、默认组与租户隔离 | `PublicAssetAPI`、素材服务与组策略 |
| Link 视频输入 | [视频生成素材处理架构](Link视频生成素材处理架构.md) | URL、本站与上游引用、参考音频、网关代为入库的时序与失败边界 | `task_hosted_media`、`task_reference_audio`、视频适配器 |
| Link 视频输出 | [视频结果 OSS 托管交付架构](Link视频结果OSS托管交付架构.md) | 主视频与尾帧如何转存、授权、选址和恢复 | `task_video_result_objects`、`video_result_transfer`、统一交付入口 |
| Provider 接入 | [Seedance模型接入设计](Seedance模型接入设计/README.md) | 已收录 Provider 的原始文档、对接、价格和能力元数据 | Provider adapter、模型映射、真实验证 |
| 图片数据面 | [图片服务与异步Provider适配架构](图片服务与异步Provider适配架构.md) | 原生图片入口、显式上游协议、异步 Provider 内联轮询、同步 Provider 适配和计费边界 | `ChannelTypeAsyncImage`、`image_upstream_protocol`、图片 dispatch 与专用 adaptor |
| Azure Batch | [AzureBatch渠道与批处理作业架构](AzureBatch渠道与批处理作业架构.md) | Batch 渠道身份、`/v1/files`/`/v1/batches` 北向、行级计费与客户文件交付 | `ChannelTypeAzureBatch`、`router/batch_relay_router.go`、`service/batch_*.go` |
| 异步与资金 | [异步任务与资金结算架构](账单计费-异步任务与计费事实架构.md) | create attempt、Task、资金、结算和 Provider exposure | `model/task*.go`、Task billing、exposure |
| 计费表达式 | [账单计费-计费表达式与协议探针架构](账单计费-计费表达式与协议探针架构.md) | 表达式校验、协议探针、价格快照和终态结算 | `pkg/billingexpr/`、`setting/billing_setting/` |
| 客户账单 | [客户账单与月结架构](账单计费-客户账单与月结架构.md) | 自助与管理员、API Key 口径、退款、来源核验、月确认与更正 | `model/billing_statement_*`、`controller/billing_reconciliation.go` |
| 上游对账 | [上游用量与渠道对账架构](账单计费-上游用量与渠道对账架构.md) | URL 与渠道、计量凭证、参考金额、系数与审计 | reconciliation router/controller/model |
| 报表日汇总 | [账单计费-报表日汇总架构](账单计费-报表日汇总架构.md) | 日汇总、历史发布、同批次下钻和共库资源控制 | `model/daily_report_*`、`model/billing_report_*`、`model/usage_report_*` |
| 日志与事后账单 | [日志与事后账单解耦架构](账单计费-日志与事后账单解耦架构.md) | 已接受的目标设计，同进程统计、客户定稿、月分区与历史归档 | 尚待完整实施与验收 |
| 数据库存储 | [数据库存储与索引治理架构](数据库-存储与索引治理架构.md) | 现行索引、读写依赖及迁移安全，月分区与单文件归档为目标设计 | `model/read_write_index_migration.go`、`model/billing_statement_task_index.go` |
| 错误日志 | [运维-API错误日志架构](运维-API错误日志架构.md) | 已鉴权请求的 4xx 统一诊断、error_events 持久化与扩展采集、查询边界 | `clienterrlog/`、`model/error_event*`、`controller/error_log*` |
| 音视频证据 | [音视频请求证据架构](音视频请求证据架构.md) | 业务请求证据的独立窗口、流式加密、文件排除、两天与磁盘高水位清理 | `task_request_evidences`、证据事件与访问审计、`TaskRequestEvidenceObjectStore` |
| 用户通知 | [运维-用户生命周期邮件通知架构](运维-用户生命周期邮件通知架构.md) | SMTP／Graph 单通道、账户通知和一次性找回密码 | `notification_setting`、通知 service |
| 运维 | [系统错误报告架构](运维-系统错误报告架构.md) | 运维日报、增量汇总、逐地址投递和资源告警 | `model/error_report*`、`service/error_report*` |
| 公开文档 | [公开API文档交付架构](公开API文档交付架构.md) | 公开合同的构建、校验和 Web 发布 | `web/src/features/docs/`、`web/scripts/docs/` |

## 事实与变更边界

- 架构文档写当前结构、设计约束和稳定取舍；“代码已存在”与“生产已启用”必须分开表述。
- 产品行为与验收写入 `10-product/`，工程命令写入 `30-engineering/`，运维和灰度写入 `40-operations/`。
- 未完成实施计划写入 `50-planning/`；一次性实现和排障记录写入 `80-dev/`，完成后归档到 `99-archive/`。
- `decisions/` 保留已接受及已被取代的 ADR。编号创建后不可重排；被取代的 ADR 通过
  `status: superseded` 与 `superseded-by` 保持决策链，当前事实以专题架构和代码为准。
- `docs/70-research/` 只作为供应商原始资料的参考来源，本目录不回写或改造研究资料。
- `docs/99-archive/` 永久只读；补充和修正写入当前事实文档，不回写归档。
- 供应商新增或能力变化时，先更新对应 Provider 四份文档与代码验证。公开素材合同变化时同步更新素材库管理篇的操作矩阵，再更新索引；不创建
  旧文件名兼容别名。

## 编写要求

- 先明确专题边界、权威事实和不承担的职责，再描述组件、数据/控制流和架构不变量；
- 同一事实只由一份专题架构详细解释，其它文档通过链接引用，不复制整套状态机或字段清单；
- 标题必须准确反映覆盖范围，避免使用“数据模型”“总体设计”等超出实际内容的泛化名称；
- “代码已存在”“真实 Provider 已验证”“生产已发布”必须分开表述；
- 不写实施步骤、日期进展、排障流水和待办清单；这些内容分别进入 30、40、50 或 80；
- ADR 只记录长期取舍及其后果，不承载当前实现清单；ADR 编号一经创建永不复用或重排。
- 文档改动完成后运行 `task docs:check`、`task ai:check`；公开 API 文档同时运行
  `cd web && bun run docs:validate`。

## 状态约定

| `status` | 含义 |
| --- | --- |
| `current` | 已由当前代码支撑的架构事实；生产可用性仍可能受配置和外部验收控制 |
| `accepted` | 已接受但尚未完整落地的目标设计 |
| `superseded` | 已被后续决策取代，保留在 ADR 目录并指向取代者 |
| `historical` | 已归档的过程或旧事实，仅放在 `99-archive/` |
