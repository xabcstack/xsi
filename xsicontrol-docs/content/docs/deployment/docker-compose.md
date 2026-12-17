+++
title = "Docker Compose 部署"
description = "使用官方镜像与 Compose 模板，在一台 Linux 主机上部署 XSI 的 API、控制台、邮件、PostgreSQL、Redis 与自动备份"
date = 2026-11-19T00:00:00+08:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 1
sort_by = "weight"

[extra]
toc = true
top = false
+++

本页介绍如何自行部署 XSI。使用 XSI Control 托管网关，请直接[开通租户](/docs/getting-started/quick-start/)。

官方模板可在一台主机上部署 API、两个控制台、邮件服务、PostgreSQL 和 Redis，并自动执行每日备份。[下载 docker-compose.yml](https://xsirouter.com/deploy/docker-compose.yml)

## 环境要求

| 项目 | 要求 |
|---|---|
| 主机 | Linux x86_64，建议 2 核 4 GB 起 |
| 软件 | Docker、Docker Compose v2、Bash、curl、OpenSSL、sed |
| 网络 | 可访问 Docker Hub、SMTP 服务器与所需的上游 API |
| 域名 | API、配置管理、账户管理各一个，HTTPS 由反向代理提供 |

## 1. 获取部署文件

请在没有同名 `xsi` 目录的位置用 Bash 执行以下命令。

```bash
(
  set -euC
  umask 077
  mkdir xsi
  cd xsi
  curl -fsSL https://xsirouter.com/deploy/docker-compose.yml -o docker-compose.example.yml
  password=$(openssl rand -hex 24)
  key=$(openssl rand -hex 24)
  sed -e "s/CHANGE_ME_POSTGRES_PASSWORD/$password/g" \
      -e "s/CHANGE_ME_ROOT_KEY/sk-Xvs${key:0:45}/" \
      docker-compose.example.yml > docker-compose.yml
)
```

成功后运行 `cd xsi`。OpenSSL 生成数据库密码与 root 账号的 API Key。root Key 写在 `INIT_USERS` 中，必须恰好 **51** 个字符（`sk-Xvs` 前缀 6 位 + 45 位随机字符）。文件包含密码与 Key，请保持 `umask 077` 生成的 `600` 权限。

## 2. 编辑 `docker-compose.yml`

1. 将文件顶部 `x-site` 中的示例域名换成自己的主机名，例如 `api.example.com`。
2. 在 `xsirouter-xsi` 的 `INIT_USERS` 和 `XAI_MAIL` 中，把 `admin@example.com` 换成管理员邮箱。
3. 在 `xsirouter-mail` 下填写 SMTP 主机、端口、账号、密码和发件人，按邮件服务商的要求设置 TLS。
4. 模板在 `xsirouter-xsi` 中默认设置 `SIGN_ENABLE: "true"`，允许公开注册。建议先改为 `"false"`，待确认邮件可投递后按需启用注册。

配置值里的 `$` 要写成 `$$`。模板端口默认绑定 `127.0.0.1`。如果反向代理在另一台主机上，请绑定代理可达的地址，限制入站来源，并在 `TRUSTED_PROXY_CIDRS` 中填写受信任的代理网段。[反向代理](/docs/deployment/reverse-proxy/)

## 3. 启动

```bash
docker compose config --quiet   # 校验配置
docker compose up -d
docker compose ps
curl --fail http://127.0.0.1:5443/healthz   # 返回 OK
```

模板使用 `pull_policy: always`，每次启动都会拉取最新镜像。`/healthz` 返回 `OK` 只表示 HTTP 服务已就绪；调用模型还需完成下文的上游配置。

## 服务清单

| 服务 | 镜像 | 端口 | 说明 |
|---|---|---|---|
| `xsirouter-xsi` | `proxyxai/xsi` | `5443` → `3443` | 模型调用与账号管理 API |
| `xsirouter-pages` | `proxyxai/xsi-pages` | `5080` → `8080`、`5081` → `8081` | 配置管理与账户管理控制台 |
| `xsirouter-mail` | `proxyxai/mail` | — | 通过 SMTP 投递注册验证和账户通知邮件 |
| `xsirouter-postgres` | `postgres:19` | — | 业务数据，命名卷挂载至 `/var/lib/postgresql` |
| `xsirouter-redis` | `redis:alpine` | — | 配置、缓存、用量与队列，命名卷挂载至 `/data` |
| `xsirouter-postgres-backup` | `postgres:19` | — | 每日 `pg_dump` 至 `backups/postgres/` |
| `xsirouter-redis-backup` | `redis:alpine` | — | 每日 RDB 快照至 `backups/redis/` |

PostgreSQL 与 Redis 只在 Compose 内部网络中可达，不发布主机端口。

## 4. 配置 HTTPS 入口

将三个域名解析到反向代理并配置证书：

| 入口 | 对外地址 | 同机转发目标 |
|---|---|---|
| API | `https://api.example.com` | `http://127.0.0.1:5443` |
| 配置管理 | `https://admin.example.com` | `http://127.0.0.1:5080` |
| 账户管理 | `https://manage.example.com` | `http://127.0.0.1:5081` |

API 入口必须支持流式响应与 WebSocket 升级，Nginx 与 Caddy 示例见《[反向代理](/docs/deployment/reverse-proxy/)》。控制台英文界面位于各自的 `/en/`。

## 5. 接入上游并创建调用账号

1. 打开配置管理控制台，使用 root Key（`INIT_USERS` 中的 `sk-Xvs...`）登录。
2. 在“模型服务”中添加上游 Key，填写 Provider、SecretKey 与 Level，例如 OpenAI 放 Level 1、Anthropic 放 Level 2。XSI 会按服务商自动生成 `LEVEL_MAPPER`。
3. 在“系统配置”中核对 `LEVEL_MAPPER`，按需设置 `MODEL_MAPPER`、`SWITCH_OVER` 等，见《[路由与故障转移](/docs/concepts/routing/)》。
4. 在自己的网关上携带租户所有者密钥调用 [`GET /x-pricing`](/docs/api-reference/pricing-api/)，核对租户价格。需要调整默认定价时，设置租户配置项 `PRICING`。
5. 在账户管理控制台创建实际调用用的子账号并分配额度，应用使用子账号的 Key。

<div class="infobox">
root Key 拥有平台的全部权限，只用于管理，不要用于日常模型调用或分发给应用。<code>INIT_USERS</code> 只创建尚不存在的账号；修改 <code>docker-compose.yml</code> 不会重置已有 root 的 Key。
</div>

## 6. 验证

先验证子账号和价格表，再调用已配置的模型。下例使用 OpenAI 兼容的 Chat Completions 接口，请按实际路由替换模型 ID。其他协议见[快速开始](/docs/getting-started/quick-start/)。

```bash
export XSI_BASE_URL="https://api.example.com"
export XSI_API_KEY="<子账号 Key>"

curl "$XSI_BASE_URL/dashboard/status" -H "Authorization: Bearer $XSI_API_KEY"
curl "$XSI_BASE_URL/v1/models" -H "Authorization: Bearer $XSI_API_KEY"

curl "$XSI_BASE_URL/v1/chat/completions" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-6.2-sol", "messages": [{"role": "user", "content": "Hello"}]}'
```

## 多租户与多实例

| 需求 | 设置 |
|---|---|
| 自助注册用户成为独立租户（自备上游 Key） | API 环境变量 `SINGLE_TENANT=false` |
| 多个 API 实例横向扩展 | 所有实例共享同一 PostgreSQL 与 Redis，并设置 `SINGLE_MODE=false` |

多实例部署时，所有 API 实例共享同一 PostgreSQL 与 Redis，并在每个 API 容器的 `environment` 中显式设置 `SINGLE_MODE: "false"`（模板默认不传递该变量）；粘性绑定、限速计数与变更通知随即通过 Redis 共享。在同一主机上扩容前，需移除模板中固定的 `container_name` 与 `5443` 端口映射。

## 相关文档

- [反向代理](/docs/deployment/reverse-proxy/)
- [配置参考](/docs/deployment/configuration/)
- [运维](/docs/deployment/operations/)
- [安全加固](/docs/deployment/security/)
