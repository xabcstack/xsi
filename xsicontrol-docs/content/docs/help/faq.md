+++
title = "常见问题"
description = "接入、计费、限额、部署与开源许可的常见问题"
date = 2021-05-01T19:30:00+00:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 1
sort_by = "weight"

[extra]
toc = true
top = false
+++

## 接入

<details>
<summary>Base URL 应该写到哪一级？</summary>

API 域名本身不含 `/v1`。OpenAI SDK 与多数 OpenAI 兼容客户端填写 `https://<API 域名>/v1`；Anthropic SDK 与 Claude Code 填写 `https://<API 域名>`；Gemini SDK 填写 `https://<API 域名>`。出现 `404` 时，通常是少写或多写了 `/v1`。

</details>
<br/>

<details>
<summary>为什么返回 401？</summary>

- `You didn't provide an API key...`：没有携带 Key，或 Key 不是 `sk-Xvs` 开头的 51 位字符串。
- `Unauthorized`：Key 不存在或已被轮换。
- `Insufficient balance...`：余额低于冻结阈值，账号刚被冻结，充值后恢复。

如果错误正文是上游服务商的 JSON 格式，说明请求可能被直接发到了官方地址，请检查 `base_url`。

</details>
<br/>

<details>
<summary>为什么提示模型无权使用，或者实际调用的模型和请求的不一样？</summary>

- `403 Access denied: You are not authorized to use the '<model>' model`：账号设置了模型白名单。
- XSI 会按 `MODEL_MAPPER` 改写模型；未在价格表中的模型名还会被模糊匹配到同家族、版本最接近的已定价模型。请使用 `GET /v1/models` 或价格目录中的准确名称。

</details>
<br/>

<details>
<summary>流式输出卡住或一次性返回？</summary>

通常是反向代理缓冲了响应。Nginx 需关闭 `proxy_buffering`，并把 `proxy_read_timeout` 设得足够长；经过 CDN 时注意其响应超时。见《[反向代理](/docs/deployment/reverse-proxy/)》。

</details>
<br/>

<details>
<summary>开源项目不支持配置 base_url 怎么办？</summary>

多数 SDK 支持通过环境变量设置地址（如 `OPENAI_BASE_URL`、`ANTHROPIC_BASE_URL`）。确实无法配置时，只能修改项目源码中的 API 地址。

</details>
<br/>

## 计费与额度

<details>
<summary>如何计费？</summary>

按上游返回的真实用量实时扣费，币种为人民币：

```text
扣费 = 原价 × 用量 × 模型 Rates × 账号 Rates × 账号 Factor
```

价格表记录服务商原币种的原价，美元标价模型的 `Rates` 默认为 7。账号的最终单价可通过 `GET /x-pricing`（携带 Key）的 `final` 字段查看。详见《[计费与价格](/docs/concepts/billing/)》。

</details>
<br/>

<details>
<summary>失败的请求收费吗？</summary>

上游直接返回错误、且没有产生用量的普通 HTTP 请求不收费。部分被 XSI 拒绝的请求，以及调用未定价的模型，会收取一次 `XAPI_FEE`（默认 ¥0.012），在账单中显示为 `XAPI`。中断或失败的请求按协议与已取得的用量结算：可靠的上游用量优先，缺失部分按已观察到的内容与会话历史估算；上游已接受的输入也可能产生费用。

</details>
<br/>

<details>
<summary>额度有有效期吗？</summary>

有。每笔额度有独立的到期时间：充值额度默认 1 年，注册赠金 1 个月，子账号获得的划转额度沿用来源额度的到期时间。可在 `GET /dashboard/info` 的 `credit_balance` 中查看。

</details>
<br/>

<details>
<summary>账户还有余额，为什么提示余额不足或被暂停？</summary>

余额不高于冻结阈值（`USER_MIN_BALANCE − 0.01`，部署模板为 ¥1.99）时，账号暂停调用：请求中首次发现余额不足返回 `401`，已被后台结算冻结时返回 `429`。充值后余额高于阈值即自动恢复。

</details>
<br/>

## 限额与限速

<details>
<summary>为什么设置了 RPM / DailyLimit 却没有生效？</summary>

额度与限速只对 Role 2（严格）和 Role 3（订阅）账号生效。由 `INIT_USERS` 创建的 root 为 Role 0；单租户自助注册账号继承 root 的 Role（通常为 0），多租户注册默认 Role 1；子账号继承父账号。请由租户所有者把需要限制的账号设为 Role 2。

</details>
<br/>

<details>
<summary>429 之后要等多久恢复？</summary>

| 命中的限制 | 恢复 |
|---|---|
| `RPM`、`TPM` | 约 1 分钟 |
| `RPH`、`TPH` | 约 1 小时 |
| `RPD`、`TPD`、`DailyLimit` | 次日零点（服务器时区） |
| `HardLimit` | 次月 |

`RPD`/`TPD` 是自然日额度，不是滚动 24 小时。客户端应使用指数退避，避免持续重试。

</details>
<br/>

<details>
<summary>为什么调用 /x-users 返回 403？</summary>

管理子账号需要同时满足：`TPD > 800000000`、具备子账号能力（`UserLimit > 0` 或已有子账号）、余额高于 `USER_API_BALANCE`（默认 ¥100）。错误正文会说明缺少哪一项。`GET /dashboard/status` 的 `manage` 字段可提前判断。

</details>
<br/>

<details>
<summary>子账号为什么不能再创建下级账号？</summary>

父账号（非 root）自身的 `UserLimit` 小于 64 时，它创建的子账号 `UserLimit` 固定为 0，只能使用服务，不能继续分发。

</details>
<br/>

## 部署

<details>
<summary>控制台无法登录，浏览器提示跨域错误？</summary>

XSI 不发送 CORS 响应头，控制台跨域调用 API 依赖反向代理为 API 域名添加 CORS 头并直接应答 `OPTIONS` 预检。参照《[反向代理](/docs/deployment/reverse-proxy/)》的 Nginx 示例配置。

</details>
<br/>

<details>
<summary>请求返回 500 No available key？</summary>

请求模型对应的 Level 中没有可用 Key：检查 `LEVEL_MAPPER` 是否把该模型映射到了正确的 Level，以及该 Level 的 Key 是否全部被禁用或处于休眠。可在配置管理控制台的“模型服务”或 `GET /x-conf` 中查看休眠与禁用的 Key。

</details>
<br/>

<details>
<summary>如何调整默认模型价格？</summary>

推荐使用租户 `PRICING` 覆盖，立即生效且无需重启；修改 `api/pricing.json` 需要重新构建或挂载文件并重启。见《[计费与价格](/docs/concepts/billing/)》。

</details>
<br/>

<details>
<summary>如何扩展到多台服务器？</summary>

所有实例连接同一 PostgreSQL 与 Redis，设置 `SINGLE_MODE=false`，在负载均衡器后运行即可。见《[运维](/docs/deployment/operations/#heng-xiang-kuo-zhan)》。

</details>
<br/>

## 开源许可与年度授权

<details>
<summary>企业可以用 XSI 运营收费 API 吗？</summary>

可以。Apache License 2.0 允许个人和企业免费自部署、修改、分发和商用 XSI。上游模型和托管服务另行计费。

</details>
<br/>

<details>
<summary>必须缴纳每年 2,400 元的授权费吗？</summary>

不必。XSI 开源版采用 Apache License 2.0，不缴费或不续费均不影响使用、更新和商用。

[XSI 年度授权](/license/)按每个主体每年 2,400 元计费，缴费和续费均自愿。年度授权用户可获得永久编号和年度授权证书，展示官方授权徽章，加入「XABC 开源共建与技术支持」群，参加每月分享并获取回放与资料。只有经本人或所属机构同意，年度授权名录才会公开相关记录。

</details>
<br/>

<details>
<summary>不想自己部署，有托管服务吗？</summary>

- [XSI Router](https://xsirouter.com) 提供按量计费的官方 API。注册并充值后即可调用模型，无需自备上游密钥。
- [XSI Control](https://xsicontrol.com) 为你托管 XSI 网关。自备上游密钥，可选择免费或付费托管方案。模型费用由上游服务商直接结算。

</details>
<br/>
