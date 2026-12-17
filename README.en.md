<div align="center">

<img src="xsi-docs/static/images/icon.svg" width="88" alt="XSI" />

# XSI

**An open-source AI gateway for routing requests and tracking usage across teams**

[简体中文](README.md) · English

[Self-host](#quick-start) · [Send a request](#first-request) · [Documentation](https://xsirouter.com/en/docs/getting-started/introduction/) · [Contribute](CONTRIBUTING.en.md) · [Apache-2.0](LICENSE)

</div>

XSI gives applications a single API host for OpenAI, Anthropic, Google, DeepSeek and other model providers. Applications keep the provider's request format and authenticate with a key issued by XSI. Operators manage upstream credentials, routing, access and pricing at the gateway.

For example, two teams can share one deployment while managing separate provider accounts and prices. Each team can give applications individual keys and budgets, then review usage by account, model and date.

| Goal | Start here |
| --- | --- |
| Connect an application with an existing XSI key | [Send a request](#first-request) · [SDK examples](https://xsirouter.com/en/docs/getting-started/sdk-integration/) |
| Run a gateway for a team or offer an API service | [Self-host](#quick-start) · [Operations](https://xsirouter.com/en/docs/deployment/operations/) |
| Explore the code or propose a change | [Architecture and code guide](docs/architecture.en.md) · [Development and testing](CONTRIBUTING.en.md) |

## How it works

<div align="center">
  <img src="xsi-docs/static/images/xai-architecture.svg" width="700" alt="XSI routes client requests to model providers" />
</div>

- Applications use **provider protocols** such as OpenAI Responses, Chat Completions, Anthropic Messages and the native Gemini API. Each protocol has its own paths and request format. See the [API reference](https://xsirouter.com/en/docs/api-reference/proxy/) and [real-time APIs](https://xsirouter.com/en/docs/api-reference/realtime/).
- The gateway uses [routing rules](https://xsirouter.com/en/docs/concepts/routing/) to select a **group of provider keys**. Operators can rewrite model names, keep sessions on the same key and configure retries and failover.
- New signups join a shared tenant by default. With `SINGLE_TENANT=false`, each new signup owns a **separate tenant** with its own provider keys, pricing and settings. See [account hierarchy](https://xsirouter.com/en/docs/concepts/user-hierarchy/) and [access control](https://xsirouter.com/en/docs/concepts/access-control/).
- XSI tracks input, output, cache usage, images, audio, video and tool calls according to the protocol and [billing rules](https://xsirouter.com/en/docs/concepts/billing/). Tenants can set **custom prices** to override the [default catalog](api/pricing.json).

<a id="quick-start"></a>

## Self-host

Start with a Linux x86_64 host, Docker, Compose v2, Bash, OpenSSL, curl and three hostnames pointing to your reverse proxy. To send a model request, you also need a provider key.

### 1. Prepare the deployment file

Run this Bash snippet from the repository root. Alternatively, [download the template](https://xsirouter.com/deploy/docker-compose.yml) as `docker-compose.example.yml`. The script generates a database password and a root key and refuses to overwrite an existing deployment file.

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

Set the three endpoint hostnames under `x-site` in `docker-compose.yml`. Set `XAI_SVC` and `XAI_DOCS` to the main site and documentation hosts used in email links. Use bare hostnames without a scheme or path.

Replace the administrator email and the mail service's SMTP settings. The template enables public signup by default. Set `SIGN_ENABLE` to `"false"` until you have verified mail delivery. Store the root key in `INIT_USERS` securely. Changing this value does not rotate an existing account's key.

### 2. Start and verify the services

```bash
docker compose up -d
docker compose ps
curl -fsS http://127.0.0.1:5443/healthz
```

Once the API starts, the health check should return `OK`. This checks only that the HTTP service responds. If startup fails, inspect `docker compose logs --tail=100 xsirouter-xsi` and redact credentials and user data before sharing logs.

Configure HTTPS for each endpoint. A reverse proxy on the same host can use the following targets.

| Endpoint | Example hostname | Proxy target |
| --- | --- | --- |
| API | `api.example.com` | `http://127.0.0.1:5443` |
| Admin Console | `admin.example.com` | `http://127.0.0.1:5080` |
| Manage Console | `manage.example.com` | `http://127.0.0.1:5081` |

The API proxy must support streaming, WebSocket upgrades and cross-origin requests from the consoles. See the [reverse proxy examples](https://xsirouter.com/en/docs/deployment/reverse-proxy/) and [full deployment guide](https://xsirouter.com/en/docs/deployment/docker-compose/).

### 3. Connect a provider and create an application account

1. Sign in to your Admin Console (`https://admin.example.com` in this example) with the root key. Add a provider key under **Model Providers** and check the routing group and price for your model. [Admin Console guide](https://xsirouter.com/en/docs/consoles/admin-console/)
2. In your Manage Console (`https://manage.example.com`), select **Create Sub-account** and enter a separate email address and initial credit. Copy the new key for the application. Adjust the account's permissions if needed. Reserve the root key for administration. [Manage Console guide](https://xsirouter.com/en/docs/consoles/manage-console/)
3. Send a request to a model your provider, routes and account permissions all support. Check the resulting usage. The models listed at `/v1/models` come from the tenant's pricing catalog. An entry alone does not guarantee access.

<a id="first-request"></a>

## Send a request

This example uses the OpenAI Responses API. Replace the host and model with values from your deployment. Omit `/v1` and the trailing slash from `XSI_BASE_URL`. Enter the application key at the Bash prompt or supply `XSI_API_KEY` through a secret manager. The provider may charge for this request.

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

With the OpenAI Python SDK installed, reuse the same environment variables. Include `/v1` in the SDK's `base_url`.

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

For other protocols, see [supported providers](https://xsirouter.com/en/docs/getting-started/supported-providers/). If a request fails, start with the [error reference](https://xsirouter.com/en/docs/api-reference/errors/).

## Contribute

The [Go API](api/) and [bilingual consoles](pages/) can be developed independently. Both documentation sites use Zola. Their sources live in [XSI Router](xsi-docs/) and [XSI Control](xsicontrol-docs/).

- The [contributing guide](CONTRIBUTING.en.md) covers native builds, the full test suite and pull requests.
- The [maintainer guide](docs/maintainer-guide.zh-CN.md) and [benchmark guide](docs/performance-review.zh-CN.md) cover account logic, caching and settlement in Chinese. For an English walkthrough, see [architecture and code](docs/architecture.en.md).
- Send general questions by [email](mailto:ywgx@xabcloud.com). Please report potential vulnerabilities or data exposure [privately](SECURITY.md#english).

## License and services

XSI is licensed under the [Apache License 2.0](LICENSE). You can use it commercially, modify it and redistribute it free of charge. Self-hosting requires no registration, activation or online license checks. See [Redistribution and image verification](DISTRIBUTION.md#english) for guidance on publishing images and operating hosted services.

See also [NOTICE](NOTICE), [copyright](COPYRIGHT), [third-party notices](THIRD-PARTY-NOTICES.md) and [brand guidelines](TRADEMARKS.md#english).

The optional [XSI Annual License](SUPPORTERS.md#english) costs **CNY 2,400 per entity per year** and includes a certificate, an official badge and technical sessions. Payment and renewal are voluntary. Access to the open-source software, updates and commercial use are independent of payment. The [public directory](https://xsirouter.com/en/supporters/) lists only participants who opt in.

[XSI Router](https://xsirouter.com/en/) provides a pay-as-you-go API. [XSI Control](https://xsicontrol.com/en/) hosts the gateway with your own provider keys. Each service is billed separately. See the [XABC Open Source Charter](OPEN-SOURCE-CHARTER.md).
