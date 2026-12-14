---
status: historical
original-status: superseded
original-superseded-by: 2026-12-12-Link视频结果全量OSS转存与官方地址优先交付方案.md
owner: Dev Team
last-reviewed: 2026-12-12
archived-at: 2026-12-13
source-path: docs/80-dev/2026-12-10-Seedance方舟与BytePlus官方成片地址直传方案.md
source-sha256: "b17d2d78e48368ca777da9826a59bd7a5d7e6c02b69bd94fe1d1b46009a5fbe8"
superseded-by:
  - docs/20-architecture/Link视频结果OSS托管交付架构.md
  - docs/40-operations/02-视频与素材渠道运维手册.md
  - docs/50-planning/路线图.md
verified-targets:
  - path: docs/20-architecture/Link视频结果OSS托管交付架构.md
    section: "Seedance 官方成片直传"
    sha256: "b42fc97f2eea31df51a76e8c847e642fec81574e44fc84be9456c35e2e376d6d"
  - path: docs/40-operations/02-视频与素材渠道运维手册.md
    section: "视频托管交付验收"
    sha256: "78c5a9a97fdc13afc5e6a04ad8a992f7e461785f1f370df3103417b2671bab43"
  - path: docs/50-planning/路线图.md
    section: "12 月待验收事项"
    sha256: "7b5c84d24f69d2f2c5c609f7e0a9d820979cd3f7edb9ed0a1c3aa296d5ea10ea"
archive-evidence: "旧版直传实测仅作历史依据。现行新结果全量转存，合格部件限时优先使用官方地址。后续见路线图第 57 项。"
---

# Seedance 方舟与 BytePlus 官方成片地址直传方案

> 本文保留此前直传策略和当时的实测结果。跳过转存的设计已由[全量 OSS 转存方案](2026-12-12-Link视频结果全量OSS转存与官方地址优先交付方案.md)取代。

## 问题与目标

Seedance Link 在本站对象存储（下称 OSS）托管交付的基础上增加以下规则。**只有上游返回的成片 URL 能确认属于火山方舟或 BytePlus 官方视频生成服务，才向已获授权的客户端原样返回该 URL，并跳过该文件的 OSS 转存。** 其他地址继续走既有托管流程。

判定对象是每个结果文件的实际地址。JD 或 Vidu 返回经核验的官方成片地址可以命中；方舟或 BytePlus 渠道返回未登记地址也要走托管。此规则仅适用于 Seedance Link 成功任务的主视频及实际返回的尾帧，不扩展到输入素材、原生视频入口或 MiniMax。

## 当前实际情况

- 生成成功后按结果部件登记交付方式。托管部件由后台按冻结连接取回并上传，登记为官方直传的部件直接使用任务中的原始 URL。任务单查、列表和控制台制品使用同一交付记录。[托管架构](../20-architecture/Link视频结果OSS托管交付架构.md) · [硬约束第 6 节](../00-context/硬约束.md)
- 两家官方接口均提供成片下载 URL，有效期为 24 小时。Seedance 2.5 系列单个视频 URL 最多下载 100 次。客户使用原链接的剩余有效期，重查本站任务不会重置上游时限或次数。[方舟任务查询](https://docs.volcengine.com/docs/ark/get-video-generation-task-api?lang=zh) · [BytePlus 任务查询](https://docs.byteplus.com/en/docs/modelark/get-video-generation-task-api)
- 12 月 8 日本地 JD 渠道的 `sdan-2.5-ry` 四秒样本返回火山北京 TOS 签名地址，有效期为 86,400 秒，本站成功取回视频。该记录证明文件当时可下载，仅凭区域端点仍无法确认具体桶属于方舟。旧链接已过期。12 月 10 日的新鲜样本见下方实测记录。[JD 网关验收记录](2026-12-08-京东云Seedance标准参数兼容方案.md)

## 优化方案

### 1. 在代码中登记官方成片主机

以官方公布的精确产物桶主机或官方任务查询响应中的精确成片主机作为归属证据。客户端下载按实际测试主机单独记录。

| 已登记完整主机 | 归属依据 | 本地客户端下载 |
| --- | --- | --- |
| `ark-acg-cn-beijing.tos-cn-beijing.volces.com` | 火山官方列出的 Seedream / Seedance 共用产物桶 | JD 的 4 秒任务已验证 |
| `ark-content-generation-cn-beijing.tos-cn-beijing.volces.com` | 火山官方列出的 Seedance 专用产物桶 | 待新鲜链接验证 |
| `ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com` | BytePlus 新加坡官方任务查询的成功响应示例 | 待新鲜链接验证 |

从已完成任务的上游结果字段读取 URL，解析为绝对 HTTPS 地址后检查主机和端口。精确匹配已核验的官方成片主机；共享主机还需精确限定已核验的桶或对象路径。拒绝用户信息段、异常端口和歧义解析。通用 TOS 后缀、名称中含有 `ark`、签名参数或跳转后的域名均不足以建立官方归属。代码登记只负责识别，交付时使用上游原始字符串，保留路径编码、签名参数及顺序。完整链接仅用于授权交付和现有任务私有数据，普通日志、指标及测试报告只记录脱敏事实。

### 2. 在生成成功时确定每个文件的交付方式

按“任务 + 主视频或尾帧”在成功处理时确定交付方式。复用现有交付记录及唯一键持久化该选择，官方直传记录引用已有任务私有结果，无需重复保存签名地址或伪造本站桶和对象键。主视频和尾帧独立判定，两者可以采用不同方式。已有交付记录（包括尚在转存的记录）继续按原方式完成；上线前的历史任务按原合同提供服务。

登记、后台领取、缺口补扫和查询共用这一选择。官方直传记录不进入 OSS 工作队列，也不被补扫当作缺失的 OSS 对象。成功回调重复、并发查询和进程重启均应得到同一结果。生成、预扣、结算及退款继续使用现有任务事实。[成功登记及补扫](../../service/video_result_transfer.go) · [结果对象模型](../../model/task_video_result_object.go)

### 3. 统一客户看到的下载行为

- **任务单查及列表**：保留现有任务与应用授权。官方直传就绪时，在 `content.video_url` 或对应的 `last_frame_url` 原样返回上游链接。主视频的 `delivery_status=ready` 表示可以交付，可以由官方直链或本站托管满足。
- **内容入口及控制台制品**：已授权的 GET 使用同一地址重定向。客户端只需持完整签名链接下载，无需附带本站或供应商 API Key。下载链接自身就是临时访问凭证。官方直传部件的 HEAD 用不带凭据的单字节范围 GET 获取元数据，每次探测可能占用上游下载次数。[交付响应入口](../../controller/video_result_delivery.go)
- **到期**：上游签名已知过期时，任务仍为生成成功，过期部件省略 URL，内容入口返回既有的 `410 video_delivery_unavailable`。缺少可识别的签名时间时，网关保留原链接，由上游决定能否下载。客户端需及时保存文件，本站没有直传部件的副本。主视频到期时仍可单独取得有效的尾帧。下载次数由上游执行，本站不推算剩余次数。普通任务查询不主动试下载，以免消耗次数。

### 4. 验收和发布条件

| 验收场景 | 预期结果 |
| --- | --- |
| 方舟、BytePlus 各一笔新鲜四秒任务 | 从客户端网络使用原 URL，无 API Key 即可 GET 到视频；核对字节、浏览器播放、拖动所需的 Range/206。若网页通过跨域 fetch 读取，再核对 CORS |
| JD 返回已登记官方地址，以及官方渠道返回未登记地址 | 前者逐字保留上游 URL，后台零 OSS 上传；后者生成本站托管地址。Vidu 普通地址继续完成既有上传、下载和计费 |
| 同一 TOS 区域的其他桶、仿冒后缀、把官方域名放在路径或用户信息段 | 所有客户入口均不返回这些原始地址；保持原有取回安全校验 |
| 主视频与尾帧归属不同、原签名过期、历史已托管任务，以及重复成功事件与补扫 | 逐部件决策稳定，各入口一致；历史对象可按原合同续签；补扫无重复上传或资金事件 |
| 外用户、外应用、已删除任务 | 查询与下载均沿用原授权结果，不向请求方披露链接 |

归属证据不足的主机继续使用 OSS。

## 本地实现与真实渠道验证（2026-12-10）

新 Seedance 任务冻结直传资格，主视频和尾帧在已有结果表按部件登记。已登记的官方直传部件跳过后台上传，存量任务和已进入托管的部件保留原交付方式。实际登记两个方舟北京成片桶（官方文档明确列出 Seedance 专用桶及 Seedream/Seedance 共用桶），以及 BytePlus 查询接口官方响应示例中的新加坡成片主机。完整清单见[代码](../../model/task_video_official_result.go)、[方舟官方产物桶说明](https://docs.volcengine.com/docs/station-wide-acceleration/accelerate-large-model-generated-content-download?lang=en)和[BytePlus 官方任务响应示例](https://ai.byteplus.com/ark/region:ap-southeast-1/docs/get-video-generation-task-api?lang=en)。

通过本地网关的创建、真实上游轮询、交付登记、任务结果投影与下载处理器，各发一笔纯文本、4 秒、480p 请求。任务和钱包使用隔离的测试数据库；两条线路使用现有测试渠道的真实凭据，Vidu 文件写入开发环境配置的 Azure Blob。客户端 Range GET 取文件开头 64 字节并核对 MP4 文件头。完整签名链接不写入验收记录。

| 渠道与模型 | 生成与交付 | 客户端结果 |
| --- | --- | --- |
| JD 国内，`sdan-2.5-ry` | 生成 4 秒视频。上游返回方舟北京 `ark-acg-cn-beijing` 官方桶地址，查询返回值与上游字符串完全相同，登记为 `official_direct`，转存尝试 0 次 | 鉴权 GET 重定向至官方地址，客户端无 Key 下载返回 206、`video/mp4` 和有效 MP4 文件头。鉴权 HEAD 返回 200 |
| Vidu 国内，`viduq3.1-drama-std` | 生成 4 秒视频。上游返回 Vidu 自有阿里云 OSS 地址，网关转存 Azure Blob，一次成功，返回本站签名地址 | 鉴权 GET 跳转到本站存储。客户端无 Key 下载返回 206、`video/mp4` 和有效 MP4 文件头。鉴权 HEAD 返回 302 |

回归用例另验证 JD 与 Vidu 互换结果主机、主视频与尾帧混合交付、过期直链、同区域其他租户、伪装主机、重复登记、缺口补扫与历史任务。本地无已启用的 BytePlus 官方渠道。

Seedance 的 OpenAI 兼容查询只提供本站鉴权内容入口。网关轮询的 debug 记录使用公开任务 ID 与已识别状态。回归覆盖 OSS 停用时的单查、列表、零转存，Vidu 转存中、完成、删除后的内容访问，混合部件的过期行为，HEAD 请求超时、拒绝与文件大小，以及日志中排除合成签名。\n\n## 发布与待验收项

- 新增的 `official_direct` 部件状态需要查询、轮询和补扫节点支持。上线时可排空旧版本节点，再恢复创建、轮询和查询流量。回滚前保留能读取已有直传记录的版本，避免旧版把直传部件报为准备中。
- 北京专用桶与 BytePlus 新加坡桶仍待新鲜链接下载验收。浏览器播放和拖动、网页跨域读取、HEAD 单字节探测的上游计数、生产账单及灰度均待验证。
