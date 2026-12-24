---
status: current
owner: Dev Team
last-reviewed: 2026-12-21
---

# FunCloud 模型与素材能力元数据

## 1. V3 运行时与公开投影

FunCloud 新配置与新提交只接受 V3。V2 的 `funcloud_seedance` 不再发布创建能力；
只保留已创建任务按冻结事实查询、响应解析与结算所需的内部实现。

`funcloud_modelark_v3` 的四模型共同读取 `plugins/seedance-link/plugin.js` 的 `FUNCLOUD_MODEL_METADATA`：

| Provider 模型 | 分辨率 | 时长 | 图/视频/音频 |
| --- | --- | --- | --- |
| `seedance-2-0` / `seedance-2-0-fast` / `seedance-2-0-mini` | 480/720p | 4–15 秒 | 30/10/10 |
| `seedance-2-5` | 480/720/1080p | 4–30 秒或 -1 | 30/10/10 |

[素材与组列表](../../Link素材库管理架构.md#21-管理接口)按账号和渠道素材域读取本地归属记录，不透传上游列表。

四模型均可配对既有 `funcloud_material`，公开创建/查询组、创建/查询/删除单素材；更新素材继续不支持。
同一 Channel 的四模型具有相同非空 `reuse_scope`，其含义仅为可尝试复用。视频协议替换确认后作用域会变化。
V3 公开视频创建、查询、本地列表和内容读取；删除操作标记不支持，与运行时能力一致。
代码与自动测试完成不代表真实 Provider、账单和生产发布均已验收；未完成项见[目标环境验收清单](../../../40-operations/目标环境验收清单.md)。

## 2. 参考媒体与素材边界

数量来自 [FunCloud V3 内容表](https://docs.leonecloud.com/docs/seedance-2-5-v3-protocol/)（2026-09-10 核查）。
四模型均接收参考图、视频和音频；没有文档禁止的纯音频组合不额外要求图片或视频。
`generate_audio` 控制输出声音，独立于输入参考音频；显式 false 保留。
四模型公开 `priority`（0–9）和 `return_last_frame`，显式 0/false 原值出站。
尾帧与主视频分别转存。尾帧就绪后，任务查询返回 `content.last_frame_url`，也可通过
授权内容入口的 `?part=last_frame` 获取。交付规则见
[Link 视频结果 OSS 托管交付架构](../../Link视频结果OSS托管交付架构.md)。
已发布扩展字段以该模型的 `api.video.creation.parameters` 为准。

能力由 `funcloud_modelark_v3` 的精确 Provider 模型表生成，不从客户模型名推断。
公开元数据只描述客户模型和北向协议，不返回 Provider 模型、路径或账号。
上游素材引用通过本站归属校验后原样提交，状态与兼容性由上游判定。本站引用按账号校验并签名。
`funcloud_material` 选择上游素材库，`funcloud_material_hosted` 与 `none` 均选择本站托管素材库。
素材库支持的媒体与视频输入合同分别判断，见[视频输入与素材库管理的职责](../../Link视频生成素材处理架构.md#1-统一术语与范围)。
