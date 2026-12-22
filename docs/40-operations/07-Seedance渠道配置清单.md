---
status: current
owner: Dev Team
last-reviewed: 2026-12-23
---

# 07 Seedance 渠道配置清单

## 1. 管理原则

所有 Seedance 官方和第三方模型均使用 `ChannelTypeSeedanceLink`。不同 Provider、协议、账号或地区使用独立 Channel 和客户模型名；同一连接可配置多个独立定价的客户模型。
一个客户模型只能由一个已启用的标准视频 Channel 履约；Priority、Weight、
Affinity、随机选渠、失败重选和 fallback 均不参与。

管理员只选择代码协议、填写单 Key、Base URL、Models、Model Mapping、Group 和价格，不填写请求路径
或 JSON 映射。新模型能完全兼容已有协议时可仅配置上线；不兼容时由技术人员新增代码协议后再交付。

先按[视频输入与素材库管理的职责](../20-architecture/Link视频生成素材处理架构.md#1-统一术语与范围)区分两项职责。管理员配置可选的上游素材协议，视频协议决定视频生成素材处理方式。
`api.assets` 和 `api.upstream_assets` 只反映客户可管理的素材与组，不能据此判断普通图片会以 URL 还是引用提交。

## 2. 视频协议清单

| 协议 | 典型线路 | 代码内置创建/查询路径 |
| --- | --- | --- |
| `modelark_v3_volcengine` | 火山方舟国内官方 | 官方 `/api/v3/contents/generations/tasks` |
| `modelark_v3_byteplus` | BytePlus 官方 | 官方 `/api/v3/contents/generations/tasks` |
| `modelark_v3_cmcc` | 移动云 AICC | `/api/v3/contents/generations/tasks` 与单项查询 |
| `jdcloud_modelark_v3` | 京东云各 Seedance 线路 | `/v1/task/contents/generations/tasks` 与单项查询 |
| `nexhina_modelark_v3` | Nexhina Seedance Mini | `/seedance/api/v3/contents/generations/tasks` 与单项查询 |
| `tokensave_media_task_v1` | TokenSave 2.0 | `/v1/media/generations`、`/v1/media/tasks/{task_id}` |
| `moxing_modelark_media_v1` | 墨行 2.0、Fast、Mini、2.5 | `/v1/media/generations`、`/v1/media/tasks/{task_id}` |
| `ark_media_v1` | Ark 反代 | `/v1/ark/media/generations`、`/v1/ark/media/tasks/{task_id}` |
| `feicai_videos_v1` | 飞彩，使用本站托管素材库，未接入飞彩上游素材库 | `/v1/videos`、`/v1/videos/{task_id}` |
| `funcloud_modelark_v3` | FunCloud Standard/Fast/Mini/2.5 | 共用 `/api/v3/contents/generations/tasks` |
| `synlink_video_v1` | Synlink 海外火山中转 | `/v1/video/generate`、`/v1/video/tasks/{task_id}` |
| `vidu_modelark_v3` | Vidu Drama 国内与海外 | `/api/v3/contents/generations/tasks` 与单项查询 |

视频和素材的管理可选项来自 `plugins/seedance-link/plugin.js` 的 `channelConfiguration`，
历史任务按冻结版本履约。这些路径不出现在管理员 JSON 配置中。不要把第三方协议挂回 `DoubaoVideo`，也不要让客户端调用第三方
私有路径。

京东云按 Provider 和素材域建立独立渠道，视频协议选 `jdcloud_modelark_v3`。填写 JD 授权的上游型号，
保留原始大小写。同一账号、项目和素材域下的多个型号可在同一渠道配置。价格和合同沿用现有管理入口。

REST 固定托管。上游 Action 默认关闭（`none`）。`seedance-link` 1.10.1 为京东云声明网关代为入库。
两种库都要填写授权的素材 Provider，例如 RY 填 `ry`，HZ 标准线路填 `hz_std`。不能从视频型号后缀推断。
项目留空时省略 `ProjectName`。两种库都要按实际取件要求填写正数 `asset_min_url_ttl_seconds`。
本站图片签名自签发起有效 24 小时，网关在创建上游素材前按剩余整秒复核，需为准备和排队留出时间。
激活前检查所有渠道，包括停用渠道和选择 `none` 的渠道。核对端点和单 Key，不能使用多 Key 渠道。
停流后用新版宿主与管理页补齐配置。当前插件未声明图片入库时，表单可预先展示随包新版要求的字段，
预填或保存不会启用新处理方式。若自动激活失败，按同步错误中的渠道编号和字段名修正后重试同步。
失败时不会切换数据库中的活跃版本，该实例暂不提供 Seedance 服务。确认所有实例均加载目标版本后再恢复流量。
保存时按需准备 `aigctokenaigeneral`，已有有效绑定或已存在响应中的可信组号直接复用。远端准备需要渠道操作权限。
京东云缺少完整按名检索。结果不明时保存失败，按返回的关联号核实上游结果，不改名重试、不删除远端组。
部署 `1.12.0` 时先升级主库和所有渠道写入口，保留旧制品和操作记录。核对 `tdapi` 线路和管理员映射。
仅 `sdan-2.5-tdapi` 双 HTTPS 参考图启用直传。第三方标准兼容使用独立协议，只开放本站库，不迁移官方渠道。
缺少默认组时，需要代为入库的请求返回 `409 conflict`。纯文本和仅使用已有上游引用的请求不依赖默认组。
切换为上游素材库前，确认客户仍有托管模型可访问原资源。

激活新版时原 `jdcloud_ry_assets_v1` 会在同一事务中转为 `jdcloud_assets_v1` 并填写 `ry`，保留原项目、
默认组与素材复用域。更换实际 Provider 时须按第 3 节确认。回滚前检查所有渠道（含停用渠道），
存在非 RY 的 JD 上游素材库配置时，旧 RY 插件无法激活。先通过新版宿主执行兼容性检查和插件切换，
保留历史任务依赖的插件。已验证的视频映射包含 `sdan-2.0-ry`、`sdan-2.5-ry`、`sdan-2.0-hz` 和 `sdan-2.5-hz`。

**真人认证插件升级（内置 `seedance-link` 1.11.2）。** 新进程首次同步时会自动提升更高版本的内置制品。
旧宿主无法解析新增的认证声明，同步失败会停止受理该实例上的 Seedance 新请求，关闭渠道认证也无法避免。
共用一个数据库的实例按同一批次切换。禁止旧宿主仍在接流时启动携带新版制品的实例。

1. 在数据库副本核对当前活跃版本、所有渠道（含停用渠道）、默认组及复用域。跨过旧 RY 版本时先按上文检查
   Provider 和图片入库配置。排查依赖历史制品的任务，保留所需版本。
   升级前筛查 RY 的 `h5_no_redirect`。如有，先在旧版管理页关闭认证或在客户已支持 HTTPS 回跳后改为
   `h5_redirect`。不兼容的设置会阻止激活，新制品不会自动修改渠道。
2. 暂停新请求和渠道编辑，排空在途请求，停止旧实例及其自动重启。启动一台新版实例，检查数据库活跃版本、
   实例加载版本和同步错误。若提升失败，保持停流，按提示修正渠道后重新同步，不手工改写版本行。
3. 启动其余新版实例，逐台确认加载目标版本且同步无错。核对普通素材和视频、认证关闭渠道的目录与准入，
   再恢复普通流量。若需不停流，先单独交付使用旧制品的兼容宿主，全量替换后才能发布新制品。
4. 回退前停止新申请，等待在途查组，按下文关闭认证并停流。用新版宿主切回兼容的旧制品，核实结果后停掉
   新版实例，再启动匹配的旧版本。防止新版进程重启时再次自动提升。仍有任务依赖旧宿主无法解析的新版制品时，
   保留能解析该制品的宿主执行冻结任务，暂缓宿主降级。

**京东云真人认证（待逐线验收）。**
仅选择京东云上游素材库且已激活制品提供选项时，渠道页显示“真人认证方式”。
托管库保留视频需要的素材配置，隐藏认证选择，保存时省略该字段。新建、无原配置的存量渠道及复制渠道均默认关闭。
编辑期间临时改变租户后改回原值，保留当前认证选择。确认换租户后关闭认证，新租户须另行核实并开启。

1. 按测试账号、Provider、项目及型号划分隔离渠道。根据核实结果选择“必须提供回跳地址”或“无回跳”。
   `ry` 已用 `sdan-2.5-ry` 验证单张真人图片生成，开启时只能选择 `h5_redirect`。
   创建会话须传合法 HTTPS 回跳地址，手机未回跳时可由本人确认完成后按原会话查组。
   `doubao`、`nexus` 分别为候选示例。`hs` 不允许开启。配置不代表已开通权益。
2. 保存并重新打开，核对目录与[真人素材验收](04-素材库验收操作手册.md#5-真人素材组)。
   必须用原视频创建和查询路径验证真人引用，核对成片、用量、费用、撤销流程和日志脱敏，完成灰度前勿向业务分组放量。
3. 单独切换方式保留复用域和默认组。替换租户后重新核实并配置。降级前先暂停新申请，等待在途查组，
   再关闭所有渠道（含已停用渠道）的认证方式。立即关闭会阻断查组，但不会撤销既有授权。

京东已有的不透明素材引用交由所选渠道解析。正式计价、供应商账单与灰度验收见[目标环境验收清单](目标环境验收清单.md)。

墨行统一为 `moxing_modelark_media_v1` 单协议，四个精确 Provider 模型
（`doubao-seedance-2-0-260128-0818`、`...-fast-260128`、`...-mini-260615`、`doubao-seedance-2-5-260628`）
登记于 `relaykit/dto/moxing_video_models.go` 唯一注册表。墨行未登记的新 Provider ID 会在保存和请求
校验被拒绝；映射目标改名时由技术人员更新该登记表，通常无需改 adapter。旧 `moxing_media_task_v1` 与
`moxing_joycreator_assets_v1` 不再接受保存或创建；存量渠道直接在同一渠道原地改协议即可，
切换前按第 3 节的素材租户替换要求检查复用域和默认组。缺省时长由 adapter 显式南向落实为 5 秒，显式 `-1`
原样发送并按登记预算上限估算。已创建的旧协议任务继续按创建时冻结事实查询与结算，不重发、不迁移。

FunCloud 仅允许 `funcloud_modelark_v3` 新配置和新提交，四模型共用
`/api/v3/contents/generations/tasks`，查询使用该路径加 `/{task_id}`。

| 客户模型示例 | Provider 模型 |
| --- | --- |
| `seedance-2-funcloud` | `seedance-2-0` |
| `seedance-2-fast-funcloud` | `seedance-2-0-fast` |
| `seedance-2-mini-funcloud` | `seedance-2-0-mini` |
| `seedance-2-5-funcloud` | `seedance-2-5` |

四模型可配置在同一 Channel 并配对 `funcloud_material`。旧 `funcloud_seedance` 不再接受保存或创建；
管理员必须显式核对 V3 模型映射、连接、素材租户与价格后切换，不能只替换协议字符串。
已创建 V2 任务继续按冻结 V2 事实查询和结算；unknown 创建不得重发到 V3。平台不自动修改存量渠道。

## 3. 素材协议清单

| 协议 | 必须配对的视频协议 | 管理字段 |
| --- | --- | --- |
| `none` | 按视频协议的允许范围 | 本站托管素材库，公开素材操作不使用上游配置 |
| `jdcloud_assets_v1` | `jdcloud_modelark_v3` | 渠道 Base URL 与 Bearer Key，素材 Provider 和正数 TTL 必填，Provider 项目可选 |
| `volcengine_assets_action_v2024_01_01` | `modelark_v3_volcengine` | 素材 AK/SK、Project、固定 Region `cn-beijing`、TTL |
| `byteplus_assets_action_v2024_01_01` | `modelark_v3_byteplus` | 素材 AK/SK、Project、Region、TTL |
| `ark_assets_v1` | `ark_media_v1` | Base URL、同一单 Key、TTL |
| `tokensave_assets_v1` | `tokensave_media_task_v1` | Base URL、同一单 Key、TTL |
| `moxing_volc_assets_v1` | `moxing_modelark_media_v1` | Base URL、同一单 Key、TTL |
| `funcloud_material` | `funcloud_modelark_v3` | Base URL、同一单 Key、TTL；四模型均可用 |
| `cmcc_aicc_assets_v2` | `modelark_v3_cmcc` | 独立素材 AK/SK、TTL |
| `nexhina_ark_assets_v1` | `nexhina_modelark_v3` | Base URL、同一单 Key、TTL |
| `funcloud_material_hosted` | `funcloud_modelark_v3`、`synlink_video_v1`、`vidu_modelark_v3` | 本站托管素材库，图片、MP3、WAV、MP4，无独立素材凭据 |

国内火山与 BytePlus 使用不同协议标识和账号作用域，不得互换 Host、Region 或素材 ID。使用同一墨行
连接、`moxing_modelark_media_v1` 和 `moxing_volc_assets_v1` 的 Fast、Mini、2.5 可以配置在同一个
Channel；不同连接或协议仍须分开。飞彩选择 `none`；FunCloud V3 四模型均可配对 `funcloud_material`。

本站托管素材库按账号共享，复用域固定。视频使用本站引用仍需符合目标模型的媒体合同，见
[素材库公开能力与操作矩阵](../20-architecture/Link素材库管理架构.md#2-公开能力与操作矩阵)。

选择上游素材库时，一个 Channel 代表一个上游素材租户。需共享该租户的模型应放在同一 Channel。
首次保存上游素材租户时生成内部随机 identity，建立后 Channel Type
不可修改。Base URL、视频/素材协议、素材 Provider、Project 或 Region 变化时，管理员直接在当前 Channel 编辑界面填写
新值：页面列出精确差异，点击保存后必须勾选并确认“替换素材租户”。成功后 Channel ID 和客户模型不变，
上游 identity 和 `reuse_scope` 更新。改为本站托管素材库后使用固定复用域。旧上游 ID 可能不可用，平台不迁移或删除。
操作前应确认在途 Task 无需改线，操作后重新查询模型目录并按新 scope 建立复用关系。轮换 Key 或素材
AK/SK 且边界不变时，仍须确认“素材租户未变化”；平台记录声明但不验证 Provider 账号等价。

上游素材库升级到统一 scope 公式后，旧上游 `reuse_scope`（包括移动云 CMCC）会失效。发布前应通知 API 调用方
清理按旧 scope 缓存的跨模型复用关系，并在升级完成后重新查询模型目录；不得把旧 scope 与新 scope
判为同组。迁移合并 Channel 时先停用旧 Channel，再启用新 Channel，接受这两个管理动作之间的短暂不可用。

### 视频协议要求网关代为入库时的配置

1. 页面只读展示视频生成素材处理方式。两种素材库管理方式下都要保留视频协议指定的素材配置。
   例如京东云需核对素材 Provider、项目、取件要求及默认上游素材组。配置缺失时不得改传 URL。
2. 管理员保存时系统自动准备所需默认组，失败保持原配置，复制渠道不继承组。更换实际素材租户须确认并清除旧组，
   包括公开选择本站托管素材库的渠道。该操作不改变本站固定复用域。
3. 发布时暂停 Seedance 新请求并等在途创建结束，核对全部渠道配置和插件版本后一次切换。
   按[验收手册](04-素材库验收操作手册.md#8-视频生成素材处理方式)核验后再恢复请求。旧任务沿用冻结版本，不重做准备。


## 4. 保存与上线检查

保存或启用前确认：每个客户模型名没有出现在其它已启用 Seedance 或 MiniMax 标准视频 Channel；只有一个 Key；需要共享上游素材租户的
模型处于同一 Channel；协议及配对正确；Channel Models 逐项经管理员 mapping 解析到经技术审核的
Provider 模型；价格和 Group 已审批。
后台保存成功只代表配置结构合法，不代表 Provider 能力已经生产验收。

上线必须逐客户模型验收真实创建、查询、下载、素材和账单，并验证删除支持或明确拒绝。失败或结果不明时不自动换渠；
管理员禁用该唯一 Channel 后，已有 Task 仍按创建时冻结的协议和连接继续处理。

FunCloud 还需按[FunCloud 四模型 Token 价格](01-计费与分组运维手册.md#25-funcloud-seedance-四模型-token-价格)
配置美元表达式和预扣上界。任何旧按秒 Standard/Fast 配置都必须在开放前替换，不得与新客户模型混用。

飞彩可按 VIP 五模型和性价比五模型分别配置。飞彩协议当前只提供完成状态和
产物，没有已接通的实测 Token 计量合同；需要以实测 Token 计费时，先取得可信用量与真实账单证据，再逐模型灰度，不得把按秒/按次旧表达式强行切换为实测 Token 收费。除 SD2 只接受
`16:9`、`9:16` 外，其余九个模型接受代码登记的六种画幅；南向只发送 `ratio`。

## 5. 价格与预扣预算

- 当前 Seedance 客户模型统一按火山官方人民币刊例价 × 系数 `0.147 USD/CNY` 换算的美元单价配置
  表达式（见[计费与分组运维手册](01-计费与分组运维手册.md#23-seedance-当前统一标价)）；
  表达式输出美元，使用 NEWAPI 任务用量字段（`u("tokens")` 等），不再接受旧 `c`/`param("_task.*")`
  语法保存或用于新受理。
- 依赖 `u("tokens")` 的表达式**必须配置预扣 Token 预算**；FunCloud V3 / Synlink 的纯固定或冻结
  条件表达式可以不配置。预算是平台预扣估算的资金授信上界，不是官网承诺上限或最终扣费封顶；
  结算仍按可信实测用量多退少补，缺实测进入等待补查。
- 价格保存在客户模型上；启用中的同一客户模型只能归属一个渠道。管理保存会校验表达式编译、字段
  合法性、预算完整性与跨类型同名冲突，冲突时拒绝保存。

### 第三方兼容制品回退

停用使用 `modelark_v3_compatible` 的渠道，禁用当前新制品，再激活已核验的旧制品。手动停用的兼容渠道继续保留，旧制品缺少协议声明时不能启用。重启时保持新制品的显式禁用状态。历史任务仍用原冻结制品，由认识该协议的宿主查单及结算。切换前后核对活跃版本、已停用渠道、在途任务和账单。
