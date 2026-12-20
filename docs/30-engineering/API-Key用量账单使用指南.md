---
status: current
owner: Dev Team
last-reviewed: 2026-12-20
---

# API Key 用量账单使用指南

## 1. 控制台

查看本人已完成消费时进入 `/billing` 或 `/usage`。选择北京时间日期、Key 和模型后，先核对已发布范围、读取缺口和待结算数，再读取金额和计量。月报只合并已发布日报。查看当日入库事件或退款请转到[使用日志](../10-product/使用日志与报表产品设计.md)。管理员的个人视图同样只返回本人数据。

## 2. 查询与分页

使用已认证的控制台身份或具有 `usage:read` 作用域的控制台访问令牌。`token_id` 只用于按 API Key 数字编号筛选明细。以下示例查询北京时间 2026 年 1 月 1 日，调用前替换为有权读取的 Key ID。

```http
GET /api/billing/consumption?start=1767196800&end=1767283200&group=detail&token_id=42&page=1&page_size=25
Authorization: Bearer <控制台访问令牌>
```

- `start` 与 `end` 是北京时间零点对应的 Unix 秒，包含起点、不含终点，最长 366 天。`group` 可用 `total`、`day`、`key`、`model` 或 `detail`。使用 `model` 过滤客户模型。个人路径禁止 `user_id`，不得传渠道或上游筛选。
- 默认第一页、每页 25 行，页大小 1 至 1,000。第二页开始原样传回第一页的 `version` 并保持页大小及筛选条件。HTTP 409 时从第一页重读。请求参数错误、权限不足或服务读取失败分别检查参数、授权和可用性，不能当作空页。
- 查询只返回已发布的消费。金额读取 `charge.amounts[]` 中的币种及十进制字符串。明确零与未知分开，折前缺项按[账单口径](../00-context/硬约束.md#41-在线资金日志写入与事后账单)展示。

## 3. 导出

```http
POST /api/billing/consumption/exports?start=1767196800&end=1767283200&group=detail&token_id=42
Authorization: Bearer <控制台访问令牌>
Accept-Language: zh
```

接受任务返回 HTTP 202。通过 `GET /api/billing/exports` 查询本人任务，使用 `GET /api/billing/exports/:job_id` 查进度、`POST /api/billing/exports/:job_id/cancel` 取消。常规 CSV 通过 `GET /api/billing/exports/:job_id/download` 下载。下载地址限当次授权使用。`POST /api/billing/exports` 用于提交使用日志任务。

### 3.1 导出客户账单分片

先用同一筛选、`group=total` 预览，再把返回的 `data.snapshot` 作为 `snapshot` 传入账单请求。
以下请求为同一 Key 选择两项附加列。

```http
POST /api/billing/consumption/exports?start=1767196800&end=1767283200&group=detail&token_id=42&format=statement&snapshot=preview_snapshot
Authorization: Bearer <控制台访问令牌>
Content-Type: application/json
Accept-Language: zh

{"summary_columns":["included_days"],"detail_columns":["price_expression"],"coverage":"complete"}
```

`coverage` 默认为 `complete`。确认只导出已发布范围时传 `published`。快照失效返回 HTTP 409，重新
预览后提交。生成期间版本变化时，任务显示 `failed` 和 `error_code=report_changed`，同样需要重新预览。传 `summary_only:true` 只生成汇总，须省略 `detail_columns` 或传空数组。

等任务成功后，按 `data.artifact.files` 的索引使用
`GET /api/billing/exports/:job_id/download?part=0` 下载汇总 CSV，从 `part=1` 起逐个下载 gzip 明细。
每次从 `data.files[0]` 读签名地址及 `expires_at`；地址过期时为同一分片重新取签。产物过期需重新预览和提交。
管理查询、选列和完整下载响应见[管理员 API 手册](管理员消费报表API使用手册.md#41-下载客户账单分片)。
另可查阅同一手册的 [PDF 版](../../output/pdf/ADMIN-客户账单日报与用量-API使用手册.pdf)。

## 4. 使用模型 API Key 查询额度

以下入口在 `Authorization` 中使用 `Bearer <API Key>`。是否允许读取账户额度取决于该 Key 的 `allow_user_quota_query` 设置。

| 入口 | 开关关闭时 |
| --- | --- |
| `GET /api/usage/token/` | 仍返回 Key 本身的用量及额度，省略 `data.user_quota`。开启时该对象含账户的 `total_available`、`total_used` |
| `GET /api/user/balance` | HTTP `403`，`code=API_KEY_USER_QUOTA_QUERY_DISABLED` |
| `GET /dashboard/billing/subscription`、`GET /dashboard/billing/usage` 及 `/v1` 前缀别名 | 站点采用账户统计时返回 HTTP `403`，机器码位于 `error.code`。站点采用 Key 统计时仍返回该 Key 的数据 |

旧 `dashboard/billing/usage` 返回累计用量。额度已耗尽或已过期的 Key 仍可使用 `/api/usage/token/` 及有权访问的 `/api/user/balance`。既有 Key 沿用保存的开关值，需要查账户额度时可在 Key 设置中开启。
