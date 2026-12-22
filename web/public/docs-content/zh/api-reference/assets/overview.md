---
page-id: assets-lifecycle
kind: api-reference
last-verified: 2026-12-22
operations:
  - listAssets
  - listAssetGroups
  - createAsset
  - getAsset
  - updateAsset
  - deleteAsset
  - createAssetGroup
  - getAssetGroup
---

# 素材与素材组

托管素材库按账号共享，统一接收图片、MP3、WAV 和 MP4。创建时填入当前 API Key 有权使用的客户模型 ID
作为 `model`。托管入库按同一套文件规则校验，与所填模型无关。同账号下，不同 API Key 和新加入的
Seedance 模型都可复用已有托管素材，无需重新上传。

提交视频生成时，才按目标模型校验媒体类型、角色、数量、组合和规格。例如，MP3 可以先入库，
但只能在支持参考音频的模型请求中使用，并须满足该模型的组合规则。

## 选择素材库

| 保存位置 | 创建与管理 | 模型字段 | 模型详情 |
| --- | --- | --- | --- |
| 本站托管库 | `/v1/assets` 和 `/v1/asset-groups` | `model` | `api.assets` |
| 上游素材库 | `POST /?Action=...&Version=2024-01-01` | JSON 正文的 `Model` | `api.upstream_assets` |

同一个模型可同时使用两个库。所有入口使用平台 Bearer 密钥。请保存素材库、模型、资源 ID 和返回的引用。
查询、更新、删除和使用组 ID 时沿用原库。网关不会根据 ID 切换库，两类库均支持素材列表和素材组列表。

**已有客户迁移**　此前通过 REST 创建的上游素材和组仍在原上游。未登记归属的旧 ID 无法通过本站管理，
仅换用 Action 不能认领旧资源。原托管素材和组继续走 REST。未开通上游库的模型调用 Action 会返回 `422 unsupported_asset_operation`。
新版本不会自动迁移素材，切换前请先确认存量客户端的写入目标。

## 调用前读取模型能力

调用 `GET /v1/models/{customer_model}`。分别检查要使用的库。缺少上游合同表示模型未开通该库。

| 字段                           | 用途                                                                                        |
| ------------------------------ | ------------------------------------------------------------------------------------------- |
| `management_mode`              | `upstream_user_scoped` 为上游素材管理模式，`platform_hosted` 为平台托管模式                     |
| `supported`                    | `false` 表示该素材合同不可用                                                      |
| `operations[]`                 | 每个创建、查询、更新、删除、素材组和认证操作是否支持，以及对应方法与路径                    |
| `verification.redirect` | 可选。真人认证完成后的回跳规则，见下文 |
| `media[]`                      | 支持的 `kind`、`media_type` 组合，对应创建请求的 `asset_kind`、`media_type` 及 `asset_group_requirement`                          |
| `creation.required_fields`     | 所选素材合同要求的创建字段                                                            |
| `creation.name_max_characters` | `name` 最大字符数，当前公共上限为 `64`                                                      |
| `creation.source.accepted_content_types` | 按媒体类型列出平台校验的源文件 MIME，字段存在时按该清单提交 |
| `creation.source`              | URL 协议、端口、最大长度、最短剩余有效期、MIME、编码大小、`max_pixels` 像素上限和重定向限制 |
| `reuse_scope`                  | 代理素材复用域；两个非空值完全相同时才可尝试跨模型复用                                    |

`asset_group_requirement=optional` 表示可省略组；`required` 表示该素材类型必须提供专用组；
`unsupported` 表示普通组不参与该模型履约，省略组即可创建，不能把这个值理解成素材创建也不支持。

## 上游素材库

每次调用都要在 JSON 正文中填写 `Model`，使用已获授权的客户模型 ID。只接受下表列出的字段，区分大小写，
除分页参数为整数，其余值均为字符串。使用平台密钥，无需官方 SDK 签名。网关按模型权限和渠道协议处理请求，调用方不能指定项目或线路。

```bash
curl "{{SITE_BASE_URL}}/?Action=CreateAssetGroup&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{"Model":"{{MODEL_ID_PLACEHOLDER}}","Name":"product-images","Description":"商品图片","GroupType":"AIGC"}'
```

| Action | 除 `Model` 外的必填字段 | 可选字段 | 成功结果 |
| --- | --- | --- | --- |
| `CreateAssetGroup` | `Name` | `Description`、`GroupType`（仅 `AIGC`） | `Result.Id` 为组 ID |
| `ListAssetGroups` | 无 | `PageNumber`、`PageSize`、`Name`、`GroupType` | `Result.Items`、`TotalCount`、`PageNumber`、`PageSize` |
| `GetAssetGroup` | `Id` | 无 | `Result.Id` 为查到的组 ID |
| `CreateAsset` | `Name`、`URL`、`AssetType`（`Image`、`Audio` 或 `Video`） | `GroupId`、`AssetKind` | `Result.Id` 为素材 ID |
| `ListAssets` | 无 | `PageNumber`、`PageSize`、`Name`、`GroupId`、`AssetType`、`Status` | `Result.Items`、`TotalCount`、`PageNumber`、`PageSize` |
| `GetAsset` | `Id` | 无 | `Result.Status`，可用时返回 `GroupId` 和 `Reference` |
| `UpdateAsset` | `Id`、`Name` | 无 | `Result.Id` |
| `DeleteAsset` | `Id` | 无 | `Result` 为空对象 |
| `CreateVisualValidateSession` | 按回跳规则填写 `CallbackURL` | 见下方真人认证 | `Result.BytedToken`、`Result.H5Link`，可选 `ExpiresAt` |
| `GetVisualValidateResult` | `BytedToken` | 无 | `Result.Status`，认证成功时返回 `GroupId` |

操作以 `api.upstream_assets.operations[].supported` 为准。成功返回 HTTP 200，失败查看 `ResponseMetadata.Error.Code`、
`Message` 和 `ResponseMetadata.RequestId`。请求超时后请核实原操作结果，避免重复创建或删除。

```bash
curl "{{SITE_BASE_URL}}/?Action=CreateAsset&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{"Model":"{{MODEL_ID_PLACEHOLDER}}","Name":"商品正面图","AssetType":"Image","GroupId":"example-group-id","URL":"https://example.com/product.png"}'
```

素材和组名称去除首尾空白后须为 1 到 64 个字符，组说明最多 300 个字符。普通素材可省略 `AssetKind` 或填写 `General`。按模型合同，省略或留空 `GroupId` 时使用默认组或不发送组号。
需要自定义组时填写原组 ID。请确保公网 HTTPS 地址满足 `creation.source` 的媒体限制和最短有效期，
有效期由调用方保障。网关不会在两个库之间复制或探测素材。

```bash
curl "{{SITE_BASE_URL}}/?Action=GetAsset&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{"Model":"{{MODEL_ID_PLACEHOLDER}}","Id":"example-asset-id"}'
```

`Processing` 时稍后单查，`Failed` 时停止查询。`Active` 时使用 `Result.Reference` 生成视频。
查询返回的 ID 和组 ID 可能与创建时不同。只展示本人已登记的组 ID。管理时保留创建返回的 `Id`，视频使用单查返回的 `Reference`，请勿自行拼接引用。

## 平台托管素材

使用本站 REST 时，可直接创建素材，再使用返回的 `reference` 生成视频。
如需分组，先创建普通素材组，并在创建素材时传入当前账号下的组 ID。同一账号的 API Key 共享素材与素材组。

- 托管库统一接受 JPEG、PNG、WebP、BMP、TIFF、GIF、MP3、WAV 和 MP4。源地址须为当次可读的公开 HTTPS URL，
  可以带临时签名。创建返回 `ready` 后，源 URL 过期不影响托管素材。
- 创建校验媒体格式和 MIME，图片另验证解码内容。编码文件最大 100 MiB，图片最大 13,107,200 像素。
  具体限制以 `creation.source` 为准。格式或 MIME 校验失败时返回 `400 invalid_request`。
  当前素材合同不支持的 `asset_kind` 与 `media_type` 组合返回 `422 unsupported_asset_type`。
- 图片、音频和视频的 reference 分别放入 `image_url.url`、`audio_url.url` 和 `video_url.url`。无效、
  已删除、跨账号或类型与槽位不匹配的托管引用在预扣前返回 `400 invalid_video_parameter`。
  托管存储、对象或签名不可用时，视频创建返回 `503 internal_error`，此时尚未预扣。
- 删除后不能在新任务中使用该素材。已受理的任务可继续执行。
- 生成请求可按目标模型支持的组合混用直接 URL 和托管引用。

## 创建素材

`POST /v1/assets` · `application/json`

```bash
curl "{{OPENAI_BASE_URL}}/assets" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "商品参考图",
    "management_mode": "platform_hosted",
    "asset_kind": "general",
    "media_type": "image",
    "model": "{{MODEL_ID_PLACEHOLDER}}",
    "source": {
      "type": "url",
      "url": "https://example.com/product.png"
    }
  }'
```

创建托管音频或视频时，将示例中的 `media_type` 分别改为 `audio` 或 `video`，并换成对应的 MP3、WAV 音频或 MP4 视频源地址。

### 创建请求参数

| 字段 | 要求 |
| --- | --- |
| `model` | 必填，客户模型 ID |
| `name` | 必填，去除首尾空白后非空，最多 64 个字符 |
| `asset_kind` | 必填，`general` |
| `media_type` | 必填，`image`、`video` 或 `audio` |
| `management_mode` | 可选，仅接受 `platform_hosted` |
| `asset_group_id` | 可选，本站同账号的组 ID，留空时不分组 |
| `source.type` | 必填，`url` |
| `source.url` | 必填，复制时有效的公网 HTTPS URL，端口 443，不带用户名、密码或片段 |

### 创建成功响应

HTTP `201`：

```json
{
  "object": "asset",
  "id": "example-asset-id",
  "model": "customer-model-name",
  "reference": "asset://example-reference-id",
  "status": "ready"
}
```

| 字段         | 类型   | 是否总是存在 | 说明                                                                 |
| ------------ | ------ | ------------ | -------------------------------------------------------------------- |
| `object`     | string | 是           | 固定为 `asset`                                                       |
| `id` | string | 是 | 本站素材 ID，用于查询和删除 |
| `model` | string | 是 | 当前模型 |
| `reference` | string | 是 | 视频生成使用的完整引用 |
| `status` | string | 是 | 复制成功后为 `ready` |

## 分页列出素材

同一账号的不同密钥可共享素材，每把密钥仍须有对应模型的权限。两类列表都从第 1 页开始，默认每页 20 条，最多 100 条，按创建时间倒序。名称按子串筛选，多个条件同时生效。列表不含已删除素材。

**本站托管库**

```bash
curl '{{SITE_BASE_URL}}/v1/assets?model={{MODEL_ID_PLACEHOLDER}}&page=1&page_size=20&media_type=image' \
  -H 'Authorization: Bearer {{API_KEY_PLACEHOLDER}}'
```

可选筛选参数为 `name`、`asset_group_id`、`media_type` 和 `status`。返回 `data`、`page`、`page_size` 和 `total`。每条包含 `id`、`name`、`media_type`、`status`、`created_at`、`reference`，有组时另含 `asset_group_id`。

**上游库**

```bash
curl '{{SITE_BASE_URL}}/?Action=ListAssets&Version=2024-01-01' \
  -H 'Authorization: Bearer {{API_KEY_PLACEHOLDER}}' \
  -H 'Content-Type: application/json' \
  -d '{"Model":"{{MODEL_ID_PLACEHOLDER}}","PageNumber":1,"PageSize":20,"AssetType":"Image"}'
```

`Result.Items` 仅列出当前账号在所选模型对应素材域内通过 `CreateAsset` 成功登记的素材。每条含 `Id`、`Name`、`AssetType`、`Status`、`CreatedAt`，显式指定组时可含 `GroupId`。`Status` 可按 `Processing`、`Active`、`Failed` 筛选。`Result.TotalCount` 为筛选后的总数。

列表显示本站最近记录的状态，不会实时向上游轮询。用 `GetAsset` 刷新状态并获取可用引用。未认领的旧 ID、跨账号、跨素材域或已删除的 ID 不可单查、更新或删除，统一返回 `404 asset_not_found`。视频请求中临时创建的图片不会加入列表。视频中的上游素材引用也须匹配账号、素材域和媒体类型。

## 查询素材

`GET /v1/assets/{asset_id}?model={customer_model}`

```bash
curl "{{OPENAI_BASE_URL}}/assets/example-asset-id?model={{MODEL_ID_PLACEHOLDER}}" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

| 参数       | 位置  | 必填 | 说明                                     |
| ---------- | ----- | ---- | ---------------------------------------- |
| `asset_id` | path  | 是   | 创建响应的 `id`，原样 URL 编码后放入路径 |
| `model`    | query | 是   | 当前 Key 可访问的模型 ID |

HTTP `200` 返回与创建相同的 `Asset` 对象。

## 更新素材名称

托管素材暂不支持改名，`PATCH /v1/assets/{asset_id}` 返回 `422 unsupported_asset_operation`。
上游素材可按模型能力使用 `UpdateAsset`。

## 删除素材

`DELETE /v1/assets/{asset_id}?model={customer_model}`

```bash
curl -X DELETE "{{OPENAI_BASE_URL}}/assets/example-asset-id?model={{MODEL_ID_PLACEHOLDER}}" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

成功返回 HTTP `204 No Content`。删除结果不明确时，保留请求 ID 核查，暂停自动重试。

## 可选：创建普通素材组

需要自定义分组时，先创建组，再将返回的 ID 作为 `asset_group_id` 提交。

`POST /v1/asset-groups` · `application/json`

```bash
curl "{{OPENAI_BASE_URL}}/asset-groups" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "产品素材",
    "description": "用于产品演示视频",
    "group_kind": "general",
    "management_mode": "platform_hosted",
    "model": "{{MODEL_ID_PLACEHOLDER}}"
  }'
```

### 素材组请求参数

| 字段           | 类型   | 必填     | 取值与说明                                                                        |
| -------------- | ------ | -------- | --------------------------------------------------------------------------------- |
| `name`         | string | 是       | 素材组名称；最多 `64` 个字符；`aigctokenaigeneral` 为系统保留名称，调用方不得创建 |
| `description`  | string | 否       | 素材组说明；最多 `300` 个字符                                                     |
| `management_mode` | string | 否 | 托管模式的普通组可传 `platform_hosted` |
| `group_kind` | string | 是 | `general` |
| `model` | string | 是 | 客户模型名 |

### 普通素材组响应

HTTP `201`：

```json
{
  "object": "asset_group",
  "id": "example-group-id",
  "model": "customer-model-name",
  "status": "ready"
}
```

| 字段     | 类型   | 说明                                                                         |
| -------- | ------ | ---------------------------------------------------------------------------- |
| `object` | string | 普通组固定为 `asset_group`                                                   |
| `id`     | string | 素材组的不透明 ID；业务需要自定义分组时可把它放入普通素材的 `asset_group_id` |
| `model`  | string | 创建素材组时使用的客户模型名                                                 |
| `status` | string | `processing`、`ready` 或 `failed`                                            |

## 分页列出素材组

**本站托管库**按账号列出普通组。支持 `page`、`page_size`、`name` 和 `group_kind=general`。

```bash
curl "{{SITE_BASE_URL}}/v1/asset-groups?model={{MODEL_ID_PLACEHOLDER}}&page=1&page_size=20" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

返回 `data`、`page`、`page_size` 和 `total`。每条含 `id`、`name`、`group_kind`、`created_at`，有描述时含 `description`。

**上游素材库**只列出当前账号在所选模型素材域内登记的组。`GroupType` 可选 `AIGC` 或 `RealPerson`，省略时列出两种组。

```bash
curl "{{SITE_BASE_URL}}/?Action=ListAssetGroups&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{"Model":"{{MODEL_ID_PLACEHOLDER}}","PageNumber":1,"PageSize":20,"GroupType":"AIGC"}'
```

`Result.Items` 每条含 `Id`、`Name`、`Description`、`GroupType` 和 `CreatedAt`。两种列表均支持按名称子串筛选，从第 1 页开始，默认每页 20 条，最多 100 条。列表不包含渠道默认组和未完成的认证会话。

普通组创建成功后登记。真人组在发起账号查询认证结果成功后登记。上游组单查、认证结果查询和使用组创建素材均要求同账号、同素材域。普通素材和真人素材须使用各自类型的组。跨账号、跨域、类型不符或未登记的历史组及会话返回 `404 asset_not_found`，不会自动认领或改用默认组。

## 查询素材组或认证结果

本站普通组使用 `GET /v1/asset-groups/{group_id}?model={customer_model}`，成功返回 HTTP 200。
上游普通组使用 `GetAssetGroup`。查询真人认证结果使用 `GetVisualValidateResult`。

## 创建真人认证会话

仅支持已开通真人认证的上游库。先核对 `api.upstream_assets.operations` 中的会话创建和认证查询能力，
再确认 `media` 中有目标 `real_person` 媒体。

1. 使用 `CreateVisualValidateSession` 传入 `Model`。`verification.redirect=required` 时须传 HTTPS `CallbackURL`。
   `unsupported` 时省略该值，传入合法地址也不会回跳。未声明时请保留手动确认入口。
2. 保存 `Result.BytedToken`，向本人展示 `Result.H5Link`。会话凭证和认证链接不得写进日志。可选的
   `ExpiresAt` 是入口有效期（Unix 秒），不能用它判定认证结果。
3. 回跳或本人确认完成后，使用原 `Model`、`BytedToken` 调用 `GetVisualValidateResult`。
   `Processing` 可稍后再查，`Failed` 停止。仅 `Active` 且 `GroupId` 非空时可继续。
4. 每份真人素材使用 `CreateAsset`，显式传 `AssetKind=RealPerson` 和认证返回的 `GroupId`。
   逐项使用 `GetAsset` 获取审核状态及引用，认证成功不能代替素材审核。

## 在视频请求中引用素材

素材 ready 且返回 `reference` 后，可把该值放入 ModelArk V3 对应媒体项：

```json
{
  "type": "image_url",
  "image_url": { "url": "asset://example-reference-id" },
  "role": "reference_image"
}
```

提交前按目标模型检查媒体类型、角色和组合。上游素材必须属于当前账号和目标模型使用的素材域。使用单查返回的完整 `Result.Reference` 生成视频，管理操作继续使用创建时的 ID。
未登记的历史引用、已删除素材、跨账号、跨域或媒体类型不符的引用会在预扣前返回 `400 invalid_video_parameter`。
如果历史素材没有归属记录，请在当前账号和目标模型下重新创建。

以下示例使用支持 `reference_image`、5 秒、`720p` 和 `16:9` 的 Seedance 模型。使用 H3 或其他模型时，
按该模型的 `api.video.creation` 调整参数。

```bash
curl "{{SITE_BASE_URL}}/api/v3/contents/generations/tasks" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "{{MODEL_ID_PLACEHOLDER}}",
    "content": [
      {"type": "text", "text": "保持商品外观，镜头缓慢环绕展示"},
      {
        "type": "image_url",
        "role": "reference_image",
        "image_url": {"url": "asset://example-reference-id"}
      }
    ],
    "duration": 5,
    "resolution": "720p",
    "ratio": "16:9"
  }'
```

将示例引用完整替换为本站 `reference` 或上游 `Result.Reference`，不要从 `id` 自行拼接。时长、分辨率、画幅仍按模型
合同取值。创建成功保存视频任务 `id`，随后按[ModelArk V3 视频](api-reference/videos/modelark)查询与下载。

同账号 API Key 共享托管素材，但不共享视频或图片任务；不要把素材共享规则套用到任务查询。

## 状态处理

本站素材创建成功即可使用。上游素材按原模型和创建 ID 单查，处理完成后保存完整引用。
创建不支持幂等键，超时后请核查原请求，重复 POST 可能创建多个素材。

## 错误响应

REST 使用以下错误结构，Action 的错误码位于 `ResponseMetadata.Error.Code`。

```json
{
  "error": {
    "message": "asset operation is not supported by this model",
    "type": "asset_error",
    "code": "unsupported_asset_operation",
    "request_id": "req-placeholder"
  }
}
```

| HTTP 状态 | `error.code`                         | 含义与处理                                                                             |
| --------- | ------------------------------------ | -------------------------------------------------------------------------------------- |
| `400`     | `invalid_request`                    | JSON、必填字段、名称、URL、有效期或参数组合无效；修正后再请求                          |
| `400` | `verification_session_unavailable` | 停止自动查询，保留原会话，待本人完成后再查。不能据此断定已过期或人脸不匹配 |
| `400`     | `reserved_asset_group_name`          | 普通调用方试图创建系统保留素材组名称；改用其它业务名称                                 |
| `404`     | `model_not_found`                    | 客户模型不存在；重新读取模型目录                                                       |
| `404`     | `asset_not_found`                    | 素材或素材组不存在，或当前账号无权访问该资源                                                 |
| `409`     | `default_asset_group_not_configured` | 当前模型的默认素材组未配置；联系管理员完成配置，或按业务需要使用已创建的合法组 ID      |
| `422`     | `unsupported_asset_type`             | 所选素材合同不支持该 `asset_kind + media_type` 组合                                        |
| `422`     | `unsupported_asset_operation`        | 当前模型未发布该素材或素材组操作                                                       |
| `429` | `rate_limit_exceeded` | 认证请求受限。若有 `Retry-After`，等待指定秒数再操作。查询沿用原会话，不自动创建新会话 |
| `502`     | `asset_upstream_error`               | 素材服务操作失败、返回无效结果，或托管存储操作失败                                  |
| `503`     | `asset_upstream_unavailable`         | 素材服务、凭据或托管存储暂不可用；保留请求 ID 后联系管理员                                       |
| `500`     | `internal_error`                     | 平台内部错误；不要依赖错误文本判断素材是否已创建                                       |
