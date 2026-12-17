+++
title = "配置参考"
description = "部署 XSI 时使用的站点地址、数据库连接、邮件、注册、计费、限额和路由设置"
date = 2026-11-19T00:00:00+08:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 3
sort_by = "weight"

[extra]
toc = true
top = false
+++

XSI 的配置分为三层：

| 层级 | 位置 | 生效方式 |
|---|---|---|
| 部署级 | 部署文件中的环境变量 | 修改 `docker-compose.yml` 后运行 `docker compose up -d` 应用新值 |
| 租户级 | Redis 中的租户配置，通过 `/x-config` 或配置管理控制台修改 | 立即生效，自动同步到所有实例，见《[租户配置 API](/docs/api-reference/tenant-config/)》 |
| 账号级 | 账号记录，通过 `/x-users` 或账户管理控制台修改 | 立即生效，见《[账号管理 API](/docs/api-reference/manage-api/)》 |

**读取规则**：环境变量只要存在就生效，即使是空字符串。整数类变量无法解析或低于下限时使用默认值；时长类变量支持 `90m`、`2h` 或整数秒，低于下限时取下限；列表类变量用 `,` 或 `;` 分隔，建议分隔符后不加空格。

## 连接与初始化

| 变量 | 默认值 | 说明 |
|---|---|---|
| `PORT` | `3443` | HTTP 监听端口 |
| `POSTGRES_DSN` | — | PostgreSQL 连接串（GORM 格式），连接失败时进程退出；首次启动自动建表与索引 |
| `REDIS_ADDR`、`REDIS_PASS`、`REDIS_DB` | —、—、`0` | 主 Redis |
| `MAIL_REDIS_ADDR`、`MAIL_REDIS_PASS` | 同主 Redis | 邮件队列使用的 Redis |
| `MAIL_REDIS_DB` | `1` | 邮件队列 DB，最小为 1；须与邮件服务的 `REDIS_DB` 一致 |
| `INIT_USERS` | — | 每项格式为 `name::email::key`，多项用英文逗号或分号分隔。新库首次启动时必须将 `root` 放在首位（ID 为 1）。数据库已有有效的 `root` 时可省略此项。其他初始账号也会成为独立的租户所有者，请在账户管理控制台创建应用子账号。名称和邮箱不能为空，密钥以 `sk-Xvs` 开头，含前缀共 51 字节。格式错误会阻止启动。已存在的同名账号保留原有凭据 |

## 部署模式

| 变量 | 默认值 | 说明 |
|---|---|---|
| `SINGLE_TENANT` | `true` | `true`：自助注册账号加入 root 租户；`false`：每个注册用户成为独立租户 |
| `SINGLE_MODE` | `true` | `true`：单实例，计数与通知在进程内；`false`：多实例，通过 Redis 共享。只有字面值 `false` 关闭 |
| `TRUSTED_PROXY_CIDRS` | 回环地址与 RFC 1918 私网 | 受信任的反向代理网段，只有来自这些地址的连接才读取转发头中的客户端 IP |
| `TZ` | 镜像默认 | 决定日期统计和日额度的切换时间。Compose 模板使用 `Asia/Shanghai`，调整 `x-tz` 时同步修改 `POSTGRES_DSN` 中的 `TimeZone` |

## 站点地址

用于邮件内容、激活链接与控制台跳转。**只写主机名**，不要带协议或路径。

| 变量 | 默认值 | 说明 |
|---|---|---|
| `XAI_SVC` | `xsirouter.com` | 站点主域名 |
| `XAI_API` | `api.<XAI_SVC>` | API 地址，激活链接为 `https://<XAI_API>/x-sign/activate` |
| `XAI_ADMIN` | `admin.<XAI_SVC>` | 配置管理控制台 |
| `XAI_MANAGE` | `manage.<XAI_SVC>` | 账户管理控制台 |
| `XAI_DOCS` | `docs.<XAI_SVC>` | 文档站 |
| `XAI_MAIL` | 空 | 填写接收平台通知的管理员邮箱，租户可另设收件人 |

## 自部署控制台

在 `xsirouter-pages` 服务的 `environment` 中设置以下可选变量。控制台会将这些值发送给浏览器，请勿填入密钥或密码。

| 变量 | 默认值 | 说明 |
|---|---|---|
| `BRAND_NAME` | `XSI` | 两个控制台的品牌名称 |
| `XABC_SUPPORTER_ID` | 空 | 自部署时留空隐藏官方授权徽章。已同意公开展示的[年度授权用户](/license/)可在授权期内填入自己的永久编号（格式示例 `XABC-YYYY-NNNN`），点击徽章即可查询年度授权证书 |
| `XABC_PROMOTIONS_ENABLED` | `true` | 浏览器默认加载远程广播和推广卡片脚本。设为 `"false"` 可同时关闭两者 |

控制台不会根据编号判断年度权益状态。年度权益已到期或撤回公开展示时，请清空该配置。官方授权徽章和推广内容分别设置，均不影响 API 的启动和运行。

## 注册

| 变量 | 默认值 | 说明 |
|---|---|---|
| `SIGN_ENABLE` | `true` | 模板默认开放自助注册。邮件服务就绪前建议先设为 `"false"` |
| `SAFE_ENABLE` | `true` | 注册保护开关 |
| `XAI_CREDIT` | 单租户 `2`，多租户 `120` | 注册赠金（1 个月有效）；部署模板设为 `0` |

## 账号与计费

| 变量 | 默认值 | 说明 |
|---|---|---|
| `USER_FILTER` | `true` | 是否执行准入检查（IP、状态、额度、限速、白名单）与 `XAPI_FEE`。`false` 仅适合完全受信的内部环境，计费仍照常进行 |
| `USER_MIN_BALANCE` | `1`（部署模板为 `2`） | 冻结阈值（余额低于该值减 0.01 时冻结），也是新子账号的最低额度；下限 1 |
| `USER_API_BALANCE` | `100` | 管理者权限所需的最低余额；下限 2 |
| `XAPI_FEE` | `0.012` | 非模型类操作的固定手续费，上限 0.24 |
| `MONTHLY_USER_CREDIT` | `3000` | 订阅账号（Role 3）的默认每月额度单位；下限 100 |
| `STATS_INTERVAL` | `1000` | 账号状态落盘频率：每 N 次请求同步 Redis，每 10N 次写 PostgreSQL；下限 10 |
| `SYNC_ENABLE` | `false` | 每次请求都同步账号状态到 Redis（调试用，有性能开销） |

## 请求与上游

| 变量 | 默认值 | 说明 |
|---|---|---|
| `REQUEST_BODY_LIMIT_BYTES` | `209715200`（200 MiB） | 请求体大小上限；`0` 不限制 |
| `RESPONSE_HEADER_TIMEOUT_SECS` | `1800` | 等待上游响应头的最长时间（秒） |
| `MASK_ERRORS` | `false` | 普通 HTTP 代理可用统一 JSON 替换 ≥ 400 的上游错误正文。Realtime 和 Live WebRTC 建会接口除外 |
| `AZURE_AI_APIVERSION` | — | Azure 的默认 `api-version` |
| `AZURE_AI_APIVERSION_CHAT`、`_RESPONSES`、`_EMBEDDINGS`、`_IMAGES`、`_AUDIO`、`_REALTIME` | — | 按接口类型指定 Azure `api-version`；Key 的 `config.api_versions` 优先 |

## 重试、休眠与故障转移

| 变量 | 默认值 | 说明 |
|---|---|---|
| `NO_RETRY_STATUS` | `200,400,403,404,405,413,421,422,499,500` | 不重试、也不计入模型失败的上游状态码 |
| `STATUS_CODES` | `429,401,402,503,408,524` | 触发 Key 自动休眠的上游状态码 |
| `KEY_BACK` | `60` | 自动休眠时长（分钟），下限 3 |
| `AUTO_DISABLE_KEY_STATUS` | — | 触发 Key 自动禁用的状态码，例如 `401` |
| `AUTO_DELETE_KEY_STATUS` | — | 触发 Key 自动删除的状态码；与上一项重复时删除优先 |
| `MODEL_FAILOVER_THRESHOLD` | `3`（部署模板为 `2`） | 模型连续失败多少次触发分组切换或模型故障替换 |
| `SWITCH_OVER_TTL` | `1h` | 分组切换持续时间，下限 1 分钟 |
| `MODEL_FAILOVER_TTL` | `1h` | 模型故障替换持续时间，下限 1 分钟 |
| `STICKY_SCHEDULER` | `true` | 全局粘性调度；`false` 时只对租户 `STICKY_LEVELS` 生效 |
| `STICKY_BINDING_TTL` | `24h` | 会话与 Key 的绑定保留时间 |

## WebSocket

| 变量 | 默认值 | 说明 |
|---|---|---|
| `WS_MAX_CONN_DURATION` | `60m` | 单个 WebSocket 连接的最长时间，下限 5 分钟 |
| `WS_WRITE_TIMEOUT` | `15s` | WebSocket 写超时，下限 3 秒 |
| `WS_DASHSCOPE_REALTIME_MAX_CONN_DURATION` | `120m` | DashScope Realtime 连接最长时间 |
| `WS_RESPONSES_INITIAL_CONNECT_ATTEMPTS` | `3` | Responses WebSocket 首次连接上游时尝试的 Key 数 |
| `WS_RELAY_QUEUE_BYTES` | `33554432` | 每个 WebSocket 从上游发往客户端、尚未写出的消息总字节数，下限 16 MiB；上游消息到达即读取并计费，不受客户端写入快慢影响 |

## 用量估算与文件

| 变量 | 默认值 | 说明 |
|---|---|---|
| `SESSION_USAGE_TTL` | `30m` | 会话最近一次真实用量的保留时间，用于估算中断请求的用量 |
| `SESSION_USAGE_LIMIT` | `100000` | 上述缓存的条目上限 |
| `USAGE_ESTIMATE_ALERT_CREDIT` | `100` | 某账号当日估算计费达到该金额时记录告警日志 |
| `USAGE_ESTIMATE_ALERT_SHARE` | `0.3` | 且估算部分占当日费用的比例不低于该值 |
| `FILE_REGISTRY_TTL` | 3 年 | DeepSeek 文件归属登记的保留时间 |

## 邮件

API（`xsirouter-xsi`）将邮件写入 Redis 队列，邮件服务（`xsirouter-mail`，镜像 `proxyxai/mail`）负责连接 SMTP 并投递。两个服务的环境变量分别配置。

| API 变量 | 默认值 | 用途 |
|---|---|---|
| `XAI_MAIL` | 空 | 平台通知收件人，需自行填写运营邮箱 |
| `EMAIL_SMTP`、`EMAIL_AUTH`、`EMAIL_PASS` | 均为空 | 租户邮件的默认 SMTP 主机、账号和密码。使用邮件服务统一投递时，按模板留空 |
| `EMAIL_PORT` | `465` | 租户 SMTP 端口 |
| `EMAIL_SENDER` | 随 `EMAIL_AUTH` 生成，账号为空时留空 | 租户邮件发件人，可显式指定 |

租户可以在控制台覆盖 API 的默认值。只有合并后的主机、账号、密码都已填写，API 才会为对应用户的邮件附上租户 SMTP 配置。其余邮件使用邮件服务自身的配置。

请在 **`xsirouter-mail`** 中配置自己的 `EMAIL_SMTP`、`EMAIL_PORT`、`EMAIL_TLS`、`EMAIL_AUTH`、`EMAIL_PASS` 和 `EMAIL_SENDER`。发件人格式为 `名称 <地址>`，须使用该账号获准发信的地址。另可设置 `REDIS_ADDR`、`REDIS_DB`（模板为 `1`）、`EMAIL_WORKERS` 和 `REDIS_POP_TIMEOUT`。

## 价格表

API 镜像在工作目录 `/home/nonroot` 中包含 `pricing.json`。以二进制方式运行时，请在 `pricing.json` 所在目录启动进程；文件缺失时 XSI 会退回一份内置的最小价格表，系统级模糊匹配失效（租户自定义的模型仍可参与匹配）。日常调价建议使用租户 `PRICING`，无需重启。

## 相关文档

- [Docker Compose 部署](/docs/deployment/docker-compose/)
- [租户配置 API](/docs/api-reference/tenant-config/)
- [安全加固](/docs/deployment/security/)
