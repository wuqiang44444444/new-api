---
status: current
owner: Dev Team
last-reviewed: 2026-12-08
---

# Seedance 专用渠道与 Link 架构

## 1. 范围与状态

本文是 Seedance、ModelArk V3、代码化上游协议、异步视频任务和无状态素材代理的总体权威架构。
Provider opaque 素材 ID 与视频引用的数据流专题细节由
[Seedance 无状态素材代理架构](Seedance无状态素材代理架构.md)负责。对外能力和操作矩阵由
[Seedance 模型素材库支持矩阵](Seedance模型素材库支持矩阵.md)负责。迁移步骤、实施
清单和评审过程不进入架构正文。

代码采集成功终态中已验证的用量，并按冻结计价方式决定是否参与客户结算。默认素材组的代码、公开元数据
与本地回归已完成，真实 Provider 验收与生产灰度未完成，不得写成生产已发布。具体 Provider 是否可进入生产分组，
仍取决于该线路的真实视频、素材、计费和灰度验收。

NEWAPI 原生 `/v1/videos`、`/v1/video/generations`、Router、DTO、Provider adapter 和计费语义不属于
Seedance Link 合同，继续以上游代码为权威。

## 2. 总体边界

Seedance 使用独立业务渠道：

```text
技术类型：ChannelTypeSeedanceLink
管理名称：Seedance 专用渠道
北向视频合同：ModelArk V3
北向素材合同：/v1/assets + /v1/asset-groups
南向履约：代码注册的 video_upstream_protocol / asset_upstream_protocol
```

所有官方和第三方 Seedance 线路都属于该渠道类型，包括火山、BytePlus、飞彩、FunCloud、TokenSave
及以后经技术人员确认的兼容线路。业务类型不等于南向协议；不同 Provider 可以使用不同协议。

Seedance Link 以统一北向协议为第一优先级。北向协议定义客户请求形状和字段语义，南向代码 adapter
负责把统一请求转换为 Provider 的字段、路径和必填组合；Provider 差异不得反向要求客户改变请求结构。
只有整个业务操作无法履约时才返回不支持。该原则不允许客户透传合同外 Provider 私有参数，也不允许
adapter 静默钳制、降级或改写其它北向字段语义。

```mermaid
flowchart LR
    C["客户 ModelArk V3 请求"] --> A["Token / Group / 计费校验"]
    A --> M["客户模型"]
    M --> CH["唯一 Seedance Channel"]
    CH --> MM["model_mapping"]
    MM --> P["代码化 upstream_protocol"]
    P --> U["官方或第三方 Provider"]
    U --> T["Task / 素材 / 计费事实"]
```

## 3. 身份、配置与职责

### 3.1 四个直接概念

| 概念 | 作用 | 权威 |
| --- | --- | --- |
| 客户模型 | 模型发现、Token 权限、Group、价格、日志和客户请求 | 管理员配置 |
| Channel | 凭据、Base URL、模型清单、协议和 Provider 作用域 | 主数据库 |
| Provider 模型 | 实际发送给上游的模型名 | `model_mapping` |
| 上游协议 | 请求、响应、状态、路径和素材转换 | 代码注册表 |

Link 不在这些概念之间插入 publication、Link SKU、逐模型 capability、`LinkImplementation`、
execution binding、内容 hash、Link Access Plan 或候选等价证明。

### 3.1.1 插件声明与渠道实例值

`seedance-link` API v3 制品统一声明现行视频协议及素材协议的配置，包括 Provider 模型、
公开参数、素材配对、Project/Region、凭据槽位、素材操作/媒体、组策略与管理默认值。账号、连接、
模型映射和素材配置实际值仍在 Channel 及受保护凭据表；声明不成为原生 `meta.models`、候选或 Ability。

渠道表单通过管理接口获取一次声明快照，保存携带非持久化版本号。Channel 写事务与插件激活、
重新启用及自动晋升共同协调版本和已有渠道兼容性。默认值仅用于管理编辑，不在升级或运行时自动
覆盖配置。新视频与远端素材转换消费同一固定编译版本；签名、HTTP、密钥、资金与 Task 属于宿主。
托管素材由声明选择原有宿主能力，资源归属、对象存储与临时 URL 签发继续在宿主履约。

Seedance 内置制品随部署自动晋升：启动同步将缺失制品入库，在既有发布锁和渠道兼容性校验下，
激活比当前 active 更高的内置版本；已入库但尚未激活的新版本同样处理，无需管理员逐次手动切换。
版本按语义版本比较，旧节点不能把共享数据库中的更高版本降回去。同版本重启保留管理员显式停用；
同版本源码不同必须发布新版本，不能覆盖存储源码。校验失败时记录发布错误并停止该节点的新请求准入，
保留数据库原状态及旧任务精确冻结版本，不静默沿用旧协议。首次同步重新读取已提交的 active 行，
确保配置与运行时同时切换。此规则只作用于 Seedance 内置扩展，不改变原生插件的发布和回滚行为。

公开模型参数投影只读取插件声明。历史 v1 制品按原源码执行；仍有精确冻结依赖的旧 Go 轮询/响应
实现只供历史履约。Provider 配置规则（组策略、默认组状态、凭据删除保护）只读固定声明：缺少合法
声明时明确失败关闭，不得回退旧 Go 协议表，也不把 `GroupAdapter` 当成运行时能力判据；旧映射表、
无调用方的旧创建转换与公开凭据 resolver 已删除（迁移与收口过程见
[归档的实施记录](../99-archive/2026/09/2026-09-11-Seedance配置统一实施记录.md)）。

#### 插件版本与执行依赖

新受理在 prepared 前固定插件 key/API version/版本并写入 attempt 恢复模板与 Task；后台状态轮询、用量
补查、删除、内容回源与恢复一律通过冻结版本解析器取得执行对象，不使用当前 active 版本替代。
prepared 引用与版本删除在同一数据库事务中经同一精确版本锁串行化；删除保护覆盖所有版本（含非
active、停用、编译失败），引用数为 Task 引用与 attempt 引用之和，查询失败显形不为零。
`UNKNOWN`、pending/failed/debt/awaiting_usage 持续保护；按现有保守引用规则，**可查询的 SUCCESS 即使
已结算也保留依赖**。飞彩（`SupportsDeleteTerminal=false`，无本地删除标记）含 SUCCESS 历史的插件
版本因此仍受删除保护。
编译失败的 active 制品停止新受理并显形，不静默沿用旧缓存。

#### 用量归一唯一权威

插件只负责解开 Provider 包裹与定位获准字段：通用协议交付 `usage_scan_root`（Provider 用量子树
定位），由宿主 `NormalizeTerminalTokenUsage` 唯一入口分桶、阻断无效字段并形成用量与来源证据，
制品自带的 usage 字段一律剥离；官方协议（火山/BytePlus/CMCC）在原始上游字节上由宿主先行归一，
插件 hook 只校验身份与状态、不转换官方响应形状，插件返回的用量不作为最终权威。`u()` 必须直接
调用精确静态键，别名、动态键在 hold 前拒绝；TokenSave 等南向 `input_mode`/`control_mode` 与宿主
按北向内容得到的计费模式不一致时，在 attempt/hold 与 Provider POST 前拒绝，不进入结算。

### 3.2 人与系统分工

技术人员负责线下判断某个 Provider 模型是否完整兼容现有代码协议。完全兼容时，管理员配置客户
模型、Channel、`model_mapping` 和已有协议即可上线；不兼容时，技术人员先新增代码 adapter。

系统负责统一北向请求结构、权限、计费上界、确定性路由、Task、资金、素材控制面转发、南向协议适配和
敏感信息保护。素材 opaque ID 的所有权与应用内隔离由受信调用方管理。系统不
根据模型名、价格、域名、Key 或 Provider 名称自动认证兼容性，也不让管理员编写 JSON 映射、响应
脚本或状态机。

## 4. 模型与渠道的确定关系

### 4.1 一个客户模型只对应一个已启用渠道

不同 Provider 线路必须使用不同客户模型名：

```text
customer_model
  -> Token / Group / price
  -> 唯一已启用 ChannelTypeSeedanceLink
  -> model_mapping
  -> provider_model
```

模型唯一性在新建启用渠道、保存已启用渠道、修改已启用渠道模型清单和重新启用时校验。停用渠道
可以暂存重名配置，但重新启用前必须解决冲突。系统不增加请求时复检、数据库唯一约束、启动扫描、
自动修复或并发补偿；绕过管理入口直接修改数据库形成的非法状态由管理员和技术人员处理。

### 4.2 不进入原生分发池

Seedance 客户模型不写入 NEWAPI 原生 Ability 或通用渠道分发缓存。模型发现和价格展示使用只读
投影：具有当前公开创建合同的已配置客户模型进入目录，是否可调用由 `available` / `availability` 单独表达；目录还投影
统一 ModelArk V3 北向操作、逐模型创建参数合同和客户安全素材操作矩阵。创建参数以允许字段白名单、
必填性、固定值、默认值、枚举、上下限及逐内容类型数量表达；未登记字段表示本站目录尚未发布该字段。
标准字段的判定依据见第 6 节。该投影不能获得
`/v1/video/generations` 履约资格，也不暴露 Provider 模型、Channel、南向协议或私有路径。

已登记为退役的协议不进入创建目录，保留的 Channel 配置及历史任务事实不受目录读取影响。仍受支持
但停用的渠道继续以 disabled 展示；未知协议或无效参数合同仍显式报错，不静默忽略配置错误。

通用 `GET /v1/models` 和 ModelArk 专用 `GET /api/v3/contents/generations/models` 复用该投影；后者只
筛出 Seedance 条目，不建立第二套模型事实或 Provider capability 注册表。

Priority、Weight、Affinity、随机分发、失败重选、跨渠道重试和 fallback 均不参与 Seedance 路由。
管理端不展示 Seedance 的 Priority/Weight 编辑项，并使用普通人可理解的说明告知管理员：每个模型
固定使用一个渠道，不会自动切换。

### 4.3 渠道凭据

Seedance Channel 只允许一个视频渠道凭据，不使用 Multi-Key 轮换。每次任务创建会冻结实际连接和
受保护凭据事实；后续查询、删除和结算不重新选择当前 Channel 的 Key。

## 5. 代码化南向协议

### 5.1 注册表是唯一事实源

管理员只能选择代码已经注册的协议。当前视频协议为：

```text
modelark_v3_volcengine
modelark_v3_byteplus
modelark_v3_cmcc
tokensave_media_task_v1
moxing_modelark_media_v1
ark_media_v1
nexhina_modelark_v3
feicai_videos_v1
funcloud_modelark_v3
synlink_video_v1
vidu_modelark_v3
```

当前素材协议为：

```text
none
volcengine_assets_action_v2024_01_01
byteplus_assets_action_v2024_01_01
ark_assets_v1
nexhina_ark_assets_v1
tokensave_assets_v1
moxing_volc_assets_v1
funcloud_material
funcloud_material_hosted
cmcc_aicc_assets_v2
```

精确枚举、路径和 transport profile 以 `relaykit/dto/upstream_protocol.go` 为代码权威。内部 transport
profile 只服务 adapter 复用和任务快照，不是第二套管理员配置协议。

`nexhina_modelark_v3` 与 `nexhina_ark_assets_v1` 可在同一 Seedance Channel 配对。视频适配复用
ModelArk V3 传输，路径使用 `/seedance` 前缀。Mini 公开文本和单张参考图，HTTPS 图片地址和普通图片
`asset://` 直接发送给 Nexhina。只有显式素材创建调用才注册素材，成片沿用本站私有 OSS 交付。
Nexhina 视频任务按冻结协议关闭排队取消与终态删除。轮询收到 HTTP 404 或 410 时进入既有对账路径，
保留预扣和可继续轮询的任务；后续可信结果仍由同一任务处理和结算。该规则不影响素材查询的 404 语义。

`vidu_modelark_v3` 使用同一套 V3 路径适配 Vidu Drama 国内与海外站，区域由 Channel 的连接和精确
模型映射表达，不从 URL 或模型名称推断协议。插件声明八个上游模型的时长、分辨率、媒体数量和
已发布字段；运行时在预扣前验证这些限制，补齐 5 秒、720p、adaptive、关闭生成音频的默认值，
并将 4K 转为上游小写值。图片、视频与音频使用既有统一内容结构，素材控制面允许配对 `funcloud_material_hosted` 或 `none`。
国内与海外型号使用同一账号级托管素材库。媒体类型与组合按目标模型视频合同校验。其它 opaque 引用会被拒绝。

Vidu 创建接口返回已核实的 HTTP 401 未授权结构时，网关将创建尝试标记为已拒绝并幂等释放预扣。空体 403、缺少已验证结构的参数错误及带有任务身份的矛盾响应均进入创建结果未知流程。

Vidu 查询由宿主在执行冻结插件前归一化：任务数字字段兼容整数及有界十进制字符串，
`frames_per_second` 映射为北向 `framespersecond`，保留视频与尾帧结果。只有可信且有界的
`usage.completion_tokens` 形成实际计费用量；仅 total、非法数字或冲突用量不会推导为零消费。
用量缺失时沿用 `awaiting_usage`，HTTP 404 等查询错误不直接判定任务失败。既有官方协议继续
使用严格数值语义，历史任务不随新渠道配置改写冻结协议。Vidu 删除语义尚未验收，不发布删除能力；
北向列表继续读取本地 Task。国内 Mini 的直接 URL 与托管素材混合生成，以及三种媒体全托管的有声生成均已
在隔离环境验收。供应商账单与生产灰度仍待验收。

代码协议注册的是“如何履约统一北向合同”，不是另一套客户协议。某个已发布北向字段在具体 Provider
不生效时，adapter 必须按北向合同忽略或转换；不得把 Provider 是否存在同名字段变成客户请求资格。

### 5.2 管理字段

所有线路复用 NEWAPI 普通 Channel 字段：Name、Base URL、Key、Models、Group、`model_mapping`、
`param_override` 和 `header_override`。管理端只根据所选协议显示真正需要的素材 Region、Project、
AK/SK 和 URL TTL 等字段；第三方已经代管这些事实时不重复要求客户或管理员填写。

视频协议与素材协议必须按代码注册关系配对。火山、BytePlus、移动云、第三方素材和无素材库是互斥的
渠道形态；系统不在运行时从一个素材协议切换到另一个。

一个 Seedance Channel 可以配置多个客户模型，客户模型数量没有代码上限。保存时对每个 Channel Model
执行原生 `ResolveModelMapping`（映射链有环即失败；未配置 mapping 时客户模型名本身必须是已登记
Provider 模型），最终 Provider 模型必须属于所选视频协议的登记表，并与所选素材协议兼容。mapping 可以
包含与当前渠道模型无关的管理员条目；只有 Channel Models 的最终解析结果参与协议资格判断。任一模型
不满足时整个保存失败，系统不自动拆 Channel、删除模型或切换素材协议，也不生成、改写客户别名。

### 5.3 凭据轮换与 Provider 可见性

一个启用素材协议的 Seedance Channel 是一个管理员声明、后端冻结的素材租户边界。首次启用素材协议时
创建随机唯一 identity；同一 Channel 的所有客户模型由
`SHA-256("seedance_channel_asset_scope:v1" + "\n" + identity)` 发布相同匿名 `reuse_scope`。不同
Channel 即使 Base URL、协议和 Project 完全相同也使用不同 identity，平台不声明跨 Channel 复用。

identity 建立后，Channel Type 不可修改。Base URL、视频协议、素材协议、Region 或 Project 不能由普通
保存静默改写；管理员在当前渠道编辑界面修改任一字段时，前端列出精确的新旧值并要求确认“替换素材
租户”。确认后的同一事务更新 Channel/凭据并生成新的 identity；改为 `none` 时删除 identity。Channel ID、
客户模型和既有 Task 不变，既有 Task 继续使用创建时快照。新请求发布新的匿名 `reuse_scope`，旧 opaque ID
和引用可能不可用，平台不迁移、探测或删除旧租户素材。未确认请求返回冲突且不产生任何配置或 identity
变化。仅轮换 Key/AK/SK 时仍须显式确认“素材租户未变化”；后端记录两类确认及具体边界字段，但不记录
凭据内容，也不声称能独立证明 Provider 租户归属。

### 5.4 Synlink 视频协议

`synlink_video_v1` 复用 Seedance 专用渠道，南向创建为 `/v1/video/generate`，查询为
`/v1/video/tasks/{task_id}`。该协议由 Synlink 实测响应定义，保持专属解析，不因为字段相似而套用
OpenAI `/v1/videos` 的返回合同；不自动尝试 `root/task/data` 多种包裹、不探测其它接口，
也不接收未经 Synlink 取证的 OpenAI 状态别名。响应严格读取 `task` 包裹、`id` 与 `outputs`；查询状态合同已按上游
实际响应取证与本地回归验证状态映射：`pending → queued`、`processing → running`、
`completed` 且结果可信 `→ succeeded`、可信 `failed → failed`。状态唯一读取 `task.status`，不读取 `metadata.status`
作为备用状态或完成信号；`processing` 不要求 metadata 存在，即使载荷携带内部成功状态、URL
或 usage 也不提前交付或结算。
失败响应须具有匹配的 `task.id`，且根级接口错误不存在或为 null。`task.error` 支持字符串或非数组错误对象
`{code,message}`；对象字段可缺失或为 null，存在且非 null 的字段必须为字符串。错误说明缺失或空白使用通用
失败说明，错误码缺失或空白使用 `upstream_task_failed`；错误对象的其它字段不传播。数字、布尔、
数组或字段类型错误保持不可采信，不从根级 `error` 或 `task.metadata.error` 回退提取失败原因。
`outputs` 缺失、null 或空数组表示没有失败结果；
非空或错误类型与失败相冲突，保持不可采信。失败只归一业务状态和错误说明，由宿主脱敏后进入
已有失败退款流程；错误按冻结模型身份脱敏并保留客户模型别名，不暴露 Synlink 名称或凭据。
不保存内部 metadata，不交付失败输出，不把失败中的 usage 用作成功计费证据。
身份不匹配、根级查询错误、非失败状态携带错误及畸形失败分别提供脱敏诊断，不混称身份错误。
查询非 2xx、未知状态及身份／结果合同违例先由该 adapter 标记为
不可采信观察，不落入通用 404/410 立即退款分支：活动任务进入 `RECONCILIATION_REQUIRED`，
已成功任务保留已接受事实，后续可信观察继续恢复或补齐用量；单次观察不制造失败或退款。
查询 HTTP 404 的诊断明确为“上游任务查询返回 404，结果仍未确认”，不依据错误页、响应重复次数或
`task_not_found` 字样推导生成失败；其它非 2xx 继续保留 HTTP 状态诊断。
既有明确本地超时与人工核查规则不变。创建只有
可信 `task.id + pending` 才建立 Task，其它不明确结果进入现有 unknown 流程。
`processing` 映射由插件 `1.3.3` 引入，字符串失败由 `1.3.4` 承载，对象型失败由 `1.3.5` 补齐；新版发布、制品激活与多节点加载核对，
以及真实 Provider 完整成功／失败生命周期验收未完成，由[路线图](../50-planning/路线图.md)跟踪。
存量 Task 保留精确冻结版本，不自动迁移或回退 active；人工核实处置见
[Synlink 失败任务处置手册](../40-operations/Synlink失败任务处置手册.md)。

视频结果默认采用本站私有 OSS 托管与固定 24 小时预签名下载（含 Synlink、FunCloud、墨行、Vidu、
官方及其他已登记线路，以及 MiniMax 标准视频扩展）。新 Seedance 任务命中已核验的方舟或 BytePlus 官方成片主机时按部件直传原地址。完整数据流、对象登记事实与公共交付合同见
[Link 视频结果 OSS 托管交付架构](Link视频结果OSS托管交付架构.md)。托管范围内的内容入口在授权后
重定向本站预签名地址，不再向上游回源传输字节；范围外原生线路（Gemini、Vertex、OpenAI/Sora 等）
继续沿用冻结连接回源，`expires_at` 到期检查与 `410 video_content_expired` 仅适用于范围外线路。
交付过程不改变成功 Task、计费或冻结连接事实，不重新生成、不换渠道、不自动退款。

Provider 四模型由 `relaykit/dto/synlink_video.go` 登记，保存／启用时校验最终映射；不根据模型名
推断协议。允许配对 `funcloud_material_hosted` 或 `none`，共享图片合同见素材架构第 7 节。
保留配置标识、既有素材表及对象 ID；管理员可另建同类型 Channel，不更改已有 FunCloud Channel。

本地请求校验沿用统一北向正时长安全上限和媒体结构；模型专属时长、分辨率及内容数量上限
尚未取得完整供应商证据，不借用其它供应商限制。目录中的通用参数形状不构成所有模型规格均已验收。
自动时长 `-1` 因缺少可冻结上限暂未发布；callback、seed、camera_fixed、output_format 等
未确认的交付／南向字段也未发布，显式请求明确拒绝，不静默删除。默认发送 5 秒、720p、
`generate_audio=false`，与冻结计费探针一致；显式布尔值保持原值。

`return_last_frame` 按请求事实冻结；上游响应实际携带 `content.last_frame_url` 时登记独立尾帧对象，
转存后成功查询在 `content.last_frame_url` 返回本站尾帧预签名地址。尾帧读取由转存 worker 按冻结连接
与 task ID 构造 `/v1/video/files/{task_id}/last-frame` 并附加冻结凭据，保留 SSRF 检查并禁止重定向；
供应商地址和凭据不进入客户响应。南向尾帧真实交付仍待验证。
列表继续查询本站 Task；未登记取消与终态删除能力，沿用既有 HTTP 409 状态语义。

终态 `task.usage` 进入通用可信用量归一。客户必须配置冻结的表达式计费；纯参数表达式
不要求 Token 预扣上限，依赖用量的表达式必须配置上限，成功缺用量沿用 awaiting_usage。
供应商价格与账单未验证，不自动复制 FunCloud 价格。代码接入不代表生产发布；
Mini 四图 URL 与纯托管引用已实测通过，其余模型、状态/尾帧/账单等剩余验收由
[路线图](../50-planning/路线图.md)跟踪（原始分阶段计划见
[归档文档](../99-archive/2026/09/2026-09-08-Synlink海外火山中转分阶段实施计划.md)）。

## 6. ModelArk V3 北向合同

Seedance Link、MiniMax Link 及后续接入此北向合同的视频渠道共用四组客户行为：

| 行为 | 接口 | 权威来源 |
| --- | --- | --- |
| 创建 | `POST /api/v3/contents/generations/tasks` | 客户模型对应的唯一 Link 视频 Channel |
| 查询单项 | `GET /api/v3/contents/generations/tasks/{task_id}` | 当前 `user_id + app_id` 的本地 Task 和交付记录 |
| 查询列表 | `GET /api/v3/contents/generations/tasks` | 主数据库内的 `user_id + app_id` Task |
| 删除 | `DELETE /api/v3/contents/generations/tasks/{task_id}` | Task 冻结 adapter；不支持时明确返回 |

未完成任务统一由现有 `async_task_poll` 后台调度查询状态，调度间隔为 15 秒，单任务的实际查询时间受
批次耗时和上游退避影响。后台按本地 Task ID 区分任务，满批次按 ID 有界轮转，跳过仍在等待
`Retry-After` 的任务。客户单项 GET 和列表只读本地已持久化状态及交付事实，不触发 Provider 查询，
也不改变后台节奏。列表纳入当前秒内已持久化的任务。有效令牌余额用尽后仍可查询自身任务和下载已完成的
ModelArk 视频，过期、停用、IP 限制和用户及应用归属继续校验。共享内容入口的原生视频分支仍执行额度校验。
正常查询使用共享周期；MiniMax JD 收到带有效 `Retry-After` 的 429 时延后该任务的
后台状态查询，临时查询故障保留最后可信状态和预扣。后台用量补查和 OSS 转存仍按各自的既有流程执行。

视频创建的北向参数以火山方舟、BytePlus ModelArk 的官方创建接口为标准，按官方注明的模型系列与场景解释。
本站目录描述已接入能力；官方新增参数应同步到入口解析、适配器与公开元数据。第三方渠道单独列出的字段不能据此成为公共参数。
[火山方舟创建视频生成任务](https://console.volcengine.com/ark/region%3Acn-beijing/docs/create-video-generation-task-api) · [BytePlus ModelArk 创建视频生成任务](https://console.byteplus.com/ark/region%3Aap-southeast-1/docs/create-video-generation-task-api)

北向入口负责 JSON 结构、必填字段、媒体节点、鉴权、资源访问与时长、分辨率、数量等计费安全边界。
对于协议兼容上游，适配器保留标准字段的显式取值和缺省语义，由上游判断模型对本次合法请求的支持情况。
上游明确拒绝创建、已受理任务随后失败，分别沿用既有创建错误和任务终态处理。异构协议由适配器完成等义转换，
条件字段仅在北向合同定义为不生效时可忽略。合同外 Provider 私有字段在入口明确拒绝。

`omni_reference_task_type` 表达客户选择的任务。Vidu 国内和海外保留显式值，省略时由上游判断；目录按已确认型号公布取值。
墨行 0818 把 `edit/extend` 转为 `editing/extension`。缺少等义操作的异构线路在预扣前拒绝显式操作。
允许管理员自定义上游模型 ID 的协议，仅根据插件中已确认的上游模型条目公布任务类型取值。
协议默认元数据不承诺各模型均支持这些操作。
`bitrate_mode` 为已发布的条件扩展，仅 `jdcloud_modelark_v3` 在客户传入时转发原 JSON 值，包括显式 `null`。
其它视频协议忽略该扩展。生成请求可同时提供两个字段。样片转成片的字段范围见第 6.2 节。

京东云视频创建与客户 DELETE 转发当次 `Trace-Id`。查询按网关任务号授权，`ark_task_id` 来自已核实的创建线路，`upstream_task_id` 来自查询观察。删除前以冻结连接刷新活动任务；上游操作回执与任务终态分别落库。回查缺失和超时不能凭空产生退款，可信终态沿用原资金事务。

模型目录的 `api.video.creation.parameters` 与 `content_types` 描述已确认的客户模型参数和媒体约束。
调用方可据此生成表单或请求，字段范围、生效条件和组合以统一北向合同为准。通用模型列表、单模型详情、ModelArk 专用模型列表和
价格目录复用同一投影；任何入口都不得返回南向协议、Provider 模型或渠道身份。

分辨率的 `enum` 是精确范围，`suggested_values` 只是推荐，不用于拒绝其它值。墨行 0818 与 2.5
分别发布四档与两档枚举，Fast/Mini 只发布两档推荐；完整模型差异和证据见
[墨行模型与素材能力元数据](Seedance模型接入设计/墨行/墨行模型与素材能力元数据.md)。
平面参数枚举不能完整表示素材组合与任务场景限制，调用方还需遵守公开 API 的场景说明。

客户端只看到平台 Task ID、客户模型和 ModelArk V3 投影；Provider task ID、Provider 模型、渠道
凭据、连接快照和原始 Provider 响应不得进入普通响应。
ModelArk V3 的消费和退款日志将南向模型放在管理员可见字段。客户用量日志及账单明细按历史记录中的
北向入口或冻结插件标识隐藏南向模型映射。

`/v1/video/generations` 始终属于 NEWAPI 原生 `DoubaoVideo` 等渠道。Seedance adapter 对缺少 ModelArk
V3 合同的调用 fail closed，不能把类型 61 当成原生 Doubao 渠道使用。

### 6.1 统一任务用量投影

单查和列表共用一个 ModelArk V3 任务投影，公开字段及单位以[视频任务用量设计](../10-product/ModelArk视频任务用量设计.md)
为准。适配器根据任务冻结的南向协议和回包事实确认字段含义。上游模型名称、客户模型别名和当前渠道配置
不参与用量解释。

| 层 | 职责与事实来源 |
| --- | --- |
| 南向适配 | 在可信的任务观察中提取已明确语义的字段。验证数值类型、范围和单位，只把统一字段所需的数据交给宿主。 |
| Task 持久化 | 复用已有可信媒体与 Token 事实。新增展示专用计量随现有观察原子持久化，保持字段存在性。后续观察可补齐空缺，缺失或冲突不能覆盖先前接受的有效值。 |
| 北向查询 | 单查、列表共用 Task 投影。序列化时将未知项写成 `0`；京东云 Seedance 未取得搜索用量时省略 `tool_usage`。查询读取本地已保存的任务，沿用用户与应用隔离。 |
| 资金结算 | 依据冻结价格表达式和已接受的协议计量进行预扣、结算和退款。展示计量和公开默认值不进入计费输入。 |

| 协议 | 媒体字段 | Token 与工具字段 |
| --- | --- | --- |
| MiniMax 官方 V2、Nexhina V2 | 输出秒、输入视频秒与图片数来自 Task 已接受的 `OfficialUsage`。音频秒和候选上游总秒由南向成功观察提取。 | 完成与总 Token 沿用现有归一结果。明确的输入 Token 从成功观察提取。 |
| Seedance | 按已登记协议使用可确认的媒体计量，缺项在北向补零。 | 完成与总 Token 沿用现有归一结果。输入 Token 和搜索次数使用对应协议的明确字段。 |
| MiniMax JD | 请求时长用于原有结算。实测时长缺项在北向补零。 | JD credit 留在供应商凭证中。Token 或工具用量缺项在北向补零。 |

展示专用观测通过 `TaskInfo` 进入现有行锁事务，逐项合并到可选的 `Task.private_data.modelark_usage`。
显式零参与合并，缺项保留为未报告。单查与列表只读授权范围内的已保存 Task，历史任务也沿这条路径投影。
终态观察的补齐复用后台轮询和用量恢复。OSS 转存只负责交付。结算读取冻结表达式和原有计费事实。

视频总秒的权威顺序是已确认分项之和、符合协议口径且与已确认分项一致的上游总秒、公开零值。
冻结请求能证明没有输入视频时，输入秒数可确认为零。部分分项已知时，候选总秒至少要覆盖已确认分项，
并落在冻结请求允许的范围内。音频单列，报价预算、请求时长和 JD credit 各保留原有用途。
行锁内以最新接受的分项校验候选，查询也校验历史候选。Seedance 展示计数读取冻结协议定义的原始回包结构。
中转协议可在顶层或 `data` 内报告 `usage`，同一字段同时报告且数值冲突时保留为未知。内部展示载体由宿主生成，
上游同名键及其大小写变体会在生成前清理。
各协议的展示字段映射见上表；生产灰度与剩余协议证据门槛见[路线图](../50-planning/路线图.md)第 39 项。

### 6.2 样片模式

共用 ModelArk V3 创建入口。省略 `draft` 或传 `false` 沿用普通生成。`draft: true` 未指定分辨率时，
宿主在计价和发送前统一取 `480p`。显式空分辨率在占款前拒绝。同形协议按原语义发送。当前同形适配包括 Vidu、FunCloud、墨行、
Volcengine、BytePlus、Nexhina 和 ArkMedia。协议无法表达请求或当前固定制品缺少样片合同声明时，
在占款前拒绝。回退只影响新建，已经冻结制品的任务继续使用原版本查询和结算。

成片只接受同一客户模型、单项 `draft_task`、显式分辨率及可选的 `draft: false`。显式提供 `omni_reference_task_type`
或 `bitrate_mode`（含 `null`）时，入口在预扣前返回 `400 invalid_request`。`draft_task.id` 必须是同一 `user_id + app_id` 内
未删除、已可信成功且确认是样片的本站 Task。宿主复用 `OriginTaskRef` 固定源渠道，逐项核对当前模型映射、
协议、根地址、创建与查询路径、代理和受保护凭据。无权限、源任务不存在或连接失配使用统一引用错误。
可信的国内 Vidu 样片创建时间按协议检查期限。Task 与创建恢复快照冻结本站关联，单查和列表从该关联投影。

两步独立创建 attempt、占款和结算。首发要求冻结输入条件选择的费率与实测 Token 相乘。客户价格按各自的可信
Token 计算。样片的任务身份、终态、结果地址及 `draft: true` 来自同一条类型化观测。补查用量时保留已接受的结果、
样片标记和可信创建时间。成功的样片请求明确返回普通视频，或成片请求明确返回
样片时，本站按 `PROVIDER_CONTRACT_FAILURE` 处理并退还该次费用，供应商成本单独记录。缺少确认或查询失败
沿用轮询额度与对账，耗尽轮询额度只进入对账，整体超时仍未确认时按未知结果处理。

样片与成片的交付、计费和发布验收见[视频与素材渠道运维手册](../40-operations/02-视频与素材渠道运维手册.md#样片模式验收)。

## 7. 视频创建与耐久执行

### 7.1 创建主链

```mermaid
sequenceDiagram
    participant C as 客户端
    participant R as ModelArk V3 Router
    participant S as Seedance Channel
    participant A as TaskCreateAttempt
    participant P as Provider Adapter
    participant T as Task

    C->>R: 标准请求 + customer_model
    R->>R: 结构、权限、计费上界校验
    R->>S: 定位唯一 Channel
    S->>A: 冻结执行事实并持有资金
    A->>P: 唯一一次 Provider POST
    P-->>A: task ID / 明确拒绝 / unknown
    A->>T: 有可信 task ID 时原子创建
    T-->>C: 平台 Task 投影
```

发送 Provider 请求字节前必须建立 durable `TaskCreateAttempt`。资金 hold、必要额度 reservation 与
`sending` 在同一事务提交；未取得可信 Provider task ID 时不得创建伪 Task。取得可信 ID 后，Task
创建、hold 转移和 attempt 完成原子提交。

### 7.2 只发送一次

每个 Seedance 创建意图只允许一次 Provider POST。系统禁止网络错误重发、换渠道重建、官方与第三方
互切，以及把结果不明当成明确失败。ModelArk V3 不增加平台自定义 `Idempotency-Key` 或
`ClientToken`；两个 POST 是两个独立创建意图。

### 7.3 `unknown`

请求已经发送但无法确认 Provider 是否创建任务时，attempt 进入 `unknown`：

- 保留资金 hold、冻结执行事实和 Provider 暴露记录；
- 不自动重发或换渠道；视频钱包创建 hold 按 ADR-0021 冻结 24 小时资金保障期限，到期自动退款；
- Provider 明确未创建时走拒绝释放；管理员政策退款只改变客户资金，不伪造 Provider 拒绝；
- 未到资金期限且没有退款指令时，取得可信 task ID 后可以按冻结事实恢复并创建 Task；已退款不得重开收费。

单次轮询返回无效 JSON、未知状态、ID 不匹配或缺失结果，只能证明本次观测不可采信，不能直接把
业务任务判为失败或退款。

## 8. Task 冻结与后续操作

Task 和 create attempt 保存已经发生的事实，包括：

- 客户模型、Token、app 和北向合同；
- Channel、Provider 模型、上游协议和 adapter 版本；
- Base URL、查询路径、代理和受保护凭据；
- 请求中的 opaque 素材引用（不附加平台所有权或 Provider 作用域结论）；
- 预扣、价格、计费表达式和结算上下文。

DELETE、内容回源、后台轮询和结算均使用冻结事实，客户 GET 读取本地 Task 投影。当前 Channel 停用、模型映射变化、凭据轮换、
协议升级或管理员改价不能重新路由或重新解释历史任务。Provider 不支持删除时返回诚实的不支持
错误，不伪造取消或删除成功。

### 8.1 控制台视频制品

Seedance 成功 Task 中已保存的视频结果可投影为 `video` 制品；制品列表由专用 ChannelType 与持久
结果事实确定，不依赖执行快照中的插件标记或 JavaScript 插件制品钩子。未成功、已删除、结果缺失或
仅保存了指回本站内容入口的占位地址时，不虚构制品。

控制台与通用任务制品接口只发布本站内容地址，复用既有按任务和制品绑定的签名访问能力。普通 API
Key 读取仍按 `user_id + app_id` 隔离；控制台会话和签名访问保持各自既有授权边界。托管范围内的内容
交付在授权后按部件登记重定向本站 OSS 预签名地址或核验过的官方直链（与 ModelArk 视频入口共用交付规则），
网关不逐次回源传输字节，也不读取当前渠道重新选择来源；`video` 的签名不授权其它内容分部。

该接线在共享 `controller/task.go` 中仅保留 Seedance 授权、列表与内容分派的窄调用；实现与回归测试
位于独立 Seedance 文件；内容授权与分派由 `controller/video_proxy_link.go` 负责，托管交付由
`controller/video_result_delivery.go` 履约，范围外线路保留原回源代理。未来同步上游时
只需保留这些制品入口接线，不修改原生适配器或插件合同。

MiniMax 标准视频沿相同的通用制品入口使用独立类型化接线。以 `ChannelTypeMiniMaxLink`（69）的成功 Task、未删除状态和
已冻结的真实 Provider task ID 投影一个 `video` 制品。京东云和官方 V2 临时视频地址不持久化，因此列表不以
`ResultURL` 的本站占位地址作为媒体来源，也不因缺少持久 CDN 地址而返回空制品。列表不访问 Provider；
结果转存 worker 使用冻结的 MiniMax adapter 解析临时地址并安全回源，托管就绪后内容请求授权并
302 重定向本站 OSS 预签名地址；客户端内容请求不再直接向上游回源。
转存所需连接或精确插件版本不可用时按交付合同处理，不查询当前渠道补齐、不切换适配器。
用户及应用隔离、签名制品范围和禁止媒体凭据泄露边界保持一致；HEAD 使用独立 HEAD 签名，
Range 与媒体下载由对象存储履约；上游文件不可用不重写成功状态或资金。
MiniMax 的授权、投影和内容分派位于 `controller/task_minimax_artifacts.go`，共享入口仅保留窄调用，
不改变 Seedance 的结果事实判定或 NEWAPI 原生插件制品接口。

MiniMax 官方 V2 由 `minimax-link` 自 1.3.0 登记，当前声明基础 H3。发送固定
`POST /v2/video_generation`，后台用冻结协议和凭据查询 `GET /v2/query/video_generation/{task_id}`。
转存 worker 使用同一冻结 adapter 从 `task.content.url` 读取结果，CDN 回源不带 Provider 凭据。
取消和删除能力关闭。制品部署入库和渠道启用各自由管理流程控制，真实 Provider、账单与灰度验收
是独立发布门槛。

Nexhina Hailuo V2 由 `minimax-link` 自 1.4.0 登记。协议支持 16:9 文生视频和最多一张参考图，固定使用
`/hailuo/v2/video_generation` 及 `/hailuo/v2/query/video_generation/{task_id}`，并将文档中的
`processing` 归一为运行中。选择来自已保存渠道协议。自 `minimax-link` 1.6.1 起，Nexhina 查询的
`task.model` 是上游展示字段，不用于匹配提交时的路由模型 ID，也不覆盖冻结的模型或计费事实。任务 ID 必须
与冻结的上游 ID 一致；上游返回任务类型、模态时，仍须分别为视频生成和视频。该线路沿用 MiniMax V2
冻结媒体计量和 OSS 交付。供应商对账读取 Nexhina 本身的结算记录。创建回包按冻结协议分类：已验证的
Nexhina 401 鉴权拒绝信封按明确拒绝释放占款，不落 `unknown`；含任务 ID、矛盾回包或超出读取上限的
响应仍按 `unknown` 保留占款，保持只发送一次。

`minimax-link` 自 1.6.0 起，三条协议均使用 `modelPolicy: configured`。渠道模型及其映射由管理员
分别配置。保存、公开目录和提交按客户模型名查一次映射，有对应值则原样发送该 ID，否则使用客户模型名。
新增与已有协议兼容的上游 ID 可通过渠道配置，新增客户模型名还须在发起请求前配置独立的 `tiered_expr` 价格。
保存继续校验协议、映射和模型唯一性，执行与公开目录共用协议默认能力声明，任务使用冻结的客户价格表达式。
管理员可在已保存的 MiniMax Link 渠道内切换已声明的标准视频协议。保持启用的切换和从停用状态启用时，
按目标协议校验各客户模型的 `tiered_expr`。管理员也可在一次渠道更新中选择切换协议并停用。
已创建任务继续使用冻结的协议、连接、上游模型和计费事实。
插件停用时可查看声明、保存停用渠道。启用渠道、模型可用性和新任务受理均要求启用的活动版本。运行节点
在其已编译版本与数据库准入版本一致时受理新请求。所有节点升级后由管理员显式激活相应版本，
已有任务继续解析其冻结插件版本。

## 9. 无状态素材代理与 Channel 默认素材组

素材控制面只代理带客户 `model` 的单资源操作，不提供列表，也不建立客户 Asset/AssetGroup、所有权、
状态、Channel 或 Provider 作用域映射。Provider 返回的 opaque ID 直接交给调用方保存；真人认证属于
素材组的上游流程，不形成平台独立授权域。

已接受的目标合同允许每个支持普通 AIGC 素材组的 Channel 保存一个内部默认 Provider group ID，固定
Provider 组名为 `aigctokenaigeneral`。该记录是 Channel 基础设施配置，不是客户 AssetGroup 资源；不
提供客户列表、所有权、状态、迁移或本地素材映射。默认组只由管理员在已保存 Channel 的管理页面手工
创建或按完全同名查询复用，业务素材请求不得自动创建。

普通 AIGC 素材创建遵守统一北向行为：调用方提供裁剪后非空的 `asset_group_id` 时保持原值并优先使用；
仅未传、空或空白时使用 Channel 默认组；北向结构错误返回 `invalid_request`，不得改用默认组；默认组未
配置时返回 `default_asset_group_not_configured`。Provider 拒绝显式 ID 后不得回退默认组。策略为 `none`
时北向字段仍然合法，adapter 不发送组字段并继续履约；直接创建素材组操作无法履约时继续返回既有
`unsupported_asset_operation`。

普通素材组行为只能由代码注册的 `GeneralAssetGroupPolicy`（`none` / `default_fallback`）决定，并同时
驱动运行时与公开元数据。`GroupAdapter` 只作为管理端创建能力门槛，不能用于运行时判断。

`aigctokenaigeneral` 是系统保留名称，普通北向素材组创建不得占用。Channel 停用保留默认组 ID，复制
Channel 不复制，删除 Channel 只删除本地配置而不删除 Provider 组。真人素材继续使用 Provider 认证流程
产生的专用组，不落入普通 AIGC 默认组。

平台不保存 source URL 或媒体二进制，不浏览 Provider 账号资源，不建立云导入、容量分配、自动物化、
跨线路迁移、source fallback、跨 Provider 探测或素材 unknown 状态机。完整定义见
[Seedance 无状态素材代理架构](Seedance无状态素材代理架构.md)。

## 10. 素材参与视频创建

ModelArk V3 可以同时携带 HTTP/HTTPS URL、Data URL 和 `asset://<opaque-id>`。平台只验证引用非空，
不查询素材或复检所有权、应用、状态、模型、Channel、账号或 Region/Project；引用直接进入当前模型
adapter，存在性、权限、审核与兼容性由 Provider 判定。详细合同见
[Seedance 模型素材库支持矩阵](Seedance模型素材库支持矩阵.md)和[Seedance 无状态素材代理架构](Seedance无状态素材代理架构.md)。

## 11. 计费与风险

客户价格、Token 权限、Group、日志和响应使用客户模型名；Provider 模型只用于上游调用。所有影响
计费的数量和时长先校验上界，quota 转换使用统一 checked 饱和函数，饱和事件进入管理员审计。

预扣、结算、差额、退款和补偿必须幂等。客户退款与 Provider 潜在成本分账；Provider 金额未知时
保持未知，不得使用客户 quota 冒充 Provider 货币成本。共享资金状态和补偿规则由
[异步任务与计费事实架构](账单计费-异步任务与计费事实架构.md)负责。

### 11.0 新受理计费接线与历史边界

Seedance 新受理统一使用原生 u() 美元表达式与唯一字段合同（权威来源 `pkg/seedancebilling`，字段、
单位与保存校验见[计费表达式与协议探针架构](账单计费-计费表达式与协议探针架构.md)）。金额单位由
快照冻结标记表达；资金生命周期仍只经既有 attempt/Task 原子资金目标入口，归属由冻结的
`VideoUpstreamProtocol` 类型化身份推导，不由金额标记、当前 Channel 配置或表达式语法推断。
`u("tokens")` 是唯一实测计量：提交时承载管理员预算，完成时只能被可信实测替换；纯冻结条件表达式
按冻结事实结算。任何当前 Seedance 价格保存（包括不改表达式、仅修改预算）都必须满足新 u() 合同；
旧 `c/_task` 当前价格须迁移后才能保存和用于新受理。历史 Task 仍按创建时冻结快照履约，
存量清空前不得删除旧快照的只读履约与展示能力。管理端与公开端按同一类型化归属报告跨类型同名
价格合同冲突并阻止编辑保存。

### 11.1 终态实际用量与计价单位分离

Provider 响应归一负责“如实取得实际用量”，冻结计费上下文负责“决定用什么单位结算”，两者不能由
同一个布尔开关绑定。成功终态原始响应中只要出现任何明确的 `usage` 或 Token 相关用量字段，并通过
数值类型、非负值、上界和溢出校验，就必须形成平台实际用量事实；不得再增加配置、逐模型白名单、
人工验收状态或 Provider 开关来决定是否采集，也不得从进度、金额或时长猜测 Token。

旧的共享用量开关曾把“是否采集”与“是否参与结算”混在一起；它不属于 Provider 合同，当前代码已删除，
没有替换成 Provider 配置或模型白名单。adapter 直接采集成功终态中的明确 usage/Token 数值，运行时按创建时冻结的计价方式
处理：

| 冻结计价方式 | 成功终态返回实际 Token usage | 客户结算 |
| --- | --- | --- |
| 按 Token | 有任一合法字段 | 按协议优先级归一为实际 Token，幂等重算预扣差额 |
| 按 Token | 没有合法字段 | 保留预扣估算，不凭空构造实际用量 |
| 按秒或按次 | 有合法 Token 字段 | 保存为 Provider 用量证据，但仍按冻结秒数或次数结算 |

同一响应的多个 Token 字段不得相加。优先使用最具体的输出/completion 字段；缺失时由 total 与 prompt
推导，最后才使用单独的 total。所有原始字段和来源进入私有、耐久计费证据，
完整 Provider 响应、私有 Task ID 和媒体 URL 不进入客户响应或通用日志。首次成功写入并结算的终态
用量不可被后续轮询覆盖；重复查询只做幂等确认，差异进入 Provider 合同异常审计。

## 12. 权威事实

| 事实 | 权威来源 | 变化影响 |
| --- | --- | --- |
| 新请求可用性 | Token、Group、Channel 状态与模型清单 | 只影响新请求 |
| 客户模型到渠道 | 已启用 Seedance Channel 模型清单 | 保存/启用时校验唯一 |
| Provider 模型 | `model_mapping` | 创建时冻结 |
| 南向协议 | 代码注册表 + Channel 协议选择 | 创建时冻结 |
| 视频创建与资金 | `TaskCreateAttempt` / `Task` | 后续按冻结事实执行 |
| 素材 opaque ID 与复用域 | 调用方保存 `model + id + reference`；主库保存 Channel 随机 identity，公开元数据只给匿名 `reuse_scope` | 同 Channel 模型共享 scope、不同 Channel 隔离；平台不建立客户 Asset/AssetGroup 事实，存在性与兼容性由 Provider 裁决 |
| Channel 默认素材组 | 主库中每个 Channel 最多一个内部 Provider group ID；名称由代码固定为 `aigctokenaigeneral` | 只作为普通 AIGC 素材创建的默认南向参数；不是客户资源，业务请求不自动创建 |
| 历史费用 | 冻结计费上下文与结算日志 | 不按当前价格回算 |

主数据库是 Channel、Task、资金、素材和审计的持久化事实源。Redis、进程缓存、模型发现投影和前端
状态都必须可重建。

## 13. 明确删除或不建立的复杂度

以下机制不属于当前架构，也不得以兼容名义恢复：

1. publication、Link SKU、逐模型 capability、implementation 和 execution binding；
2. Link Access Plan、改绑审计、内容 hash 和候选交集；
3. 根据模型、Channel、价格、域名或 Key 自动认证 Link 身份；
4. 一个 Seedance 客户模型对应多个渠道；
5. Priority/Weight/Affinity、失败重选、跨渠道重试或 fallback；
6. 管理员编写协议 JSON、字段映射或状态脚本；
7. 请求时重复唯一性检查、启动扫描、自动修复和低频并发补丁；
8. 通用 0..N AssetBinding、跨账号/区域迁移和 source fallback；
9. 平台人脸认证、法律授权、独立撤回域和 Provider 数据删除承诺；
10. 素材幂等、unknown 对账、孤儿扫描和管理员核查工作流。

## 14. 架构不变量

1. NEWAPI 原生合同不由 Link 识别、包装、收紧或降级。
2. 所有 Seedance 线路使用 `ChannelTypeSeedanceLink`，南向差异由代码协议表达。
3. 一个已启用客户模型只对应一个 Seedance Channel。
4. Seedance 不进入原生分发池，不使用 Priority/Weight/重试/切换。
5. 每个视频创建只发送一次 Provider POST；创建占款满 24 小时客户资金保障期限后
   自动释放（ADR-0021），不自动重发或换渠道。
6. Task 按创建时冻结的 Channel、协议、连接、素材和计费事实执行。
7. 素材 API 不提供列表或本地资源身份；opaque ID 由调用方保存，视频调用不做本地素材可用性校验。
8. 真人认证直接使用 Provider 页面，平台不保存生物识别材料。
9. 合同外字段和无法履约的操作明确失败，不静默兼容或伪造成功；统一北向条件字段由 adapter 履约。
10. 主数据库持有耐久事实，缓存和投影不能成为唯一权威。
11. Provider 实际用量的采集与客户计价单位分离；成功终态中的任何明确 usage/Token 数值均为合法
    用量，不得被配置、白名单或共享布尔开关静默丢弃。
12. 一个启用素材协议的 Channel 当前只拥有一个随机 identity；同 Channel 模型 scope 相同，不同 Channel
    scope 不同。Channel Type 不可修改；其它边界字段替换必须显式确认并原子重建 identity，凭据轮换必须
    显式确认租户未变化。
13. 统一北向协议优先于南向字段差异；adapter 负责转换和条件忽略，客户不按 Provider 改变请求结构。
14. 每个支持普通 AIGC 素材组的 Channel 最多保存一个当前默认组 ID；只由管理员创建或复用，业务请求
    不自动创建，删除 Channel 不删除 Provider 组。

## 15. 变更性质：Link 新增与 NEWAPI 原生边界

| 变更面 | 性质 | 说明 |
| --- | --- | --- |
| ModelArk V3 Router、Seedance ChannelType、视频/素材协议注册 | Link 专属新增 | 独立于 NEWAPI 原生视频入口，不修改原生模型识别或拒绝逻辑 |
| TaskCreateAttempt、Seedance Task 快照和 Provider usage 归一 | 共享异步底座的本地扩展 | 复用耐久 Task/计费事实；只在显式接入的 Link 任务启用 |
| `/v1/assets` 单资源代理与 `asset://<opaque-id>` | Link 专属合同优化 | 不建立客户 Asset/AssetGroup、resolver、列表或所有权事实；Channel 默认组只是一对一基础设施配置 |
| 原生鉴权、计费和日志底座 | NEWAPI 原生能力复用 + 必要窄接线 | 仅传递合同/任务事实或调用共享服务；原生入口保持原语义 |

未来接取上游时，新增类型、协议、校验和测试应优先放在 `relay/channel/task/seedance/`、协议注册表或
新文件中；只有无法通过独立接线完成时才修改 NEWAPI 原生热路径，并记录最小接线点。

## 16. 相关文档

- [架构概览](架构概览.md)
- [Seedance 模型素材库支持矩阵](Seedance模型素材库支持矩阵.md)
- [Seedance 无状态素材代理架构](Seedance无状态素材代理架构.md)
- [异步任务与计费事实架构](账单计费-异步任务与计费事实架构.md)
- [公开模型元数据投影架构](公开模型元数据投影架构.md)
- [图片服务与异步 Provider 适配架构](图片服务与异步Provider适配架构.md)
- [Seedance Provider 接入设计](<Seedance模型接入设计/README.md>)
- [ADR-0008：共享异步任务计费状态机与原子补偿](decisions/0008-共享异步任务计费状态机与原子补偿.md)
- [ADR-0017：调用方自管无状态素材代理](decisions/0017-调用方自管无状态素材代理.md)
- [ADR-0018：Channel 默认素材组基础设施配置](decisions/0018-Channel默认素材组基础设施配置.md)
