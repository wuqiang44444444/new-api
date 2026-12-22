---
status: current
owner: Dev Team
last-reviewed: 2026-12-22
---

# Link 素材库管理架构

## 1. 管理边界

本篇负责素材和素材组的公开合同、存储、组策略与租户边界。REST 固定管理本站资源。
渠道可另行配置上游素材协议，开放 Action。视频怎样使用素材见[视频生成素材处理架构](Link视频生成素材处理架构.md)。
视频生成不会把请求里的媒体自动保存到本站素材库。

| 公开合同 | 本站托管素材库 | 上游素材库 |
| --- | --- | --- |
| 管理模式 | `platform_hosted` | `upstream_user_scoped` |
| 谁保存资源 | 本站按 `user_id` 管理私有对象、素材和组，同账号不同 Key 共享 | 上游保存媒体，本站记录素材归属和摘要，调用方保存 `model + id + reference` |
| 哪些模型可管理 | 接入托管合同的 Seedance 与 MiniMax 标准视频模型 | 已选择上游素材协议的 Seedance 模型 |
| 复用域 | 固定为 `platform_hosted_user`，不因换渠道或更换上游凭据改变 | 按渠道素材租户派生，同一非空域只表示可尝试复用 |
| 删除单个素材 | 停止新引用，保留对象和已受理任务 | 协议支持时代理删除，成功后本地标记删除 |

[素材服务](../../service/asset_service.go)按客户模型和访问权限定位渠道。Seedance 插件的 `assetProtocols`
限定可选上游协议。`none` 和 `funcloud_material_hosted` 均关闭公开上游 Action。
REST 和 Action 分别指定 `HostedAssets`、`UpstreamAssets`。两者共用模型授权，互不回退。
`model_mapping` 只负责视频模型映射。REST 接受可选的 `management_mode=platform_hosted`。

旧 REST 客户端管理上游资源时改用对应的 Action。未登记归属的历史 ID 不可管理，不迁移或双读。
视频使用本站引用独立于目标模型的素材库选择。素材 API 的访问授权、视频输入授权和结果下载授权分别执行。

## 2. 公开能力与操作矩阵

模型目录的 [素材投影](../../model/channel_seedance_public_catalog.go)分别通过 `api.assets` 和可选的 `api.upstream_assets` 描述两套操作。
具体模型的操作看 `operations[].supported`。媒体类型看 `media`，源地址要求看 `creation.source`。
`supported=false` 时无法使用该素材服务。生成模型的输入类型、角色、数量与组合另看 `api.video.creation`。

### 2.1 管理接口

所有操作均使用平台 Bearer 鉴权，检查客户模型、令牌及合同范围。REST 创建从最终 JSON 读取 `model`，
查询和删除读取同名查询参数。[上游 Action](../../controller/asset_action.go) 使用
`POST /?Action=...&Version=2024-01-01`，只接受 JSON 正文中唯一的 `Model`。

| 操作 | 本站托管 REST | 上游 Action |
| --- | --- | --- |
| 创建素材 | `POST /v1/assets` | `CreateAsset` |
| 素材列表 | `GET /v1/assets?model={model}` | `ListAssets` |
| 查询素材 | `GET /v1/assets/{asset_id}` | `GetAsset` |
| 更新素材名称 | PATCH 返回 422 | `UpdateAsset` |
| 删除素材 | `DELETE /v1/assets/{asset_id}` | `DeleteAsset` |
| 创建普通组 | `POST /v1/asset-groups` | `CreateAssetGroup` |
| 素材组列表 | `GET /v1/asset-groups?model={model}` | `ListAssetGroups` |
| 查询普通组 | `GET /v1/asset-groups/{group_id}` | `GetAssetGroup` |
| 创建真人认证会话 | 不支持 | `CreateVisualValidateSession` |
| 查询认证结果 | 不支持 | `GetVisualValidateResult` |

Action 由所选渠道声明逐项授权。未配置上游库或缺少操作返回 `422 unsupported_asset_operation`。
客户不能覆盖项目或线路。两类库均无组更新或组删除。平台不主动删除上游组。
仅已登记的南向适配器处理上游鉴权与协议差异，客户无需官方 SDK 签名。
成功响应经公开字段投影后返回 `ResponseMetadata` 和 `Result`，失败使用 `ResponseMetadata.Error`。
素材与认证结果的 `processing`、`ready`、`failed` 对应 `Processing`、`Active`、`Failed`。
普通素材可选 `GroupId` 映射至 `asset_group_id`。`AssetKind` 缺省为 `General`，真人用 `RealPerson`。

### 2.2 资源 ID 与视频引用

托管资源单查使用 `id`，视频使用 `reference` 原值。本站素材和组分别使用 `fhas_*`、`fhgrp_*`。
上游创建返回 `Result.Id`，按原模型和 ID 调用 `GetAsset`。网关单次查询，不持续轮询。
上游资源 ID 和引用可能不同。就绪后使用 `Result.Reference` 原值，不自行拼接。

```json
{
  "ResponseMetadata": {"Action":"GetAsset","Version":"2024-01-01","RequestId":"example"},
  "Result": {
    "Id": "example-resource-id",
    "Reference": "asset://example-reference-id",
    "Status": "Active"
  }
}
```

## 上游真人认证

### 能力与职责

认证是上游素材组的一种创建流程。客户应用负责把申请人、客户模型和原会话关联起来。
本人在上游页面完成认证。网关只记录会话摘要与账号、素材域的关系，不保存令牌原文、H5 链接、人脸档案、证件、授权正文或撤回状态。

[渠道生效声明](../../pkg/jsplugin/seedance_verification.go)结合当前插件与选定渠道配置，按本次请求
独立计算，不改写共享插件。管理保存、制品激活、素材适配器和[公开目录](公开模型元数据投影架构.md)
共用该规则。调用方检查 `get_asset_group_verification`、`real_person` 媒体和可选的
`api.upstream_assets.verification.redirect`，不能从普通组查询能力推断认证可用。

| 回跳声明 | 北向请求与南向履约 |
| --- | --- |
| `required` | 必须传合法 HTTPS `CallbackURL`，缺失或非法返回 400 |
| `unsupported` | 可省略，合法值不向上游发送，非法值仍返回 400 |
| 未声明 | 未提供回跳规则，不能推定支持或无回跳 |

固定协议按自身声明履约。[京东云多线路](Seedance模型接入设计/京东云/京东云模型与素材库对接设计.md)
仅在选择上游库且开启允许的模式时同时开放会话创建、查组和真人图片入库。
本站托管库和[视频内部图片准备](Link视频生成素材处理架构.md)不获得真人认证能力。

### 会话、组、素材与引用

```mermaid
sequenceDiagram
    participant C as 客户应用
    participant G as 网关
    participant P as 上游
    participant U as 本人
    C->>G: CreateVisualValidateSession
    G->>P: 创建认证会话
    P-->>G: 会话凭证和 H5 链接
    G-->>C: BytedToken、H5Link
    C-->>U: 展示链接或由应用生成二维码
    U->>P: 在上游页面完成认证
    U-->>C: 浏览器回跳或手动确认
    C->>G: GetVisualValidateResult，原模型与 BytedToken
    G->>P: 单查认证结果
    P-->>G: 当次结果
    alt 可信成功且组号非空
        G-->>C: Active、GroupId
        C->>G: 以该组逐张创建真人图片
        G->>P: 向专用组提交图片
        P-->>G: 素材 ID
        G-->>C: Result.Id
        C->>G: 按原模型和素材 id 单查
        G->>P: 查询指定图片
        P-->>G: 该图片的审核结果
        G-->>C: 就绪后返回Result.Id 和 Result.Reference
        C->>G: 视频请求原样使用 reference
    else 未确认成功
        G-->>C: 处理中、失败或错误，不交付组号
    end
```

| 客户应用保存的值 | 唯一用途 |
| --- | --- |
| 会话 `BytedToken` | 回跳或手动确认后，以原模型查询认证结果。普通组查询不会自动识别会话 |
| 成功响应的 `GroupId` | 作为 `GroupId` 显式创建 `AssetKind=RealPerson` 素材，不用普通默认组 |
| 每张素材的 `Id` | 按原模型查询该素材，认证通过不替代逐图审核 |
| 素材就绪后的 `Reference` | 放入视频媒体节点。上游引用按账号、素材域和媒体类型验证后交给选定适配器，不远程预查或换线 |

### 证据、期限与停用

- 创建只交付有效会话和 HTTPS 链接。`ExpiresAt` 仅描述本次认证入口。适配器优先采用有效的绝对
  Unix 秒。未提供绝对值时按正整数有效秒数换算。均缺失则省略，非法、溢出、过期或响应自相矛盾时
  返回 502，不发链接。入口到期不证明已完成的结果不可查询。
- 回跳参数和本人确认仅触发单查。按[认证结果校验](../../service/asset_verification.go)，回显会话须一致。
  仅适配器确认成功且组号非空时返回 `ready`。明确的 `processing` 或 `failed` 不带组号。
  成功缺组、矛盾或未知响应返回 502。仅已登记的暂不可用响应返回 `400 verification_session_unavailable`，
  停止自动轮询并保留原会话。限流与其他失败见[公开错误与安全边界](#6-公开错误与安全边界)。
- 会话操作不创建视频 Task 或预扣视频费用。关闭认证会同时阻断新会话、在途查组和显式真人入库，
  不撤销既有授权。已知素材仍可按发布的操作单查，已有引用仍按视频协议处理。
- 会话 ID 按凭证保护，认证地址只通过当次授权响应交付。访问日志只记录路径模板，代理、监控和错误日志
  均须清除实际会话路径段、回跳参数和认证地址。故障样本与验证方法见
  [真人素材组验收](../40-operations/04-素材库验收操作手册.md#5-真人素材组)。

## 3. 本站托管素材库

[托管服务](../../service/asset_hosted_funcloud.go)在创建调用内检查公网 HTTPS 来源、安全策略和媒体格式，
复制到私有对象存储，成功后记录账号、可选组、存储位置及对象键。源 URL 只需在复制时有效。
同一地址多次创建生成独立 ID 和对象。写入对象后数据库失败不返回可用素材，不自动补删。

- [托管媒体定义](../../relaykit/dto/seedance_hosted_media.go)由创建校验和元数据共用。单文件编码上限为
  100 MiB。图片支持 JPEG、PNG、WebP、BMP、TIFF、GIF，检查 MIME、解码完整性与 13,107,200 像素上限。
- MP3、WAV、MP4 在请求期间使用私有临时文件，验证音频帧、文件头和数据块或媒体盒边界。
  截断文件创建失败，返回前清理临时文件。[请求级参考音频](Link视频生成素材处理架构.md#4-请求级参考音频)另有传输限制。
- 对象记录包含 backend、endpoint、bucket/container、prefix 和 key。引用必须与当前存储位置一致，
  不在新桶中解释旧键。凭据轮换不改变位置。已知对象缺失、存储不可达或位置不符时不能报告就绪。
- 删除后拒绝新引用，不删除对象、不扫描孤儿、不自动迁移或定时清理。已受理任务按创建时快照继续。

## 4. 上游素材库与租户边界

### 4.1 上游素材管理归属

[归属表](../../model/upstream_asset.go)仅记录显式 `CreateAsset` 成功后的账号、渠道素材域、管理 ID、
名称、显式组、媒体类型、最近状态与创建时间。域与原始 ID 的字节摘要保证同域唯一，禁止覆盖原归属。
不保存上游媒体、源地址、凭据、引用地址或原始回包。渠道默认组只作配置。

[素材组归属表](../../model/upstream_asset_group.go)按账号和渠道素材域保存普通组及认证成功的真人组。
显式创建普通组时登记返回的组 ID、名称和描述。首次创建认证会话时仅存带域的会话摘要与归属。
查询认证结果前先核对归属，就绪后将同一记录绑定至唯一组 ID。重复确认同一结果幂等，不允许换组或覆盖其他归属。
未完成的会话不出现在列表。普通组单查不建立归属。上游单查返回未登记在本人名下的组 ID 时，素材详情不展示该组。

显式使用的组在素材创建前校验账号、域和类型。未登记、跨账号、跨域或类型不符统一返回 404。
协议忽略普通组字段时仍忽略，省略普通组时沿用原默认组策略。默认组和客户组写入在同一渠道行锁下相互检查，
不允许同一 ID 兼任两种角色。上游 HTTP 调用不持有渠道行锁。

[列表](../../service/asset_list.go)在主库按账号、上游素材域和筛选条件计数、分页，不拉取共享账号的全量素材。
同账号不同密钥仍须分别通过模型和合同授权。未知、跨账号、跨域或已删除 ID 单查、更新和删除统一返回
`404 asset_not_found`，不访问上游。未认领历史 ID 不回填，禁止按查询认领。
单查刷新状态，更新成功刷新名称。京东云激活后可能返回新的引用 ID，管理归属仍绑定创建 ID，
不允许借换号认领其他资源。删除成功或上游明确表示删除对象不存在后，标为删除并保留唯一性约束。
列表不实时校验媒体是否可用。视频引用在预扣前校验本地归属，不登记视频请求内临时素材。
创建或经授权的单查确认就绪后，若引用与管理 ID 不同，[仅保存带域的引用摘要及原记录摘要](../../model/upstream_video_reference.go)。
二者共用唯一键空间，引用记录不进入列表、计数和管理接口。同一引用可重复确认，冲突或迟到的已删除记录不可绑定。
视频授权读取未删除的原记录并校验账号、域和媒体类型。已有不同引用时只能用确认后的引用生成。

每次显式创建都是独立意图。未取得可信 ID 或删除结果无法确认时，返回脱敏失败，
不重发、不换渠道、不进入视频任务 `unknown` 或自动对账。历史 `ast_*`、`astgrp_*` 无兼容别名或双读。
升级不自动删除历史表和数据，运行时不从旧表恢复资源。

### 4.2 租户身份与复用域

选择上游素材库的 Seedance 渠道具有[独立随机身份](../../model/channel_asset_scope_identity.go)（identity）。其公开 `reuse_scope` 按统一版本和 identity
单向生成，具体投影见[模型元数据设计](Seedance模型接入设计/公开模型调用与素材能力元数据设计.md#4-素材能力与复用域)。
同渠道共享，不同渠道即使端点、协议和项目相同也各自独立。非空值相同不证明所有权、审核状态或模型兼容性。

- identity 建立后不能修改渠道类型。更换端点、协议、素材 Provider、项目、区域或实际账号须确认替换租户。
  [渠道事务](../../model/channel_mutation.go)同时更新配置、重建上游身份并清除旧默认组。切换至 `none` 或空值时移除身份记录，
  切换至 `funcloud_material_hosted` 时轮换内部身份。两种托管配置均只发布本站固定域。未确认则拒绝保存。已受理任务继续使用冻结事实。
- 同租户轮换 Key 或 AK/SK 必须确认租户未变，允许保留原组。平台记录确认及边界变更，不记录凭据，
  也不能独立证明两个账号等价。旧 ID 不迁移、不探测。
- 例如 `jdcloud_assets_v1` 的素材和组共用渠道凭据，`/v1/asset/{Action}` 只带一个编码后的 `provider`。
  线路由 `asset_provider` 指定，不从视频型号推断。项目为空省略 `ProjectName`。历史 RY 固定线路与显式 `ry` 对应同域。

## 5. 素材组策略

普通素材的 `asset_group_id` 为可选字段。北向结构非法返回 `invalid_request`。唯一的
`GeneralAssetGroupPolicy` 同时驱动运行时和公开 `asset_group_requirement`，不从模型名或管理接口推断。

| 组策略 | 客户显式组 | 省略、空或空白 | 南向行为 |
| --- | --- | --- | --- |
| `hosted` | 校验本站组与账号归属 | 创建无组素材 | 不发送上游组 |
| `default_fallback` | 裁剪后非空则保留原值，拒绝后不回退 | 使用渠道默认上游素材组 | 只发送解析后的组 ID |
| `none` | 结构合法时忽略 | 无需组 | 不发送组字段，直接组操作无能力时明确拒绝 |

组策略 `none` 与素材协议 `none` 含义不同。前者表示不发送普通组字段，后者只关闭公开上游 Action。
真人素材必须使用认证产生的专用组，不使用普通组策略。

### 5.1 默认上游素材组

每个支持普通组的渠道最多保存一个内部组 ID，名称固定为 `aigctokenaigeneral`，普通客户不可占用。
[默认组服务](../../service/channel_default_asset_group.go)只允许管理员在已保存的渠道上手工操作。

同渠道已配置时直接复用本地 ID。并发操作返回 409，不排队补建。SQLite 使用单实例进程锁，
MySQL 和 PostgreSQL 另使用数据库会话锁。远端调用期间不持有渠道行锁，写入前再次核对租户。
若创建结果未知或本地保存失败，管理员先核对上游，不能假定重试一定不会重复建组。

1. 未配置且支持查询时遍历可证明完整的结果集，按返回顺序复用第一个完全同名组，不判断创建来源。
   确认不存在时才创建。查询失败、缺少名称或分页不完整均停止。仅有创建能力时直接创建。
2. 组 ID 保存在主库渠道一对一配置中。管理页只展示支持情况、配置状态及名称。停用保留，复制不继承，
   删除渠道或替换租户只清除本地配置。业务请求和升级均不自动建组或回填。
3. [网关代为入库](Link视频生成素材处理架构.md#5-网关代为入库)复用同一个默认组。
   关闭公开上游 Action 时，内部上游组仍须受租户保护，不能影响本站固定域。组内可能混有公开创建的素材，禁止按组批量清理。

## 6. 公开错误与安全边界

| 情况 | HTTP/错误码 | 处理原则 |
| --- | --- | --- |
| 模型未提供素材服务或 adapter 未实现操作 | `422 unsupported_asset_operation` | 直接失败，不尝试其它 Provider |
| Provider 明确不存在 | `404 asset_not_found` | 只针对当前模型选定的 Provider |
| 请求字段、URL、TTL、MIME 或大小不合法 | `400 invalid_request`（或具体校验错误） | 预先满足 `creation` 约束 |
| 认证查询明确返回已登记的会话不可用错误 | `400 verification_session_unavailable` | 停止自动查询并保留原会话。本人确认完成后再查，不能据此判定失败或过期 |
| 上游创建或查询会话返回 HTTP 429 | `429 rate_limit_exceeded` | 只转发通过校验的单个非负整数 `Retry-After` 秒数，不重发创建 |
| Provider 业务拒绝 | `502 asset_upstream_error` | 不改判为平台“不支持” |
| Provider 暂时不可用 | `503 asset_upstream_unavailable` | 不切换 Channel、不 fallback |
| `default_fallback` 下无非空显式组且渠道缺少默认组 | `409 default_asset_group_not_configured` | 管理员先在渠道页面创建或复用默认组；业务请求不自动创建 |
| 普通调用方尝试创建保留名称 | `400 reserved_asset_group_name` | `aigctokenaigeneral` 只允许管理端默认组动作使用 |
| 客户直接请求素材组操作但南向无此能力 | `422 unsupported_asset_operation` | 沿用既有公开错误；素材创建本身仍按统一北向合同履约 |

[素材错误出口](../../controller/asset.go)不返回上游身份、渠道、账号、区域、项目、原始模型、凭据或原始响应。
源地址、签名和媒体正文不得进入普通日志或业务快照。受保护请求证据按[硬约束第 6 节](../00-context/硬约束.md#6-安全与数据)处理。
公开素材错误与[视频准备失败](Link视频生成素材处理架构.md#5-网关代为入库)分别投影。

## 7. 设计依据与接线

素材路由、服务和适配器由 Link 管理，复用原生鉴权和错误底座。迁移登记本站托管资源、上游素材与组的归属表及渠道默认组配置，
不自动认领历史素材。实际可用操作须按渠道和供应商验证。接入与验收见[素材库对接指南](../30-engineering/素材库对接指南.md)
和[素材库验收手册](../40-operations/04-素材库验收操作手册.md)。

决策依据见 [ADR-0026](decisions/0026-上游素材归属与列表隔离.md)、
[ADR-0018](decisions/0018-Channel默认素材组基础设施配置.md) 和 [ADR-0025](decisions/0025-素材库管理与视频生成适配分离.md)。
