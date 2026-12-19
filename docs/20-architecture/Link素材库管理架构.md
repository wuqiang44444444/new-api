---
status: current
owner: Dev Team
last-reviewed: 2026-12-19
---

# Link 素材库管理架构

## 1. 管理边界

本篇负责素材和素材组的公开合同、存储、组策略与租户边界。管理员为同一渠道的两个 API 选择同一种
**素材库管理方式**。视频怎样使用素材见[视频生成素材处理架构](Link视频生成素材处理架构.md)。
视频生成不会把请求里的媒体自动保存到本站素材库。

| 公开合同 | 本站托管素材库 | 上游素材库 |
| --- | --- | --- |
| `api.assets.management_mode` | `platform_hosted` | `caller_managed_stateless` |
| 谁保存资源 | 本站按 `user_id` 管理私有对象、素材和组，同账号不同 Key 共享 | 上游保存资源，调用方保存 `model + id + reference` |
| 哪些模型可管理 | 接入托管合同的 Seedance 与 MiniMax 标准视频模型 | 已选择上游素材协议的 Seedance 模型 |
| 复用域 | 固定为 `platform_hosted_user`，不因换渠道或更换上游凭据改变 | 按渠道素材租户派生，同一非空域只表示可尝试复用 |
| 删除单个素材 | 停止新引用，保留对象和已受理任务 | 仅在上游协议支持时代理删除，不管理本地镜像 |

[素材服务](../../service/asset_service.go)按客户模型和访问权限定位渠道。Seedance 插件的 `assetProtocols`
限定可选协议，渠道的 `asset_upstream_protocol` 决定实际分派。`none` 和 `funcloud_material_hosted`
都进入本站托管分支。选择上游协议时只调用该渠道的素材适配器。`model_mapping` 负责视频模型映射，
不负责素材 ID 转换或素材库选择。客户不能通过请求切换素材库，只有托管库接受显式 `management_mode=platform_hosted`。

切换素材库不搬迁、删除或重新解释历史资源。原本站资源仍可通过同账号有权访问的托管模型管理。
视频使用本站引用独立于目标模型的素材库选择。素材 API 的访问授权、视频输入授权和结果下载授权分别执行。

## 2. 公开能力与操作矩阵

模型目录的 [`api.assets` 投影](../../model/channel_seedance_public_catalog.go)描述客户能管理的资源。
具体模型的操作看 `operations[].supported`。媒体类型看 `media`，源地址要求看 `creation.source`。
`supported=false` 时无法使用该素材服务。生成模型的输入类型、角色、数量与组合另看 `api.video.creation`。

### 2.1 单资源接口

所有操作均要求客户 `model`，POST、PATCH 放在 JSON 正文，GET、DELETE 放在查询参数。
[路由](../../router/asset-router.go)沿用模型访问控制，模型与凭据无权访问时不探测其他渠道。

| 操作 | 路径 | 本站托管素材库 | 上游素材库 |
| --- | --- | --- | --- |
| 创建素材 | `POST /v1/assets` | 校验源文件并保存副本，成功返回 `ready` | 代理创建，允许仍在处理 |
| 查询素材 | `GET /v1/assets/{asset_id}` | 按账号查询并核对对象可用性 | 只查询该 ID 的当次状态 |
| 更新素材 | `PATCH /v1/assets/{asset_id}` | 不支持 | 按已发布操作执行 |
| 删除素材 | `DELETE /v1/assets/{asset_id}` | 停止新引用 | 按已发布操作执行 |
| 创建组 | `POST /v1/asset-groups` | 本站普通组 | 按已发布操作创建普通组或发起真人认证 |
| 查询组 | `GET /v1/asset-groups/{group_id}` | 按账号查询 | 按已发布操作查询该组 |
| 查认证结果 | `GET /v1/asset-groups/{session_id}?model={model}&verification_session=true` | 不支持 | 按原模型和会话 ID 查询一次 |

两个列表路由均未注册，元数据保留 `list_assets`、`list_asset_groups` 并标记 `supported=false`。
素材组更新和删除既无公开路由也不登记操作。上游内部的分页查询不能用于发布客户资源列表。
平台不主动删除上游组。需清理时由上游管理员核实组内资源归属和级联影响。

### 2.2 资源 ID 与视频引用

单项管理使用响应中的 `id`，视频使用 `reference` 原值。`reference_format` 是统一格式说明，
调用方不能自行拼接 ID。本站素材和组分别使用 `fhas_*`、`fhgrp_*`，视频引用形如 `asset://fhas_*`。
上游资源 ID 和引用值可能不同，例如下列合成响应。

```json
{
  "object": "asset",
  "id": "provider-opaque-resource-id",
  "model": "customer-model-name",
  "reference": "asset://provider-opaque-reference-id",
  "status": "ready"
}
```

公开创建只返回当次结果。上游审核未完成时可能只返回 ID 和 `processing`，不含 `reference`。
调用方以原模型和 ID 再查，每次查询只取一次状态。网关不在公开 API 持续轮询。

## 上游真人认证

### 能力与职责

认证是上游素材组的一种创建流程。客户应用负责把申请人、客户模型和原会话关联起来。
本人在上游页面完成认证。网关代理当次操作，不维护会话表、人脸档案、证件、授权正文或撤回状态。

[渠道生效声明](../../pkg/jsplugin/seedance_verification.go)结合当前插件与选定渠道配置，按本次请求
独立计算，不改写共享插件。管理保存、制品激活、素材适配器和[公开目录](公开模型元数据投影架构.md)
共用该规则。调用方检查 `get_asset_group_verification`、`real_person` 媒体和可选的
`api.assets.verification.redirect`，不能从普通组查询能力推断认证可用。

| 回跳声明 | 北向请求与南向履约 |
| --- | --- |
| `required` | 必须传合法 HTTPS `redirect_url`，缺失或非法返回 400 |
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
    C->>G: 创建组 group_kind=real_person
    G->>P: 创建认证会话
    P-->>G: 会话凭证和 H5 链接
    G-->>C: processing、id、verification_url
    C-->>U: 展示链接或由应用生成二维码
    U->>P: 在上游页面完成认证
    U-->>C: 浏览器回跳或手动确认
    C->>G: 原模型、原会话 id、verification_session=true
    G->>P: 单查认证结果
    P-->>G: 当次结果
    alt 可信成功且组号非空
        G-->>C: ready、group_id
        C->>G: 以该组逐张创建真人图片
        G->>P: 向专用组提交图片
        P-->>G: 素材 ID
        G-->>C: 素材 id 和当次状态
        C->>G: 按原模型和素材 id 单查
        G->>P: 查询指定图片
        P-->>G: 该图片的审核结果
        G-->>C: 就绪后返回素材 id 和 reference
        C->>G: 视频请求原样使用 reference
    else 未确认成功
        G-->>C: 处理中、失败或错误，不交付组号
    end
```

| 客户应用保存的值 | 唯一用途 |
| --- | --- |
| 会话 `id` | 回跳或手动确认后，以原模型查询认证结果。普通组查询不会自动识别会话 |
| 成功响应的 `group_id` | 作为 `asset_group_id` 显式创建 `asset_kind=real_person` 素材，不用普通默认组 |
| 每张素材的 `id` | 按原模型查询该素材，认证通过不替代逐图审核 |
| 素材就绪后的 `reference` | 放入视频媒体节点。已有上游引用按视频合同直交选定适配器，不预查或换线 |

### 证据、期限与停用

- 创建只交付有效会话和 HTTPS 链接。`expires_at` 仅描述本次认证入口。适配器优先采用有效的绝对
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

### 4.1 无状态代理

上游凭据只在宿主使用。平台不保存上游媒体副本，不为上游客户资源建立素材表、组表、所有权、
列表索引、跨请求映射或状态机。默认上游组只作为渠道履约配置保存。客户在受信应用内维护 ID 和最终用户权限。
共享上游账号无法保证应用间的资源隔离，需要强隔离时使用独立账号或项目。

每次显式 POST 都是独立创建意图。未取得可信 ID 或删除结果无法确认时，返回脱敏失败，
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

组策略 `none` 与素材协议 `none` 含义不同。前者表示不发送普通组字段，后者选择本站托管素材库。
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
   公开选择本站托管素材库时，内部上游组仍须受租户保护，不能影响本站固定域。组内可能混有公开创建的素材，禁止按组批量清理。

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

素材路由、服务和适配器由 Link 管理，复用原生鉴权和错误底座。迁移只登记本站托管资源表和渠道默认组配置，
不为上游资源建目录。实际可用操作须按渠道和供应商验证。接入与验收见[素材库对接指南](../30-engineering/素材库对接指南.md)
和[素材库验收手册](../40-operations/04-素材库验收操作手册.md)。

决策依据见 [ADR-0025](decisions/0025-素材库管理与视频生成适配分离.md)。

## 京东云素材单查与视频引用

RY、VY 线路按当前响应返回标识。以下示例使用已配置默认组的上游素材库。

```mermaid
sequenceDiagram
    participant C as 客户
    participant G as 网关
    participant J as 京东云
    C->>G: POST /v1/assets，客户模型与图片
    G->>J: CreateAsset，沿用渠道默认组
    J-->>G: 创建标识 A
    G-->>C: id A，processing
    C->>G: GET /v1/assets/A，携带原客户模型
    G->>J: GetAsset，输入 A
    J-->>G: Active，本次标识 B
    G-->>C: id B，ready，reference asset://B
    C->>G: 同模型视频请求引用 asset://B
    G->>J: 原样转发客户提供的引用
```

上图是换号回归示例。A、B 可以相同。公开单查使用上游本次非空字符串 ID 组装引用，组字段也取本次响应。无本地映射、额外探查或换渠道重试。网关仍按北向合同转换状态并脱敏，不能把上游私有响应整体返回客户。JD 单查只对已激活且错误对象恰有 Code、Message 两个空字符串的情况忽略该占位。有效错误、异常字段、无效 ID 或未知状态不能伪造 ready。视频直接引用与网关代为上传普通图片是两条路径，后者仍限制在当次请求创建的素材内。

验证见[控制器测试](../../controller/jdcloud_asset_mode_test.go)和[占位错误测试](../../relay/channel/task/seedance/assets/jdcloud_placeholder_test.go)。
