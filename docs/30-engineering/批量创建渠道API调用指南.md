---
status: current
owner: Dev Team
last-reviewed: 2026-12-18
---

# 批量创建渠道 API 调用指南

向 `POST /api/channel/bulk` 发送一次请求，即可创建多条配置各自独立的渠道。请求体只包含 `items`。成功后返回每条渠道的 ID，新渠道均为**待审核、已停用**，管理员在后台审核通过后才会启用。

## 请求地址与认证

本地默认地址为 `/api/channel/bulk`。请按实际部署替换主机和端口，远程调用使用 HTTPS。调用前确认服务已更新并完成数据库迁移。

使用 Root 或已获「渠道管理 → 编辑敏感渠道设置」权限的管理员账号。在个人安全页（`/security/`）打开「会话与访问 → 访问令牌 → 创建访问令牌」，勾选「编辑敏感渠道设置」（`channel:sensitive_write`）。

| 请求头 | 填写值 |
| --- | --- |
| `Authorization` | `Bearer <个人访问令牌>`，Bearer 后留一个空格 |
| `Content-Type` | `application/json` |
| `Idempotency-Key`（可选） | 每批自行生成一个唯一值，例如 UUID。同一批重试时复用原值 |

个人访问令牌用于管理本站渠道，请求体中的 `key` 用于访问对应上游。本站模型调用 API Key 不能代替个人访问令牌。请勿把真实凭据写入文档、日志或共享请求记录。

## 渠道类型 `type` 完整列表

批量创建支持以下 **15 种**渠道。每条 `items[].type` 必须填写整数，例如 `"type": 43` 表示 DeepSeek。同一批可以混用不同类型。表中列出的是当前服务代码配置的默认地址，省略 `base_url` 时使用该地址。

| `type` | 渠道 | 默认 `base_url` 或填写要求 |
| ---: | --- | --- |
| 1 | OpenAI | `https://api.openai.com` |
| 3 | Azure OpenAI | **必填**，填写 Azure 资源的终结点地址 |
| 14 | Anthropic（Claude） | `https://api.anthropic.com` |
| 17 | 阿里云百炼（通义千问） | `https://dashscope.aliyuncs.com` |
| 20 | OpenRouter | `https://openrouter.ai/api` |
| 24 | Google Gemini | `https://generativelanguage.googleapis.com` |
| 25 | 月之暗面（Moonshot / Kimi） | `https://api.moonshot.cn` |
| 26 | 智谱 AI（Zhipu V4） | `https://open.bigmodel.cn` |
| 27 | Perplexity | `https://api.perplexity.ai` |
| 34 | Cohere | `https://api.cohere.ai` |
| 40 | 硅基流动（SiliconFlow） | `https://api.siliconflow.cn` |
| 42 | Mistral AI | `https://api.mistral.ai` |
| 43 | DeepSeek | `https://api.deepseek.com` |
| 48 | xAI（Grok） | `https://api.x.ai` |
| 60 | New API | **必填**，填写上游 New API 实例的地址 |

- **Azure OpenAI（3）** 还必须在 `other` 中填写 API 版本，并手动提供 `models` 数组。可用 `azure_responses_version` 单独指定 Responses API 版本。
- **OpenAI（1）** 可选填组织 ID 字段 `openai_organization`。其他类型不接受该字段。
- **表外编号** 不支持通过本接口创建。若某一条使用了表外编号，该条的 `results[].error` 为 `type`，整批不会写入。

## 一次创建两条渠道

选择 POST，将以下 JSON 作为请求体。替换两个上游密钥，并按实际授权填写模型。示例将两条渠道设为相同优先级，分别设置权重。渠道 A 还配置了请求参数、请求头和响应过滤规则。

```json
{
  "items": [
    {
      "action": "create",
      "type": 1,
      "name": "本地测试渠道 A",
      "key": "<上游密钥 A>",
      "model_source": "manual",
      "models": ["gpt-4o-mini", "gpt-4o"],
      "groups": ["default"],
      "priority": 10,
      "weight": 80,
      "status_code_mapping": {"429": "503"},
      "param_override": {
        "operations": [{"path": "temperature", "mode": "set", "value": 0.7}]
      },
      "header_override": {"X-Trace-Id": "{client_header:X-Trace-Id}"},
      "upstream_response_header_filters": ["X-Internal-*", "Server"],
      "response_usage_filters": ["usage.cost", "usage.cost_nano_usd"],
      "pass_through_body_enabled": false,
      "system_prompt": "请用简洁的中文回答。",
      "system_prompt_override": true,
      "allow_service_tier": false
    },
    {
      "action": "create",
      "type": 1,
      "name": "本地测试渠道 B",
      "key": "<上游密钥 B>",
      "model_source": "manual",
      "models": ["gpt-4o-mini"],
      "groups": ["default"],
      "priority": 10,
      "weight": 20
    }
  ]
}
```

- 每批支持 1 至 1000 条，请求体上限为 8 MiB。每条使用一个密钥。新建时省略 `id` 和 `enabled`，即使传入 `enabled: true` 仍需审核。
- 示例中的两条渠道均使用 OpenAI 默认地址。自定义 `base_url` 时请逐条核对目标主机，确保密钥发往预期上游。
- 手动指定模型时不会测试密钥或模型是否可用。自动拉取时设置 `"model_source": "auto"` 并移除 `models`。服务会在本次请求内访问上游，任一条拉取失败则整批不写入。Azure 需要手动指定模型。

## 优先级与权重

以下可选字段直接放在每条 `items[]` 中，与 `name`、`type` 同级。渠道审核通过并启用后参与分发。

| 字段 | JSON 类型 | 取值与含义 |
| --- | --- | --- |
| `priority` | 整数 | −2147483648 至 2147483647，默认 0。数值越大，优先级越高 |
| `weight` | 整数 | 0 至 2147483647，默认 0。同优先级内的相对权重，数值不代表固定流量百分比。0 不等于停用 |

## 请求与响应

以下字段均可在 `action: "create"` 时按需填写，直接放在每条 `items[]` 中。请省略不适用于当前渠道的字段。对象和数组直接使用 JSON 格式，开关使用 `true` 或 `false`，无需自行拼装 `setting` 或 `settings`。

### 覆盖规则与过滤器

| 字段 | JSON 类型 | 填写方法 |
| --- | --- | --- |
| `status_code_mapping` | 对象 | 将上游错误状态码映射为目标状态码，例如 `{"429":"503"}`。两端均须在 100 至 599 之间 |
| `param_override` | 对象 | 参数覆盖。支持简单键值对和页面编辑器生成的 `operations` 规则，示例见上方请求体 |
| `header_override` | 对象 | 请求头覆盖。普通请求头的值为字符串，例如 `{"X-Team":"team-a"}`。可用 `{"re:^x-trace-":true}` 按名称匹配透传，或用 `{"*":true}` 启用页面的请求头透传模板 |
| `request_plugins` | 字符串数组 | 按执行顺序填写已配置的请求插件实例 ID，例如 `["instance-a","instance-b"]`。ID 不能重复。绑定插件要求账号及个人访问令牌另有 `task_plugin:bind` 权限 |
| `upstream_response_header_filters` | 字符串数组 | 对客户隐藏指定上游响应头。每项为完整名称或以 `*` 结尾的非空前缀，例如 `["Server","X-Internal-*"]` |
| `response_usage_filters` | 字符串数组 | 对客户隐藏用量字段。每项为区分大小写的完整路径，例如 `["usage.cost"]`。不支持通配符，内部计费仍读取原始用量 |

页面中过滤器的每一行对应数组中的一项。参数和请求头覆盖规则可能被有渠道读取权限的人员查看，请勿在规则中写入明文密钥、令牌或 Cookie。

响应头过滤按实际交付响应的渠道应用，头名匹配忽略大小写。上游的 `Access-Control-Expose-Headers` 同时移除匹配项。用量字段过滤在 JSON 或 SSE 写回客户时应用，内部追踪、用量解析和结算继续使用原始数据。空列表沿用各入口的响应行为。[响应头过滤](../../service/upstream_response_header_filters.go) · [用量过滤](../../common/response_usage_filters.go)

`header_override` 可用 `{api_key}` 引用当前渠道的上游密钥，例如 `{"Authorization":"Bearer {api_key}"}`。用 `{client_header:X-Trace-Id}` 引用客户请求头时，占位符须占据整个值。认证头和 Cookie 不可作为客户请求头来源。自动拉取模型时没有客户请求头，静态覆盖值可能随模型列表请求发往上游。

### 请求处理

| 字段 | JSON 类型 | 适用的 `type` | 含义 |
| --- | --- | --- | --- |
| `responses_websocket_enabled` | 布尔 | 1、3、60 | 启用 Responses WebSocket |
| `force_format` | 布尔 | 1 | 强制按 OpenAI 标准格式输出响应 |
| `thinking_to_content` | 布尔 | 全部 15 种 | 将推理内容转换为正文中的 `<think>` 内容 |
| `pass_through_body_enabled` | 布尔 | 全部 15 种 | 在协议匹配时透传请求体。可能跳过模型重定向、参数覆盖和格式转换，需要参数覆盖时请关闭 |
| `system_prompt` | 字符串 | 全部 15 种 | 渠道默认系统提示词，保留换行和首尾空格 |
| `system_prompt_override` | 布尔 | 全部 15 种 | 启用系统提示词拼接，将渠道提示词与客户已有的系统提示词合并 |

### 字段透传

| 字段 | 适用的 `type` | 设为 `true` 时的行为 |
| --- | --- | --- |
| `allow_service_tier` | 1、14、60 | 允许透传 `service_tier` |
| `disable_store` | 1、60 | **禁止**透传 `store` |
| `allow_safety_identifier` | 1、60 | 允许透传 `safety_identifier` |
| `allow_include_obfuscation` | 1、60 | 允许透传 `stream_options.include_obfuscation` |
| `allow_inference_geo` | 1、14、60 | 允许透传 `inference_geo` |
| `allow_speed` | 14、60 | 允许透传 `speed` |
| `claude_beta_query` | 14 | 在 Claude 请求中追加 `beta=true` 查询参数 |

上表列出可以保存这些开关的渠道类型。实际转发行为取决于请求协议与上游模型。Ollama 专用开关 `ollama_openai_chat` 只适用于类型 4，当前批量接口不支持该渠道。

## 成功响应示例

```json
{
  "success": true,
  "results": [
    {"index": 0, "action": "create", "name": "本地测试渠道 A", "id": 101, "review_status": "pending"},
    {"index": 1, "action": "create", "name": "本地测试渠道 B", "id": 102, "review_status": "pending"}
  ]
}
```

仅当 `success` 为 `true` 时，按从 0 开始的 `results[].index` 将渠道 ID 与输入逐条对应。上面的 ID 仅为示例。

## 后台审核

1. 使用具备渠道读取、编辑敏感渠道设置和渠道操作权限的管理员账号登录后台。个人访问令牌不能调用审核接口。允许导入账号本人登录后台审核，系统不强制由不同账号复核。
2. 在渠道管理页按状态筛选「待审核」。按返回的 ID 核对名称、上游地址、分组和模型，必要时单独测试渠道。上游测试成功不会自动通过审核。
3. 在单行选择「审核渠道」，或打开批量模式并只勾选待审核渠道，再选择「审核渠道」。关闭敏感信息显示时，请先恢复显示以核对配置。
4. 核对无误后点击「通过并启用」。系统记录审核人和时间，并写入系统审计日志。暂不通过时点击「取消」或关闭弹窗，渠道保持待审核和停用，不写入审核结果。

待审核渠道不能直接启用、批量启用、按标签启用或复制。通过后 `review_status` 为 `approved`，渠道立即启用，之后可以正常停用或再次启用。

同一批审核全部成功才生效。若管理员查看列表后配置被修改，或其他人已处理其中任一条，请刷新列表、重新核对后再提交。

审核只适用于 `/api/channel/bulk` 的 `create` 操作。既有渠道、后台手动创建和原有 `POST /api/channel/`（含批量模式）沿用原有规则。两个创建入口共用敏感写入权限，请仅向受信任的管理员发放。

## 失败与重试

整批写入在同一事务中完成。任一条写入失败，本次整批变更都会回滚。

| 现象 | 处理方法 |
| --- | --- |
| HTTP 401 | 检查请求是否携带了有效的个人访问令牌，确认账号处于启用状态 |
| HTTP 403 | 分别核对账号的管理权限和令牌的 `channel:sensitive_write` 授权 |
| HTTP 200 但 `success=false` | 业务操作未通过，继续检查顶层 `error` 和逐项错误 |
| `format` 或 `invalid` | 检查批量条数、顶层字段和逐项错误。例如第 2 条的模型列表为空时，`index=1`，逐项错误为 `models` |
| `fetch`（逐项错误） | 检查对应上游地址、密钥和模型列表接口 |
| `commit` 或网络超时 | 先核对渠道列表和审计记录，确认本批是否已经写入 |

建议首次请求就带上 `Idempotency-Key`。同一账号在成功写入后的 15 分钟内重复使用相同值，系统会拒绝再次写入，返回 `success=false` 和 `error=commit`，不会重放首次响应。未提供该请求头、换用新值或超过有效期时，重复提交可能创建重复渠道。
