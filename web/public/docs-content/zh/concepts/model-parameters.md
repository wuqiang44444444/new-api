---
page-id: model-parameters
kind: guide
last-verified: 2026-12-20
operations: []
---

# 模型与参数

先选公开模型和操作，再根据该模型的参数表构造请求。本文解释模型目录中的机器可读字段；每种接口的
完整请求与响应仍以对应 API Reference 为准。

## 1. 确认当前模型可调用

用发起请求的同一 API Key 调用 `GET /v1/models` 或 `GET /v1/models/{model}`。单段模型 ID 放入
路径时做 URL 编码。含 `/` 的 ID 从列表按完整值查找，编码为 `%2F` 也不能用于单模型路径。
请求 JSON 始终保留原始 ID。

标准视频条目返回 `available` 与 `availability`。生成前确认 `available=true`，并选用该模型发布的
操作。原生模型可能省略这两个字段。媒体模型的候选渠道参数无法确定为同一份合同时，也可能省略 `api`。
未启用合同绑定时，原生静态模型的详情可能仍可查询，即使该模型没有进入当前 Key 的列表。

| 字段                              | 如何使用                                                        |
| --------------------------------- | --------------------------------------------------------------- |
| `id`                              | 请求中使用的客户模型 ID，不自行改名或追加后缀                   |
| `supported_endpoint_types`        | 接口类型提示；用对应协议与模型公开合同选择操作                  |
| `api.image.creation`              | 图片生成方法、路径、内容类型和参数                              |
| `api.image.edit`                  | 图片编辑输入；不能用生成参数表代替                              |
| `api.image.async`                 | 图片显式异步请求头、查询路径和流式优先规则                      |
| `api.video.protocol` / `creation` | 视频协议及创建合同                                              |
| `api.assets`                      | 本站托管合同。上游操作与复用域见可选的 `api.upstream_assets`                        |
| `operations[]`                    | 找到目标 `operation`，确认 `supported=true`，使用对应方法和路径 |

托管入库使用平台统一的文件规则。生成时才按目标模型的 `api.video.creation.content_types` 和视频合同校验媒体限制。
各模型公开的操作范围以目录返回的合同为准。

启用合同绑定的 Key 仅显示合同当前有效范围与 Key 模型限制共同允许的模型。不同 Key 的目录可能
不同；不要用控制台或其他 Key 的模型清单替代当前 Key 的结果。合同读取异常不能解释为空目录。

系统默认要求 API Key 绑定启用的客户合同。未绑定或合同停用时，模型列表返回 HTTP `200` 和对应协议的空数组，
模型详情返回 `404 model_not_found`，新模型调用返回 `403`。管理员关闭要求后，此类 Key 按原生分组权限访问。

| 调用协议 | 缺少启用合同的拒绝响应 |
| --- | --- |
| OpenAI 兼容、本站 Gemini 代理 | `error.code=contract_required` |
| Claude | `type=error`，`error.type=permission_error` |
| ModelArk、素材、Batch | 各自错误结构中的 `error.code=contract_required` |
| DashScope 原生、豆包原生 | 分别使用顶层 `code=contract_required` 和 `error.code=contract_required` |
| Kling、即梦 | 各自错误结构中的数字 `code`，分别为 `1103` 和 `50400` |
| Midjourney | Midjourney 错误结构中的数字 `code=4` 和 `description` |
| Responses WebSocket | 握手前返回 HTTP `403`。已建立连接上的新请求通过错误事件返回 `contract_required` |

单模型查询在合同范围外返回 `404 model_not_found`；非合同路径可能保留 HTTP `200` 的错误信封，
所以还需检查正文 `error`。合同模型目录读取失败为 `500` 的 `success=false` / `message` 正文；
合同授权加载暂不可用可能返回 `503`。这些加载错误应有限重试查询，不应改用其他模型猜测权限。

## 2. 读取参数约束

| 参数合同字段                  | 含义与处理                                                                           |
| ----------------------------- | ------------------------------------------------------------------------------------ |
| `required_fields`             | 请求的必填字段；有点号时为嵌套字段                                                   |
| `required_one_of`             | 请求级：多个输入字段中恰好选一；参数级：对象内部或每个对象数组元素内部的属性恰好选一 |
| 图片 `content_type`           | 当前参数表描述的推荐请求编码；其他编码的字段形状见接口文档                           |
| `parameters[].required`       | 对应参数是否必填                                                                     |
| `type` / `item_type`          | JSON 类型与数组元素类型。`type=any` 允许任意 JSON 值（含 `null`）。表单格式见接口文档  |
| `fixed_value`                 | 字段被固定；显式发送时必须使用该值                                                   |
| `default_value`               | 省略时采用的值；不是所有模型共享的默认值                                             |
| `enum`                        | 允许的值集合，大小写与类型都应保持一致                                               |
| `minimum` / `maximum`         | 数值范围                                                                             |
| `special_values`              | 明确允许的特殊值；不能由范围自行推导，例如视频的自动时长值                           |
| `min_length` / `max_length`   | 字符串长度约束                                                                       |
| `min_items` / `max_items`     | 数组长度约束；参考图数量与输出图片数量分开计算                                       |
| `suggested_values` | 非穷举推荐值；不能当作 `enum` 白名单，也不能据此推断其他值均支持 |
| `size_constraints` | 显式 WxH 的格式、每边上下限及精确宽高比；须同时满足，不能就近取比例 |
| `max_decoded_bytes` | 每张内联参考图解码后的字节上限；对数组逐张计算，不是 URL 字符数 |
| `additional_properties=false` | 遵循对应 API 的字段范围和组合限制                                                   |

`fixed_value=false`、`default_value=0` 都是有效值。程序应判断字段是否存在，不用“是否为真”决定是否读取。
`false`、`0`、空字符串与省略不等价；可选字段没有值时省略，不统一发送 `null`。

图片创建与编辑只填写参数表发布的字段。ModelArk V3 的参数表列出当前客户模型已确认的参数和取值。合同外字段会被拒绝。对于条件扩展
`bitrate_mode`，目录列出时才生效，显式 `null` 会作为 JSON 值原样传递。字段的组合条件见
[ModelArk V3 创建参数](api-reference/videos/modelark#顶层请求参数)。

带点的参数名表示嵌套位置。若模型发布 `extra_fields.resolution`，JSON 应写成
`extra_fields` 对象中的 `resolution` 字段，不能发送名为 `"extra_fields.resolution"` 的顶层键。
`extra_fields` 也不是任意字段透传入口，只填写模型公开的子字段。

`images[].image_url` 表示 `images` 数组中每个对象的 `image_url` 字符串属性。原生 GPT Image 的
`item_type=object` 要求对象数组；统一图片适配的 `item_type=string` 要求字符串数组，两者不可混用。
对象参数的 `required_one_of=["image_url", "file_id"]` 表示每个对象恰好提供其中一个属性；
可选 `mask` 对象省略时不需要这些子字段。完整示例见[图片编辑](api-reference/images/edits)。

`size_constraints.format=WxH` 使用小写 `x`；宽、高分别满足 `min_dimension` / `max_dimension`，
且比例严格匹配 `aspect_ratios`。例如公布 16:9 时 `1600x900` 满足比例，而 `1600x901` 不满足。
`auto` 是另外声明的默认值，不能按 WxH 解析。存在 `enum` 时仍须遵守枚举，不能用其他模型的尺寸
范围代替。

## 3. 区分通用上限与模型规格

公开 API 的总参数表表示各模型支持字段的范围，不能证明某个模型支持整张表。
例如图片数量有公共安全上限，某个模型仍可能固定 `n=1`；统一图片适配的参考图上限为 14 张或更少，
原生 GPT Image 对象数组最多 16 张，不能统一套用 14 张限制。

第一次调用优先只填必需字段，再逐项加入尺寸、质量、数量等选项。示例中的 `720p`、`16:9`、时长和数量
都需要核对当前模型，不应当作所有模型的通用组合。

部分视频字段带生效条件，例如是否返回末帧、是否输出音频或使用哪种参考图角色。请按对应视频参数表
选择组合。ModelArk 模型的参数表有 `draft` 时可请求样片，`content_types` 有 `draft_task` 时可用
唯一一项样片引用请求成片。普通媒体的必填项和数量约束不适用于该成片请求。

## 4. 保存调用上下文

保存任务 ID、模型 ID 和调用入口，并使用原 API Key 查询。素材保存 `model + id + reference`。
跨模型复用代理素材时，比较两个模型的完整、非空 `reuse_scope`。托管素材按账号共享，详见[素材与素材组](api-reference/assets)。

## 图片返回格式

`response_format` 可选 `url` 或 `b64_json`，对应 `data[].url` 或 `data[].b64_json`。
异步默认返回 URL，需在创建时指定 `b64_json` 才返回 Base64。同步默认值和流式响应见
[图片返回格式](api-reference/images/generations#返回格式)。

## 视频结果交付

通过 `api.video.documentation_path` 查看查询和下载方式。对于托管结果，任务成功后检查
`content.delivery_status`。就绪后使用响应中的签名 URL 下载，无需 API Key。
`output_format` 表示文件格式。详见[视频下载](api-reference/videos/modelark#下载视频或末帧)。
