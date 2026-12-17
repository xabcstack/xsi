+++
title = "注册 API"
description = "自助注册流程：邮箱激活链接、推荐码与注册域名策略"
updated = 2026-11-19T00:00:00+08:00
weight = 7
sort_by = "weight"
draft = false

[extra]
toc = true
top = false
+++

XSI 内置邮箱自助注册。注册通过**激活链接**完成：用户提交邮箱，收到邮件后打开链接确认，账号随即创建，API Key 显示在确认页面并通过欢迎邮件发送。

- 总开关：环境变量 `SIGN_ENABLE`（默认 `true`）。关闭时所有 `/x-sign` 请求返回 `403 {"success": false, "message": "Self-registration is currently disabled"}`。
- 依赖邮件服务：激活邮件通过 Redis 队列交给独立的邮件服务投递，开放注册前请先完成邮件配置。
- 新账号的归属取决于部署模式，见[账号归属](#zhang-hao-gui-shu)。

## 流程

<div class="xd xd-steps">

1. `POST /x-sign`<small>发送激活邮件，链接 10 分钟内有效</small>
2. `GET /x-sign/activate?token=...`<small>打开确认页面，由用户点击确认</small>
3. `POST /x-sign/activate`<small>创建账号，页面显示 API Key，并发送欢迎邮件</small>

</div>

打开链接（GET）只显示确认页面，不会创建账号，以免邮件安全扫描器预取链接造成误激活。

## 发送激活邮件

```bash
curl -X POST "$XSI_BASE_URL/x-sign" \
  -H "Content-Type: application/json" \
  -d '{"email": "alice@example.com", "referral_code": "pk-Xvs..."}'
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `email` | 是 | 邮箱，自动转为小写 |
| `referral_code` | 否 | 推荐人的公开标识（`pk-Xvs...`，见 `GET /dashboard/status` 的 `public_key`）。站点关闭推荐功能时会忽略此字段 |

成功响应：

```json
{"success": true, "message": "Verification code sent successfully", "data": {"email": "alice@example.com"}}
```

所有响应都是 `{"success", "message", "data"}` 结构。业务错误返回 `400`，`message` 为原因：

| `message` | 原因 |
|---|---|
| `Invalid email address` | 邮箱格式不正确 |
| `Email domain is not allowed for self-registration` | 不满足注册域名策略 |
| `Email already registered` | 邮箱已注册 |
| `invalid referral code` | 推荐码不存在或推荐人已停用 |
| `Please wait before requesting another verification code` | 请求过于频繁，请稍后再试 |
| `Too many verification codes requested from this IP today` | 请求次数过多，请稍后再试 |
| `Failed to send verification email` | 邮件入队失败 |

请求过于频繁时，除上表中的 `400` 外，也可能直接返回 `429`，正文为 `{"success": false, "message": "..."}`。

## 激活

激活邮件中的链接为 `https://<XAI_API>/x-sign/activate?token=<48 位令牌>`。

- `GET /x-sign/activate?token=...`：返回 HTML 确认页面。
- `POST /x-sign/activate`（表单字段 `token`）：创建账号并返回 HTML 成功页，页面显示新账号的 API Key，并提供进入控制台的按钮（多租户部署指向 `XAI_ADMIN`，单租户指向 `XAI_MANAGE`）。
- 令牌无效或过期时显示 `Invalid or expired activation link`。

创建的账号：

| 属性 | 值 |
|---|---|
| 账号名 | 随机系统名（单租户 `u_` 前缀，多租户 `o_` 前缀） |
| 显示名 | 由邮箱前缀生成 |
| API Key | 新生成的 51 位 `sk-Xvs` Key，另生成公开标识 `pk-Xvs...` |
| 注册赠金 | `XAI_CREDIT`（代码默认单租户 2、多租户 120；部署模板为 0），有效期 1 个月 |
| 子账号名额 | 1 |

## 账号归属 {#zhang-hao-gui-shu}

| 部署模式 | 新账号 |
|---|---|
| 单租户（`SINGLE_TENANT=true`，默认） | 成为 root 租户下的普通账号，继承 root 的 Level、Gear、Role、价格与限速 |
| 多租户（`SINGLE_TENANT=false`） | 成为一个**新的租户所有者**，拥有独立的 Key 池、配置与价格，登录配置管理控制台后录入自己的上游 Key |

## 注册域名策略

由 root 通过 `/x-config` 的 `SIGNUP_ALLOW_DOMAINS` 与 `SIGNUP_DENY_DOMAINS` 设置，对所有注册生效，语法见《[租户配置 API](/docs/api-reference/tenant-config/#zhu-ce-yu-ming-gui-ze-jin-root)》。

## 相关文档

- [配置参考](/docs/deployment/configuration/)
- [账号体系](/docs/concepts/user-hierarchy/)
