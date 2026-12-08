---
status: current
owner: Dev Team
last-reviewed: 2026-12-08
---

# FunCloud 模型价格与计费

本文记录现有 V2 接入的报价资料与平台 Token 结算方式，不是最新 V3 费率确认。
最新 V3 文档描述 2.0 系列按秒计费、2.5 智能时长按 Token 计费，且用量可能缺失，
见[原始技术文档整理](FunCloud供应商原始技术文档整理.md)。不能直接沿用本表作为 V3 上游账单依据；
V3 已增加纯参数表达式无需 Token 上限的窄接线；Token 表达式继续要求预扣上限，结算复用现有冻结快照。
用户确认 V3 计费与当前 FunCloud 一致；独立测试模型复制对应现有价格与上限，原模型价格不变。

FunCloud 2.5 带参考视频时，显式 `edit`、`auto` 以及省略任务类型都会按编辑执行。即使客户提交固定秒数，平台也按智能时长冻结 `per-token` 和 30 秒预估上界，按渠道价格表达式预扣并依实际用量结算。显式 `extend` 保留客户提交的时长。计费依据取自经宿主核对的实际出站请求，FunCloud 2.0 的固定时长编辑仍按秒计费。[FunCloud 2.5 接口说明](https://docs.leonecloud.com/docs/seedance-2-5/)

## 1. Provider 价格

单位为 USD/百万 Token；`has_video_input=true` 只在请求含视频时命中，图片和音频不算视频输入。

| 模型 | 无视频输入 | 含视频输入 | 官方 BytePlus 对照 |
| --- | ---: | ---: | --- |
| Standard 480/720p | 6.74 | 4.11 | 官方 7.00 / 4.30，约低 3.7% / 4.4% |
| Standard 1080p | 7.48 | 4.55 | 官方 7.70 / 4.70，约低 2.9% / 3.2% |
| Fast 480/720p | 5.43 | 3.23 | 官方 5.60 / 3.30，约低 3.0% / 2.1% |
| Mini 480/720p | 3.37 | 2.05 | 官方 3.50 / 2.10，约低 3.7% / 2.4% |
| 2.5 480/720p | 10.26 | 6.16 | 官方 10.70 / 6.40，约低 4.1% / 3.8% |

对照使用 [Seedance 国内火山与海外 BytePlus 官方价格基准](../Seedance国内火山与海外BytePlus官方价格基准.md)；FunCloud 报价资料的折扣/人民币列不覆盖平台客户账单。

## 2. 客户计费表达式

四个客户模型使用 `tiered_expr`，以 `completion_tokens` 结算：

```text
无视频：c * provider_price
有视频：c * provider_video_price
```

表达式实际通过 `param("_task.has_video_input")`、`param("_task.resolution")` 和 `tier()` 展开，单位是 USD/百万 Token；统一转换为 `quota = cost / 1,000,000 × QuotaPerUnit × group_ratio`。

预扣上界（`task_billing_setting.preconsume_tokens`）只决定创建时暂挂金额，按满规格真实用量 ×
1.25–1.3 余量取值（实测 token 速率 480p ≈ 10.1k/s、720p ≈ 21.9k/s、1080p ≈ 48.7k/s，与分辨率面积
成正比）：Standard 920,000、Fast/Mini 420,000、2.5 860,000。预扣上界不复用为成功证据的信任上界，
也不充当结算上界——信任上界由 adapter 按冻结探针推导（≥2.4 倍实测余量），实际费用高于预扣时
原子补扣差额，资金不足进入可重试 `debt`，业务任务保持 `SUCCESS`。

## 3. 结算与 Provider 成本分账

`completionTokens` 是客户结算依据；`pointConsume` 仅记录为 Provider exposure 证据，必须为有限正数且顶层/输出值一致。成功结算写入私有 `provider_billing_evidence`；失败终态统一原子退款，unknown 保留 hold。可信成功但计量缺失时进入 awaiting_usage，由后台有限补查，超限转运营并保留预扣；已报告非法、非正或超信任上界的计量仍进入 reconciliation，不估算、不退款。所有 quota 转换使用 checked 饱和函数，异常进入管理员审计。

## 4. 与官方计价的解释

当前 V2 接入的官方对照与 FunCloud 客户表达式都按成功视频的 Token 量计费，但官方价格按地区与输入视频档分开；FunCloud 是第三方报价，不能因为数值接近就把线路映射为官方渠道，也不能把官方资源包/汇率带入客户表达式。价格变化只影响新 Task，历史任务使用冻结表达式。

## 5. 证据状态

Standard 曾取得 `completionTokens` 与 Provider 账单一致样本；Fast/Mini/2.5 的真实终态、失败账单和素材账单仍需逐模型验收，未完成前不标为生产发布。
