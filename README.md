<div align="center">

<img src="xsi-docs/static/images/icon.svg" width="88" alt="XSI" />

# XSI

**为多个团队管理模型接入、路由和用量的开源 AI 网关**

简体中文 · [English](README.en.md)

[快速部署](#quick-start) · [发送请求](#first-request) · [文档](https://xsirouter.com/docs/getting-started/introduction/) · [贡献指南](CONTRIBUTING.md) · [Apache-2.0](LICENSE)

</div>

XSI 让应用通过一个 API 地址访问 OpenAI、Anthropic、Google、DeepSeek 等模型服务。应用沿用对应服务商的请求格式，使用 XSI 签发的密钥。运维人员在网关配置上游密钥、模型路由、访问权限和价格。

例如，两个团队可以共用一套部署，各自管理上游账号和价格。团队内部可以再为每个应用分配密钥和额度，按账号、模型和日期查看用量。

| 你想做什么 | 从这里开始 |
| --- | --- |
| 已有 XSI 地址和密钥，接入应用 | [发送请求](#first-request) · [SDK 示例](https://xsirouter.com/docs/getting-started/sdk-integration/) |
| 自行部署，管理团队或对外提供 API | [快速部署](#quick-start) · [运维指南](https://xsirouter.com/docs/deployment/operations/) |
| 查看实现或提交修改 | [架构与代码导读](docs/architecture.md) · [本地开发与测试](CONTRIBUTING.md) |

## 工作原理

<div align="center">
  <img src="xsi-docs/static/images/xai-architecture.svg" width="700" alt="客户端通过 XSI 将请求路由到不同模型服务商" />
</div>

- 应用沿用各服务商的**原生协议**，包括 OpenAI Responses、Chat Completions、Anthropic Messages 和 Gemini。[API 参考](https://xsirouter.com/docs/api-reference/proxy/)中列出了各协议的路径和请求格式，长连接场景可查阅[实时接口](https://xsirouter.com/docs/api-reference/realtime/)。
- 网关根据[路由规则](https://xsirouter.com/docs/concepts/routing/)选择**上游密钥组**。可以改写模型名，让同一会话优先使用同一把密钥，并配置重试和故障切换。
- 新注册账号默认加入同一个租户。设置 `SINGLE_TENANT=false` 后，每个新注册账号拥有**独立租户**，可以管理自己的密钥池、价格、[子账号](https://xsirouter.com/docs/concepts/user-hierarchy/)和[访问权限](https://xsirouter.com/docs/concepts/access-control/)。
- XSI 根据接口和[计量规则](https://xsirouter.com/docs/concepts/billing/)分别统计输入、输出、缓存、图片、音视频和工具调用。租户可以为各项用量**单独定价**，覆盖[默认价格表](api/pricing.json)。

<a id="quick-start"></a>

## 快速部署

以下步骤适用于新的 Linux x86_64 主机。准备 Docker、Compose v2、Bash、OpenSSL、curl，以及指向反向代理的三个域名。运行模型请求还需要上游服务的密钥。

### 1. 生成本机配置

在仓库根目录用 Bash 执行。也可单独[下载部署模板](https://xsirouter.com/deploy/docker-compose.yml)，保存为 `docker-compose.example.yml`。命令会生成数据库密码和 root 密钥，并拒绝覆盖已有的部署文件。

```bash
(
  set -euC
  umask 077
  password=$(openssl rand -hex 24)
  key=$(openssl rand -hex 24)
  sed -e "s/CHANGE_ME_POSTGRES_PASSWORD/$password/g" \
      -e "s/CHANGE_ME_ROOT_KEY/sk-Xvs${key:0:45}/" \
      docker-compose.example.yml > docker-compose.yml
)
```

在 `docker-compose.yml` 的 `x-site` 填写三个入口的域名。`XAI_SVC` 和 `XAI_DOCS` 分别填写可访问的主站和文档域名，邮件会引用这两个地址。所有域名都不带协议和路径。

替换管理员邮箱和邮件服务的 SMTP 参数。模板默认开启公开注册，邮件服务配置并验证前，建议将 `SIGN_ENABLE` 设为 `"false"`。妥善保存 `INIT_USERS` 中的 root 密钥。修改这项配置不会重置已有账号的密钥。

### 2. 启动并验证

```bash
docker compose up -d
docker compose ps
curl -fsS http://127.0.0.1:5443/healthz
```

等待 API 启动后，健康检查应返回 `OK`。它只检查 HTTP 服务是否响应。首次启动失败时，先查看 `docker compose logs --tail=100 xsirouter-xsi`，分享日志前请移除凭据和用户数据。

为三个入口配置 HTTPS。同机反向代理可使用下表中的地址。

| 入口 | 示例域名 | 代理目标 |
| --- | --- | --- |
| API | `api.example.com` | `http://127.0.0.1:5443` |
| 配置管理 | `admin.example.com` | `http://127.0.0.1:5080` |
| 账户管理 | `manage.example.com` | `http://127.0.0.1:5081` |

API 入口需支持流式响应、WebSocket 升级和控制台跨域访问。参阅[反向代理示例](https://xsirouter.com/docs/deployment/reverse-proxy/)和[完整部署说明](https://xsirouter.com/docs/deployment/docker-compose/)。

### 3. 接入模型并创建应用账号

1. 用 root 密钥登录自己的配置管理控制台（示例为 `https://admin.example.com`），在「模型服务」添加上游密钥，检查模型对应的路由分组和价格。[配置管理指南](https://xsirouter.com/docs/consoles/admin-console/)
2. 在账户管理控制台（示例为 `https://manage.example.com`）点击「创建子账户」，填写独立邮箱和初始额度。复制新账号的密钥供应用使用，按需在「更新子账户」调整权限。root 密钥仅用于管理。[账户管理指南](https://xsirouter.com/docs/consoles/manage-console/)
3. 选择上游已开通、路由已配置且账号有权调用的模型，发送一次真实请求，再核对用量。`/v1/models` 展示租户价格表中的模型，仅凭列表无法判断请求能否成功。

<a id="first-request"></a>

## 发送请求

以下示例使用 OpenAI Responses 接口。将地址和模型替换为部署中的实际值。`XSI_BASE_URL` 不含 `/v1` 和末尾斜杠。请在 Bash 中输入应用密钥，或通过密钥管理工具设置 `XSI_API_KEY`。请求可能产生上游费用。

```bash
export XSI_BASE_URL="https://api.example.com"
export XSI_MODEL="gpt-6.2-sol"
if [[ -z ${XSI_API_KEY:-} ]]; then
  read -rs -p "XSI API key: " XSI_API_KEY </dev/tty && echo
fi
export XSI_API_KEY

curl --fail-with-body "$XSI_BASE_URL/v1/responses" \
  -H "Authorization: Bearer ${XSI_API_KEY:?Set XSI_API_KEY}" \
  -H "Content-Type: application/json" \
  -d "{\"model\":\"$XSI_MODEL\",\"input\":\"Hello\"}"
```

已安装 OpenAI Python SDK 时，可复用上面的环境变量。SDK 的 `base_url` 要包含 `/v1`。

```python
import os
from openai import OpenAI

client = OpenAI(
    base_url=os.environ["XSI_BASE_URL"].rstrip("/") + "/v1",
    api_key=os.environ["XSI_API_KEY"],
)
response = client.responses.create(model=os.environ["XSI_MODEL"], input="Hello")
print(response.output_text)
```

需要接入其他协议，可查看[服务商与接口](https://xsirouter.com/docs/getting-started/supported-providers/)。排查请求失败时，先核对[错误响应](https://xsirouter.com/docs/api-reference/errors/)。

## 参与开发

[Go 服务](api/)与[双语控制台](pages/)可以分别开发。两个文档站使用 Zola 构建，源文件位于 [XSI Router](xsi-docs/) 和 [XSI Control](xsicontrol-docs/)。

- [贡献指南](CONTRIBUTING.md)介绍本地构建、完整测试和提交修改的方法。
- [维护者指南](docs/maintainer-guide.zh-CN.md)说明账号、缓存和结算规则。[验证指南](docs/performance-review.zh-CN.md)提供回归测试和基准对比步骤。
- 普通问题可通过[邮件](mailto:ywgx@xabcloud.com)反馈。涉及安全或数据泄露的问题请按[安全报告流程](SECURITY.md)私下联系。

## 许可与服务

XSI 采用 [Apache License 2.0](LICENSE)。个人和企业均可免费商用、修改和分发。自行部署无需注册、激活或联网核验。发布镜像或提供托管服务前，请查阅[再分发与镜像核验指南](DISTRIBUTION.md)。

相关文件包括 [NOTICE](NOTICE)、[版权声明](COPYRIGHT)、[第三方许可](THIRD-PARTY-NOTICES.md)和[品牌规范](TRADEMARKS.md)。

[XSI 年度授权](SUPPORTERS.md)为自愿项目，每个主体每年 **2,400 元**，提供年度证书、官方授权徽章和技术交流等权益。缴费与续费均自愿，不影响开源版的使用、更新或商用。[年度授权名录](https://xsirouter.com/supporters/)仅展示同意公开的用户。

[XSI Router](https://xsirouter.com/) 提供按用量计费的 API，[XSI Control](https://xsicontrol.com/) 提供自备上游密钥的托管服务。两者独立计费。详见 [XABC 开源公约](OPEN-SOURCE-CHARTER.md)。
