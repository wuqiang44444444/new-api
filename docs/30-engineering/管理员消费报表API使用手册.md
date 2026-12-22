---
status: current
owner: Dev Team
last-reviewed: 2026-12-20
---

# 管理员消费报表 API 使用手册

适用于开发版 V2。查询读取已发布的客户消费或上游报告量。日、周、月合计使用同一消费口径，月合计只纳入已发布日报。异步任务按完成日归属，同步消费按日志写入日归属。示例均使用虚构数据。

## 1. 选择查询入口

下表路径均以 `/api/billing/admin` 为前缀。调用者须为已启用的 Admin 或 Root。脚本在 `Authorization` 请求头中发送具有相应作用域的控制台访问令牌。`token_id` 只用于按 API Key 编号筛选消费。

| 请求 | 令牌作用域 | 返回内容 |
| --- | --- | --- |
| `GET /consumption` | `billing:read` | 授权范围内的客户消费、金额与计量 |
| `GET /upstream` | `billing:read` | 授权范围内的上游报告量、渠道及历史地址 |

以下查询指定客户在北京时间 2026 年 11 月 30 日的逐笔消费。

```http
GET /api/billing/admin/consumption?start=1795968000&end=1796054400&group=detail&user_id=123
Authorization: Bearer <控制台访问令牌>
```

| 参数 | 规则 |
| --- | --- |
| `start`、`end` | 必填，北京时间零点的 Unix 秒。含起点、不含终点，最长 366 天 |
| `group` | 必填。常用 `total`（合计）、`day`（按日）、`detail`（逐笔）。客户视图还支持 `customer`、`rank`（按应付降序）、`model`、`key` |
| `user_id`、`app_id`、`token_id` | 正整数。省略 `user_id` 时查询授权内所有客户。筛选应用、Key ID 或 `token_name` 前先指定客户 |
| `model` | 客户模型名。上游视图可用 `host`、`channel_id`、`address_id`、`provider`、`protocol` 缩小范围，按 `channel`、`provider` 或指定域名后的 `host_model` 分组 |
| `pending_only`、`dispatch` | `pending_only=true` 限上游视图。`dispatch=regular` 或 `batch` 须指定模型、Key 或上游域名，范围最长 62 天。`group=dispatch` 在相同范围内读取分类计数 |
| `page`、`page_size` | 默认第 1 页、每页 25 行。每页最多 1,000 行 |

参数在 URL 查询串中各出现一次，值须非空。查询月范围时将 `end` 设为次月第 1 天零点，使用 `group=total`。用量排行按指定的 `metric` 排序，适用于 `customer`、`model` 和已选客户的 `key` 分组。管理员可用 `compare_from` 将查询窗划成两个等长区间，按 `order=delta` 看变化量。

## 2. 读取客户金额与用量

下例是 `data.rows[]` 中一条客户逐笔记录的节选。原件仅有应付时，示例中的应付和账单折前相同。

```json
{
  "day": 1795968000,
  "charge": {
    "amounts": [{"currency": "CNY", "final": "0.02", "original": "0.02"}],
    "missing_amount": 0,
    "missing_original": 0
  },
  "usage": {
    "rows": 1, "calls": 1, "pending": 0,
    "values": {"prompt_tokens": 1547, "completion_tokens": 0, "input": 779}
  }
}
```

- `charge.amounts[]` 的金额是已换算的十进制字符串或 `null`，读取同项的 `currency`。`final` 对应应付金额，`original` 对应账单折前金额。有独立存储时，`storage` 是应付金额中的存储费。原始 quota 不在 API 金额字段中。明确的零返回 `"0"`，应付与折前均未知时相应金额为空，整项展示金额也可能省略。
- 账单折前优先使用原件已记折前额度。原件只记录应付时，以应付展示并汇总账单折前。汇总先加额度，再换算金额。`missing_amount` 和 `missing_original` 为相应缺项的笔数。`contract_ratio`、`group_ratio`、`contract_id`、`contract_version` 和 `expression` 按明细记录展示。
- 消费量读取 `usage.values` 的 `prompt_tokens`、`completion_tokens`、`cache_read_tokens`、`cache_write_tokens`、`cache_write_1h_tokens`、`cache_write_12h_tokens` 及独立记录的图片、音频输入输出 Token。已记的 `images`、`task_tokens`、`seconds_micros`、`token_hours` 等按原单位返回。计费图片张数另读 `charge.charged_images`。
- 客户逐笔的 `input`、`output`、`read`、`write`、`write_1h`、`write_12h` 及 `image_*`、`audio_*` 是已记计费分项，可含折算小数。分项、消费量和总量可能重叠，分别读取。计量数字 `0` 表示明确零，键缺失表示未记录或不适用。存储行可有计量而无调用次数。

## 3. 读取上游用量与覆盖

- 上游读取 `rows[].upstream.usage`。其中 `input`、`output`、缓存读写和有效期分项、图片、音频、任务 Token 等均按实际报告量返回。`seconds_micros` 按微秒，`token_hours` 按 Token·小时。各量独立，不能用客户计费量填补。
- 上游行可带 `host`、`channel_id`、`address_id`、`address`、`provider`、`protocol`、`test`。上游完成时间在 `upstream.finished_at`。上游的 `usage.pending` 是待回执数，明细 `receipt_status` 可为 `pending` 或 `included`。上游响应省略客户身份、消费金额和合同。
- 按 `data.calendar[]` 核对日期覆盖。`status` 为 `not_started`、`building` 或 `published`。北京时间次日 03:00 起，昨日进入应发布范围。`source_gap=partial` 表示已登记的来源缺口，`source_complete=true` 表示已发布日具有完整来源证据。`data.published` 包含标记 `restricted` 的已发布日，合计和明细会跳过这些日期。空范围缺少完整来源证据时保留空值。

## 4. 连续翻页与异步导出

翻页时固定调用身份、筛选、分组、排序和 `page_size`。第 2 页起回传首页的 `data.version`，按 `data.more` 决定是否继续。返回 409 时重新读取第 1 页。

导出前用同一筛选的 `group=total` 预览。`data.snapshot` 绑定查询范围与日报发布版本，从汇总预览切换到 `group=detail` 时保留其余筛选。`format=statement` 和 `format=detail` 必须传入该值，省略 `format` 的兼容 CSV 可选传入。快照失效返回 `409`，重新预览并确认。若 `409` 的 `code` 为 `export_user_busy`，等待现有任务完成或取消。

| 请求（同一管理前缀） | 令牌作用域 | 用途 |
| --- | --- | --- |
| `POST /consumption/exports` | `billing:write` | `format=statement` 生成单客户账单，`format=detail` 生成全站客户明细，省略 `format` 使用兼容 CSV |
| `POST /upstream/exports` | `billing:write` | `format=detail` 生成上游明细，省略 `format` 使用兼容 CSV |
| `GET /customer-exports`、`GET /customer-exports/:job_id` | `billing:read` | 查看本人的任务。列表分页用 `p`、`page_size` |
| `POST /customer-exports/:job_id/cancel` | `billing:write` | 申请取消本人任务 |
| `GET /customer-exports/:job_id/download` | `billing:read` | 再次核验授权，获取文件和短期下载地址 |

查询条件放在 URL。两种显式格式均发送 JSON 对象和 `Content-Type: application/json`。可用 `Accept-Language: zh` 选择中文列名，缺省为英文。导出覆盖全部匹配页。提交返回 HTTP `202` 和 `data.job_id`。等待 `status=succeeded` 后请求下载。

### 4.1 下载客户账单分片

先预览指定客户的查询范围。将返回的 `data.snapshot` 作为 `snapshot` 随提交发送，替换以下占位值。
分片账单必须指定有权读取的 `user_id`。

```http
POST /api/billing/admin/consumption/exports?start=1795968000&end=1796054400&group=detail&user_id=123&format=statement&snapshot=preview_snapshot
Authorization: Bearer <控制台访问令牌>
Content-Type: application/json
Accept-Language: zh

{"summary_columns":["included_days"],"detail_columns":["price_expression"],"coverage":"complete"}
```

- `summary_columns` 与 `detail_columns` 选择附加列。省略 `detail_columns` 默认加入 `price_expression`，传 `[]` 只保留固定列。只需汇总时传 `summary_only:true`，并省略 `detail_columns` 或传空数组。
- `coverage=complete` 是默认模式，要求请求内每一天已有发布结果，且没有已登记的覆盖缺口。历史来源是否已确认以 `source_complete` 为准。确认只导出当前可用的已发布范围时用 `published`。缺少必要参数，或范围内有可导出日报但未通过 `complete` 检查时返回 `400`。没有已发布日或范围含归属风险时返回 `403`。快照失效返回 `409`。
- `format=statement` 在生成期间遇到报表版本变化时，任务显示 `status=failed`、`error_code=report_changed`，须重新预览并提交。
- 任务成功后按 `data.artifact.files` 顺序下载。用 `GET /customer-exports/:job_id/download?part=0` 获取汇总 CSV，后续索引逐一获取 gzip 压缩的明细 CSV。每次只为所选文件返回一条 `data.files` 记录，包含 `file_name`、`url`、`expires_at`、`size_bytes`、`line_count`、`sha256`。`part` 缺少、重复、非整数或为负数时返回 `400`，索引超出文件列表时返回 `403`。
- 下载地址最多有效五分钟，并受文件剩余保留期限制。地址过期时重新请求同一分片；任务产物过期或已失效时会返回 410，需重新预览并提交。存储暂不可用可能返回 503。排障记录使用文件名、行数或大小。

### 4.2 全站客户和上游逐笔 CSV

全站客户明细通过 `/consumption/exports` 提交 `format=detail`，省略 `user_id`。上游明细通过 `/upstream/exports` 提交 `format=detail`，保留上游查询筛选。两者都须在查询串提交预览的 `snapshot`。

```http
POST /api/billing/admin/consumption/exports?start=1795968000&end=1796054400&group=detail&format=detail&snapshot=preview_snapshot
Authorization: Bearer <控制台访问令牌>
Content-Type: application/json
Accept-Language: zh

{"detail_columns":["cache_read"]}
```

上游 CSV 可用 `{"detail_columns":["request_type"]}` 追加调用方式，传空数组只取固定列。全站客户 CSV 的 `data.artifact.line_count` 是消费记录数，各分片的表头不计入行数。

逐笔 CSV 和兼容 CSV 下载可省略 `part`，一次取得所有文件的地址。也可用从 `0` 开始的 `part`，只为一个 CSV 分片取签。

## 5. Root 单日重算与排查

控制台在客户账单、客户用量及上游账单的管理汇总首页提供重算入口。Root 选择已发布日并确认全站影响。API 调用也需由 Root 明确确认该影响，访问令牌须有 `billing:write`。

```http
POST /api/billing/admin/reports/rebuild
Authorization: Bearer <控制台访问令牌>
Content-Type: application/json

{"date":"2026-11-30"}
```

请求只接受一个北京时间日期。HTTP 202 返回 `data.rebuild_id`、`data.rebuild_status`。受理后立即从明细、合计和新导出撤下该日。并发提交复用活动任务。状态为 `queued`、`running`、`published` 或 `failed`。失败后保持撤下，由 Root 重试。重算只处理派生报表，沿用原身份、价格引用和读取边界。计费、资金及既有交付按原业务流程处理。

URL 或正文格式错误返回 `400`。查询参数超出允许范围、角色或数据范围不符时可能返回 `403`。日期不可重算或报表版本变化返回 `409`。暂时不可读或维护期间可能返回 `503`。部分错误响应没有 JSON 正文。Root 可通过 `GET /reports/diagnostics` 和 `billing:read` 查看总体进度，单日重算状态见管理查询 `group=total` 或上游查询 `group=channel` 返回的 `calendar[].rebuild_status`。

**依据与验收** · [路由](../../router/consumption.go) · [查询参数](../../controller/consumption_report.go) · [金额与响应](../../model/consumption_result.go) · [覆盖与重算](../20-architecture/账单计费-报表日汇总架构.md) · [运维验收](../40-operations/目标环境验收清单.md)
