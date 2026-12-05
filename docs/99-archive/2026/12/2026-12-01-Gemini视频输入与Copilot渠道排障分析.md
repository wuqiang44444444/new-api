---
status: historical
owner: Dev Team
last-reviewed: 2026-12-01
archived-at: 2026-12-05
source-path: docs/80-dev/2026-12-01-Gemini视频输入与Copilot渠道排障分析.md
superseded-by:
  - docs/20-architecture/运维-API错误日志架构.md
  - docs/50-planning/路线图.md
---

# Gemini 视频输入与 Copilot 渠道排障分析

## 问题与目标

2026-11-30，视频剪辑应用经渠道 267 调用 Gemini `generateContent`，小视频和视频外链返回 400，多段内联视频返回 413。本记录核对故障归属、`copilot/` 来源及可行的视频理解路径。目标场景包括看实际画面、比较多个片段、定位可裁剪时间段，以及结合口播内容生成剪辑建议。

## 当前实际情况

### 生产证据与直连复测

附件中的 `southbound_send` 和 `upstream_response` 记录的是 yuan-gateway 与 CLIProxyAPI 的交换。`543076` 是内联 MP4 的 400，`542924` 是 `fileData.fileUri` 的 400，`542347` 是六段内联 MP4 的 413。下表的线上复测直接走 CLIProxyAPI，使用自制素材或公开测试素材。生产配置、两个仓库的业务代码均未因复测修改。 [请求证据架构](../../../20-architecture/音视频请求证据架构.md)

| 请求形态 | 环境与模型 | 实际结果 |
| --- | --- | --- |
| Gemini `generateContent` 纯文本 | 线上 CPA，`copilot/gemini-3.8-flash`、`copilot/gemini-4-neon`、`copilot/gemini-4-argon` | 均为 200 |
| 单段自制 H.264 MP4，正文小于 3 KB | 同三个带前缀模型 | 均为 400 `Invalid inference request` |
| 小 MP4，改用无前缀名称 | 线上 CPA 同名三个模型 | 均为 400。无前缀名称对应的具体账号或路由未核实 |
| 单张 PNG | `copilot/gemini-3.8-flash` | 200，正确识别颜色 |
| `fileData.fileUri` 引用可公开访问的 MP4，正文 287 B | `copilot/gemini-3.8-flash` | 400 `Invalid inference request` |
| 小 MP4 改走 Chat Completions 的 `video_url` | `copilot/gemini-3.8-flash` | 400 `Invalid inference request` |
| 同为 `9,998,222 B` 的两种请求 | `copilot/gemini-3.8-flash`，分别用 JSON 空白和六段内联 MP4 填充 | 空白版 400，六段内联版 413 `Unable to complete the request` |
| 两张有时间标签的合成 PNG | 2026-12-01，同三个带前缀模型，每次正文 `1,474 B` | 四次均为 200，并按顺序识别两张图的颜色，其中 Flash 额外验证了反转顺序 |

### 问题清单

1. **当前 Copilot 路径的视频输入不可用。** 三个带前缀模型的线上元数据只公布 `TEXT`、`IMAGE`。CPA 将 `inlineData` 变成带 Base64 的 `video_url`，将 `fileData.fileUri` 变成 URL 形式的同一种内容块，再按账号目录选择上游推理端点。视频输入继续进入推理路径，调用方最终只收到通用 400。历史同文案报错和大输入 token 数不足以判定媒体类型。 [CPA Gemini 转换器](../../../../../cpa/CLIProxyAPI/internal/translator/openai/gemini/openai_gemini_request.go#L409) [CPA 端点与能力投影](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/models.go#L204)
2. **413 与转换后的媒体载荷有关。** 同尺寸对照能区分本次的 CPA 入口字节限制与转换后上游链路拒绝。CPA 入口按长度拒绝时使用 `http: request body too large`。复测的 413 回包匹配 Copilot 插件的上游状态封装。`9,998,222 B` 是已失败的 CPA 入站样本。精确阈值、出站字节数及限额组件仍需 CPA 的同次上游尝试记录。本次可用凭据访问 CPA 管理配置返回 401。 [CPA 入口限额](../../../../../cpa/CLIProxyAPI/internal/api/server_middleware.go#L316) [Copilot 上游响应](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/executor.go#L219)
3. **已确认的代码问题是错误状态映射和响应协议。** CPA 有意向调用方隐藏上游内部错误文本，400 使用 `Invalid inference request`，413 使用泛化消息 `Unable to complete the request`。CPA 的 Gemini 映射缺少 413 分支，回落为 `INTERNAL`，丢失请求过大的分类。yuan-gateway 同步 Gemini 入口先按 OpenAI DTO 读错误对象，再返回 OpenAI 结构，丢掉 Gemini `error.status`。这两个问题影响诊断及客户端按协议处理错误。视频为何被拒绝仍需 CPA 到 GitHub Copilot 这一跳的端点和上游错误证据。 [CPA 对外错误脱敏](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/plugin/plugin.go#L117) [CPA Gemini 状态映射](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/errors.go#L50) [网关错误解析](../../../../relaykit/dto/error.go#L41) [网关响应出口](../../../../controller/relay.go#L120)
4. **历史 413 停止重试尚未证实为代码故障。** 默认状态表排除 400，并将 413 纳入 `409–499`。实际决策还受运行时 `AutomaticRetryStatusCodes`、渠道状态码映射、剩余次数及会话或渠道约束影响。如果 413 当次的同步策略事件确实是 `status_not_retryable`，该原因指向参与判断的状态码未命中当时的重试范围。次数不足、固定渠道等有各自的原因。附件只给出汇总结论，缺少原始策略事件和历史生效配置。 [同步重试决策](../../../../service/relay_error.go#L20) [默认范围](../../../../setting/operation_setting/status_code_ranges.go#L19) [状态码映射](../../../../relay/gemini_handler.go#L145) [运行时选项](../../../../model/option.go#L770)
5. **Debug 输出完整正文是代码缺陷，1,428 B 差值尚不能归因。** 证据 543076 中 `1,811,255 B` 是客户端请求头声明的 `Content-Length`，`1,812,683 B` 是附件时间线记录的大小，附件未说明其对应的数据库字段或采集阶段。网关为 `north_receive` 和 `southbound_send` 分别采集正文，出站也可能经历重新序列化或参数覆盖。须核对同一条证据的事件、正文字节数和实际转发模式后才能判断大小差值的来源。代码已确认在非透传分支遇到 `DEBUG=true` 会把完整出站 JSON 写入普通日志，可能包含提示词、视频 Base64 和签名 URL，违反原文仅允许进入受保护请求证据的边界。生产是否启用及是否实际输出未核实。 [入站采集](../../../../service/api_request_evidence.go#L36) [出站采集](../../../../service/api_request_evidence.go#L164) [Gemini 正文与日志](../../../../relay/gemini_handler.go#L92) [Debug 开关](../../../../common/init.go#L89) [请求证据边界](../../../00-context/硬约束.md#L177)

### `copilot/` 前缀归属

渠道 267 的 `model_mapping` 在 yuan-gateway 将客户模型名映射到 `copilot/<模型名>`，Gemini adapter 以映射结果拼出站 URL，并使用渠道凭据。CLIProxyAPI 内置 Copilot 插件定义默认命名空间 `copilot/`，接到请求后恢复模型目录中的上游原生 ID。普通 Gemini 渠道的 `channel.update` 审计记录操作者和渠道 ID，变更字段列表未单列 `model_mapping`。确定具体保存者需要历史配置差异和审计记录。 [网关映射](../../../../relay/helper/model_mapped.go#L19) [Gemini URL](../../../../relay/channel/gemini/adaptor.go#L191) [CPA 命名空间](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/model_namespace.go#L11) [渠道审计](../../../../controller/channel.go#L1586)

### GitHub Copilot 官方客户端的视频附件

- **桌面 App 确实能添加视频附件。** GitHub 发布日志列出了 `@` 引用、时长、缩略图和播放预览。官方文档说明 App 基于 GitHub Copilot CLI，并提供本地与云端 Agent 会话。发布日志里的附件上传和预览可以发生在会话文件层，公开说明没有把视频附件列为可送模型的媒体类型，也没有提供可提交给推理端点的视频文件 ID。本轮未对桌面 App 的 GitHub 云端会话做端到端抓包。 [App 发布日志](https://github.com/github/app/blob/319bfe9967f91793a851d2b46a95be1e65929e84/changelog.md#L1816) [App 会话文档](https://docs.github.com/en/copilot/how-tos/github-copilot-app/agent-sessions)
- **核对了桌面 App 1.5.0 实际发行包随附的 SDK。** macOS arm64 包的 `Resources/copilot-sdk/types.d.ts` 中，`MessageOptions.attachments` 接受本地路径、Base64 等附件形状。`generated/session-events.d.ts` 的 `AttachmentFile` 和 `AttachmentBlob` 将 `assetId` 标为内部 `session.binary_asset` 的内容哈希，例如 `sha256:…`，用于会话事件持久化时引用已处理字节。文件型附件还允许记录提供给模型的 `taggedFilesEntry` 文本。公开输入未提供上游推理 `file_id`，官方 SDK 遥测文档也明确区分本地 asset 哈希与模型 Provider 的文件 ID。 [App 1.5.0 官方发行包](https://github.com/github/app/releases/tag/v1.5.0) [SDK 附件遥测说明](https://github.com/github/copilot-sdk/blob/0057fcf340feaf44d5340f9ddbef7d66459dd178/docs/observability/opentelemetry.md#L149-L160)
- **追到桌面 App 的附件暂存和会话传输。** 核对官方发布摘要和签名后，检查 macOS arm64 1.5.0 可执行文件。App 包含 `AttachmentInput::Video` 和 `image_proxy::media::resolve_video_attachment`。附件暂存实现包含文件复制和独立的图片处理调用。会话传输的 `prepare_attachment_publication` 调用 `PreparedAttachments::prepare` 和 `publish`，前者计算 SHA-256，后者把附件注册到会话连接的 `VirtualResourceStore`。这确认了 App 有独立的媒体预览及会话附件传输能力。下文补充已登录 App 的本机 Chat 抓包结果。Cloud 沙箱仍待实测。现有 CPA 凭据无法替代 App 所需的 GitHub 登录。 [App 1.5.0 官方发行包](https://github.com/github/app/releases/tag/v1.5.0) [App 登录和 BYOK 说明](https://docs.github.com/en/copilot/how-tos/github-copilot-app/add-llm-models)
- **VS Code 和网页需看具体层级。** VS Code 的视频功能包含附件与资源管理器的媒体轮播播放。VS Code 1.148.0 的 Copilot CLI 路径对二进制附件执行图像 MIME 白名单。GitHub 对 IDE、网页 Chat 和 CLI 发布的 Copilot Vision 推理能力列出图片和 PDF。 [VS Code 视频播放](https://code.visualstudio.com/updates/v1_114#_preview-videos-in-the-image-carousel) [VS Code 实际附件转换](https://github.com/microsoft/vscode/blob/661626d0e72f97806550790a98fb87116c9db825/extensions/copilot/src/extension/chatSessions/copilotcli/node/copilotcliPromptResolver.ts#L168-L189) [GitHub Copilot Vision 能力](https://github.blog/changelog/2026-07-01-copilot-vision-is-generally-available/)
- **已登录 VS Code 插件的在线实测。** 使用 VS Code 1.148.0、自带 Copilot 0.76.0 和 GitHub 提供的 `gemini-3.8-flash`，在无项目的窗口用 Ask 模式，通过“添加上下文 → Files”选择一个 4 秒、22,581 字节的 H.264/AAC MP4。默认 Copilot（Agent Host）会话接受附件，模型回复画面和声音均不可用。切换到 VS Code 的 Local 会话后，用同一模型和同一文件重新发送。Chat Debug 记录一次与该提示词对应的 Gemini 生成，`Show Raw Request Body` 显示 `messages` 中的 system 和 user 内容都是字符串。MP4 以文件名、本地文件路径和 `<attachment id="probe-mp4.mp4" startByte=0 endByte=128 totalSize=22581 ...>` 的十六进制文件头进入提示词。推理请求没有 `file_id`、`video_url`、`input_video`、媒体 MIME 或完整视频。 [VS Code 请求调试](https://code.visualstudio.com/docs/agents/agent-troubleshooting/chat-debug-view)
- **确认 Local 附件分支的上传行为。** 同版本源码先从本地文件系统读取二进制，再把默认前 128 字节格式化为文本。标签内的 `id` 来自附件变量名，实测值为文件名。该分支没有单独上传文件的调用，也没有向推理提交上传后的标识。请求体取自插件自身的调试视图。 [按文件类型构造附件](https://github.com/microsoft/vscode/blob/661626d0e72f97806550790a98fb87116c9db825/extensions/copilot/src/extension/prompts/node/panel/fileVariable.tsx#L167-L170) [本地二进制读取和十六进制预览](https://github.com/microsoft/vscode/blob/661626d0e72f97806550790a98fb87116c9db825/extensions/copilot/src/extension/prompts/node/panel/binaryFileHexdump.tsx#L33-L53) [附件标签与预览长度](https://github.com/microsoft/vscode/blob/661626d0e72f97806550790a98fb87116c9db825/extensions/copilot/src/extension/prompts/node/panel/binaryFileHexdump.tsx#L66-L85)
- **默认 Copilot（Agent Host）模式复测。** 用同一个 22,581 字节 MP4、同一 GitHub 模型，在无项目 Ask 会话附加一次并发送。附加前开启 Agent Host 的本地文件 OpenTelemetry 内容捕获。实时 `chat gemini-3.8-flash` span 的 `gen_ai.input.messages` 中，视频只表现为一个用户文本段里的 `[probe-mp4.mp4](file://…)`。没有 Local 模式的十六进制预览、音视频内容块、MP4 Base64 或模型可引用的 `file_id`。SDK 会话事件的附件字段为 `type: file`、`path`、`displayName` 和 `taggedFilesEntry`。同版本 VS Code Agent Host 源码也使用 SDK 的本地 `file` 引用。 [Agent Host OpenTelemetry 配置](https://github.com/microsoft/vscode/blob/661626d0e72f97806550790a98fb87116c9db825/src/vs/platform/agentHost/OTEL.md#L333-L356) [Agent Host 文件附件转换](https://github.com/microsoft/vscode/blob/661626d0e72f97806550790a98fb87116c9db825/src/vs/platform/agentHost/node/copilot/copilotAgentSession.ts#L8178-L8239)
- **默认模式的运行时记录。** 同次 trace 记录了附件筛选、附件准备和一次 Gemini 模型调用，未见独立媒体上传 span。会话日志记录一次 HTTP `/chat/completions` 调用，正文 49,607 字节、zstd 压缩后 20,747 字节，工具调用为 0，未出现 `session.binary_asset`。模型再次回复画面和声音都不可用。 [Copilot 运行时模型消息追踪字段](https://docs.github.com/en/copilot/reference/enterprise-administrators/opentelemetry-reference)

#### 默认 Copilot 模式的 HTTPS 实测

在已登录的 VS Code 1.148.0 默认 Copilot 会话中，用同一个 22,581 字节 MP4 和 `gemini-3.8-flash` 做第三次对照。对原版 Copilot 运行时临时使用本地 HTTPS 调试代理，采集范围从打开附件选择器之前到模型流式回复完成。套接字采样期间，运行时只连接本机调试代理，由代理转发到真实 GitHub 服务。临时 CA 仅提供给该运行时。代理只记录脱敏后的请求摘要，不保存认证头或完整请求正文。试验后恢复 VS Code 设置、关闭代理并移除临时 CA。 [GitHub Copilot 的代理与证书说明](https://docs.github.com/en/copilot/concepts/security-governance-and-network-settings/network-settings)

| 受测窗口内的请求 | 次数 | MP4 证据 |
| --- | ---: | --- |
| `POST /chat/completions`，`gemini-3.8-flash` | 1 | `/chat/completions` 收到 HTTP 200。zstd 请求正文为 20,979 字节，解压后为 50,145 字节。`messages` 内一个 system 和两个 user 的 `content` 都是字符串。视频只以文件名和本地 `file://…` 出现，无 `file_id`、媒体字段或 MP4 字节。流式回复确认画面和声音均不可用。 |
| `POST /responses`，`gpt-5.4-nano` | 1 | 请求包含测试提示词，输入为 `input_text`。视频只以文件名和本地路径出现，无媒体字段和文件 ID。 |
| 模型列表、MCP、记忆能力检查、遥测 | 8 | 无上传路径、视频 MIME、multipart 正文或样本的二进制及 Base64 特征。 |

从添加附件到流式回复结束，受测 Copilot 运行时没有单独发送 MP4，Gemini 请求没有可交给 CLIProxyAPI 的推理文件 ID。结论覆盖此 VS Code 模式和账号实测路径。
- **本地实测模型收到的内容。** 将官方 GitHub Copilot CLI 1.0.117 和 `@github/copilot-sdk` 1.0.34 分别接到回环地址上的 BYOK Chat Completions 模拟端点。CLI 用 `@文件名`，SDK 则显式提交 Base64 `blob` 和 MIME。两个入口的 PNG 都以内联 `image_url` 到达模型请求。有效 H.264 MP4 在两个入口里都只留下名称或路径等文本线索，没有视频字节、视频内容块或 `file_id`，也未向模拟端点发起文件上传。该实验覆盖本地客户端的发包行为，GitHub 托管端私有实现与账号灰度仍未验证。 [CLI 官方附件说明](https://docs.github.com/en/copilot/how-tos/copilot-cli/use-copilot-cli/overview) [SDK 图像输入](https://docs.github.com/en/copilot/how-tos/copilot-sdk/features/image-input)

#### 已登录 GitHub Copilot 桌面 App 的 HTTPS 实测

macOS GitHub Copilot App 1.5.0，使用已登录账号、`This computer`、`Chat` 和 `Interactive`，明确选择 GitHub 托管的 `gemini-3.8-flash`。通过 `Add context → Files` 加入与 VS Code 相同的 4 秒 H.264/AAC MP4（22,581 字节）。App 显示可预览视频。发送一条要求写出画面文字与口播的消息，要求只使用直接随消息提供的媒体。三次成功返回的测试均报告画面与声音不可用。 [GitHub App 会话说明](https://docs.github.com/en/copilot/how-tos/github-copilot-app/agent-sessions)

抓包在添加附件之前开始，覆盖附件已就绪、发送和回复完成。临时代理仅为 App 及其运行时配置，解密受测推理和遥测域名的请求。其它经代理的 TLS 隧道只计客户端字节。复测后关闭代理并恢复 App 正常启动。以下为最后一次成功复测的记录。 [GitHub Copilot 的代理与证书说明](https://docs.github.com/en/copilot/concepts/security-governance-and-network-settings/network-settings)

| 阶段 | 实际网络请求 | MP4 证据 |
| --- | --- | --- |
| 添加附件至发送前 | `POST /telemetry`，另有不解密的通用 GitHub TLS 流量 | 解码后的遥测无样本文件名、二进制和 Base64 特征。剩余可见隧道共 1,275 个出站字节。 |
| 主推理 | `POST /chat/completions`，`gemini-3.8-flash`，HTTP 200 | zstd 正文 62,827 字节，解压后 197,236 字节。`messages` 中一个 system 和三个 user 的 `content` 都是字符串。文件名仅出现在消息文本。`attachments` 两处都位于工具参数 JSON Schema，消息里没有视频块、视频字节、`file_id`、`asset_id` 或上传后的 URI。 |
| 伴随模型调用 | `POST /v1/messages`，`claude-haiku-5.5`，HTTP 200 | 请求带本次提示词，user 内容为 `text`，无样本文件名、媒体字段或文件 ID。该调用没有接收可供分析的视频。 |
| 其它出站流量 | MCP、记忆能力检查、遥测及未解密 TLS 隧道 | 已解码请求无媒体上传特征。发送阶段未解密隧道共 3,908 个出站字节。进程采样同时核对到 App 的其它活跃连接为本机回环连接。 |

在本机 Chat 路径，抓包未发现由 App 单独发送 MP4 的请求。两阶段可见未解密隧道合计 5,183 个出站字节，低于该样本原始大小和 gzip 压缩后大小（20,409 字节）。字节采样不能逐条解释未解密隧道内的请求，Cloud 沙箱也未覆盖。主推理请求可以直接确认只收到了文件名相关文本，CLIProxyAPI 没有可复用的 MP4 推理文件 ID。一次应用发送触发的伴随文本模型调用不能据此归因为视频理解。

### 上传 ID 的含义与 CLIProxyAPI 接入边界

GitHub 的 Issue / PR 附件支持 MP4，`gh --attach` 返回供正文引用和播放的 URL。Copilot Spaces 接受多种内容作为空间上下文，官方列出的本地上传类型包括图片、文本、富文档和表格。Copilot SDK 则公开以路径或 Base64 向会话提交附件，文档描述的实验性 `fetch` 文件模式是将 HTTP 响应写到运行时主机路径。以上公开合同都没有给出上传 MP4 后把其 ID 作为 Copilot 模型输入的流程。 [GitHub CLI 附件](https://docs.github.com/en/github-cli/github-cli/attaching-files-with-github-cli) [Copilot Spaces 文件来源](https://docs.github.com/en/copilot/how-tos/copilot-on-github/customize-copilot/copilot-spaces/create-copilot-spaces) [SDK fetch 说明](https://github.com/github/copilot-sdk/blob/0057fcf340feaf44d5340f9ddbef7d66459dd178/nodejs/README.md#L276-L297) [Copilot REST API](https://docs.github.com/en/rest/copilot)

CLIProxyAPI 当前内置 Copilot 插件只会选择 `/chat/completions`、`/responses` 或 `/v1/messages` 推理。通用 `HTTP` 分派显式返回 501。通用 OpenAI 协议转换器中的 `file_id` 负责保留已有的文件引用，插件没有创建、查询或绑定 GitHub Copilot 视频文件的实现。现有证据下没有可接入的原生视频文件 ID 接口。若供应商后续公开此合同，需要确认上传认证与文件归属、MP4 就绪状态、可引用的模型和请求格式，再在 Copilot provider 层接入并按画面内容验收。接入官方 SDK 作为 Agent 工具运行时可以另作产品设计，复测所见的附件行为不会由此变成原生视频推理。 [Copilot 推理端点](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/models.go#L204) [HTTP 分派](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/executor.go#L617) [通用 `file_id` 字段转换](../../../../../cpa/CLIProxyAPI/internal/translator/openai/openai/responses/openai_openai-responses_request.go#L511)

如果要求应用只提交一次请求，且原始 MP4 的画面、音轨理解和最终回复全部由 GitHub Copilot 完成，当前 CLIProxyAPI 路径无法交付。桌面 App 本机 Chat 只把文件名相关文本送入 Gemini，VS Code 默认模式传递本地路径，Local 模式还提供文件头文本。这三条实测路径均无可复用的推理文件 ID。现有 CPA 路径把内联 MP4 和 HTTPS MP4 转成 `video_url`，两种输入都实测返回 400。下面的工具循环验证使用了预置视频证据，不能作为全 Copilot 视频能力的验收。 [CPA 外链媒体转换](../../../../../cpa/CLIProxyAPI/internal/translator/openai/gemini/openai_gemini_request.go#L478)

## 优化方案

### 本轮实施范围与验收

1. **模型名由管理员配置。** 管理员通过渠道模型清单和 `model_mapping` 自定义发布名称与南向模型。裸名是可选配置方式。yuan-gateway 按既有行为转发和记录模型元数据，CPA 根据其自身的模型命名空间和别名配置解析请求。
2. **修复第 3 条。** CPA 将 HTTP 413 映射为明确的 `Request payload is too large`，Gemini 错误体使用 `INVALID_ARGUMENT`。yuan-gateway 的 Gemini relay 保留上游标准错误状态，并按最终 HTTP 状态输出 `error.code`、脱敏的 `error.message` 和 `error.status`。本地错误或上游未提供 Gemini 状态时按最终 HTTP 状态生成。已打开的 Gemini 流使用同样的错误对象。上游原始错误详情继续由既有证据机制处理。
3. **在 os-ai-proxy 保留完整正文日志。** 使用既有 `plugins.configs.observability.archive.enabled` 请求正文归档，为已鉴权请求保存客户端输入、CPA 写回内容及各次实际尝试的上游输入和已读取输出。归档默认关闭，归档卷用量达到 90% 且回收后仍处于该水位时暂停保存新正文。yuan-gateway 的普通 Debug 日志和受保护请求证据沿用各自边界。 [os-ai-proxy 请求日志](../../../../../cpa/CLIProxyAPI/docs/10-product/请求日志.md) [正文归档配置](../../../../../cpa/CLIProxyAPI/docs/20-architecture/请求日志架构.md#配置与启停)
4. **验收。** 用合成上游验证 413、已有 400、流式错误、管理员自定义模型映射和 os-ai-proxy 四段正文归档。第 4 条重试规则及 1,428 B 差值留待历史证据核对，本轮不修改。

### 本地实施结果

- CPA 内置 Copilot 插件保留 HTTP 413，明确报告 `Request payload is too large`。Gemini 错误状态为 `INVALID_ARGUMENT`。变更位于现有的消息和 Gemini 状态映射。 [CPA 消息映射](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/plugin/plugin.go#L163) [CPA Gemini 状态映射](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/errors.go#L50)
- yuan-gateway 复用现有上游错误读取和状态码映射，在同步 Gemini 中继的 HTTP 和已打开的 SSE 响应出口投影原生错误对象。只读取可信的标准状态值，沿用错误消息脱敏；非 Gemini 中继继续使用各自错误协议。接线在既有请求及响应出口，错误投影主体位于独立文件，上游合并冲突限于这些接线点。 [Gemini 错误投影](../../../../service/gemini_relay_error.go) [网关响应出口](../../../../controller/relay.go#L105)
- 已撤回基于 `copilot/` 的响应、错误消息和客户日志模型名改写。合成上游验证管理员配置的客户别名仍映射到指定 CPA 模型。yuan-gateway 的 Gemini 生成和嵌入普通 Debug 日志不记录完整正文。 [网关映射与日志回归](../../../../relay/gemini_request_security_test.go)
- os-ai-proxy 本地启用请求正文归档，合成上游返回 HTTP 413。从管理接口读取客户端输入、CPA 写回内容、上游请求和上游原始响应，四段归档正文均与对应的实收或实发字节一致。 [os-ai-proxy 归档回归](../../../../../cpa/CLIProxyAPI/test/copilot_gemini_archive_e2e_test.go)

本轮验证覆盖本地代码和合成上游。生产环境的实际归档开关状态待核对。

### 路径一：走原生视频理解渠道

让应用把已有视频引用交给确认支持视频的模型和端点。Gemini Developer API 文档明示支持可访问的 HTTPS URL 或预签名 URL，也提供 Files API，上传处理完成后使用该服务的文件引用。Vertex 的 `generateContent` 文档明确支持受支持模型的 `fileUri`，包括符合访问条件的 `gs://` 对象及公开可读取的 HTTP URL，限制随模型、端点和 VPC Service Controls 配置而变化。私有 OSS 的签名取件兼容性须按目标端点实测。渠道 103 据附件处于停用状态，238、274、101 未做视频验证。 [Gemini 视频理解](https://ai.google.dev/gemini-api/docs/video-understanding) [Gemini 外部文件输入](https://ai.google.dev/gemini-api/docs/file-input-methods#external-urls) [Vertex 视频理解](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/capabilities/video-understanding)

**Google 官方直连的请求次数。** 视频已在可访问的对象存储时，可把多段 `fileData.fileUri` 和提示词放进一个 `generateContent`。Google 在请求内取件、处理视频并生成答案，应用只发一次模型推理请求。使用官方 JavaScript SDK `@google/genai` 3.6.1 和本地模拟端点，验证两个 HTTPS MP4 引用随同一个 POST 发出，SDK 接收一份 `usageMetadata`。该探针验证客户端发包，未进行 Google 真推理或测量后端调用次数。选用 Files API 时，上传和等待就绪的查询是额外的文件操作，随后可在一次推理中引用文件。Google Cloud 上支持的视频 `AGENTIC` 模式也可通过一次请求启动，普通外部 HTTPS 不在官方列出的该模式的来源内，OSS 链接按默认 `STATIC` 核对。 [Google 视频调用与处理模式](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/capabilities/video-understanding#agentic-video-understanding) [Gemini 外部文件输入和 Files API](https://ai.google.dev/gemini-api/docs/file-input-methods)

这条路径优先用于要求逐段看画面、给出剪辑点的业务。先在隔离渠道验证单段与多段、实际可读的对象引用、音频理解、画面时序和时间点准确性，再验证整个剪辑输出。只有 CPA 账号目录公开支持视频的端点或供应商提供独立的视频上传与推理合同，并通过相同用例，才具备继续使用 Copilot 原生视频的条件。

#### 经官方文档核实的托管音视频理解方案

| 候选 | 能力与输入 | 在现有网关的接入判断 |
| --- | --- | --- |
| Google 官方 Gemini / Vertex | Vertex 的标准 Gemini 3 及以后模型文档支持单请求最多 10 段、视频内音轨和时间定位。`gemini-3.7-flash` 的模型卡也列出结构化输出。可用合规的 `gs://` 引用或可访问的 HTTPS URL，具体模型、区域及短签名地址需实测。 [Vertex 视频理解](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/capabilities/video-understanding) [Gemini 3.7 Flash](https://docs.cloud.google.com/gemini-enterprise-agent-platform/models/gemini/3-7-flash) | 最接近现有 `generateContent` 请求。已存在 Gemini 和 Vertex 适配器，媒体输入可继续使用 `fileData` 和 `videoMetadata`。先以六段素材和既有剪辑提示词验证目标模型。 [Vertex 适配器](../../../../relay/channel/vertex/adaptor.go#L57) [Gemini 媒体 DTO](../../../../relaykit/dto/gemini.go#L333) |
| 阿里云百炼 `qwen3.8-omni-flash` | 文档明确支持北京区，单次最多 64 个视频输入，直接传可访问的 MP4 链接并理解画面与内嵌声音。Chat Completions 使用 `video_url`，Responses 使用 `input_video`。Chat 文档提供 JSON Mode，模型不支持服务端 JSON Schema 模式，剪辑字段需要应用校验。 [Qwen-Omni 调用与限制](https://help.aliyun.com/zh/model-studio/qwen-omni) | 如果使用阿里侧 OSS 或需要国内服务，优先验证现有素材 HTTPS 短签名链接。应用可切到网关 `/v1/responses` 或 `/v1/chat/completions`。当前 Ali adapter 有两类上游入口，Gemini 入站转换尚未实现。 [Ali 协议和 URL](../../../../relay/channel/ali/adaptor.go#L49) [Ali Responses 转换](../../../../relay/channel/ali/adaptor.go#L188) |
| 火山方舟 `doubao-seed-2-1-lite-260915` | 视频理解 API 支持 HTTP(S) 视频和 Files API。上传后使用处于 `active` 状态的 `file_id`。带音轨的 Files 预处理需指定支持音频的模型，官方音频指南有该模型的完整示例。六段同请求的音画输出和直接链接路径的音轨效果需实测。 [方舟视频理解](https://console.volcengine.com/ark/region:cn-beijing/docs/video-understanding) [视频内嵌音频](https://docs.volcengine.com/docs/ark/audio-understanding?lang=zh) [Responses 文件引用](https://docs.volcengine.com/docs/ark/create-model-responses-api?lang=zh) | 已有 VolcEngine `/v1/responses` 转发路径，Responses DTO 以原始 JSON 保存 `input`。首轮可在应用从方舟取得 `file_id` 后走网关发推理。网关现有 `/files` 路由未提供上传端点。 [VolcEngine Responses URL](../../../../relay/channel/volcengine/adaptor.go#L274) [Responses DTO](../../../../relaykit/dto/openai_request.go#L1060) [文件路由](../../../../router/relay-router.go#L169) |

TwelveLabs 适合单视频的带时间戳分段或批量逐条分析。其同步分析单次接收一个视频，批量 API 为每个视频生成独立任务。当前业务需要六段一起比较并取舍，优先验证能把多个源视频放进同次请求的服务。 [TwelveLabs 分析接口](https://docs.twelvelabs.io/api-reference/analyze-videos) [批量任务语义](https://beta.docs.twelvelabs.io/api-reference/analyze-videos/batch-analysis/create-batch)

采用托管方案时，业务应用负责提供已有 MP4 引用和剪辑输出校验，由上游负责视频解码、帧采样和音轨理解。用同一组六段素材核对输出是否引用正确的片段编号、录音中的特征句和真实画面，裁剪时间使用每段自己的时间轴并落在文件时长内。只有要求保留 Copilot 作为文案编排模型时，才额外调用一次 Copilot，根据上游输出的结构化镜头与口播事实生成成稿。三个替代方案本轮仅完成文档和本地适配器核对，尚未使用实际供应商账号进行推理。

### 保留 Copilot 接入的一次请求方案

**复用 GitHub Copilot 的工具执行循环。** GitHub 官方说明桌面 App 基于 Copilot CLI 和 SDK。客户端发一条会话消息，CLI 运行内部循环。Copilot 模型决定要调用哪些工具以及何时结束，运行时执行工具并把结果交回模型，最终给出答案。视频附件的 UI 和会话文件能力已有证据，原始 MP4 进入 GitHub Copilot 模型做原生推理仍无可用证据。 [GitHub Copilot Agents 说明](https://docs.github.com/en/copilot/responsible-use/agents) [官方 Agent 循环](https://docs.github.com/en/copilot/how-tos/copilot-sdk/features/agent-loop)

**CLIProxyAPI 的现状。** 已有 Copilot 插件能够传递工具声明、调用及结果。工具结果续轮根据协议结构标记 `X-Initiator: agent`。现有 `Execute` 完成一次推理并返回结果，运行工具和继续会话需要外部宿主。不能仅在请求加 `tools` 字段就期待现有同步 `generateContent` 自行执行工具。 [现有 Copilot 执行器](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/executor.go#L44) [工具结果续轮](../../../../../cpa/CLIProxyAPI/internal/plugins/githubcopilot/provider/executor.go#L667)

**本轮概念验证。** 本地临时 `generateContent` 入口接收两个合成 `fileData` 引用，使用官方 Copilot SDK `1.0.34` 启动一次会话，向模型提供唯一的 `analyze_video_clips` 工具。工具返回预置的片段、起止时间和两句中文口播。确定性模拟上游和真实 CPA `copilot/gemini-3.8-flash` 各通过一次。真实用例中，应用发送一次 HTTP 请求，SDK 只提交一次会话消息，现有 CPA Chat Completions 收到两次推理调用并均返回 200，工具执行一次。续轮收到两段工具结果，应用最终收到一个 Gemini 形状的响应，其中两段剪辑 JSON 的片段、时间及口播与工具结果一致。MP4 URL 未进入模型请求。

随后直接测试真实 CPA 的同一个原生 Gemini `generateContent` 模型入口。首轮用 `functionDeclarations` 收到 `analyze_video_clips` 的 `functionCall`，次轮带回 `functionResponse` 得到使用两段口播证据的 `STOP` 回包，两轮均为 200。在线探针采用测试替身提供工具结果。真实视频供应商、生产一请求入口、客户端集成和正式计费尚未验收。现有 CPA 的 Gemini 控制和工具结果协议定向测试也通过。 [现有 Gemini handler](../../../../../cpa/CLIProxyAPI/sdk/api/handlers/gemini/gemini_handlers.go#L352)

**最小接入边界。** 把流程放在 CPA 的显式启用路径或它背后的服务，保持 yuan-gateway 对原生 Gemini 请求的转发行为。客户可继续向相同 API 地址发一个 `generateContent` 请求。试点应通过明确的渠道或模型配置启用。宿主把每段已授权的媒体绑定到本请求内的 `clip_id`，模型只接收编号、客户的剪辑要求和受控工具声明。工具内部批量调用确认支持音视频的供应商，返回带片段 ID、时间区间、画面与口播证据的结果。Copilot 根据这些证据决定裁剪、编排和最终输出。复用官方 SDK 可以沿用完整工具循环。现有 Gemini 路线已经实测工具往返，若上线范围仅含同步视频剪辑，也可使用受控的两轮执行，复用原有执行器和凭据选择。 [SDK BYOK](https://docs.github.com/en/copilot/how-tos/copilot-sdk/auth/byok) [CPA 决策边界](../../../../../cpa/CLIProxyAPI/docs/00-context/智能体边界规范.md)

候选实现属于 `hybrid`。Copilot 负责需要哪些证据、如何取舍和成稿，宿主保证素材归属、唯一工具执行入口、调用预算、失败返回及输出结构。首轮以一次工具批量处理六段作为常规开销，测量两次 Copilot 推理和一次视频供应商调用的总延迟，并核对调用次数、实际成本和中断行为。若模型跳过工具、缺少片段证据或工具失败，返回明确失败。先验收非流式 `generateContent`，再单独验证流式最终内容、错误与取消。

### 路径二：保留 Copilot，在应用侧把视频转换为图像和文本

应用可从已有素材对象读取视频，按场景切换及时间间隔抽帧，保留片段编号和原始时间戳。对口播单独转录，按时间段与画面对应，再把多张图片和相关文字发给 Copilot。对候选剪辑点可补一轮密集抽帧。合成两帧的生产探针证明当前三模型能读取有序图片，画面跳切、细动作、口型和精确裁剪仍需用实际样例评价。应用应明确显示这是抽帧分析，不能把图像之间的区间写成已观看画面。

### OSS 的职责与剩余事项

OSS 可保存原片、为应用处理提供输入，也可为支持远程取件的上游减少生成请求正文。当前 CPA 的外链会被转换为同一种 `video_url` 内容块，公开外链已返回 400。单独替换托管域名无法补齐视频输入能力，也不适合通过网关静默抽帧或更换渠道来维持原生请求的表面成功。

待核验事项包括 CPA 到 Copilot 的原始错误和正式限额、渠道 267 的实际重试策略及配置历史、替代渠道对真实剪辑样例的效果，以及当前生产是否开启完整正文 Debug 日志。签名地址须遵循已有请求证据和普通日志边界。 [项目硬约束](../../../00-context/硬约束.md)
