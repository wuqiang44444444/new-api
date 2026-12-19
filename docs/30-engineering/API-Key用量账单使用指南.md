---
status: current
owner: Dev Team
last-reviewed: 2026-12-19
---

# API Key 用量账单使用指南

## 1. 控制台

查看本人已完成消费时进入 `/billing` 或 `/usage`。选择北京时间日期、Key 和模型后，先核对已发布范围、读取缺口和待结算数，再读取金额和计量。月报只合并已发布日报。查看当日入库事件或退款请转到[使用日志](../10-product/使用日志与报表产品设计.md)。管理员的个人视图同样只返回本人数据。

## 2. 查询与分页

使用已认证的控制台身份或有 `usage:read` 权限的访问令牌。筛选参数 `token_id` 是 API Key 的数字标识，不传密钥原文。以下示例查询北京时间 2026 年 1 月 1 日，使用示例编号，调用前替换为有权读取的 Key ID。

```http
GET /api/billing/consumption?start=1767196800&end=1767283200&group=detail&token_id=42&page=1&page_size=25
```

- `start` 与 `end` 是北京时间零点对应的 Unix 秒，包含起点、不含终点，最长 366 天。`group` 可用 `total`、`day`、`key`、`model` 或 `detail`。使用 `model` 过滤客户模型。个人路径禁止 `user_id`，不得传渠道或上游筛选。
- 默认第一页、每页 25 行，页大小 1 至 1,000。第二页开始原样传回第一页的 `version` 并保持页大小及筛选条件。HTTP 409 时从第一页重读。请求参数错误、权限不足或服务读取失败分别检查参数、授权和可用性，不能当作空页。
- 查询结果只包含已发布结果。实付和计量没有记录时留空，已记录零与未知分开。计费争议不通过重建日报解决。

## 3. 导出

```http
POST /api/billing/consumption/exports?start=1767196800&end=1767283200&group=detail&token_id=42
Accept-Language: zh
```

接受任务返回 HTTP 202。通过 `GET /api/billing/exports` 查询本人任务，使用 `GET /api/billing/exports/:job_id` 查进度、`POST /api/billing/exports/:job_id/cancel` 取消、`GET /api/billing/exports/:job_id/download` 请求下载。下载地址限当次授权使用，不保存或打印。`POST /api/billing/exports` 提交的是使用日志任务，不能代替消费报表导出。

管理员接口和身份限制见[查询及交付](../20-architecture/账单计费-客户账单与月结架构.md#2-接口权限与下钻)。接口依据为[路由](../../router/consumption.go)、[参数处理](../../controller/consumption_report.go)及[读取授权](../../model/consumption_read.go)。
