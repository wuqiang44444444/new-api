---
status: historical
original-status: implemented-pending-acceptance
owner: Dev Team
last-reviewed: 2026-12-12
archived-at: 2026-12-13
source-path: docs/80-dev/2026-12-12-京东云Seedance多Provider接入方案.md
source-sha256: "c88f3a2e38ba07f778e5511f6885e656989c2db0293f8d90c48722675b2f4f3c"
superseded-by:
  - docs/20-architecture/Link素材库管理架构.md
  - docs/20-architecture/Seedance专用渠道与Link架构.md
  - docs/50-planning/路线图.md
verified-targets:
  - path: docs/20-architecture/Link素材库管理架构.md
    section: "4.2 租户身份与复用域"
    sha256: "26198e3456bc47b66775508970855b8ba990dbf5b5abd0ab8349063306e65106"
  - path: docs/20-architecture/Seedance专用渠道与Link架构.md
    section: "6. ModelArk V3 北向合同"
    sha256: "009b514eefd4910b0f9ea2c0b24900a789348d9a6d88fdea2143565eec3ed172"
  - path: docs/50-planning/路线图.md
    section: "12 月待验收事项"
    sha256: "7b5c84d24f69d2f2c5c609f7e0a9d820979cd3f7edb9ed0a1c3aa296d5ea10ea"
archive-evidence: "模拟线路与插件升级回归支持按渠道配置，VY 和 TDAPI 仍需核实授权和费用。后续见路线图第 56 项。"
---

# 京东云 Seedance 多 Provider 接入方案

## 1. 问题与目标

京东云（JD）已有 HZ、RY 线路，下一批拟接入 VY、TDAPI 的五个型号。目标是让管理员通过渠道配置
接入采用相同协议的新线路，客户继续使用统一的 ModelArk V3 视频和素材接口。

**已确认的业务前提**是所有 JD Seedance Provider 的请求协议、输出参数、定价与计费规则一致。
管理员通过现有模型定价入口配置价格。包括 Flash 在内，所有型号共用一套响应解析、用量读取、
预扣、结算、退款和账单逻辑。代码不按 Provider 设置价格、倍率或计算分支。

**建议采用一个视频协议、一个 JD 上游素材协议，每个 Provider 独立建渠道。** 视频线路由渠道映射的
上游模型决定，素材线路由管理员配置的 `asset_provider` 决定。客户无需指定 Provider。
**本地实现状态**。内置 Seedance Link 插件已更新至 `1.9.0`。本次仅修改仓库代码和文档，未调整线上
渠道、价格或客户合同。自动化验证结果和待完成的真实渠道验收见第 4 节。

### 每个 Provider 独立渠道

下图展示选择「京东云上游素材库」时的目标结构。每次请求按客户模型只命中一个渠道。
渠道框列出可配置的视频型号，下一层标出素材接口的查询参数。VY、TDAPI 的参数值为待核对示例。

```mermaid
flowchart TD
    client["客户请求 · 只传客户模型和业务参数"] --> link["Seedance Link · 按客户模型选择唯一渠道"]
    link --> ry["JD-RY · 渠道 276<br/>2.0 / 2.5"]
    link --> hz["JD-HZ<br/>2.0 / 2.5"]
    link --> vy["JD-VY<br/>2.0 / 2.5"]
    link --> td["JD-TDAPI<br/>2.0 / 2.5 / 2.5 Flash"]
    ry --> r["provider=ry"]
    hz --> h["provider=hz_std"]
    vy --> v["provider=vy"]
    td --> t["provider=tdapi"]
    r --> jd["JD 统一素材接口"]
    h --> jd
    v --> jd
    t --> jd
    classDef existing fill:#d9f5e6,stroke:#278157,color:#134e35
    classDef planned fill:#e5efff,stroke:#4172b8,color:#163e74
    class ry,r existing
    class vy,v,td,t planned
```

**图中的四条分支只表示素材请求。** 视频创建也按客户模型选中同一个渠道，随后直接用该渠道映射的
上游型号调用 JD 统一视频接口。以 TDAPI 为例，素材请求发送 `?provider=tdapi`，视频请求在正文中发送
`"model": "sdan-2.5-tdapi"`。网关不会同时请求多条线路，也不会在一条线路失败后尝试其他线路。

## 2. 当前实际情况

下表以 `main` 的 `4ffc70c97` 为改造前基线。

| 环节 | 改造前行为 | 本次处理 |
| --- | --- | --- |
| 视频创建 | [JD 插件](../../plugins/seedance-link/plugin.js) 使用 `modelPolicy: configured`，允许管理员配置上游型号。普通创建按映射替换 `model` | 沿用 `jdcloud_modelark_v3`，无需为五个型号扩充视频路由或白名单 |
| 素材与素材组 | `jdcloud_ry_assets_v1` 固定发送 `?provider=ry`，`ProjectName` 已可配置 | 将固定值改为渠道参数，保留原有 Action、鉴权和 ID 语义 |
| 素材隔离 | [素材租户边界](../../model/channel_asset_tenant_boundary.go) 已检查地址、协议、项目和区域 | 将 Provider 纳入同一边界 |
| 任务号 | [ArkTaskID](../../model/task_modelark.go) 仅对 JD 的 `sdan-2.5-ry` 且创建 ID 以 `cgt-` 开头时返回 | 按统一的任务号语义处理，见第 3.4 节 |
| 公开模型目录 | JD 默认元数据覆盖管理员配置的型号，仅 `sdan-2.5-ry` 额外列出 `omni_reference_task_type=reference` | 区分请求透传、已核实的输入能力和各线路共有的输出字段 |

在旧版中，如果只改视频映射，保留 RY 素材协议，网关仍会在 RY 创建和查询素材，视频却可能提交给 TDAPI。
同一个 JD 账号不能证明两条线路可以互用素材。已有 HZ 示例中，视频型号后缀为 `hz`，素材参数为
`hz_std`，因此不能截取模型名后缀生成 Provider。

[既有 RY 核验](2026-12-11-京东云素材管理模式与方舟任务ID核验.md)已覆盖建组、素材引用生成、
任务号和尾帧。曾有素材详情的 `GroupId` 与建组返回值不同的样本。VY、TDAPI 的具体素材参数、
型号大小写和账号授权仍需在接入时核对。统一输出合同不等于这五个型号已经完成实测。

## 3. 优化方案

### 3.1 为什么不把五个新型号直接加到渠道 276

渠道 276 已有 RY 素材组。假设管理员只添加 TDAPI 视频映射，客户用新模型建组、上传图片和生成视频，
前三次调用就可能出现下列错配。

| 客户操作 | 只改渠道 276 的视频映射 | 独立配置 JD-TDAPI 渠道 |
| --- | --- | --- |
| 创建「商品图片」组 | RY 返回组号 A | TDAPI 返回组号 B |
| 在该组创建图片 | RY 在 A 组返回素材号 X | TDAPI 在 B 组返回素材号 Y |
| 引用图片生成视频 | TDAPI 收到 `asset://X`，可能无法读取 RY 素材 | TDAPI 收到同一素材域的 `asset://Y` |

A、B、X、Y 均为示意值。即使视频已受理，也不能证明跨线路素材可读。客户可能直到异步生成失败才发现错配。

**独立渠道直接复用现有隔离机制。** 每个渠道独立维护凭据、项目、默认素材组、匿名复用域
`reuse_scope`、启停状态和统计。混用多个 Provider 则要为同一渠道再维护多套默认组和复用域，
还需为每个模型增加素材路由规则。分渠道的代价是管理员要分别维护渠道和客户模型别名。
同一素材域内的多个型号可以共用一个渠道，接入本批五个型号通常只需新建 VY、TDAPI 两个渠道。

#### 渠道与模型映射

保留渠道 276 的 RY 业务。VY、TDAPI 分别新建 Seedance Link 渠道。同一 Provider 下，只有共享
账号授权、项目和素材域的型号才放在同一渠道。每个启用的客户模型仍只对应一个渠道。

| 渠道示例 | 客户模型示例 | 上游模型原值 | 素材 Provider |
| --- | --- | --- | --- |
| JD-RY（276） | `seedance-2-0-j`、`seedance-2-5-j` | `sdan-2.0-ry`、`sdan-2.5-ry` | `ry` |
| JD-HZ | `seedance-2-5-hz` | `sdan-2.5-hz` | `hz_std` |
| JD-VY | `seedance-2-0-vy` | `sdan-2.0-vy` | `vy`（待核对） |
| JD-VY | `seedance-2-5-vy` | `Sdan-2.5-vy` | `vy`（待核对） |
| JD-TDAPI | `seedance-2-0-td` | `sdan-2.0-tdapi` | `tdapi`（待核对） |
| JD-TDAPI | `seedance-2-5-td` | `sdan-2.5-tdapi` | `tdapi`（待核对） |
| JD-TDAPI | `seedance-2-5-flash-td` | `sdan-2.5-flash-tdapi` | `tdapi`（待核对） |

表中保留提供的 `Sdan-2.5-vy` 大写首字母。管理员按 JD 授权的准确型号填写，网关不转换大小写。
`model_mapping` 只转换客户模型名。视频继续使用 `POST /v1/task/contents/generations/tasks`，
不向视频请求追加素材专用的 `provider` 查询参数。

### 3.2 管理员渠道配置界面

下面是「编辑渠道 → 连接与模型」的界面示意，示例使用 JD-TDAPI。星号表示必填。
管理员只需要新增填写一个字段「素材 Provider」。原界面中的「Provider 项目」始终对应 `ProjectName`。

```text
连接与模型                      路由与映射

视频协议
┌────────────────────────────────────────────┐
│ JD Cloud ModelArk V3                     ▾ │
└────────────────────────────────────────────┘

Seedance 素材协议
┌────────────────────────────────────────────┐
│ 京东云上游素材库                         ▾ │
└────────────────────────────────────────────┘
  可切换为「本站托管素材库」

素材 Provider *
┌────────────────────────────────────────────┐
│ tdapi                                      │
└────────────────────────────────────────────┘
  填写 JD 提供的线路标识，可输入新值。
  例如 ry、hz_std。不要填写视频模型名。

Provider 项目（可选）
┌────────────────────────────────────────────┐
│                                            │
└────────────────────────────────────────────┘
  留空时不发送 ProjectName。

素材 URL 最短有效期（秒） *
┌────────────────────────────────────────────┐
│ 3600                                       │
└────────────────────────────────────────────┘

                         [ 取消 ]  [ 保存 ]
```

#### 切换模式时管理员会看到什么

| 操作 | 界面与保存结果 |
| --- | --- |
| 选择本站托管素材库 | 当前版本隐藏 JD 字段；接入视频图片适配后按下文保留并校验 |
| 选择京东云上游素材库 | 展示图中三个素材字段。Provider 可直接输入，常用值只作提示，新线路无需更新下拉枚举 |
| Provider 留空或全空白 | 在对应输入框提示「请填写京东云素材 Provider」，阻止保存。项目为空不报错 |
| 重新打开已保存渠道 | 回显实际 Provider 和项目。存量 RY 升级后显示 `ry`，原来留空的项目仍为空 |
| 修改已建立素材域的 Provider 或项目 | 显示变更前后值和默认组影响，按第 3.3 节确认。取消后原配置和默认组不变 |

#### 从表单到 JD 请求

素材和组 API 只在本站托管素材库与上游素材库间二选一。当前版本选 `none` 时隐藏并清理 JD 字段。
[统一素材库与视频生成素材适配方案](2026-12-12-Seedance统一素材库与视频生成素材适配方案.md)拟让 JD 视频在两种选择下都使用已登记的素材接口。
接入后两者均显示并保存下表字段，默认组和租户变更保护同步生效，公开素材库选择不变。
客户请求不得覆盖渠道选择、Provider 或项目。

| 管理字段 | 保存与发送规则 |
| --- | --- |
| 素材 Provider | 新增唯一业务配置 `asset_provider`，保存在渠道 `other_settings`。当前选择上游素材库时必填，接入上述视频适配后两种选择均必填。使用可输入的文本框，允许常用值提示，不限定固定枚举 |
| Provider 项目 | 复用 `asset_provider_project`。有值时发送 `ProjectName`，留空时省略。HZ 的 `customer01` 是既有配置示例，不作默认值 |
| 素材 URL 最短有效期 | 复用 `asset_min_url_ttl_seconds` 和既有校验 |

上图保存后，渠道 `other_settings` 中与本方案相关的字段如下。示例用于核对表单与代码，管理员无需编写 JSON。

```json
{
  "video_upstream_protocol": "jdcloud_modelark_v3",
  "asset_upstream_protocol": "jdcloud_assets_v1",
  "asset_provider": "tdapi",
  "asset_provider_project": "",
  "asset_min_url_ttl_seconds": 3600
}
```

| 线路示例 | 管理员填写的素材 Provider | 管理员填写的项目 | 创建素材的请求路径 | 请求体中的项目 |
| --- | --- | --- | --- | --- |
| RY | `ry` | 留空 | `/v1/asset/CreateAsset?provider=ry` | 省略 `ProjectName` |
| HZ | `hz_std` | `customer01` | `/v1/asset/CreateAsset?provider=hz_std` | `"ProjectName": "customer01"` |
| VY | `vy` | 留空 | `/v1/asset/CreateAsset?provider=vy` | 省略 `ProjectName` |
| TDAPI | `tdapi` | 留空 | `/v1/asset/CreateAsset?provider=tdapi` | 省略 `ProjectName` |

将 RY 专用协议推广为 `jdcloud_assets_v1`，共用渠道 Bearer 凭据。由现有适配器选择允许的 Action，
将 Provider 作为单个查询参数安全编码。空白配置在管理保存时拒绝，运行时配置缺失则停止调用，
不得默认为 RY。具体线路是否存在、账号是否获授权由 JD 判断。

```http
POST /v1/asset/{Action}?provider={已编码的渠道配置值}
```

建组、查组、创建素材、查询素材及管理员默认组操作均须使用同一配置。保留现有四项公开操作，
不新增素材列表、跨渠道查找或资源映射表。显式非空白组 ID 原值优先，未提供有效组号时沿用已有
默认组规则。JD 拒绝显式组号时不改用默认组。

### 3.3 租户切换与存量升级

管理员把已有素材域从 RY 切到 TDAPI 时，「替换素材租户」确认框展示变更值和影响。以下为示意。

```text
替换素材租户

素材 Provider       ry  →  tdapi
Provider 项目       留空（未变更）

保存后将清除本渠道的默认组配置，并更新素材复用域。
旧素材仍保存在原线路，切换后可能无法再用旧 ID 查询或生成。
已有视频任务继续按原线路执行。

                    [ 取消 ]  [ 确认替换并保存 ]
```

**真实切换 Provider** 时，前后端都将 `asset_provider` 纳入素材租户变更确认。复用
[渠道更新事务](../../model/channel_mutation.go)，未确认时拒绝变更。确认后清除本地旧默认组配置，
更新匿名 `reuse_scope`，保留上游资源。旧引用不自动迁移、不探测其他 Provider。历史任务继续按创建时
冻结的模型、连接、协议、凭据和计费事实执行。
管理员创建默认组时，JD 返回后才锁定当前渠道并核对素材租户边界。若等待期间已切换 Provider，
拒绝写入旧组号，避免覆盖新线路的默认组。远程请求期间不持有数据库锁。

**现有 RY 协议改名** 时，实际租户未变。插件激活时将 `jdcloud_ry_assets_v1` 一次性迁移为
`jdcloud_assets_v1` 与显式 `asset_provider=ry`，保留原项目、默认组、素材域身份及 `reuse_scope`。
不得通过模拟租户替换完成改名。迁移只处理原 RY 协议，重复执行不产生额外变化。

[配置转换](../../model/seedance_jd_asset_migration.go)和[插件激活检查](../../model/seedance_plugin_configuration.go)
处于同一事务，覆盖启用和停用的渠道。只转换协议标识及 Provider 字段。若配置在转换期间发生变化、
任一渠道与目标插件不兼容，整个事务回滚。只有 Provider 为 `ry` 的通用配置可以反向转换为旧 RY 协议。
存在 VY、TDAPI 等上游素材配置时，切回 RY 专用插件会失败，单纯停用这些渠道也不会绕过保护。
原插件仍保留用于冻结任务。生产升级和回滚应避免新旧宿主混用，先在目标数据库副本验证，再安排切换。

### 3.4 共同的请求与返回合同

沿用 [JD 视频透传与取消删除方案](2026-12-11-京东云视频协议透传与取消删除方案.md)。
所有 JD Provider 共用下列规则，客户模型别名不得影响结果。

#### 以 TDAPI 为例，从建组到取得成片

以下为示例请求流程，组号 B 和素材号 Y 沿用第 3.1 节的示例。每次素材操作都带同一个客户模型。
网关不保存客户的素材映射，调用方自行保存组号和素材引用。

```mermaid
sequenceDiagram
    participant C as 客户端
    participant G as 网关 · JD-TDAPI 渠道
    participant J as JD
    C->>G: 创建素材组
    G->>J: CreateAssetGroup?provider=tdapi
    J-->>G: Result.Id = B
    G-->>C: id = B
    C->>G: 创建图片，asset_group_id = B
    G->>J: CreateAsset?provider=tdapi，GroupId = B
    J-->>G: Result.Id = Y
    G-->>C: id = Y，reference = asset://Y
    loop 客户端查询素材，直到可用或失败
        C->>G: 查询素材 Y
        G->>J: GetAsset?provider=tdapi
        J-->>G: 素材状态和详情 GroupId
        G-->>C: 状态和原值 asset_group_id
    end
    opt 素材已可用
        C->>G: 创建 4 秒视频，引用 asset://Y，要求尾帧
        G->>J: model = sdan-2.5-tdapi，保留 asset://Y
        J-->>G: 创建任务号
        G-->>C: 网关 id 及已核实的 ark_task_id
        loop 网关主动轮询至终态
            G->>J: 按冻结的上游任务号查询
            J-->>G: 状态、结果和用量
        end
        C->>G: 使用网关 id 查询
        G-->>C: 成功时返回成片、可用尾帧和用量
    end
```

客户向 `POST /api/v3/contents/generations/tasks` 提交的示例正文如下。

```json
{
  "model": "seedance-2-5-td",
  "content": [
    {"type": "text", "text": "镜头缓慢向前推进"},
    {"type": "image_url", "role": "reference_image", "image_url": {"url": "asset://Y"}}
  ],
  "duration": 4,
  "resolution": "480p",
  "seed": 0,
  "generate_audio": true,
  "watermark": false,
  "return_last_frame": true
}
```

对这笔普通创建，网关向 `POST /v1/task/contents/generations/tasks` 提交时，业务正文只需替换模型名。

```diff
- "model": "seedance-2-5-td"
+ "model": "sdan-2.5-tdapi"
```

引用仍为 `asset://Y`，显式的 `0` 和 `false` 保留。视频请求的 URL 和正文均不增加素材 Provider 或项目。

#### 客户关心的五项返回值

| 对照项 | 客户可观察的行为 |
| --- | --- |
| 素材 ID | 创建和查询保留 JD `Result.Id` 原值，`asset://` 引用保留 ID 首尾空白。必需 ID 缺失、类型错误或全空白按上游响应异常处理 |
| 素材组 ID | 建组和查组保留组的 `Result.Id`。素材详情的 `Result.GroupId` 单独按原值返回为 `asset_group_id`，不覆盖建组号，不强制相等 |
| 任务 ID | 创建、单查、列表以网关 `id` 供授权操作。已确认的字节创建号通过 `ark_task_id` 返回。轮询中的字符串 `upstream_task_id` 独立原值返回，缺失时省略 |
| 结果视频 URL | 对 `content.video_url` 应用已有官方来源与有效期规则。确认属于方舟或 BytePlus 的有效地址原样交付，跳过 OSS 上传 |
| 尾帧图 URL | `return_last_frame=true` 时核对 `content.last_frame_url`。独立判断来源，适用与成片相同的规则。两个部件的非官方地址分别走 OSS |

例如，若建组返回 B，上传时使用 B，查询素材 Y 的详情却显示组号 D，客户继续用 B 管理原组，
用 `asset://Y` 生成视频。网关在详情中如实显示 D，不替客户将 B 改为 D。

#### 网关任务号与字节任务号分别用于什么

| 字段 | 来源 | 客户如何使用 |
| --- | --- | --- |
| `id` | 网关创建的 `task_…` | 查询、列表筛选、取消、删除、下载均使用该值 |
| `ark_task_id` | 确认为字节任务号的 JD 创建响应顶层 `id` | 与字节任务核对，无需等待首次轮询 |
| `upstream_task_id` | JD 查询响应的同名字符串字段 | 有值时按原值核对，缺失时省略，不用其他 ID 填补 |

根据业务方转述的 JD 确认，所有 JD Seedance 线路创建响应顶层 `id` 的 `cgt-` 值均为字节任务号。
网关统一按任务创建时冻结的 `jdcloud_modelark_v3` 及创建号前缀判断，覆盖客户别名、Flash 和已有任务。
缺少该前缀或协议不符时省略 `ark_task_id`。此规则不依赖当前渠道、素材 Provider 或查询响应中的其他编号。

#### 已发布参数和任务操作

- 保留显式 `seed=0`、`false`、顶层 `tools` 和已发布的 JD 扩展 `bitrate_mode` 的原有透传规则。
  单查与列表按上游实际返回处理 `seed`、`tools`、`execution_expires_after`、`output_format`，
  未返回的可选字段不从请求补造。创建与删除继续转发当次 `Trace-Id`。
- 合法的 `omni_reference_task_type` 继续交给 JD 判断。已核实共用的输入能力可归入 JD 默认元数据，
  不从输出结构推断全部型号均接受 `edit`、`extend` 或任意分辨率。
- 单查、列表及后台轮询沿用现有职责。取消和删除交由 JD 裁决，删除后查不到任务不能单独触发退款。
  官方地址的交付细节沿用[结果交付架构](../20-architecture/Link视频结果OSS托管交付架构.md)。

### 3.5 统一定价、计费和对账

管理员在现有模型定价和合同入口维护价格及授权。所有线路采用相同定价与计费规则，均读取现有
价格配置。Provider、型号后缀和 Flash 名称不参与定价判断。无需新增价格字段、计费公式或账本。

统一读取 `usage.completion_tokens`、`usage.total_tokens` 及实际返回的 `usage.tool_usage.web_search`。
预扣估算和最终结算分开核对。相同价格、合同、计价档位与实际计费用量下，各线路应得到相同结算金额。
每笔任务以冻结的计价事实为准，核对预扣、差额退补、使用日志和客户账单，避免使用当前价格反推历史费用。
详见[异步任务与计费事实架构](../20-architecture/账单计费-异步任务与计费事实架构.md)。

## 4. 最小改动与验收

| 位置 | 已实现的改动 |
| --- | --- |
| Seedance 插件、宿主协议注册和 relaykit DTO | 通用化 JD 素材协议，新增渠道字段，保持视频协议和已有定价入口不变 |
| [素材服务](../../service/asset_service.go)与[插件适配器](../../relay/channel/task/seedance/assets/plugin_adapter.go) | 仅转交渠道 Provider 和项目，将 RY 的 ID 原值规则应用到 JD 通用协议 |
| 渠道管理前后端 | 字段显示、保存、回显、复制、模式切换及素材租户变更确认。中英文文案同步 |
| Task 对外响应 | 只调整已核实的 JD 创建号判断，创建、单查、列表继续共用现有投影 |

不新增 ChannelType、视频路由、任务表或跨渠道重试。共享文件只保留必要接线，JD 转换放在专用适配器，
减少后续同步原生代码的冲突。Vidu 原有渠道配置、素材模式、生成和计费保持不变。

### 4.1 本地验证结果

| 验证范围 | 已核对的行为 |
| --- | --- |
| 模拟 JD 的四项素材操作和 4 秒创建 | RY、HZ、五个新型号及自定义线路均按配置发送单个 `provider` 参数。覆盖大小写、特殊字符、可选项目、ID 首尾空白、详情组号差异、同一素材引用进入视频请求 |
| 默认组与多媒体 | 管理员默认组与 PNG、MP4、MP3、WAV 来源 URL 使用相同的 Provider 和项目。缺失 Provider 时停止调用。模拟测试只验证出站字段，不证明 JD 已下载、解码或审核素材 |
| 任务号与隔离 | Flash 客户别名的创建、单查、列表保留网关号和相同字节号，独立返回轮询扩展。非 JD 和非 `cgt-` 编号保持省略 |
| SQLite 隔离库 | 使用仓库基线的 1.8.4 原始插件与新版验证重复升级、RY 回滚、拒绝不兼容降级、默认组与匿名复用域保留。主动更换 Provider 需确认，确认后重建复用域并清除默认组配置 |
| 渠道管理前端 | 渠道目录 63 个测试文件、567 项通过，覆盖 Provider 必填、项目可选、配置回显、切回托管清理、替换确认和现有 Vidu 配置。类型检查和生产构建通过 |

共享代码仅在渠道配置、插件激活、素材适配器入参、租户边界与任务响应处接线。
旧 RY 协议保留给历史插件，当前插件只声明上游素材库及本站托管素材库。同步上游代码时重点复核
`ChannelOtherSettings`、插件发布事务与素材服务构造参数。未改变原生路由、定价、轮询或账本。

### 4.2 复验清单与待完成的真实验收

以下真实请求和对账仍需具备 JD 对应线路授权。模拟结果不代表生产已发布。

1. **配置与迁移回归**。覆盖 RY、HZ、VY、TDAPI 和未预登记的合法 Provider 值，验证项目留空与有值、
   查询参数编码、模式切换、默认组、租户替换确认、旧 RY 升级及回滚。验证其他渠道未收到 JD 参数。
2. **素材联测**。VY、TDAPI 各建组并查组，分别创建、查询 PNG、MP4、MP3、WAV，记录每种格式的
   受理与可用状态。逐值比对组号、素材号、详情组号及实际用于生成的 `asset://` 引用。
3. **五型号联测**。每个型号通过网关提交 4 秒任务，优先 480p，引用同线路素材并请求尾帧。
   覆盖 `seed=0`、`generate_audio=true`、`watermark=false`、`omni_reference_task_type=reference`、
   `bitrate_mode=high` 和 `tools`。区分 JD 接受请求、实际回显和字段生效三种证据。
4. **返回与资金核对**。按同一任务比对客户请求、JD 创建与轮询、网关创建与单查及列表，核对上述五项、
   用量、官方地址零转存、最终结算、余额变化、日志和账单。补测创建拒绝、异步失败、删除后查无任务。
   原始证据遵守[硬约束第 6 节](../00-context/硬约束.md)，方案和普通日志只保留脱敏结论。
5. **回归与发布**。覆盖现有 RY 渠道、客户别名和 Vidu 两种存量托管配置。涉及 relaykit 时独立执行
   `cd relaykit && GOWORK=off go build ./...`。记录自动化测试、真实渠道联测和生产验收各自结果。

## 5. 管理员如何接入下一条线路

1. 向 JD 核对授权型号、素材 Provider 准确值、项目要求及可共享的素材域。
2. 为该线路新建独立 Seedance Link 渠道，填写 JD 连接信息，选择 JD Cloud ModelArk V3。
3. 在「路由与映射」配置客户模型及准确的上游型号，确认客户模型未在其他渠道启用。
4. 按第 3.2 节选择素材模式。使用 JD 上游库时填写 Provider 和项目，保存后复查回显。
   需要省略客户组号时，由管理员在已保存的渠道中手动创建或复用默认组。
5. 在现有定价和合同入口配置价格与模型授权，按第 4 节联测素材、生成、返回字段、日志与账单。
   验收通过后再开放客户使用。

当接口协议和计费规则保持一致时，仅新增 Provider 名称无需再发布适配器。
