# 迁移进度

本目录（server/）是仓库唯一服务端实现，`npm start` / `启动.bat` / 安卓 jniLibsServer 都已接入。每次推进后更新本文件，
长期任务按这里的「下一个」继续，不要重复已完成项。

> 历史条目里「保留 Node 实现作对照」「不迁移检查脚本」等计划，已被 2026-11-10 的收编取代：
> Node 实现已删除，检查脚本与服务端都以 `server/` 的 Go 实现为准。

## 已完成

### 2026-11-22 · 修「检测」按钮必报需要填写 Key（第 137 周期，用户实测报告第二处）

- 点卡片「检测」必弹需要配置 API Key —— **第 121/122 周期协议网关迁移引入的回归**：
  `testChatProviderBlock` 的草稿 Key 交给 `callChatAPI`，但 `providerKeyPayload(keyRef,
  inlineKey, forceInline=false)` 在无 providerId 时不发 Key，服务端必回 APP_KEY_MISSING。
  TTS/ASR 的测试按钮一直有 `forceInlineKey` 处理，只有 chat 测试路径漏了。
- **修复**：`callChatAPI` 透传 `settings.forceInlineKey === true`；`testChatProviderBlock`
  草稿带 `providerId` 与 `forceInlineKey: true`。两条路实测都通：草框有值 → Key 直发；
  草框为空（保存过之后回来）→ keyRef 回退服务端密钥表。
- 验证：浏览器实测两种形态都「对话连接正常」；`check-chat` 新增 2 条断言（174/0）；
  `npm run check` 2610/0；`go test -count=1 ./...` 全绿。

### 2026-11-22 · 修「有 Key 却报需要填写 Key」（第 136 周期，用户实测报告）

- 用户报告：配置了 Key 仍提示「需要填写 Key」。浏览器实测复现确认**前端请求构造缺陷**：
  默认模型对失效（删默认供应商留空对 / 添加时没勾"设为默认"）→ `activeChatSettings`
  回落原始 settings → keyRef 空 → 服务端正确回 400（服务端三条路径均验证正确）。
- **修复**：`callChatAPI` 发送前预检 —— providerId 与 inline Key 都空时本地抛
  `DEFAULT_MODEL_NOT_SET`（chatProviderKeys 有 Key，指引选默认）或 `NO_CHAT_PROVIDER`
  （完全没配），不再发出注定失败的请求误导用户。展示分支同步。
- 验证：浏览器实测负路径弹窗变为「还没选默认模型」+ 指引、正路径不受影响；
  `check-chat` 新增 6 条断言（172/0）；`npm run check` 2608/0；`go test -count=1` 全绿。

### 2026-11-22 · 4xx 访问日志注记语义码（第 135 周期）

- D24 让响应带上了 `code`，但访问日志里所有 4xx 都是一句 "request failed"。
  现在 `logWriter.SetLogNote`（note 机制的通用化）让失败写出口把码注记到日志行：
  `writeProviderFailure` 带 `code=…`、`writeKeyUnresolved` 带 `keyUnresolved`、
  `writeJSONCookies` 对 4xx/5xx 且含 `code` 键的响应自动注记（覆盖全部 httpapi 端点）。
- 真实服务验证（落盘文件核对）：`400 code=APP_KEY_MISSING` / `403 code=AGENT_DELETE_FORBIDDEN`
  / `403 code=AGENT_DISABLED` / `502 code=UPSTREAM_UNAVAILABLE` —— 同类 4xx/5xx 不再同貌。
  200 + ok:false 的 models 失败按设计不进访问日志（快 200 不记），明细在 `[Models]` 行与响应体。
- 验证：`go test -count=1 ./...` 全绿；`npm run check` 2603/0。

### 2026-11-22 · 全面测试 + 日志补正 + 实测修层叠缺陷（第 134 周期）

- **链路测试**：真实服务（独立端口）+ 本地假上游，13 条路径逐条过 —— chat/models/asr/tts
  的错误码与证据字段、market 自定义源与回落、agent/browser/delete 的语义码、
  `/api/plugins` 的 `serverRoutes.failed[].code`、memory 探针。全部符合预期，日志无意外 ERROR。
- **日志补正**：`market` / `announcements` 此前零日志（后台预拉取失败服务端沉默），
  各接 `logx.Logger`：逐源失败留痕、成功带源与条数。真实服务验证三条日志输出符合预期。
- **实测修复**：欢迎向导 z=1200 被设置页 100001 盖住（全新档案直达 /settings 时确认按钮
  点不到）→ 提到 100005，浏览器 hit-test 验证。存量缺陷。
- **前端死代码收尾**：删最后 3 个零引用函数，复扫归零；清 `check-chat` 沙箱 3 处残留。
- 验证：`go test -count=1 ./...` 全绿；`npm run check` 2603/0。

### 2026-11-22 · 连接点对账 + 前端死代码清零（第 133 周期）

- 服务端 69 条端点逐条与前端调用对账：除 `/api/agent/activity` 外全部有消费方，
  其余"没字面量"的端点都是动态拼接（`API_BASE + path` 等），不是死端点。
- 兼容分支盘点：全库仅 `vectors.go` 两处"旧客户端不传 buildId"——浏览器缓存旧页 + 服务端
  重启是真实场景，保留；前端"旧服务端没有 begin"回退由 `check-data` 钉着。
- 删最后 3 个零引用前端函数（`chatModelBindingValue` / `clearStoredApiSecrets` /
  `describeModelBinding`），复扫归零；清 `check-chat` 沙箱对已删函数的 3 处残留。
- 核实后不动：`/api/relay` 链路（`relayRequest` / `getJsonFromDevice`）——协议自动探测
  要按候选 URL × 认证头组合逐个试 `/models`，`/api/provider/models` 覆盖不了该场景。
- 验证：`npm run check` 2603/0；`go test -count=1 ./...` 全绿。

### 2026-11-22 · 钉死并发假红 + 插件失败码接线（第 132 周期）

- **假红根因**（取自失败栈，非猜测）：`EPERM ... at rmSync` —— Windows 上服务端进程刚 kill
  还没退出，日志与临时 socket 仍占用目录，`rmSync({force:true})` 照样抛（force 只忽略"不存在"）。
  用例内外两处清理都抛 → 同一失败记两次。
- **修法**：`check-harness` 新增 `cleanupDir()`（吞清理异常，不把断言已跑完的用例判失败）；
  `caseLANShare` 两处先 `await srv.stopped()`；`caseSecurityHardening` 两处裸 `rmSync` 也换掉。
- **插件失败码接线**：`serverRoutes.failed[]` 补 `code`；`plugins.js` 读 `serverRoutes`
  （`failed` / `needsRestart`）与 `installResults`，按码出措辞。此前服务端插件装载失败只落日志，
  用户启用后接口 404 而界面无提示（违背 D20「说清楚」）。
- **核实后不动**：`/api/agent/activity` 仓库内无任何消费者，端点保留（仓库外插件可能用）。
- 验证：`npm run check` 连跑 3 次全绿（2602/0，此前 6 次红 3 次）；`go test ./...` 全绿。

### 2026-11-22 · 前后端分工写成可判定规则（第 131 周期）

- `AGENTS.md` 新增 **D24**：失败原因由后端判定（发语义 `code`）、展示措辞由前端决定。
  判定栏三条可机检：后端不得写 `设置 →` 导航文案（例外仅模型说明 / 服务端登录页 / 插件作者错误）；
  面向用户的错误响应必须带 `code`；前端必须保持「`payload.code` 优先」且代理出口不丢 `payload`。
  同步表 A28、`check-frontend` 新增「前后端错误边界（D24）」用例（扫描全 `server/internal`）。
- 抽 `web/js/request-json.js`：`createRequestAbort` / `fetchWithTimeout` / `requestJson` 成为
  同源请求唯一实现。此前 `fetchWithTimeout` 定义在 `asr.js` 却被 `core-relay.js` / `core.js` 调用。
- 商店索引上移 `internal/market` + `GET /api/market/index`（多源兜底 / UA / 10 分钟缓存 /
  失败沿用上次成功 / 后台预热；自定义源不进共享缓存）。前端 `mod-market.js` 删掉 4 个 CDN 直连。
- 插件装载/安装/agent/browser 错误补码（表 A28）。
- 验证：`go test ./...` 全绿（market 新增 6 用例）；`npm run check` 2589 通过 / 0 失败。
- **未闭环**：`PLUGIN_NOT_ENABLED` / `PLUGIN_ALREADY_INSTALLED` / `/api/agent/activity` 的
  `AGENT_DISABLED` 码已下发但页面尚未消费。

### 2026-11-21 · 模型列表失败改回「码 + 证据」（第 130 周期）

- `modelsFailureMessage`（拼多行中文排错文案）→ `modelsFailureOf`，返回码 + 证据
  （`code` / `url` / `snippet` / `hintedUrl` / `upstream`）；文案移到 `web/js/models.js` 的
  `modelListFailureText`。五个码：`MODELS_KEY_MISSING` / `MODELS_HTML_RESPONSE` /
  `MODELS_NOT_JSON` / `MODELS_EMPTY_LIST` / `MODELS_UPSTREAM_STATUS`。
- 清 `core-chat.js` 五个零引用函数（思考参数映射三件套 + `getChatBaseUrl` + `isDeepSeekOfficial`）：
  第 121 周期协议上移后的壳，此前只被 `check-stream` 当测试对象养着。`check-stream` 改为断言 Go 侧。
- 核实后保留：`/api/memory/timeline`、`/api/memory/items/ids`（`TestMemoryItemsHTTPRoundTrip` 是契约）；
  前端向量桶 begin/upsert/commit（远端失败会置 `unavailable`，与 rebuild 不并存写）。
- 验证：`models_test.go` 三个用例改为断言码与证据字段；`check-chat` 加 5 条断言；`check-stream` 181/0。

### 2026-11-21 · 错误信封补 `code`（第 129 周期）

- `writeProviderFailure` 增加 `code` 参数，47 个调用点归类为 8 个语义码（表 A26）；
  上游原样透传的失败不带 code —— 后端不确定的事不编码。
- 前端 `providerProxyError` / `asBytes` 失败分支补传 `payload`（此前 code 在这两处丢失）；
  `getClientErrorPresentation` 补 4 个新码的展示分支。
- 修回归：迁移后「没填 Key」被 400 归类成 `BAD_REQUEST`，用户看到「请求内容有误」；
  现在命中 `APP_KEY_MISSING`，标题回到「需要填写 Key」。
- 验证：`TestChatMissingKey` 加 code 断言 + 新增 `TestChatUpstreamFailureCarriesNoCode`；
  `check-chat` 新增 20 条契约断言。

### 2026-11-21 · 撤回三项过度迁移（第 128 周期）

- 删除 `plugin/market.go` + `/api/plugins/market-compare`、`agent/loop.go` + `/api/agent/loop-step`；
  前端恢复本地判定（`market-utils.js` 版本比较/更新清单/依赖排序、`agent-continue.js` 通道与熔断判据）。
  理由：纯函数微秒级、且 loop-step 每步都要调一次，换来的是延迟与双份实现。
- `/api/memory/index/rebuild` 请求体去掉 `conversations`，改由 `loadConversationsForIndex` 从 store 读。
- 验证：真实服务种入会话后仅凭 fingerprint 重建，`total=2 embedded=2`，上游收到 1 次 2 条请求；全量 `npm run check` 2564/0。

### 2026-11-21 · Agent 续跑决策上移（第 127 周期，M7）

- `agent/loop.go` 的 `DecideNextStep`：熔断（无进展 / 催办超限）、催办计数、通道选择（工具/标签）、完成判定；
  `POST /api/agent/loop-step`。执行体仍留在 WebView（插件工具、手机操作）。
- 前端先取决策再执行，服务不可用时回退本地判据（与 Go 逐条一致）。
- 验证：loop_test 6 用例；真实端点 6 场景实测一致；全量 `npm run check` 2564/0。

### 2026-11-21 · 记忆向量索引重建编排上移（第 126 周期，M6）

- `memoryindex/corpus.go`（语料构建 + `QuantizeInt8`，id 与前端逐字同口径）与 `rebuild.go`
  （增量 diff → 分批嵌入 → upsert/delete → commit；ready 桶复用自身 buildId；维度变化整桶重建）。
- `relay.Embed` 后台嵌入出口（无 ResponseWriter）；`POST /api/memory/index/rebuild`（10 分钟超时）。
- 前端 `ensureMemoryVectorIndex` 优先走远端重建，本地 Store 路径保留（无服务 / 关键词兜底）。
- 验证：rebuild_test 8 用例；真实端到端「首次 2 → 复用 0 → 增量 1」，上游调用次数吻合。

### 2026-11-21 · 插件版本判定与依赖排序上移（第 125 周期）

- `plugin/market.go`：版本比较（semver + 预发布）、`UpdateCandidates`、`SortUpdateFirstDeps`（依赖先行、成环不死循环）；
  `POST /api/plugins/market-compare`。页面删掉同名实现（market-utils 218 → 135 行）。
- 理由：一键更新用商店版本覆盖本地（覆盖安装先删目录），判错方向即数据丢失；判定收进服务端可被 go test 固定。
- 验证：market_test 5 用例、check-mod 新增 5 断言；全量 `npm run check` 2547/0。

### 2026-11-21 · 版本比较上移 + 插件包服务端下载（第 124 周期）

- `updatecheck.CompareVersions` / `BuildSummary`：版本比较（含预发布逐段）、资产分组与 hasUpdate 在服务端；
  `/api/app/update` 增发 `summary`，前端删掉本地实现与 GitHub 直连分支。
- `relay.DownloadPackage` + `POST /api/plugins/fetch-install`：镜像回退、zip EOCD 检查、200MB 上限、
  仅本机且只收 https；前端 `download.js`（271 行）删除，市场只发包地址。
- 验证：updatecheck 4 用例、relay/download 6 用例、check-mod 新用例；全量 `npm run check` 2534/0。

### 2026-11-21 · 公告上移 Go + APK 密钥同步（第 123 周期）

- `internal/announcements` + `GET /api/announcements`：多源兜底、UA、10 分钟缓存、后台预热、服务端归一化；
  拉取失败沿用上次成功结果（面板不空白）。前端只发一次同源请求；有效期与已读仍在页面。
- `store.SecretOverlay` + `GET/POST /api/secrets`：APK 的 Keystore 在启动/保存后同步到服务端内存覆盖层，
  代理按 keyRef 取值；不落盘。`providerKeyPayload` 不再按平台决定带 inline key。
- 验证：announcements 9 用例、secret_overlay 4 用例；真实服务冒烟（409 → 同步 → keyRef 调通）。

### 2026-11-21 · 出口退役：前端协议层清零（第 122 周期）

- 删除 `web/js/chat-providers.js`、`web/js/chat-stream.js`、`core-relay.js` 的 `requestChatJson`/`streamJsonFromDevice`、
  `core.js` 的 `window.ChatDeps`。前端不再持有对话协议实现，对话只走 `POST /api/provider/chat`。
- 补齐 Go 侧能力：流式空闲超时（`idleReader`）、思考模式 300s 超时、`toolsSkipped` 如实上报。
- 保留 `postJsonFromDevice` 等出口（搜索 / 语音 / 嵌入 / 重排 / 模型列表仍用）。
- 验证：`npm run check` 2513/0；`go test ./...` 全绿；真实 UI 端到端复验通过。

### 2026-11-21 · 对话网关 M5b+M5c（第 121 周期）

- `POST /api/provider/chat`：三协议（openai-compatible / anthropic / openai-responses）的端点、认证头、请求体、
  消息转换与思考字段都在 `chat.go`；`chat_stream.go` 读上游 SSE 并回统一帧 `{type: delta|toolcall|done|error}`，
  末帧 `final` 带整段结果；上游非 SSE 时只回一帧 `done`+`final`。
- 400 点名参数剥离重试（tools/thinking/reasoning_effort/temperature/top_p），按「地址|参数」记忆。
- 前端 `callChatAPI` 改发语义请求；页面侧协议解析与流式解析保留但不在主链路上。
- 验证：go test（三协议/流式/回退/错误/工具）；真实服务冒烟通过；`check-chat` 改为语义请求断言。

### 2026-11-21 · 模型列表请求上移 Go（第 120 周期，协议网关第一阶段）

- `POST /api/provider/models`：认证头降级（Anthropic x-api-key → Bearer，仅 401/403/404 重试）、
  响应解析与四类排错文案（空 Key 401 / HTML / 非 JSON / data 为空）进 Go；端点规则仍由前端算，
  保证与对话地址同源。凭据走 keyRef 或 inline（草稿）。
- 前端 `fetchModelList` 改为代理调用，三个调用点分别传 `providerId` / `forceInline`。
- 验证：`models_test.go` 覆盖网络行为；`check-chat` 改为代理形状断言；全量以 `npm run check` 为准。

### 2026-11-21 · 服务商代理 Key 收敛（第 119 周期）

- `store.SecretForRef` + `relay.SetSecretResolver`：代理按 `keyRef`（`provider:<id>` / `setting:<name>`）从密钥表取凭据；
  五个代理端点统一 `resolveKey`：inline key 优先（APK 的 Keystore / 测试按钮草稿），缺失才读密钥表。
- 前端 `core-relay.js` 新增 `providerKeyPayload`：Web 只发 keyRef，`__nodeBase` 存在或 forceInline 时才带请求体 key。
- 验证：go test（解析/优先级/400/坏表）；check-data 新增断言；真实服务冒烟仅凭 keyRef 调通嵌入代理。

### 2026-11-21 · 嵌入 / 重排序代理上移 Go（第 118 周期）

- `internal/relay/embed.go`：新增 `POST /api/provider/embeddings|rerank`，服务端负责端点拼接、请求体与响应归一
  （嵌入 `{embeddings, dims}`；重排按分数降序的 `{index, relevanceScore}`），复用 `fetchProvider` / SSRF / 错误信封。
- 前端 `model-api.js` 远程分支改经 `postProviderProxy`；对话模型兜底与本地校验不变。
- 验证：go test（形状/排序/过滤/空结果/错误透传/校验）；check-data 新增代理断言；全量以 `npm run check` 为准。

### 2026-11-21 · 后端掉线感知（第 117 周期）

- 前端 `server-health.js`：8s 探针 `/api/server-info`，连续 3 次失败整页切到「后端服务器异常」失败视图；
  「查看详细」展示掉线前缓存的最后 10 分钟服务端日志（15s 增量拉 `/api/logs/tail`，页面内存 ≤400 条），
  「重新加载」刷新网页（模块标志 + 按钮禁用防连点）。
- 恢复自动隐藏并广播 `elaina:backend-revived`：APK 转发层复位 `nodeDown` 并重探插件路由；桌面无监听者。
- 服务端 `/api/server-info` 成功请求进入日志静默名单（探针不刷内存缓冲）；`modal.js` 支持 `plain` 纯文本正文。
- 验证：check-log 新增「后端掉线失败页与日志缓存」用例通过；全量以 `npm run check` 输出为准。

### 2026-11-21 · 前端计算与协议上移 Go（第 116 周期）

- 向量召回：`memoryindex.Search` + `POST /api/memory/index/search`（int8 余弦，公式与前端同口径），页面只发查询向量与 topK；
  前端调用失败回退桶内本地算分（file:// 模式与旧服务端不受影响）。
- 设置归一：`store/settings_normalize.go` 移植 `loadSettings` 的纯归一，在 `MigrateIfNeeded` 与手机旧 Store 导入后各跑一次
  （幂等、未知键保留、有变化才落盘）；老单键 `tavilyApiKey` 直接转进密钥表。前端 loadSettings 与四个结构性迁移原样保留。
- 服务商代理：`internal/relay` 新增 `/api/provider/search|tts|asr`（Tavily / 自定义源、四家 TTS、两种 ASR；TTS 回二进制音频），
  `resolveTarget` 与 `/api/relay` 共用 SSRF 口径；前端 `core-relay.js` 新增代理调用层，`NODE_FIXED_PREFIXES` 增加 `/api/provider/`。
- 兼容：数据格式零变化；凭据随请求体传入、服务端只用不落盘；无本机服务时联网搜索 / 云端语音不可用（正常模式都有内嵌服务）。
- 验证：`go test ./...` 全绿；check-browser / check-chat / check-stream / check-data / check-security / check-agent 通过；
  全量以 `npm run check` 输出为准。

### 2026-11-11 · 访问密码改存 config.json

- 界面改密后新密码明文写入 `data/config.json` 的 `password` 字段并删除旧密码文件（auth.json / web/.local-auth.json）；启动时 config 密码权威派生哈希、不再重建 auth.json。
- 向下兼容：config 没写 password 时旧 auth.json 照常生效；config 管理状态下 UI 仍可改密（写 config），409 拒绝分支移除，设置页输入框不再被禁用。
- 实现：`auth.SetPasswordInMemory` / `auth.ClearSessions`（`SetPassword` 重构复用）、`config.SetConfigPassword`（保留字段 / 缺失建最小对象 / 损坏拒绝覆盖 / 原子写）、Server 注入 configPath；设置页与登录页提示同步。
- 验证：go test（config/auth/httpapi 新用例：保留字段、删文件不动会话、改密写 config + 重启模拟）；`check-security` 新增改密写 config / 删 auth.json 断言；全量以运行输出为准。
- 检查基建：并发全量假红根因修复——`run-checks` 按 worker 给子进程注入不相交的 `ELAINA_CHECK_PORT_BASE` 端口区间，`startGoServer` 默认把 `ELAINA_CONFIG_FILE` 指到各自 DATA_DIR（改密用例写共享配置会让后启动的模块带起密码）。

### 2026-11-10 · 提示词层级 + 向量表 v4 + 旧值转换

- 提示词：system 消息统一带 1-5 级标签（宿主系统 / 用户设定 / 插件提示 / 运行时能力 / 记忆资料），
  记忆规则与记忆数据拆开；核心协议的事实优先级不再用数字编号，避免与提示词层级冲突。
- 向量：`vectors` 改 `(fingerprint, id)` 复合主键 + `vector_buckets`（dims / ready / build_id）；
  新增 `begin`（无条件接管同指纹构建）与 `commit`（校验 buildId），未 commit 的桶读出为空；
  删除按指纹收窄，维度冲突 400、旧 build 409、超大请求 413。
- 前端：对话模型兜底指纹固定为 `chat-keywords|int8q1|kw2`，中文关键词改 2-gram；重建走
  begin→upsert(buildId)→commit，409 时清空本轮索引；查询维度与桶不一致时重置桶回退关键词。
  兜底提示词补输入边界、JSON 结构与 1.0/0.7/0.3/0 评分标尺。
- 旧值：`legacy_core_migrated` 真正生效（置位后残留记忆只归档不导入）；备份移动整批回滚、
  恢复合并全部备份目录；分类记忆按类目合并，空类目写 `[]`；`conversations.json` 按 id 合并 +
  完成标记；`store.json` 双份时先补缺失键再归档；手机迁移只补空键并过滤无用键；
  旧设置包内嵌 Key 在删除字段前转进密钥表；前端不再写旧单卡镜像，记忆旧键移出 DATA_KEYS。
- 内嵌 Key 转存补口：Go 启动迁移与手机导入后就地转存（`MigrateEmbeddedLegacySecrets`，
  名单与前端 `API_SECRET_NAMES` 对应），APK 原生读取分支把密钥表里 Keystore 缺的名字回填进
  Keystore —— 「只起服务不开页面」与「只装 APK」两个场景的老 Key 不再丢。
- 验证：`go test ./...` 全绿；`check-agent`、`check-stream`、`check-mod`、`check-system`、
  `check-data`、`check-chat`、`check-frontend`、`check-security` 通过；`npm run check` 全量
  通过，具体通过数见最后一次运行输出。

### 2026-11-10 · 手机数据统一到 Go store

- 服务模式启动时把旧 `filesDir/store.json` 一次性迁入 Go store（标记 `main/.mobile-store-migrated`，旧文件改名 `.migrated-*` 保留）；插件状态在文件缺失后回退 Go store。
- 手机 `store.js` 原生后端改走绝对 `__nodeBase + /api/store`（`X-Store-Client`），`store.cache.json` 只在服务未就绪时兜底读；加载用 replace 语义。
- 手机备份 / 数据面板 / 局域网共享改走 `/api/data/*`；`chat-backup.js` 删除。
- 手机 LAN 共享双向放开：service mode 允许无访问密码、仅 6 位验证码的临时共享；PC 端仍要求访问密码。

### 2026-11-10 · 密码规则放宽 + 局域网共享验证码

- 密码规则改为 ≥8 位、数字 + 其他字符（字母或符号），不再强制大小写；客户端提示、登录页与重置说明同步。
- 局域网共享改为 5 分钟有效、6 位随机验证码；`/api/auth/login` 同时接受验证码与访问密码（旧接收端兼容），连错 5 次自动换码。
- `host=127.0.0.1` 时共享临时监听 `0.0.0.0` 的随机端口，只暴露登录与导出；主应用仍只绑回环。

### 2026-11-09 · 基础服务端 + 数据层

- 同端口 HTTP/HTTPS 复用（首字节 `0x16` 分流）、自签证书（`crypto/x509`，不依赖 openssl）
- 静态资源（`web/`、`mods/`）、路径穿越与隐藏文件拦截、Host 白名单、跨站请求拦截
- `data/config.json`：端口 / host / HTTPS / 自定义证书路径（环境变量优先）
- 访问密码 / 会话 / 改密 / 防爆破 / 密码强度；`data/auth.json`、`data/sessions.json` 格式兼容
- `/api/server-info`、`/api/ping`、`/api/auth/*`、`/api/client-log`
- 端口扫描与「已有实例」识别（退出码 3）
- `/api/store` GET/POST、`/api/store/stream`（SSE，25 秒心跳、跳过发起方）
- 磁盘布局与 `server/store.mjs` 对齐：`data/main/store.json`、`characters/`、`conversations/`、
  `memory/`、`voice-samples/`，含旧单文件 `store.json` / `conversations.json` / `memory.json`
  与 `data/` 顶层目录收进 `main/` 的一次性迁移；参考音频拆分 / 拼回
- `go test ./...` 覆盖：scrypt RFC 向量、密码强度、防爆破、网络边界、store 读写/迁移/语音样本、HTTP store 往返

体积：`go build -trimpath -ldflags "-s -w"` 产出约 9.9MB 单文件（M1 时点；M2 加入 goja 后约 18MB）。

### 2026-11-09 · M2 插件宿主与收窄 ctx 契约（方案二）

- 新增 `internal/plugin`：扫描 `mods/`、生成 `/mods/index.json`（字段与 `server/mods.mjs` 一致）、
  装载 `manifest.server.entry`、分发插件路由、解析插件静态目录、上传目录按二进制流返回
- 入口只允许 `export function register(ctx)`，`import` / `require` 直接拒绝（goja 无 ESM）
- `ctx.fs` / `ctx.path` / `ctx.zip` / `ctx.exec` / `ctx.base64` / `ctx.utils`；
  `fs-read` / `fs-write` / `exec` / `zip` 四个新能力名，调用点全部先过 `need(capability)`
- `ctx.fs` 路径限制在插件目录内；解压走宿主唯一实现（体积上限 / 危险扩展名 / GBK / 路径穿越）
- 请求体由宿主预读为 `request.body`，不再把流暴露给插件；handler 返回 `false` 可继续下一个路由
- Node 宿主 `server/mod-server.mjs` 同步同一套 ctx 与能力名；`ctx.readJson` 改为读 `request.body`
- 重写 `mods/pet-1.1.0/server.mjs`（`ctx.exec` + `ctx.base64`）与
  `mods/live2d-models-1.0.0/server.mjs`（`ctx.fs` / `ctx.path` / `ctx.zip`）；
  manifest 能力分别为 `route-register,exec` 与 `route-register,static-read,fs-read,fs-write,zip`
- 验证：`node scripts/check-mod.mjs` 399 通过 / 0 失败；`go test ./...` 全绿；
  真实服务里 `/api/live2d/models`、`/live2d/vendor/*`、zip 上传 / 重命名 / 删除均通过
- 文档：`开发文档.md` 表 A23 与 `开发文档-变更史归档.md` 第 24 周期变更史已同步

**注意**：`mods/` 不入库（见 `.gitignore` 与 `.aiinclude`），这两个内置插件的改动要同步到插件仓库
（XYZ921746/web），否则发行版里仍是旧写法。

### 2026-11-09 · M3（部分）relay 中转

- 新增 `internal/relay`：`POST /api/relay`，把 AI 请求搬到服务端发出，绕开浏览器 CORS
- SSRF 防护：协议白名单、云元数据地址拒绝；本机与局域网来源可访问内网服务商，公网来源不许打回环/内网；
  拨号器按解析出的 IP 再判一次并直接拨 IP（防 DNS rebinding 的 TOCTOU），不走系统代理
- 转发语义：剥离 Host/Cookie/Origin/Referer 等浏览器身份头、`accept-encoding: identity`、
  手动跳转（3xx 原样返回）、GET/HEAD/POST/PUT/PATCH/DELETE、32MB 请求体上限
- 超时：默认 120s、最短 1s、硬顶 10 分钟；等响应头与正文空闲都计时，收到数据就续期
- 流式：SSE 逐块 flush、`X-Accel-Buffering: no`；TLS 握手类失败自动用 TLS 1.2 重试一次
- 追踪：请求/响应摘要进日志（`[Chat] 提问 / 回复`），图片只记大小不记 base64；
  流式响应里 `data:` 行的报错也能挖出来
- 验证：`go test ./internal/relay` 覆盖转发、头过滤、SSRF、方法/协议校验、上游错误透传、
  SSE、等头超时、摘要/报错解析；真实服务 + 本地 echo 上游冒烟通过

### 2026-11-09 · M3（部分）日志缓冲与查看器接口

- `logx` 增加 3000 条环形缓冲：每条日志都进缓冲，不受落盘级别约束；
  `/api/logs/tail` 读取时按级别 / 模块 / 关键词过滤，新→旧返回
- 增量游标支持 `since`（时间戳）与 `sinceSeq`（同毫秒内的写入序号），
  只给 `since` 时保持严格 `>` 语义
- `/api/logs/settings` GET/POST：落盘级别、控制台级别、对话追踪开关可在运行期调整；
  日志全文改用 `Tracef`，关掉追踪只影响全文，提问/回复摘要仍保留
- 验证：`go test ./...`（缓冲过滤 / 游标 / 级别控制 / HTTP 路由）全绿；
  真实服务冒烟：`/api/logs/tail` 返回启动日志与模块标签，改级别后新 DEBUG 不再落盘

### 2026-11-09 · M3（部分）agent 文件接口

- 新增 `internal/agent`：`/api/agent/roots|ls|read|write|delete`，以及 `internal/pccmd` 的 `/api/agent/exec`
- 档位与 Node 版一致：off 整块关闭；strict 每次写 / 删都要 `overwrite` / `confirmed`；
  auto 允许写但禁止删除；full 全放行。档位以 store 里的 `agentAccess` 为准，
  请求参数只在设置缺失时兜底（不让前端自己宣布自己是 full）
- 路径支持 `%DESKTOP%` / `%DOCUMENTS%` 等别名与 `~`；根目录探测含 OneDrive 变体
- 应用目录内非 full 档禁止写 `.html/.js/.svg/.exe` 等可执行类型；删除守卫覆盖盘符根、
  项目根、应用目录、系统目录与 Program Files
- `read` 上限 300KB、`write` 上限 1MB；错误文案带真实位置提示，AI 下一轮能自己纠正
- `/api/agent/exec`：危险命令规则表（删除 / 关机 / 注册表 / 下载执行 / 管道直灌 shell / 重定向系统路径等），
  strict 每条都要 `approved`、auto 只拦危险命令、full 全放行；30s 超时、2 万字符输出截断、
  PowerShell 强制 UTF-8、命令作为单个 argv 交给 shell
- 验证：`go test ./...`（列表排序 / 读写 / 确认分支 / auto 禁删 / 应用目录守卫 / 档位来源 /
  别名展开 / 危险命令分类 / 超时与截断）全绿；真实服务冒烟：roots / ls / read / strict 写确认 /
  auto 禁删 / 确认删除 / exec full 执行 / strict 未确认拒绝 / auto 危险命令拒绝

### 2026-11-09 · M3 完成：备份 / 插件 / 技能 / MCP / 浏览器 / 活动 / 局域网 / 版本检测

- `internal/zipx`：全库唯一 zip 读写与解压安全规则；`internal/plugin/zip.go` 改为薄包装
- 备份：`/api/data/export|import|info`，v1/v2/v3 布局与 merge/replace 语义对齐 `server/store.mjs`
- `internal/packages`：插件 / 技能扫描、安装、卸载、README / SKILL.md、备份收集与恢复
  （`/api/plugins`、`/api/skills` 全部接口）
- `internal/mcp`：stdio + Streamable HTTP 客户端与注册表；`/api/mcp/*` 五个接口
- `internal/browser` + `internal/wsx`：CDP 浏览器（临时 profile、只绑回环、URL 白名单、空闲关闭）
- `internal/activity`：前台窗口 / 进程（PowerShell，UTF-8 / GBK 双解码，带缓存）
- `internal/lanshare`：`enable` / `export` / `pull`，30 分钟开关与私网 SSRF 校验
- `internal/updatecheck`：GitHub Release 检测（缓存、错误归一化、公共 DNS 直连、hosts 证据）

### 2026-11-09 · M4：运行时与打包切到 Go

- `启动.bat` 运行 `server-go/bin/elaina-server.exe`（缺失时用本机 Go 编译，不再回落 Node）
- `dist/Windows/shell/ShellHost.cs` 启动 `server\elaina-server.exe`；`Form1.cs` 改用
  `ServerExited` / `ServerExitCode`；日志 `app/logs/server.log`
- `dist/Windows/build-installer.cmd` 编译 Go 二进制，包内不再带 `node/`
- `scripts/check-go.mjs`（build / vet / test，无 Go 时环境性跳过）已登记进 `run-checks.mjs`
- README、`开发文档.md` 第 2/4/8/11 节同步；`go test ./...` 与 `npm run check` 全绿

### 2026-11-09 · M4 续：安卓 APK 服务端迁到 Go（用户授权 D10 例外）

- 服务模式：`ELAINA_SERVICE_MODE=1`、`ELAINA_PORT_FILE`、`ELAINA_PLUGIN_STATE_FILE`；
  Origin 固定 `https://localhost` + CORS；`/api/ping` / `/api/mods/status` / `/api/shutdown`
- `ElainaNodeService.java`：ProcessBuilder 执行 `nativeLibraryDir/libelaina_server.so`，
  端口文件轮询 → Messenger，stdout 转 logcat，停止走 `/api/shutdown`
- `build.gradle`：`ELAINA_LOCAL_SERVER` 开关、`jniLibsServer` 独立目录、`useLegacyPackaging=true`、
  versionCode 12；`sync-web.mjs` 交叉编译 arm64-v8a / x86_64
- 验证：Android 15 x86_64 模拟器跑通 debug APK 的 exec / 端口 / 插件路由 / logs / shutdown

## 下一个

- 内置插件源码在插件仓库（XYZ921746/web），`mods/` 不入库；修改 `mods/*/server.mjs` 时要同步过去。
- AI 协议网关化（M5）：relay 从透明管道升级为协议感知网关（SSE 解析、参数兼容重试、Key 服务端存储），
  搬完 `core-relay.js` 的三级出口与 `chat-providers.js` / `chat-stream.js` 的协议层。先写设计说明再动。
- embedding / rerank 代理：与 `/api/provider/*` 同形状的端点；届时记忆查询向量也可随之上移。
- Agent 主循环：评估「Go 编排 + 浏览器回调执行 mod 工具」的双循环方案，前置条件是协议网关先落地。

## 待确认

- `elaina_open_character_card`（旧格式的「当前生效角色卡」）在 Node 版里也不落盘，
  重启后消失；Go 版保持同行为，若前端仍需它需要单独立项。
- 安卓 arm64 发布包未在 arm64 环境实测：本机是 x86_64 Windows，Android Emulator 37.2
  明确拒绝 arm64 系统镜像（`Avd's CPU Architecture 'arm64' is not supported by the QEMU2
  emulator on x86_64 host`）；直接拉起自带 QEMU 2.12 的 aarch64 设备又卡在 ranchu 无 PCI
  总线（`PCI bus not available for virtio-snd-pci` / `hda`），未能在本机得到可用 arm64 环境。
  已用 release 双 ABI 测试包（`-PelainaReleaseAbis=arm64-v8a,x86_64`）在 x86_64 模拟器验证
  R8 之后的 exec / ping / 插件路由 / logs / shutdown；arm64 二进制本身只做了 ABI/ELF 与打包校验。
- 若日后有 arm64 真机或 arm64 host：装 release APK，确认 `:node` 执行 `libelaina_server.so`、
  `/api/ping` 的 `runtime=go`、插件路由可调即可补上这一格。

## 约束（每次运行都要遵守）

- 不修改 `android-app/`，除非用户明确授权
- 不用 `git checkout` / `restore` / `reset --hard` / `stash drop`（D17）
- 不新增 npm 依赖；不执行 `git commit`（用户未要求）
- 新增注释只写「为什么」（D8）
