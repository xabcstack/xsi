# 参与 XSI 开发

简体中文 · [English](CONTRIBUTING.en.md) · [项目首页](README.md) · [架构与代码导读](docs/architecture.md)

修正一处文档、提供最小复现或补充回归测试，都可以帮助其他人使用 XSI。小改动可直接提交拉取请求。涉及协议兼容、计费或数据迁移的改动，建议先用一个具体场景说明现有行为和预期结果。

发现凭据泄露、跨租户数据访问等安全问题，请走[私下报告渠道](SECURITY.md)。普通问题可在仓库提交 Issue，或发邮件至 [ywgx@xabcloud.com](mailto:ywgx@xabcloud.com)。

## 从哪里开始

| 改动 | 代码入口 | 建议验证 |
| --- | --- | --- |
| 代理请求、模型路由、流式用量 | [请求处理](api/handler/proxy_handler.go)、[字段解析](api/handler/request_body_fields.go) | 正常返回、取消、上游错误、用量结算 |
| 账号、权限与租户配置 | [账号](api/handler/user_handler.go)、[租户配置](api/handler/config_handler.go) | 本人、下级、同级和其他租户 |
| 数据库与缓存 | [持久化](api/repo/)、[数据模型](api/models/) | 重复请求、并发写入、重启后读取 |
| 控制台 | [配置管理](pages/admin/)、[账户管理](pages/manage/) | 同步中英文，检查桌面和窄屏 |
| 文档与接口示例 | [Router](xsi-docs/content/docs/)、[Control](xsicontrol-docs/content/docs/)、[接口摘要](api/llms.txt) | 路径、权限、参数和示例输出 |

## Go 服务

以下命令从仓库根目录执行。使用 [go.mod](api/go.mod) 指定的 Go 版本。测试使用 SQLite，需要本机 C 编译器并启用 cgo。常规测试使用临时数据库、本地模拟上游和进程内 Redis 测试服务，无需上游密钥、SMTP 账号或常驻数据库。

```sh
cd api
go build -o xsi .
go vet ./...
go test -count=1 ./...
```

只跑某个回归用例，或在支持竞态检测的平台上检查并发行为时，仍在 `api/` 下执行。

```sh
go test -count=1 ./handler -run '^TestProcessBodyKeepsRawGeminiPathModelWithoutInjectingJSONModelField$'
go test -race -count=1 ./...
```

[通知发件箱行锁测试](api/repo/notification_outbox_test.go)需要一个名为 `yai_reset_outbox_test` 的独立 PostgreSQL 测试库。设置 `YAI_RESET_OUTBOX_TEST_DSN` 后该用例才会运行，测试会修改库里的数据。详见[验证指南](docs/performance-review.zh-CN.md)。

运行 `./xsi` 会根据环境配置连接实际 PostgreSQL 和 Redis，并初始化数据。请使用独立开发环境，参阅[配置参考](https://xsirouter.com/docs/deployment/configuration/)。从 `api/` 启动可以加载同目录的 `pricing.json`。

## 控制台

从仓库根目录执行，使用 Bash 和 Node.js。控制台无需安装 npm 依赖。修改脚本或样式后，第一条命令会更新 HTML 中的资源版本，后两条只做检查。

```sh
bash pages/scripts/bump-assets.sh
bash pages/scripts/bump-assets.sh --check
node pages/scripts/check-pages.mjs
```

提交界面改动时，请附上对应语言的截图，使用虚构账号和测试数据。若修改接口，也请检查控制台能否区分成功、部分成功和失败。

## 文档

中文为默认语言。英文页面位于同目录的 `*.en.md`。先编辑 [Router 文档](xsi-docs/content/docs/)，再同步两个站点共用的内容。Control 的入门、部署和自备密钥说明中有独立页面，范围见[同步脚本](xsicontrol-docs/sync-docs.sh)。

同步使用 `rsync --delete`，会替换共享目录并删除已移除的共享页面。运行前请先保存 Control 目录中的工作。两个站点均使用 Zola 0.23.6。

```sh
sh xsicontrol-docs/sync-docs.sh
git diff -- xsicontrol-docs
node scripts/check-docs.mjs
zola --root xsi-docs build
zola --root xsicontrol-docs build
```

只改仓库首页或开发指南时，单独执行 `node scripts/check-docs.mjs` 即可。给接口添加示例时，请区分 XSI 应用密钥、上游密钥和公开标识，并写明所需权限。涉及计费的请求应注明可能发生的成本。

## 提交修改

- 一个拉取请求集中解决一个问题。说明用户可见的变化、如何复现、运行过哪些检查，以及仍未覆盖的场景。
- 对修改过的 Go 文件执行 `gofmt`，提交前运行 `git diff --check`。修复缺陷时尽量补一个能复现原问题的测试。
- 不要提交实际部署文件、令牌、邮件登录链接、真实请求内容或数据库备份。示例使用 `example.com` 和虚构数据。
- 如果修改默认配置、接口响应或持久化格式，请说明兼容性影响和升级步骤。新增依赖时一并核对[第三方许可说明](THIRD-PARTY-NOTICES.md)。
