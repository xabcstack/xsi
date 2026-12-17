# XSI 维护者指南

[中文 README](../README.md) · [English README](../README.en.md) · [贡献指南](../CONTRIBUTING.md) · [Contributing](../CONTRIBUTING.en.md) · [性能与结算一致性验证](performance-review.zh-CN.md)

本指南说明账号继承、运行时缓存、计费结算和服务集成，供维护者与部署人员查阅。基础安装与调用示例见 README。支付、邮件与广播服务独立部署，集成时需确认所用服务支持相应接口。

- [账号树与管理权限](#accounts)
- [运行时缓存与持久配置](#runtime-cache)
- [运行与计费约定](#operations)
- [xAI 图片与视频](#xai-media)
- [XPAY 支付集成](#payments)
- [商品目录](#products)
- [广播服务](#broadcast)

<a id="accounts"></a>

## 账号树与管理权限

XSI 用账号树表示上下级关系。符合条件的账号可以通过同一套管理 API 管理自己的后代。租户配置、上游 Key 和平台级操作还要分别检查租户所有者和平台管理员权限。判断函数见 [user_handler.go](../api/handler/user_handler.go)。

| 概念 | 判断或字段 | 用途 |
| --- | --- | --- |
| 平台管理员（root） | `DNA == "."` | 账号树的根，可跨租户管理后代。 |
| 租户所有者（Owner） | `ID == OID` | 管理本租户的上游 Key 和配置。所有者身份本身不授予跨子树的账号管理权。 |
| 直属父账号 | `PID` | 记录直接上级，用于统计直属子账号和判断套餐是否跟随父账号。 |
| 所属租户 | `OID` | 标识账号使用的租户配置。 |
| 祖先路径 | `users.dna` | 记录从根到直属父账号的 ID 序列，不含本账号的 ID。 |

### 管理和创建子账号

账号通过认证后，[canManageUserTree](../api/handler/auth.go) 检查以下三个条件。控制台根据 `/dashboard/status` 返回的 `manage` 决定是否显示子账号管理入口。

- 每日 Token 上限 `TPD` 严格高于 `TPDThreshold`（800,000,000）。
- `UserLimit > 0` 或已有直属子账号（`UserN > 0`）。
- 账户余额严格高于 `USER_API_BALANCE`（默认 100）。

创建新子账号还要求 `UserN < UserLimit`。root 不受以上条件限制。非 root 操作者的 `UserLimit < 64` 时，创建或管理子账号会将目标的 `UserLimit` 置为 0。达到 64 只表示可以授予相应额度，目标账号仍须满足管理条件。

[自助注册](../api/handler/sign_handler.go)和管理员创建子账号是不同流程。注册时 `UserLimit` 默认为 1。单租户模式下，注册账号从 root 继承线路、费率、角色及请求和 Token 限额。多租户模式下，新注册账号成为独立租户的所有者。

### 策略继承和额度

创建子账号时，`inheritChildPolicy` 使用事务内锁定的父账号记录，确保线路、费率、访问权限和初始授信使用同一份策略。

- 继承线路 `Level`、路由模式 `Gear`、角色 `Role`、每日额度 `DailyLimit`、模型及线路映射，以及 `Resources`、`AllowIPs`、`AllowModels`、`ModelLimits` 和 `AllowLevels`。
- 子账号的 `Rates` 不低于父账号。普通父账号创建时，`Factor` 与父账号相同，`UserLimit` 不超过父账号。Owner 创建时，`Factor` 不低于父账号，`UserLimit` 受系统上限约束。每分钟、每小时和每日的请求与 Token 限额均不超过父账号。
- 普通父账号更新子账号时，重新约束线路、映射、费率和限额。直接设置 `Level`、`Factor`、`LevelMapper` 和 `Role` 需要 Owner 权限。修改父账号策略后，不能假定所有后代已同步更新。涉及整棵子树的权限变更应单独核对作用范围。
- 当账号不是 Owner 且 `PID != 0`、`PID != OID` 时，`/dashboard/status` 返回 `plan_follows_parent=true`。控制台只显示充值入口。带订单号的履约请求如试图变更该账号的 `Level`，网关返回 HTTP 409。若款项已收取，支付方需核对订单并处理退款。
- 普通父账号授信时，额度从父账号对应的余额项转出，按 `子账号 Rates / 父账号 Rates` 折算。回收和删除时需要区分余额来源、欠款与手续费。删除 `TPD` 不高于门槛的子账号时不退回正余额。跨线路的特殊情况见[额度与线路变更](#level-balance)。

### 查询后代

子账号的祖先路径由父账号的 `DNA`、父账号 ID 和一个句点拼接而成。例如，`.1.5.12.` 的直属父账号是 12，祖先依次是 1、5、12。

`isAncestor(a, b)` 检查 `b.DNA` 是否包含 `.a.ID.` 这一完整片段。查询账号 X 的所有后代时，使用 `X.DNA + X.ID + "."` 作为前缀，配合 `idx_users_dna_pattern` 索引。新增管理接口时，应分别验证本人、直属子账号、更深层后代和其他租户的访问结果，见[租户边界](#tenant-scope)。

<a id="runtime-cache"></a>

## 运行时缓存与持久配置

### 模型解析与 ModelMapper

[getModelWithConfig](../api/handler/proxy_handler.go) 按以下顺序解析模型名。

1. 若存在该账号和请求模型的故障转移记录，直接返回备用模型。
2. 查询账号的 `ModelMapper`，先匹配完整名称，再匹配通配符。
3. 查询 Owner 的 `ModelMapper`。
4. 由 `findOptimalFor` 在该租户可用的模型中进行模糊匹配。命中后，对候选名称再依次应用账号和 Owner 映射。
5. 未命中时保留原名。仅符合模型名称规则的原名会写入缓存。

模糊匹配比较模型家族、模态、版本和变体等信息，见 [model_match.go](../api/internal/xstring/model_match.go)。需要稳定指向特定上游模型的别名应显式配置 `MODEL_MAPPER`。模糊匹配和名称映射不能替代模型访问控制。

### 线路解析与 LevelMapper

`Level` 标识上游 Key 池。`getLevelWithConfig` 根据 `Gear` 选择映射来源，未匹配时返回账号的 `VirtualLevel`。

| 路由模式 | 查询顺序 | 写入运行时缓存 |
| --- | --- | --- |
| `Gear > 0` | Owner 的 `RuntimeLevelMapper`，再查 `LevelMapper` 的精确规则和通配符 | Owner 的 `RuntimeLevelMapper` |
| `Gear <= 0` | 账号 `LevelMapper` 的精确规则和通配符 | 内存中账号对象的 `LevelMapper` |

命中通配符或使用合法模型名的默认线路后，会缓存精确结果。Owner 的运行时缓存采用写时复制，避免改变已有请求的配置快照。

### 请求快照与持久配置

`snapshotUserState` 返回请求使用的账号快照。修改该快照不会更新缓存。模型别名解析后的精确结果通过 `cacheResolvedModel` 写入内存中的账号对象，线路结果由 `cacheResolvedLevel` 写入上表所列位置。

运行时生成的映射不应覆盖 Owner 的持久配置。变更映射解析、配置加载或每日清理逻辑后，检查新增缓存是否生效、旧快照是否隔离、配置更新是否使旧缓存失效，以及清理时是否保留仍需要的规则。见[模型映射测试](../api/handler/model_mapper_cache_test.go)和[线路映射测试](../api/handler/level_mapper_cache_test.go)。

### 账号缓存与写入

- 按数字 ID 缓存账号，凭据索引指向账号 ID 和对应的 `EncryptionKey` 密文。缓存命中时，在同一把读锁内核对密钥后缀和密文，复制请求快照。首次加载按完整凭据或 ID 合并并发查询，依次查询 Redis 和 SQL。
- 普通代理请求在内存中计数、扣费。根据 `STATS_INTERVAL` 和 `SYNC_ENABLE` 的设置投递保存任务。后台按账号串行保存，复制快照后释放内存锁，再执行存储操作。批量权限更新按账号排序加锁，在事务内复核子树，释放整棵树的锁后再逐个同步。
- 多节点模式下，按账号记录待写入的请求数、扣款金额和对应的余额来源。后台在 Redis 中比较读到的版本，写入冲突时合并本机增量再尝试，单次最多尝试三次。耗尽次数后保留增量，后续保存继续处理。配置通知以 SQL 为准，共享用量从 Redis 合并。从存储加载账号后，仅在缓存中该账号仍然缺失时才回填。
- 后台消费写入 SQL 时要求请求数和累计消费都不回退，至少一项增加。两项都相同时，迟到的消费快照不能覆盖新授信。清理过期额度允许计数不变，多节点首次加载账号并清理过期额度时还会核对 SQL 行的 `updated_at`。
- 自动清理把 Redis 活跃索引作为候选列表。执行删除前复查内存活动、待保存消费和共享状态，SQL 在自动清理时只删除已过期、没有直接子账号的非 root 账号。已删除账号的在途结算和排队保存不能重新创建账号。

### 统计保存与跨节点报表

单节点的常规用量留在内存，由维护任务分批保存。多节点统计只合并队列中已有的请求，每批最多 32 笔。日、月及配额字段按账号一起检查版本并写入。维护任务按约 256 个字段分批，避免拆开同一账号。多节点报表批量读取共享统计，本机尚有待写数据时优先展示本机快照，报表读取不改写结算缓存。

多节点写入的 Redis 账号与统计 JSON 带有内部版本字段 `_v`，用于区分数值相同的独立写入和重复执行同一写入。无版本记录首次写入时按原文比较。该字段不属于 SQL 模型或外部 API。升级前应确认所有写入方都遵循相同的版本检查规则。

若日志出现 `Failed to unmarshal usage data for`，先根据日志中的字段定位 Redis 哈希 `XAI:Usage` 里的异常记录。保留原值和时间信息，核对受影响账号的日、月及配额数据。进程内可能还保留待写增量。恢复前应协调各节点的写入，核实备份时间点与已入账部分，避免直接覆盖新数据或重复计入增量。

[main.go](../api/main.go) 将 `SIGHUP` 用于触发保存检查点。收到 `SIGHUP checkpoint failed` 日志后，应检查失败原因、后续保存结果和实际账目。强制终止进程可能丢失尚未保存的增量。回归测试和适用范围见[性能与结算一致性验证](performance-review.zh-CN.md)。

<a id="operations"></a>

## 运行与计费约定

### 1. 计费结算

HTTP 代理通过 `serveThenSettle` 在 `defer` 中调用一次结算函数。正常返回、客户端断开或发生 panic 时均会进入该函数，panic 在结算后继续抛出。`responseWriter.Write` 将完整的上游数据块交给用量跟踪器，包括下游写入失败的部分。结算函数执行完毕并不保证数据已持久化。进程被强制终止时，`defer` 也可能无法运行。见 [HTTP 中断测试](../api/handler/proxy_abort_recovery_test.go)。

[Responses WebSocket](../api/handler/ws_openai_responses.go) 面向 Codex CLI 和 App。首次 `response.create` 决定上游连接。连接建立后，一条客户端会话只对应一条上游连接，网关不会在会话中途重连或自动重放请求。

- 同一时间只允许一个进行中的响应。终止事件到达前再次发送 `response.create` 会收到错误事件。单独的 `error` 事件不会结束当前请求。
- 对于触发换 Key 的上游账号错误，网关将该 Key 暂时停用，以关闭码 `1013` 结束会话。客户端重连后需重新发送完整请求。
- 已收到终止事件时，按事件中的用量及对应计费规则结算。失败的终止事件缺少可用的上游用量时不计费。中继结束时，`settleOpenTurn` 处理已发给上游但尚未收到终止事件的请求。见 [Responses 会话测试](../api/handler/ws_openai_responses_test.go)。

Live 与 Responses 会话在后续准入检查时重新核对握手凭据的后缀和密文。网关收到换钥更新后，即使新旧凭据的后缀相同，也会拒绝旧会话的新请求。

### 2. 超时、故障隔离与连接恢复

- `RESPONSE_HEADER_TIMEOUT_SECS` 控制等待上游响应头的时间，默认 1800 秒。应与应用和反向代理的各层超时一起核对。
- 模型失败计数与故障切换状态使用 `(OID, 模型)` 作为键。阈值判断、定时恢复和过期清理仅作用于所属租户。
- Redis Pub/Sub 的 `KeyChange`、`UserChange` 等订阅失败后会退避重连。断线期间的消息不会重放，恢复连接后应核对各节点状态。
- 浏览器通过 `openai-insecure-api-key.<key>` 子协议提交的 XSI Key 在建立上游连接前被剔除。该处理不影响网关与客户端之间的子协议协商。

### 3. 请求体大小限制

`REQUEST_BODY_LIMIT_BYTES` 默认值为 200 MiB，设为 `0` 可关闭网关这一层的限制。非 GET 请求声明的 `Content-Length` 超过上限时，网关可在读取前返回 HTTP 413。读取时还会检查实际字节数，支持解压的请求按解压后大小计算。反向代理可能有独立的限制。

### 4. 上游路由与换 Key 重试

首次请求（`setProxyRewrite`）与换 Key 重试（`sendHTTPRequest`）共用 `applyProviderRoute`。每次都按当前上游服务商的规则设置路径和鉴权头。新增路径映射后，应验证首次请求和重试两种情况，见 [TestRetryUsesFirstAttemptProviderRoute](../api/handler/proxy_retry_route_test.go)。

普通轮询的游标读取和写入分别具有原子性，整个递增过程允许并发覆盖，不能假定各 Key 的请求数严格相等。单 Key 池跳过递增。重试时，`NextMatching` 在同一份池快照中依次扫描候选，避免其他请求推进游标时漏掉可用 Key。

### 5. 请求与流式用量解析

[processBody](../api/handler/proxy_handler.go) 对非 multipart 的 JSON 请求调用 [scanRequestBodyFields](../api/handler/request_body_fields.go)，通过 `gjson.GetTopLevelBytesUnique` 一次读取 `model`、`stream`、`prompt_cache_key`、`speed` 和 `service_tier`。当请求体以 JSON 对象开始时，即使声明了其他媒体类型，也会执行该检查。

- 上述字段如有重复或大小写变体，网关会拒绝该请求。新增影响路由、权限或计费的字段时，需要一并更新扫描和校验逻辑。Responses WebSocket 也对其读取的事件字段执行唯一性检查。
- `requestImageModel` 在需要估算 `image_generation_call` 的图片用量时，才读取请求中的工具模型，见 [TestImageToolModelIsReadOnlyWhenAnItemNeedsIt](../api/handler/usage_snapshot_test.go)。
- 对不含用量的非终止 SSE 事件，`applyStreamEventEnvelope` 提取模型和计费速度。解析时借用当前事件的字节缓冲区，模型名变化时复制后再保存。变更快速解析逻辑时，应运行 [TestStreamEventEnvelopeMatchesDecodedEvent](../api/handler/sse_usage_tracker_gate_test.go) 核对结果。

<a id="tenant-scope"></a>

### 6. 租户边界

- 管理关系由 DNA 决定。`/x-users/{id}` 的更新和删除、批量授信、定向 `/x-news` 仅作用于操作者的 DNA 后代。修改自己走自我更新，任何账号都不能删除自己。root 是所有账号的祖先，可管理跨租户的后代。
- 越出管理范围时，指定数字 ID 的更新、删除和定向通知返回 `403`。账号名与邮箱只在自己的子树内解析，更新、删除账号与创建通知时找不到会返回 `404`。批量授信会跳过范围外的账号。
- 租户上游 Key、`/x-config`、`/x-conf`、`/x-info` 只允许 Owner 管理本租户。root 同样遵守 `OID == ID`。租户配置 `MODEL_MAPPER`、`LEVEL_MAPPER`、`MODEL_LIMITS` 经 `GetTenantMembers` 按 OID 枚举成员。`editUserRouting` 在账号锁内检查归属与筛选条件，SQL 只更新选定的路由列及时间戳。
- 新账号的 `ID` 与计数由服务端决定，不接受客户端输入。回归测试见 [user_tenant_scope_test.go](../api/handler/user_tenant_scope_test.go)。

### 7. 构建与部署

[拉取请求检查](../.github/workflows/pull-request.yml)运行 Go 构建、静态分析、竞态检测、文档和控制台检查，不包含发布步骤。

[主分支工作流](../.github/workflows/build.yml)包含测试、镜像发布和生产部署。使用自己的镜像仓库时，请先核对镜像名称及 `DOCKER_HUB_USERNAME`、`DOCKER_HUB_ACCESS_TOKEN` 等配置。主分支手动触发工作流或推送带 `[prod]` 标记的提交都可能触发生产部署。启用前请检查目标主机、部署目录、`PROD_IP` 和 `HOST_SSH_KEY`，避免误操作。自部署步骤见 [README](../README.md) 和 [Compose 模板](../docker-compose.example.yml)。

控制台的 JS 和 CSS 引用使用内容哈希 `?v=<hash>`，部署时生成的 `config.js` 除外。修改静态资源后，在仓库根目录运行以下命令更新引用并校验。

```sh
bash pages/scripts/bump-assets.sh
bash pages/scripts/bump-assets.sh --check
node pages/scripts/check-pages.mjs
```

`render-config.mjs` 在构建时也会更新版本号。Chart.js、二维码和图表脚本通过 `loadLazyScript` 按需加载，地址定义在 `<meta data-lazy-script>` 中，调用方应等待加载完成。

### 8. 高并发部署排查

先记录目标并发量、连接建立失败率、响应延迟和上游连接复用情况，再判断瓶颈所在。以下观测方法适用于安装了相应工具的 Linux 主机。

| 现象 | 建议核对 |
| --- | --- |
| 突发连接建立失败 | 用 `ss -ltn` 查看实际监听地址和队列，观察 `nstat` 中 `TcpExtListenOverflows`、`TcpExtSyncookiesSent` 的变化。结合 Nginx 的 `listen ... backlog` 与内核 `net.core.somaxconn` 判断是否存在排队压力。 |
| 无法建立更多上游连接 | 检查代理进程和 API 进程的文件描述符用量与上限，以及 Nginx 的 `worker_connections`。代理同时需要客户端和上游连接，连接复用、流式请求和协议多路复用都会改变实际需求。 |
| 长连接频繁中断 | 对照请求日志核对反向代理、负载均衡器和网关各自的超时设置，区分等待上游响应头、流式响应空闲和客户端提前断开。 |

调整参数前保存原配置，每次只改变一个因素，在相同负载下复测。修改 Nginx 后先检查配置，再按部署流程重新加载并复查指标。内核网络参数会影响同一主机的其他服务，应评估影响范围并保留回滚方案。

### 9. 计价与模型广场

网关用人民币记录额度。价格表中的基础单价与实际扣费应分开核对。对于按量项目，将用量换算到定价单位后，按 `用量 × 单价 × 模型 Rates × 账号 Rates × 账号 Factor` 计算相应费用。模型 `Rates` 可配置，默认价格表常用 7 和 1 分别换算美元和人民币标价，并不会自动跟随实时汇率。账号 `Factor` 是额外价格系数。各类计价单位和倍率见 [pricing_handler.go](../api/handler/pricing_handler.go) 和 [pricing.json](../api/pricing.json)。

支付商品由独立的 XPAY 网关配置，套餐和价格由各部署自行决定。商品配置中的字段名和 XSI 履约请求的字段名存在差异。

- 渠道套餐通过 `level`、`level_mapper` 与 `gear` 选择上游，通过 `factor` 调整价格。使用 Owner 路由时，按模型配置 `LEVEL_MAPPER`。固定渠道套餐应显式指定线路。
- 在 XSI 履约请求中，`LevelMapper` 和 `ModelMapper` 使用 `"*"` 清空映射，`AllowModels` 使用 `"*"` 恢复父账号的许可范围。不要假定空字符串具有相同效果。见 [TestAllModelsPackageRestoresDefaultProfile](../api/handler/level_boundary_test.go)。
- 纯充值商品仅增加额度。带策略的商品还可能修改线路、价格或模型范围。切换 Level 对正余额和欠款的影响见[额度与线路变更](#level-balance)。

文档站的 [模型广场](../xsi-docs/static/js/models.js) 从 `/x-pricing` 读取价格，按原币种展示基础单价。

模型文档页通过 `extra.apis` 指定可用协议，第一项为默认选项卡。站点支持 `responses`、`chat`、`messages`、`images`、`embeddings`、`moderations`、`rerank`、`videos`、`realtime` 和 `live`。使用 `extra.examples` 可覆盖指定语言的示例或补充自定义选项卡。仅列出上游实际支持的协议。

```toml
[extra]
apis = ["images", "edits"]

# 替换生成的 Images 示例中的 Python 与 cURL，Node 仍用生成的
[extra.examples.images]
python = """..."""
curl = """..."""

# 自定义选项卡使用 label 指定名称，endpoint 可选，其余键对应示例语言
[extra.examples.edits]
label = "图像编辑"
endpoint = "POST https://api.example.com/images/edits"
curl = """..."""
```

模型广场与详情页显示同一组选项卡。没有文档页的模型按类型推断，文本模型列出 Chat、Responses、Claude Messages 三种并注明以厂商支持为准。站点按配置的 `api_url` 生成示例地址。上例的 `https://api.example.com` 为占位地址。

<a id="level-balance"></a>

### 10. 额度与线路变更

不同 `Level` 可对应不同的上游和价格。切换线路或在父子账号间划转额度时，需区分以下场景。

- 订阅履约触发 Level 变化（`FulfillmentSource: system_subscription`）或 `ProfileReset` 时，清空原有正余额，欠款仍计入余额。团购的 `SubscriptionReset` 同样保留订阅欠款。
- 普通父账号更新子账号时，子账号跟随父账号的 Level，Gear 不得超过父账号。如果因此切换 Level，子账号先清空正余额。
- 普通父账号不能回收不同 Level 子账号的正余额（HTTP 403）。删除时也不退回正余额，仍需结算欠款与手续费。批量授信与回收跳过 Level 不同的子账号（`skipped_level_mismatch`）。
- 创建子账号时，Level、Gear、映射、Rates 与 Factor 从锁定后的父账号行读取，与父账号同时进行的套餐切换不会让新账号带着旧 Level 拿到新 Level 的额度。父账号 Rates 提高后，子账号的 Rates 在下次被更新时跟随提高，余额（含欠款）先按新 Rates 折算。
- Owner 手工调整账号策略与支付订单履约的校验条件不同。同一租户内 `Gear > 0` 的账号共用 Owner 的运行时选路缓存，设置不同的默认线路时应检查模型实际使用的 Key 池。

回归测试见 [level_boundary_test.go](../api/handler/level_boundary_test.go)。

<a id="xai-media"></a>

## 使用 xAI API 生成图片与视频

在配置管理控制台添加 xAI 上游 Key。以下为字段示例，请勿将真实凭据提交到仓库。

```json
{
  "Provider": "https://api.x.ai",
  "SecretKey": "<xAI API Key>",
  "config": {}
}
```

将这些 Key 放入专用 Level。例如，若使用 Owner 路由并将 xAI Key 放到 Level 3，可在 `LEVEL_MAPPER` 中添加以下规则。

```text
grok-imagine*=3
```

`LevelMapper` 决定请求使用哪个 Key 池。`ModelMapper` 只改写模型名，不负责选择 Key。客户端使用标准模型名 `grok-imagine-image-quality` 时通常不需要 ModelMapper。

若账号配置了 `Resources` 白名单，按客户端实际使用的路径开放相应入口。

```text
/v1/images
/v1/videos
/images
/videos
```

前两项用于带 `/v1` 的标准 API 客户端。后两项用于 base URL 不含 `/v1` 的客户端。

图片价格由 [pricing.json](../api/pricing.json) 和租户的 `PRICING` 覆盖项决定。配置固定调用费 `Call` 时，需核对是否与单图价格叠加。对于 `grok-imagine-image-quality`，缺少分辨率时默认按 1k 计算，无法识别的分辨率按已配置的最高输出单价计算。见[图片计价测试](../api/handler/grok_image_pricing_test.go)。

视频生成需要将轮询请求路由到创建任务的同一把上游 Key。网关不单独持久化任务与 Key 的对应表。

1. 客户端调用 `POST /v1/videos/generations`。成功响应中的 `request_id` 被替换为带 HMAC 签名的 `vjob_...` 标识。网关不会自动重试视频创建请求。
2. 客户端将返回值原样传给 `GET /v1/videos/{request_id}`。网关验证签名和账号，定位原上游 Key，并在转发前还原上游 ID。Key 池未加载时可能触发重新加载。
3. 签名与用户、线路、Key 和上游路由配置绑定。修改凭据、禁用或删除 Key、变更路由都可能使在途任务无法轮询。多实例部署时需保持签名格式和对应配置一致。见 [video_job_token.go](../api/handler/video_job_token.go) 和[任务路由测试](../api/handler/video_job_affinity_test.go)。

默认 `VideoPricing` 包含 `grok-imagine-video` 和 `grok-imagine-video-1.5`。需要兼容预览名称时，可在 `MODEL_MAPPER` 中添加 `grok-imagine-video-1.5-preview=grok-imagine-video-1.5`。

`/x-pricing` 的 `effective` 展示当前单价和模型倍率，`final` 应用模型倍率、账号 `Rates` 和 `Factor`。创建请求返回 2xx 后按分辨率、生成秒数和输入图片数计费。轮询不重复计费，后续任务失败或过期不会自动退款或补差。

<a id="payments"></a>

## XPAY 支付网关接入说明

XPAY 是独立部署的支付网关，服务端代码不在本仓库中。两个控制台通过 `XPAY_API` 连接租户地址，例如 `https://pay.example.com/t/example`。账户管理控制台要求地址包含 `/t/{tenant_code}`，未配置有效地址时隐藏钱包入口。下文的支付接口路径相对于该租户地址，`/dashboard`、`/healthz` 和 `/x-notify` 属于 XSI。

### 用户端充值流程

[钱包页面](../pages/manage/script.js)提供按量充值与订阅套餐两种下单方式。

1. 通过 `GET /wallet/catalogs` 读取 `subscription_plans`，结合 XSI 的 `/dashboard/info` 判断当前套餐和切换影响。`plan_follows_parent` 为真时不请求套餐目录。
2. 向 `POST /orders/create` 提交账号、金额和支付方式。直接充值不传 `product`，钱包默认最低输入金额为 ¥50。购买套餐另传 `product: {kind: "subscription", code}`。切换 Level 且余额为正时，页面要求先确认清空余额。金额下限、商品价格和账号权限还需由支付网关校验。
3. 使用 `code_url` 或 `h5_url` 渲染二维码。HTTP 或 HTTPS 支付地址还会显示可点击的链接。
4. 调用 `GET /orders/query?out_trade_no=...` 轮询状态。套餐已付款但仍在生效时，页面阻止重复下单。
5. 调用 `GET /orders/list?limit=32` 展示最近订单。

控制台默认提交 `pay_method: "native"`。对接微信支付（`ypay`）时可返回 Native 扫码内容，对接 Stripe Checkout（`spay`）时可返回结账页面地址。不同渠道的支付回调、退款通知和对账规则由支付网关处理。

### 管理后台流程

[配置管理控制台](../pages/admin/script.js)使用以下 XPAY 接口。集成时应逐项核对服务端支持的操作和权限。

| 操作 | XPAY 路径 |
| --- | --- |
| 商品维护 | `/subscriptions`、`/payg-products`、`/addons`、`/services` |
| 服务订单 | `/admin/service-orders`、`/admin/service-orders/status`、`/admin/service-orders/deliver` |
| 团购配置 | `/admin/group-buys/list`、`/admin/group-buys/launch` |
| 订单查询 | `/admin/orders/get`、`/admin/orders/list` |
| 原路退款 | `/admin/orders/refund` |
| 收入统计 | `/admin/revenue/stats` |
| 租户目录 | `/admin/tenants` |

### 订阅履约时校验 Level

XSI 在 `/healthz` 响应头 `X-YAI-Capabilities` 中声明 `system-subscription-level-cas-v1`。支付网关用 `FulfillmentSource: system_subscription` 标明系统订阅订单，并可用 `ExpectedCurrentLevel` 指定预期的原线路。

- 指定预期线路时，XSI 在数据库行锁内比较当前值。不匹配则返回 HTTP 409，并回滚本次余额、充值账本和通知发件箱变更。
- 仅提供履约来源时，按行锁内读到的实际 Level 判断是否发生变化。余额和欠款处理见[额度与线路变更](#level-balance)。

接入时应测试同一订单重复回调、当前线路已变化、通知写入失败等情况。见[充值幂等测试](../api/handler/recharge_idempotency_test.go)和[订阅变更测试](../api/handler/subscription_level_reset_test.go)。

<a id="products"></a>

## 充值商品配置说明

商品目录由配置管理控制台（`pages/admin`）维护。账户管理控制台（`pages/manage`）展示订阅套餐（`subscription`）。以下四类商品由支付网关解释，接入前需核对所用网关的字段和履约规则。

- 订阅套餐 `subscription`
- 按量充值产品 `payg_card`
- 扩展包 `addon`
- 服务商品 `service`

### 商品选择与下单

支付网关下发目录。以下为购买订阅套餐的示例请求体，价格、商品编码和用户 ID 均为示例值。

```json
{
  "user_id": 123,
  "amount": 199,
  "amount_input": "199.00",
  "pay_method": "native",
  "product": {
    "kind": "subscription",
    "code": "subscription-l2"
  },
  "metadata": {
    "source": "manage-self-recharge"
  }
}
```

`product.kind` 与 `product.code` 共同标识商品。`metadata` 用于附加说明，不用于确定商品或成交金额。

### 多租户商品目录

在支付网关的 `official` 租户模式下，root 可以选择编辑范围。控制台从 `/admin/tenants` 加载 `catalog_mode=dedicated` 的独立店铺，读写商品时通过 `tenant` 参数指定目录。

| 参数 | 范围 |
| --- | --- |
| `tenant=shared` | 多个店铺共用的商品目录 |
| `tenant={tenant_code}` | 指定店铺的独立目录 |

控制台按商品类别提交完整数组。保存前先加载指定目录的全部商品（包括未上架项），核对并保留其他对象及字段。若网关按整份数组替换，提交经过筛选的部分列表会删除未提交的商品。独立目录的变更应单独核对。

### 商品级租户可见性

支持 `tenant_allowlist` 的网关可以按租户限制商品。以下片段表示商品仅对 `official` 租户开放。编辑时保留原对象中的其他必填字段。

```json
{
  "code": "monthly-example",
  "tenant_allowlist": ["official"],
  "active": true
}
```

- 省略该字段表示对使用本目录的全部租户开放。设置时使用 `/admin/tenants` 返回的实际 `code`，保留大小写并去重。不要使用空数组、空白代码或目录选择参数 `shared`。
- 在支付网关分别验证钱包目录、商品查询、公开团购列表和新建订单。仅在页面隐藏商品无法限制直接提交订单的请求。另有自定义商品接口的店铺应单独验证其访问控制。
- 保存后重新读取目标租户的目录，并核对已有订单的履约规则。目录缓存时长、独立目录的同步方式和订单快照行为取决于所用支付网关。

### 收入统计与日报邮件

配置管理控制台通过 `/admin/revenue/stats` 查询收入统计。日报的生成时间、统计区间和租户范围由支付网关决定。XSI 接收 `POST /x-notify/revenue-daily-report`，检查 Owner 权限、报告日期、来源和幂等标识，渲染 `revenueDailyReport` 模板后将邮件放入 Redis 队列。

收件人优先取租户的 `XAI_MAIL`，未配置时使用系统通知邮箱。邮件实际投递由独立服务完成。排查时分别核对[通知处理](../api/handler/notification_handler.go)、[邮件入队](../api/handler/email.go)和投递结果。

### 商品字段与履约行为

以下字段用于核对支付网关的商品配置。实际默认值和可选字段以所接入的网关版本为准。

| 通用字段 | 用途 |
| --- | --- |
| `code` | 唯一商品编码 |
| `name`、`description` | 前台显示名与说明 |
| `price_fen` | 售价，单位为分。例如 10000 表示 100 元。 |
| `active` | 上架状态。下架后请确认网关拒绝新订单。 |
| `tenant_allowlist` | 可选的租户代码数组，用于限制商品可见范围。 |

| 商品 | 主要字段与处理方式 |
| --- | --- |
| 订阅套餐 `subscription` | `credit_amount` 为到账额度，`duration_days` 为有效天数，`tier_rank` 为档位顺序。套餐可更新账号策略。 |
| 按量充值产品 `payg_card` | `grant_amount` 为到账额度，`duration_days` 为有效天数。未设置 `policy` 时只增加额度。带策略的商品可通过 `policy_exclusive` 标识互斥关系。 |
| 扩展包 `addon` | 通过 `grant_amount` 和 `duration_days` 补充额度，不修改订阅策略。`min_subscription_balance` 表示购买所需的最低订阅余额。 |
| 服务商品 `service` | 生成独立的服务订单。控制台支持更新交付状态及交付数字商品（`delivery_type: "digital"`）。 |

订阅套餐常见的账号策略字段包括以下几组。

- 角色、路由和费率由 `role`、`gear`、`level`、`factor` 配置。
- 模型权限和映射由 `allow_models`、`model_mapper`、`level_mapper` 配置。
- 请求、Token 和每日额度限制由 `rpm`、`rph`、`rpd`、`tpm`、`tph`、`tpd`、`daily_limit` 配置。

对订阅套餐和带策略的按量商品，`policy_profile` 用于标识策略，同一策略的续费应保持标识一致。若网关支持 `profile_reset`，需核对切换策略时实际发送的 `ProfileReset` 和 `Level`。XSI 不直接读取商品目录中的 `policy_profile`。关闭商品的 `profile_reset` 不会取消系统订阅切换 Level 时对余额的独立处理。

<a id="broadcast"></a>

## 广播与推广卡片

自部署控制台默认加载远程广播与推广卡片脚本。启用前请核对脚本来源及部署环境的第三方资源策略。设置 `XABC_PROMOTIONS_ENABLED=false` 可同时关闭两者。若只需隐藏推广卡片并保留广播，设置 `XAI_HIDE_CARD=true`。排查外部服务故障时，确认登录和用量查询仍能正常使用。

自部署控制台默认将 `XABC_SUPPORTER_ID` 留空。年度授权用户同意公开展示后，可在有效期内填写本主体的永久编号以展示官方授权徽章。点击徽章才会访问对应的年度授权证书，控制台不会联网核验。到期或撤回展示时请清空该配置。编号不代表访问权限，禁止用作登录、入群或软件启动凭据。详见 [XABC 年度授权协议](../SUPPORTERS.md)。

官方控制台域名 `m.xsirouter.com` 和 `a.xsirouter.com` 的爱心图标链接到年度授权名录，不展示具体编号。控制台显示规则见 [runtime-brand.js](../pages/manage/assets/runtime-brand.js)。
