---
page-id: assets-lifecycle
kind: api-reference
last-verified: 2026-12-24
operations:
  - listAssets
  - listAssetGroups
  - createAsset
  - getAsset
  - deleteAsset
  - createAssetGroup
  - getAssetGroup
---

# 素材与素材组

要在多个视频中复用同一张图片，可以先在[平台托管库](#平台托管素材)创建素材，再把响应中的 `reference` 原样放进视频请求。需要使用模型提供的素材库或真人认证时，选择[上游素材库](#上游素材库)，用 `GetAsset` 查询，等状态变为 `Active` 后使用 `Result.Reference`。

**管理素材用创建时的 ID，生成视频用完整引用，查看内容用临时预览链接。**

## 选择素材库

| 操作 | 平台托管库 · REST | 上游素材库 · Action |
| --- | --- | --- |
| 创建普通组 | [POST /v1/asset-groups](#创建普通素材组) | [CreateAssetGroup](#createassetgroup-创建普通组) |
| 查询组 | [GET /v1/asset-groups/{group_id}](#查询素材组) | [GetAssetGroup](#getassetgroup-查询素材组) |
| 素材组列表 | [GET /v1/asset-groups](#分页列出素材组) | [ListAssetGroups](#listassetgroups-列出素材组) |
| 创建素材 | [POST /v1/assets](#创建素材) | [CreateAsset](#createasset-创建素材) |
| 查询素材 | [GET /v1/assets/{asset_id}](#查询素材) | [GetAsset](#getasset-查询素材) |
| 素材列表 | [GET /v1/assets](#分页列出素材) | [ListAssets](#listassets-列出素材) |
| 删除托管素材 | [DELETE /v1/assets/{asset_id}](#删除素材) | — |
| 真人认证 | — | [创建会话](#createvisualvalidatesession-创建认证会话)、[查询结果](#getvisualvalidateresult-查询认证结果) |

一个模型可以同时使用两个库，请记录创建时选择的库、模型和 ID。组 ID 和素材 ID 只能在所属库使用。

### 调用前读取模型能力

以下 cURL 示例使用平台 API 密钥。请替换密钥、模型、示例 ID 和媒体地址。`example.com` 仅表示地址格式。路径和查询参数中的 ID 按原值进行 URL 编码。删除示例会实际删除指定素材，请只使用测试资源。

先用当前密钥查询 `GET /v1/models/{customer_model}`。

```bash
curl "{{SITE_BASE_URL}}/v1/models/{{MODEL_ID_PLACEHOLDER}}" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

| 查看模型详情中的字段 | 如何使用 |
| --- | --- |
| `api.assets`、`api.upstream_assets` | 分别对应托管库和上游库。未返回对应字段或 `supported=false` 时，该库不可用 |
| `management_mode` | 托管为 `platform_hosted`，上游为 `upstream_user_scoped` |
| `operations[]` | 按操作检查 `supported`、请求方法和路径 |
| `media[]` | 核对 `kind`、`media_type` 组合及 `asset_group_requirement`。`optional` 可省略组，`required` 必须传专用组，`unsupported` 表示该模型不使用普通组 |
| `creation.required_fields`、`creation.name_max_characters` | 创建必填项和名称长度限制 |
| `creation.source` | 查看 HTTPS 地址长度、最短剩余有效期、`accepted_content_types`、文件大小、`max_pixels` 和重定向限制 |
| `reuse_scope` | 两个模型的值均非空且相同时，才可尝试跨模型复用上游素材 |
| `verification.redirect` | 真人认证是否要求回跳地址 |

**共享范围**　同一平台账号的不同密钥可以共享素材和组，每把密钥仍须有相应模型权限。上游库还按模型对应的素材域隔离。视频和图片任务不随素材一起共享。已有托管资源继续使用 REST。此前通过 REST 创建但未登记归属的上游资源不能通过切换接口认领，需在当前账号下重新创建。

### 分页与时间字段

两类列表从第 1 页开始，默认每页 20 条，最多 100 条。名称支持子串匹配，多个筛选条件同时生效。总数只统计当前账号可见且符合条件的记录。无匹配项时返回空数组和总数 `0`。托管库按登记时间倒序排列。上游库支持[筛选、排序与分页](#上游列表通用参数)。

| 托管库 | 上游库 | 含义 |
| --- | --- | --- |
| `project_name` | `ProjectName` | 平台逻辑项目，当前为 `default`，无需在请求中指定 |
| `created_at` | `CreatedAt` | 列表中的平台登记时间。托管库返回 Unix 秒级时间戳，上游库返回 UTC RFC 3339 字符串，例如 `2026-12-23T03:35:42Z` |
| `create_time` | `CreateTime` | 资源创建时间，UTC RFC 3339 字符串，可含小数秒。上游未提供时省略 |
| `update_time` | `UpdateTime` | 资源修改时间，UTC RFC 3339 字符串。上游库的 `UpdateTime` 精确到秒，例如 `2024-05-14T21:30:00Z`。上游未提供时省略 |
| `last_inference_time` | `LastInferenceTime` | 最近一次已知的素材使用时间，UTC RFC 3339 字符串，可含小数秒。仅适用于素材，无记录时省略 |

上游列表读取平台已登记的数据，不会实时刷新。打开详情时可获取较新的状态和时间。请勿用 `CreatedAt` 推算上游的 `CreateTime` 或 `UpdateTime`。

## 平台托管素材

创建请求在 JSON 正文中传 `model`，查询和删除在查询参数中传 `model`。创建时，平台将文件复制到私有存储。创建成功后，原始地址过期不影响已托管的素材。同账号可在其他支持托管库的模型中复用素材。

### 创建普通素材组

`POST /v1/asset-groups`。分组可选。不需要分组时可直接[创建素材](#创建素材)。

| 请求字段 | 要求 |
| --- | --- |
| `model`、`group_kind` | 必填。填写有权使用的模型 ID，组类型固定为 `general` |
| `name` | 必填。去除首尾空白后为 1 到 64 个字符，不可使用保留名称 `aigctokenaigeneral` |
| `description` | 可选，最多 300 个字符 |
| `management_mode` | 可选，仅支持 `platform_hosted` |

```bash
curl "{{SITE_BASE_URL}}/v1/asset-groups" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "{{MODEL_ID_PLACEHOLDER}}",
    "name": "产品素材",
    "description": "用于产品演示视频",
    "group_kind": "general"
  }'
```

**成功响应 · HTTP 201**

```json
{
  "object": "asset_group",
  "id": "fhgrp_example",
  "model": "{{MODEL_ID_PLACEHOLDER}}",
  "status": "ready"
}
```

保存返回的 `id`。创建组内素材时将这个值传给 `asset_group_id`。

### 查询素材组

`GET /v1/asset-groups/{group_id}?model={customer_model}`。把路径中的 `group_id` 替换为创建组时返回的 `id`。

```bash
curl "{{SITE_BASE_URL}}/v1/asset-groups/fhgrp_example?model={{MODEL_ID_PLACEHOLDER}}" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

**成功响应 · HTTP 200**

```json
{
  "object": "asset_group",
  "id": "fhgrp_example",
  "model": "{{MODEL_ID_PLACEHOLDER}}",
  "status": "ready",
  "name": "产品素材",
  "description": "用于产品演示视频",
  "group_kind": "general",
  "project_name": "default",
  "create_time": "2026-12-01T10:00:00Z",
  "update_time": "2026-12-01T10:00:00Z"
}
```

`object` 为 `asset_group`。未填写组说明时可能省略 `description`。跨账号查询返回 `404 asset_not_found`。

### 分页列出素材组

`GET /v1/asset-groups`。必填 `model`，可选 `page`、`page_size`、`name` 和 `group_kind=general`。仅列出当前账号的普通组。

```bash
curl "{{SITE_BASE_URL}}/v1/asset-groups?model={{MODEL_ID_PLACEHOLDER}}&page=1&page_size=20&group_kind=general" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

**成功响应 · HTTP 200**

```json
{
  "object": "list",
  "data": [
    {
      "id": "fhgrp_example",
      "name": "产品素材",
      "description": "用于产品演示视频",
      "group_kind": "general",
      "created_at": 1796119200,
      "project_name": "default",
      "create_time": "2026-12-01T10:00:00Z",
      "update_time": "2026-12-01T10:00:00Z"
    }
  ],
  "page": 1,
  "page_size": 20,
  "total": 1
}
```

`data` 是当前页的组，`page` 和 `page_size` 分别为页码和每页条数，`total` 是匹配的组总数。

### 创建素材

`POST /v1/assets`。使用公开可访问的 HTTPS 地址。托管库接受 JPEG、PNG、WebP、BMP、TIFF、GIF、MP3、WAV 和 MP4。文件最大 100 MiB，图片最多 13,107,200 像素，具体限制以模型详情中的 `creation.source` 为准。

| 请求字段 | 要求 |
| --- | --- |
| `model`、`name` | 必填。填写模型 ID 和素材名称，名称去除首尾空白后为 1 到 64 个字符 |
| `asset_kind`、`media_type` | 必填。素材类型固定为 `general`，媒体类型可选 `image`、`audio` 或 `video` |
| `source.type`、`source.url` | 必填。类型为 `url`，地址使用 HTTPS、443 端口，不带用户名、密码或片段。临时地址须在复制期间有效 |
| `asset_group_id` | 可选，当前账号的托管组 ID。不分组时省略 |
| `management_mode` | 可选，仅支持 `platform_hosted` |

```bash
curl "{{SITE_BASE_URL}}/v1/assets" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "{{MODEL_ID_PLACEHOLDER}}",
    "asset_kind": "general",
    "name": "商品正面图",
    "media_type": "image",
    "asset_group_id": "fhgrp_example",
    "source": {
      "type": "url",
      "url": "https://example.com/product.png"
    }
  }'
```

**成功响应 · HTTP 201**

```json
{
  "object": "asset",
  "id": "fhas_example",
  "model": "{{MODEL_ID_PLACEHOLDER}}",
  "asset_group_id": "fhgrp_example",
  "reference": "asset://fhas_example",
  "status": "ready"
}
```

`id` 用于查询和删除。`status` 为 `ready` 时，`reference` 可直接用于[视频生成](#在视频请求中引用素材)。未分组时省略 `asset_group_id`。上传音频或视频时，更换 `media_type` 和文件地址即可。

### 查询素材

`GET /v1/assets/{asset_id}?model={customer_model}`。使用创建时返回的 `id`。下例展示有分组、使用记录和临时预览链接的图片，链接已脱敏。

```bash
curl "{{SITE_BASE_URL}}/v1/assets/fhas_example?model={{MODEL_ID_PLACEHOLDER}}" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

**成功响应 · HTTP 200**

```json
{
  "object": "asset",
  "id": "fhas_example",
  "model": "{{MODEL_ID_PLACEHOLDER}}",
  "asset_group_id": "fhgrp_example",
  "reference": "asset://fhas_example",
  "status": "ready",
  "name": "商品正面图",
  "media_type": "image",
  "project_name": "default",
  "create_time": "2026-12-01T10:01:00Z",
  "update_time": "2026-12-01T10:01:00Z",
  "last_inference_time": "2026-12-01T10:05:00Z",
  "url": "https://example.com/v1/asset-preview?access_token=REDACTED"
}
```

详情比创建响应多出名称、媒体类型和时间等字段。`url` 仅供预览，不返回创建时提交的 `source.url`。

### 分页列出素材

`GET /v1/assets`。必填 `model`，可选 `page`、`page_size`、`name`、`asset_group_id`、`media_type` 和 `status`。例如，查询指定组内可用的图片。

```bash
curl "{{SITE_BASE_URL}}/v1/assets?model={{MODEL_ID_PLACEHOLDER}}&page=1&page_size=20&asset_group_id=fhgrp_example&media_type=image&status=ready" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

**成功响应 · HTTP 200**

```json
{
  "object": "list",
  "data": [
    {
      "id": "fhas_example",
      "name": "商品正面图",
      "media_type": "image",
      "asset_group_id": "fhgrp_example",
      "status": "ready",
      "reference": "asset://fhas_example",
      "created_at": 1796119260,
      "project_name": "default",
      "create_time": "2026-12-01T10:01:00Z",
      "update_time": "2026-12-01T10:01:00Z",
      "last_inference_time": "2026-12-01T10:05:00Z"
    }
  ],
  "page": 1,
  "page_size": 20,
  "total": 1
}
```

`data` 中每条托管素材都含完整 `reference`。`total` 为筛选后的素材总数，不含已删除素材。列表不含 `url`。

### 删除素材

`DELETE /v1/assets/{asset_id}?model={customer_model}`。请确认路径使用素材 ID。

```bash
curl -X DELETE "{{SITE_BASE_URL}}/v1/assets/fhas_example?model={{MODEL_ID_PLACEHOLDER}}" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}"
```

**成功响应 · HTTP 204 No Content**

响应体为空，客户端无需解析 JSON。删除后该素材不再出现在列表中，不能用于新任务，旧预览链接也会失效。已受理的视频任务可以继续执行。若请求超时，请先查询原 ID 核对结果，避免重复提交。

## 上游素材库

每次调用均使用 `POST /?Action={操作名}&Version=2024-01-01`。使用平台密钥即可，无需额外签名。模型是否开放某项操作，以 `api.upstream_assets.operations[]` 为准。

- **请求**　在 JSON 正文中传 `Model`。字段区分大小写，分页值为整数，列表的 `Filter` 为对象。请勿传入额外字段、重复字段、`null` 或尾随逗号。只传 `X-Model` 不能代替正文的 `Model`。
- **成功**　HTTP 200。`ResponseMetadata` 包含请求 ID、操作名和版本，业务数据在 `Result` 中。创建素材返回 200 仅表示已取得 ID，仍需查询处理状态。
- **失败**　读取 `ResponseMetadata.Error.Code`，并保留 `ResponseMetadata.RequestId` 以便排查。参见[错误响应](#错误响应)。

### CreateAssetGroup 创建普通组

正文必填 `Model` 和 `Name`。`Name` 去除首尾空白后为 1 到 64 个字符，不能使用 `aigctokenaigeneral`。`Description` 可选，最多 300 个字符。`GroupType` 可省略，填写时仅接受 `AIGC`。真人组请通过[真人认证](#真人认证)获取。

```bash
curl "{{SITE_BASE_URL}}/?Action=CreateAssetGroup&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "Model": "{{MODEL_ID_PLACEHOLDER}}",
    "Name": "产品素材",
    "Description": "用于产品演示视频",
    "GroupType": "AIGC"
  }'
```

**成功响应 · HTTP 200**

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "CreateAssetGroup",
    "Version": "2024-01-01"
  },
  "Result": {
    "Id": "example-group-id"
  }
}
```

保存 `Result.Id`。查询组时传 `Id`，创建组内素材时传 `GroupId`。

### GetAssetGroup 查询素材组

正文必填 `Model` 和 `Id`。仅可查询当前账号在同一素材域已登记的组。

```bash
curl "{{SITE_BASE_URL}}/?Action=GetAssetGroup&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "Model": "{{MODEL_ID_PLACEHOLDER}}",
    "Id": "example-group-id"
  }'
```

**成功响应 · HTTP 200**

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "GetAssetGroup",
    "Version": "2024-01-01"
  },
  "Result": {
    "Id": "example-group-id",
    "Name": "产品素材",
    "Description": "用于产品演示视频",
    "GroupType": "AIGC",
    "ProjectName": "default",
    "CreateTime": "2026-12-01T10:00:00Z",
    "UpdateTime": "2026-12-01T10:00:00Z"
  }
}
```

`Name` 和 `Description` 为组名称和说明。普通组的 `GroupType` 为 `AIGC`，真人组为 `LivenessFace`。未取得创建或修改时间时，响应会省略对应字段。

### 上游列表通用参数

`ListAssetGroups` 和 `ListAssets` 都只需传入 `Model` 即可查询第一页。结果仅包含当前账号在所选模型素材域内已登记的记录。省略 `Filter.GroupIds` 可跨组查询，无需先获取组 ID。

| 字段 | 类型 | 用法 |
| --- | --- | --- |
| `Model` | string | 必填，当前密钥可用的模型 ID |
| `Filter` | object | 可选，按下表组合筛选。不同字段同时生效，同一数组内匹配任一值即可 |
| `Filter.GroupType` | string | `AIGC` 为普通组，`RealPerson` 为真人组。省略时不限类型 |
| `Filter.GroupIds` | string[] | 1 到 100 个非空组 ID，按原值匹配。无权访问或未登记的 ID 不会命中 |
| `Filter.Name` | string | 名称子串，最多 64 个字符。查组时匹配组名，查素材时匹配素材名 |
| `PageNumber` | integer | 页码，从 1 开始，默认 1 |
| `MaxResults` | integer | 每页 1 到 100 条，默认 20。也可使用 `PageSize`，两者不能同时传入 |
| `SortBy` | string | 支持 `CreateTime`。缺少上游创建时间时，仅在排序时使用平台登记时间 |
| `SortOrder` | string | `Desc` 从新到旧，`Asc` 从旧到新，默认 `Desc` |
| `ProjectName` | string | 可省略，填写时仅接受 `default` |

使用 `Filter`、`MaxResults` 或任一排序字段时，默认按 `CreateTime` 降序。沿用旧参数且不指定排序时，仍按平台登记时间降序。新旧写法可以组合，但重复指定同一条件会返回 `400 invalid_request`。

响应中的 `Result.PageSize` 是实际采用的每页条数，`Result.TotalCount` 是筛选后的总数。当 `PageNumber × PageSize < TotalCount` 时，保持筛选和排序条件不变，将 `PageNumber` 加 1 继续查询。当前使用页码分页，不支持 `NextToken`。

### ListAssetGroups 列出素材组

按[上游列表通用参数](#上游列表通用参数)查询素材组。以下示例查找组名包含“产品”的普通组，最新创建的组排在前面。旧请求仍可在顶层传 `GroupType` 和 `Name`。

```bash
curl "{{SITE_BASE_URL}}/?Action=ListAssetGroups&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "Model": "{{MODEL_ID_PLACEHOLDER}}",
    "Filter": {
      "GroupType": "AIGC",
      "Name": "产品"
    },
    "PageNumber": 1,
    "MaxResults": 20,
    "SortBy": "CreateTime",
    "SortOrder": "Desc"
  }'
```

**成功响应 · HTTP 200**

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "ListAssetGroups",
    "Version": "2024-01-01"
  },
  "Result": {
    "Items": [
      {
        "Id": "example-group-id",
        "Name": "产品素材",
        "Description": "用于产品演示视频",
        "GroupType": "AIGC",
        "ProjectName": "default",
        "CreateTime": "2026-12-01T10:00:00Z",
        "UpdateTime": "2026-12-01T10:00:00Z",
        "CreatedAt": "2026-12-01T10:00:00Z"
      }
    ],
    "PageNumber": 1,
    "PageSize": 20,
    "TotalCount": 1
  }
}
```

`Items` 只包含当前账号在该素材域登记的组。`TotalCount` 为筛选后的组总数。系统默认组和未完成的认证会话不会出现在列表里。注意，真人组的筛选值是 `RealPerson`，返回值是 `LivenessFace`。

### CreateAsset 创建素材

| 正文字段 | 要求 |
| --- | --- |
| `Model`、`Name` | 必填。模型 ID 和素材名称，名称去除首尾空白后为 1 到 64 个字符 |
| `AssetType` | 必填，`Image`、`Audio` 或 `Video` |
| `URL` | 必填，公网可读的 HTTPS 文件地址。请保证地址满足模型所需的最短有效期 |
| `AssetKind` | 普通素材可省略或填 `General`。真人素材填 `RealPerson` |
| `GroupId` | 普通素材按模型要求填写。真人素材必须传认证成功后取得的组 ID |

```bash
curl "{{SITE_BASE_URL}}/?Action=CreateAsset&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "Model": "{{MODEL_ID_PLACEHOLDER}}",
    "Name": "商品正面图",
    "AssetType": "Image",
    "GroupId": "example-group-id",
    "URL": "https://example.com/product.png"
  }'
```

**成功响应 · HTTP 200**

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "CreateAsset",
    "Version": "2024-01-01"
  },
  "Result": {
    "Id": "example-asset-id"
  }
}
```

**请保存创建时的 `Result.Id`**，后续用它查询素材状态和视频引用。普通组和真人组不能混用。普通素材未指定组时，模型可使用默认组或不分组。显式传入无效组 ID 不会改用默认组。

`GroupType` 仅用于组操作。创建素材时请使用 `AssetKind`。误传 `GroupType` 会得到 `400 invalid_request`。

### GetAsset 查询素材

正文必填 `Model` 和创建素材时得到的 `Id`。每次调用查询一次当前状态。下例中素材已可用于视频生成，没有可用的预览链接。

```bash
curl "{{SITE_BASE_URL}}/?Action=GetAsset&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "Model": "{{MODEL_ID_PLACEHOLDER}}",
    "Id": "example-asset-id"
  }'
```

**成功响应 · HTTP 200**

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "GetAsset",
    "Version": "2024-01-01"
  },
  "Result": {
    "Id": "example-asset-id",
    "Name": "商品正面图",
    "GroupId": "example-group-id",
    "AssetType": "Image",
    "Status": "Active",
    "ProjectName": "default",
    "CreateTime": "2026-12-01T10:01:00Z",
    "UpdateTime": "2026-12-01T10:03:00Z",
    "LastInferenceTime": "2026-12-01T10:05:00Z",
    "Reference": "asset://example-reference-id"
  }
}
```

| `Result` 字段 | 说明 |
| --- | --- |
| `Id`、`GroupId` | 本次查询返回的资源 ID 和可见组 ID。两者可能与创建时不同，`GroupId` 可能省略。管理素材仍用创建时的 `Id` |
| `Name`、`AssetType` | 素材名称和媒体类型 |
| `Status` | `Processing` 时稍后再查。`Active` 时读取 `Reference`。`Failed` 时停止轮询并检查素材 |
| `Reference` | 可用时返回的完整视频引用。请原样使用，不要从 `Id` 拼接 |
| `URL` | 可选的短期预览链接。原始来源地址不会返回。`Active` 不保证存在此字段 |
| `Error` | 有可公开的失败信息时返回，包含 `Code` 和 `Message` |

**处理失败的示例 · HTTP 200**

查询本身成功，素材处理失败。请区分这里的 `Result.Error` 和请求失败时的 `ResponseMetadata.Error`。

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "GetAsset",
    "Version": "2024-01-01"
  },
  "Result": {
    "Id": "example-failed-id",
    "Name": "商品正面图",
    "AssetType": "Image",
    "ProjectName": "default",
    "Status": "Failed",
    "Error": {
      "Code": "upstream_asset_failed",
      "Message": "asset operation failed"
    }
  }
}
```

### ListAssets 列出素材

除[上游列表通用参数](#上游列表通用参数)外，还可按媒体类型和状态筛选。以下示例查询两个普通组中已就绪的图片，按创建时间从早到晚排列。

| 可选字段 | 取值 |
| --- | --- |
| `Filter.AssetTypes` | 字符串数组，可选 `Image`、`Audio`、`Video`。单选也可用 `Filter.AssetType` 字符串 |
| `Filter.Statuses` | 字符串数组，可选 `Processing`、`Active`、`Failed`。单选也可用 `Filter.Status` 字符串 |

数组均需包含 1 到 100 项。旧请求可继续在顶层使用 `Name`、`GroupId`、`AssetType` 和 `Status`。例如，`GroupId` 与 `Filter.GroupIds` 只能选用一种。

```bash
curl "{{SITE_BASE_URL}}/?Action=ListAssets&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "Model": "{{MODEL_ID_PLACEHOLDER}}",
    "Filter": {
      "GroupType": "AIGC",
      "GroupIds": ["example-group-id", "example-group-id-2"],
      "AssetTypes": ["Image"],
      "Statuses": ["Active"]
    },
    "PageNumber": 1,
    "MaxResults": 20,
    "SortBy": "CreateTime",
    "SortOrder": "Asc"
  }'
```

**成功响应 · HTTP 200**

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "ListAssets",
    "Version": "2024-01-01"
  },
  "Result": {
    "Items": [
      {
        "Id": "example-asset-id",
        "Name": "商品正面图",
        "GroupId": "example-group-id",
        "AssetType": "Image",
        "Status": "Active",
        "ProjectName": "default",
        "CreateTime": "2026-12-01T10:01:00Z",
        "UpdateTime": "2026-12-01T10:03:00Z",
        "LastInferenceTime": "2026-12-01T10:05:00Z",
        "CreatedAt": "2026-12-01T10:01:00Z"
      }
    ],
    "PageNumber": 1,
    "PageSize": 20,
    "TotalCount": 1
  }
}
```

`Items` 只含当前账号在该素材域通过 `CreateAsset` 登记的素材。`TotalCount` 是匹配的素材总数。已删除素材和视频请求中临时创建的素材不会列出。

列表中的状态可能滞后，且不返回 `URL` 或 `Reference`。请用列表中的 `Id` 调用 `GetAsset` 获取最新状态和可用引用。

## 真人认证

仅适用于已开放真人认证的上游库。先检查模型的 `verification.redirect`、认证操作及 `media[]` 是否支持所需的 `real_person` 媒体。请让素材本人完成认证。

### CreateVisualValidateSession 创建认证会话

正文必填 `Model`。`verification.redirect=required` 时必须传 HTTPS `CallbackURL`。为 `unsupported` 时请省略，传入合法地址也不会回跳。未声明回跳规则时，请提供手动确认入口。

```bash
curl "{{SITE_BASE_URL}}/?Action=CreateVisualValidateSession&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "Model": "{{MODEL_ID_PLACEHOLDER}}",
    "CallbackURL": "https://example.com/verification/complete"
  }'
```

**成功响应 · HTTP 200**

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "CreateVisualValidateSession",
    "Version": "2024-01-01"
  },
  "Result": {
    "BytedToken": "example-session-id",
    "H5Link": "https://example.com/verification/start",
    "ExpiresAt": 1796121000
  }
}
```

保存 `BytedToken`，将 `H5Link` 交给本人打开。两者都是敏感信息，请勿记录到日志。可选的 `ExpiresAt` 是认证入口到期时间，单位为 Unix 秒。回跳或入口到期都不能单独证明认证结果。

### GetVisualValidateResult 查询认证结果

本人确认完成或收到回跳后，使用同一账号、原 `Model` 和创建会话时取得的 `BytedToken` 查询。

```bash
curl "{{SITE_BASE_URL}}/?Action=GetVisualValidateResult&Version=2024-01-01" \
  -H "Authorization: Bearer {{API_KEY_PLACEHOLDER}}" \
  -H "Content-Type: application/json" \
  -d '{
    "Model": "{{MODEL_ID_PLACEHOLDER}}",
    "BytedToken": "example-session-id"
  }'
```

**成功响应 · HTTP 200**

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "GetVisualValidateResult",
    "Version": "2024-01-01"
  },
  "Result": {
    "Status": "Active",
    "GroupId": "example-verified-group-id"
  }
}
```

`Processing` 时使用原会话稍后再查，`Failed` 时停止。只有 `Status=Active` 且 `GroupId` 非空时，才能使用该真人组。

创建真人素材时，在 `CreateAsset` 中传 `AssetKind=RealPerson` 和认证返回的 `GroupId`。每份素材仍要用 `GetAsset` 单独确认状态及引用。

## 在视频请求中引用素材

1. 托管素材创建成功后，复制 `reference`。上游素材用 `GetAsset` 查询，确认 `Status=Active` 后复制 `Result.Reference`。
2. 图片、音频和视频分别放入 `image_url.url`、`audio_url.url`、`video_url.url`。不要自行拼接 `asset://`，也不要传入预览链接。
3. 查看目标模型的 `api.video.creation`，确认媒体类型、角色、数量和组合。素材可以入库，不代表每个模型都支持这个输入。模型允许时可在同一请求中混用素材引用与 HTTPS 地址。

以下示例要求模型支持 `reference_image`、5 秒、`720p` 和 `16:9`。请替换完整引用。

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

创建成功后保存任务 `id`，按[ModelArk V3 视频](api-reference/videos/modelark)查询与下载。未登记、跨账号、跨域、已删除或媒体类型不匹配的引用会在预扣前返回 `400 invalid_video_parameter`。托管对象或签名不可用时，视频创建可能返回 `503 internal_error`，此时尚未预扣。

## 错误响应

**REST 示例 · HTTP 404**

查询已删除的素材或其他账号的资源时，读取 `error.code`，排查时提供 `error.request_id`。

```json
{
  "error": {
    "message": "asset was not found by the selected model",
    "type": "asset_error",
    "code": "asset_not_found",
    "request_id": "example-request-id"
  }
}
```

**Action 示例 · HTTP 400**

如果 `CreateAsset` 中误传 `GroupType`，请移除该字段。读取 `ResponseMetadata.Error.Code`，排查时提供 `ResponseMetadata.RequestId`。

```json
{
  "ResponseMetadata": {
    "RequestId": "example-request-id",
    "Action": "CreateAsset",
    "Version": "2024-01-01",
    "Error": {
      "Code": "invalid_request",
      "Message": "asset request is invalid"
    }
  }
}
```

### 常见错误码

创建操作不支持幂等键。请求超时后先核实结果，重复提交可能创建多个资源。请按 HTTP 状态和错误码处理，不要依赖错误消息文本。

| HTTP | 错误码 | 处理方式 |
| --- | --- | --- |
| `400` | `invalid_request` | 检查 JSON、字段大小写、必填项及参数组合。确认源地址、有效期、文件格式和 MIME 符合要求 |
| `400` | `verification_session_unavailable` | 保留原会话，待本人完成后再查。不能据此判断会话过期或认证失败 |
| `400` | `reserved_asset_group_name` | 更换普通组名称 |
| `404` | `model_not_found` | 重新核对当前密钥可用的模型 ID |
| `404` | `asset_not_found` | 核对账号、素材库、素材域、组类型和创建 ID。已删除或未登记的资源也会返回此错误 |
| `409` | `default_asset_group_not_configured` | 传入已有且可用的普通组 ID，或联系管理员配置默认组 |
| `422` | `unsupported_asset_type` | 检查模型支持的素材类型与媒体类型组合 |
| `422` | `unsupported_asset_operation` | 检查模型是否开放所选库及对应操作 |
| `429` | `rate_limit_exceeded` | 认证请求受限。如响应包含 `Retry-After`，按提示等待，继续使用原会话 |
| `500` | `internal_error` | 保留请求 ID，核查操作结果 |
| `502` | `asset_upstream_error` | 素材处理或存储操作失败。核实原请求结果后再决定是否重试 |
| `503` | `asset_upstream_unavailable` | 素材服务或存储暂不可用，请携带请求 ID 联系管理员 |

遇到 HTTP 401 时检查平台密钥，遇到 HTTP 403 时检查密钥是否有权使用所选模型。
