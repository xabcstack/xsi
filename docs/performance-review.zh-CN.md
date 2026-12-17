# XSI 性能与结算一致性验证

[中文 README](../README.md) · [English README](../README.en.md) · [贡献指南](../CONTRIBUTING.md) · [Contributing](../CONTRIBUTING.en.md) · [维护者指南](maintainer-guide.zh-CN.md#runtime-cache)

本页说明如何用仓库内的 Go 测试检查代理请求的存储开销、并发选取上游 Key 的行为，以及多节点写入时的账目一致性。基准测量的是指定代码段的耗时和内存分配，不能据此推算公网延迟、生产吞吐量或服务容量。

## 准备隔离环境

从仓库根目录进入 `api`，按 [go.mod](../api/go.mod) 选择 Go 版本。SQLite 测试需要启用 cgo 并安装本机 C 编译器。竞态检测还需要 Go 支持当前平台的 `-race`。

```sh
cd api
go version
go env GOOS GOARCH CGO_ENABLED
go build ./...
go vet ./...
go mod verify
```

[配置初始化](../api/conf/system_config.go)在 `go test` 下自动跳过部署用 PostgreSQL、Redis 和邮件队列的初始化。[handler 的 TestMain](../api/handler/main_test.go) 为测试进程提供独立的 miniredis。常规用例使用临时 SQLite 和回环模拟上游，无需配置部署凭据或启动外部服务。

```sh
go test -count=1 ./...
go test -race -count=1 ./...
```

[通知发件箱行锁测试](../api/repo/notification_outbox_test.go)依赖真实 PostgreSQL。未设置 `YAI_RESET_OUTBOX_TEST_DSN` 时，该用例会跳过。如需验证，请在本机临时实例中创建专用空库 `yai_reset_outbox_test`，将该变量指向这个库，再执行以下命令。用例会迁移表结构并写入数据，请勿指向共享或生产数据库。

```sh
go test -v -count=1 -run '^TestPostgresNotificationOutboxClaimSkipsLockedRow$' ./repo
```

核对输出中该用例的状态为 `PASS`。完成后清理临时数据库与环境变量。

## 重点回归测试

| 场景 | 用例与验证范围 |
| --- | --- |
| 单节点缓存命中 | [TestProxySingleModeWarmRequestStaysInMemory](../api/handler/proxy_memory_test.go) 使用回环模拟上游。首个请求访问 SQL 和 Redis，第二个请求从代理入口到用量入队不增加 SQL 语句、Redis 命令或账号保存任务。测试关闭同步写入和后台持久化工作协程，两次请求均未到达周期性保存的间隔。 |
| 并发轮询与重试 | [TestConcurrentRoundRobinRetriesFindEligibleKey](../api/handler/sticky_scheduler_test.go) 和 [TestRoundRobinNextMatchingUsesOneSnapshotAndLocalPosition](../api/internal/xload/round_robin_test.go) 检查排除不可用 Key 后，重试能在同一份池快照内找到候选。普通轮询允许并发请求重复选中同一位置。 |
| 账号扣款和授信 | [账号持久化测试](../api/handler/user_persistence_test.go)中的 `TestSharedAccountRebasesConcurrentCharges`、`TestSharedAccountLateSQLSnapshotAfterGrant` 和 `TestExpiredSubscriptionCleanupAtUnchangedUsage` 检查并发扣款合并、迟到的 SQL 快照不能覆盖授信，以及用量不变时清理过期额度。 |
| 多节点统计 | [TestSharedUsageAlternatingGateways](../api/repo/usage_concurrency_test.go) 在同一进程内交替运行两个统计更新器并模拟 Redis 故障，核对日、月和配额数据。`TestSharedUsageBatchIsolatesBrokenAccount` 检查异常账号是否影响同批其他账号。 |
| 请求字段解析 | [顶层字段测试](../api/pkg/gjson/toplevel_test.go)核对通用查询函数的行为。另见 [HTTP 请求字段测试](../api/handler/request_body_fields_test.go)和 [Responses WebSocket 测试](../api/handler/ws_openai_responses_test.go)，两者覆盖网关如何处理有歧义的输入。 |

可单独复查某一类问题。例如，检查持久化和统计冲突，或对通用字段解析器运行限时模糊测试。

```sh
go test -race -count=1 -v -run '^Test(SharedAccount|SharedUsage|ExpiredSubscriptionCleanup|UsageRetryAfterPartialRedisPipelineFailure)' ./handler ./repo
go test -run '^$' -fuzz '^FuzzGetTopLevelBytesMatchesGet$' -fuzztime=30s ./pkg/gjson
```

## 对比两个版本的基准

在相同硬件、Go 版本、CPU 设置和负载下分别检出待比较的提交。记录提交 ID、操作系统、架构、CPU 型号、Go 版本和完整命令。使用相同测试输入和计时范围。若用例发生变化，应先说明差异。

```sh
git rev-parse HEAD
go test -run '^$' -bench '^Benchmark(WarmRoute|RoundRobinNextWithPosition|CachedAuthentication|UserMemory|StickySelection)$' -cpu=1,4 -benchmem -count=4 -p=1 ./handler ./internal/xload
go test -run '^$' -bench '^Benchmark(SSEUsageTrackerTierChat|SSEUsageTrackerResponsesStream|GetUserUsageRangeMonth)$' -benchmem -count=4 -p=1 ./handler ./repo
```

- `-cpu=1,4` 分别设置 `GOMAXPROCS`。只有用例主动分配并发工作时，增大这个值才会增加工作协程数。`-p=1` 限制包之间的并行执行。
- [BenchmarkWarmRoute](../api/handler/user_hot_benchmark_test.go) 为每个工作协程分配一个账号，共用 16 把上游 Key，测量缓存认证、请求序号、选取 Key 和内存计数。HTTP 收发、上游生成和持久化均不在计时范围内。同文件中的 `BenchmarkUserMemory` 区分单节点、多节点以及多个协程是否共享账号。
- [SSE 事件](../api/handler/sse_usage_tracker_gate_test.go)和 [Responses 流](../api/handler/usage_settle_test.go)按每次用例处理的整组数据计时。[月度用量查询](../api/repo/usage_test.go)使用 miniredis，无法反映跨网络访问 Redis 的延迟。
- 逐项比较 `ns/op`、`B/op` 和 `allocs/op`，报告每组的中位数与波动范围。并发用例的耗时按总操作数摊算，不能解读为单个请求的尾延迟。

## 验证边界

缓存未命中、开启同步、触发周期性保存、使用跨节点共享状态时，存储开销会不同。多节点结算可能因版本冲突推迟写入，SQL 与 Redis 的读数也可能短时不同。遇到保存错误，应核对后续保存结果、余额、日月用量和配额，不能仅凭请求完成或队列为空认定已经落盘。

上述用例没有覆盖多进程之间的完整故障时序。跨节点管理操作与消费没有全局事务。验证进程被强制终止、通知丢失或写入成功后响应丢失等场景时，需另行设计隔离的多实例测试，记录各节点的操作顺序、初始余额、预期扣款和重启后的对账结果。
