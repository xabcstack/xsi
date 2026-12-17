# 从请求到结算

简体中文 · [English](architecture.en.md) · [返回首页](../README.md) · [贡献指南](../CONTRIBUTING.md)

以一个调用 `POST /v1/responses` 的子账号为例。沿着这条路径可以找到 XSI 如何识别账号、选择上游、转发响应和记录用量。本文中的文件链接都指向当前版本的源码。

## 一次请求经过哪些组件

| 步骤 | 行为 | 代码入口 |
| --- | --- | --- |
| 1. 分派 | 一个 Go 进程提供模型代理和管理 API。两个静态控制台通过 HTTP 调用管理 API。 | [setupRoutes](../api/main.go)、[控制台](../pages/) |
| 2. 认证 | XSI 用应用密钥找到账号，读取账号状态和租户配置。应用不需要持有服务商密钥。 | [认证](../api/handler/auth.go)、[认证缓存](../api/handler/auth_guard.go)、[租户配置](../api/conf/owner_config.go) |
| 3. 解析 | 读取模型、流式选项和服务档位等字段。路由、权限与计量必须对同一字段作出一致解释。 | [请求字段](../api/handler/request_body_fields.go)、[顶层 JSON 字段](../api/pkg/gjson/toplevel.go) |
| 4. 路由 | `MODEL_MAPPER` 可改写模型名，`LEVEL_MAPPER` 决定模型使用的密钥分组。分组内可使用多个上游密钥。 | [代理与重试](../api/handler/proxy_handler.go)、[路由规则](https://xsirouter.com/docs/concepts/routing/) |
| 5. 响应与结算 | 普通 HTTP、流式 HTTP 和 WebSocket 的结束条件不同。检查成功、断开和重试路径，确认用量只结算一次。 | [HTTP 结算](../api/handler/proxy_handler.go)、[Responses WebSocket](../api/handler/ws_openai_responses.go)、[用量回退](../api/handler/usage_fallback.go) |

HTTP 请求体若以 JSON 对象开头，网关会解析其中用于路由和计量的顶层字段，即使声明的媒体类型不一致。可选字段可以省略。已提供的字段需要使用准确的大小写，重复或大小写冲突会被拒绝。文件上传和其他非 JSON 请求需要单独验证。修改解析逻辑时还应覆盖 Responses WebSocket 的 JSON 事件。

## 账号树与租户

假设 root 的 ID 为 1，租户所有者的 ID 为 8，应用账号的 ID 为 12。三者的关系如下。

| 账号 | ID | OID | DNA |
| --- | --- | --- | --- |
| root | 1 | 1 | `.` |
| 租户所有者 | 8 | 8 | `.1.` |
| 应用账号 | 12 | 8 | `.1.8.` |

`DNA` 是由祖先 ID 组成的路径。root 和账号 8 都是账号 12 的祖先。账号 8 和 12 的 `OID` 相同，所以它们使用同一租户的密钥池和价格。root 能执行平台级操作，但 root 自己的租户配置只作用于 `OID=1` 的成员。

- [isRoot、isOwner 和 isAncestor](../api/handler/user_handler.go) 分别判断平台权限、租户所有权和账号管理关系。允许对自己执行的操作还会用到 [canManageUser](../api/handler/user_resource_scope.go)。数字 ID 可在全局定位账号，处理请求时仍需校验操作者与目标账号的关系。
- [租户成员查询](../api/repo/user.go)按 `OID` 选择成员。[批量路由更新](../api/handler/key_handler.go)逐个加锁并重新检查归属。只写入需要变更的路由字段，避免旧快照覆盖并发产生的用量。
- 默认 `SINGLE_TENANT=true` 时，新注册账号加入 root 租户。设置为 `false` 后，新注册账号成为各自租户的所有者。创建子账号和公开注册是两条不同的流程。

## 状态与运行环境

| 位置 | 数据及用途 |
| --- | --- |
| [进程内存](../api/handler/common.go) | 热点账号、模型匹配与请求处理所需的本地状态 |
| [PostgreSQL](../api/repo/postgres.go) | 账号、上游密钥记录、充值流水和待发送的通知记录 |
| [Redis](../api/repo/redis.go) | 账号缓存、用量、限流计数、租户配置与节点间消息 |
| [邮件队列](../api/internal/queue/email.go) | API 写入邮件任务，部署模板中的独立邮件服务通过 SMTP 投递 |

排查一次调用时，先对照[路由配置](../api/handler/key_handler.go)和[生效价格](../api/handler/owner_pricing.go)，再检查[错误响应](https://xsirouter.com/docs/api-reference/errors/)和实际用量。公开价格目录、账户权限和上游可用性需要分别确认。

进一步阅读 [维护者指南](maintainer-guide.zh-CN.md)和[性能与结算一致性验证](performance-review.zh-CN.md)。
