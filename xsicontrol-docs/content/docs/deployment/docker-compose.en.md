+++
title = "Docker Compose Deployment"
description = "Deploy the XSI API, consoles, mail, PostgreSQL, Redis, and automatic backups on a single Linux host using the official images and Compose template"
date = 2026-11-19T00:00:00+08:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 1
sort_by = "weight"

[extra]
toc = true
top = false
+++

This guide covers self-hosted XSI. To use the hosted XSI Control gateway, [create a tenant](/en/docs/getting-started/quick-start/).

The official Compose template runs the API, both consoles, mail delivery, PostgreSQL, Redis, and daily backups on one host. [Download docker-compose.yml](https://xsirouter.com/deploy/docker-compose.yml)

## Requirements

| Item | Requirement |
|---|---|
| Host | Linux x86_64, at least 2 cores and 4 GB recommended |
| Software | Docker, Docker Compose v2, Bash, curl, OpenSSL and sed |
| Network | Access to Docker Hub, an SMTP server, and the upstream APIs you need |
| Domains | One each for the API, configuration console, and account console; HTTPS is provided by the reverse proxy |

## 1. Get the deployment files

Run this in Bash in a directory without an existing `xsi` folder.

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

After the commands succeed, run `cd xsi`. OpenSSL generates the database password and root key. The root key lives in `INIT_USERS` and must be exactly **51** characters (the 6-character `sk-Xvs` prefix plus 45 random characters). The file contains credentials. Keep its permissions at `600`.

## 2. Edit `docker-compose.yml`

1. In `x-site`, replace the example domains with your own hostnames, such as `api.example.com`.
2. Under `xsirouter-xsi`, replace `admin@example.com` in `INIT_USERS` and `XAI_MAIL` with your administrator email address.
3. Under `xsirouter-mail`, enter your SMTP host, port, username, password, and sender. Set TLS as required by your mail provider.
4. The template enables public signup with `SIGN_ENABLE: "true"` under `xsirouter-xsi`. Set it to `"false"` until you verify email delivery. Enable it only if you want public signup.

Write a literal `$` in a configuration value as `$$`. The template binds ports to `127.0.0.1`. If the reverse proxy runs on another host, bind the ports to an address it can reach, restrict inbound access, and set `TRUSTED_PROXY_CIDRS` to the trusted proxy ranges. [Reverse proxy](/en/docs/deployment/reverse-proxy/)

## 3. Start

```bash
docker compose config --quiet   # Validate the configuration
docker compose up -d
docker compose ps
curl --fail http://127.0.0.1:5443/healthz   # Returns OK
```

The template uses `pull_policy: always`, so every start pulls the latest images. `/healthz` returning `OK` only means the HTTP service is ready; calling models also requires the upstream setup below.

## Services

| Service | Image | Ports | Description |
|---|---|---|---|
| `xsirouter-xsi` | `proxyxai/xsi` | `5443` → `3443` | API for model requests and account management |
| `xsirouter-pages` | `proxyxai/xsi-pages` | `5080` → `8080`, `5081` → `8081` | Configuration and account consoles |
| `xsirouter-mail` | `proxyxai/mail` | — | Delivers signup verification and account notifications over SMTP |
| `xsirouter-postgres` | `postgres:19` | — | Business data, named volume mounted at `/var/lib/postgresql` |
| `xsirouter-redis` | `redis:alpine` | — | Configuration, cache, usage, and queues, named volume mounted at `/data` |
| `xsirouter-postgres-backup` | `postgres:19` | — | Daily `pg_dump` to `backups/postgres/` |
| `xsirouter-redis-backup` | `redis:alpine` | — | Daily RDB snapshot to `backups/redis/` |

PostgreSQL and Redis are reachable only on the internal Compose network and publish no host ports.

## 4. Configure HTTPS entry points

Point the three domains at the reverse proxy and configure certificates:

| Entry point | Public URL | Same-host target |
|---|---|---|
| API | `https://api.example.com` | `http://127.0.0.1:5443` |
| Configuration console | `https://admin.example.com` | `http://127.0.0.1:5080` |
| Account console | `https://manage.example.com` | `http://127.0.0.1:5081` |

The API entry point must support streaming responses and WebSocket upgrades; see [Reverse proxy](/en/docs/deployment/reverse-proxy/) for Nginx and Caddy examples. Each console's English interface is at its `/en/` path.

## 5. Connect upstreams and create calling accounts

1. Open the Admin Console and sign in with the root key (the `sk-Xvs...` value in `INIT_USERS`).
2. Under "Model Providers", add upstream keys with Provider, SecretKey, and Level, for example OpenAI in Level 1 and Anthropic in Level 2. XSI generates `LEVEL_MAPPER` automatically based on the provider.
3. Under "System Config", check `LEVEL_MAPPER` and set `MODEL_MAPPER`, `SWITCH_OVER`, and so on as needed; see [Routing and failover](/en/docs/concepts/routing/).
4. Call [`GET /x-pricing`](/en/docs/api-reference/pricing-api/) on your own gateway with the tenant owner key to review tenant prices. Use `PRICING` to override defaults if needed.
5. In the account console, create the sub-accounts that will actually make calls and allocate credit to them; applications use the sub-account keys.

<div class="infobox">
The root key has full platform privileges. Use it only for administration, never for routine model calls or distribution to applications. <code>INIT_USERS</code> only creates accounts that do not exist yet; editing <code>docker-compose.yml</code> does not reset an existing root key.
</div>

## 6. Verify

Check the sub-account and model catalog first. The example uses an OpenAI-compatible Chat Completions endpoint. Replace the model ID with one you have routed or choose another protocol in the [quick start](/en/docs/getting-started/quick-start/).

```bash
export XSI_BASE_URL="https://api.example.com"
export XSI_API_KEY="<sub-account key>"

curl "$XSI_BASE_URL/dashboard/status" -H "Authorization: Bearer $XSI_API_KEY"
curl "$XSI_BASE_URL/v1/models" -H "Authorization: Bearer $XSI_API_KEY"

curl "$XSI_BASE_URL/v1/chat/completions" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "gpt-6.2-sol", "messages": [{"role": "user", "content": "Hello"}]}'
```

## Multi-tenant and multi-instance

| Need | Setting |
|---|---|
| Self-registered users become independent tenants (bringing their own upstream keys) | API environment variable `SINGLE_TENANT=false` |
| Scale out with multiple API instances | All instances share the same PostgreSQL and Redis, with `SINGLE_MODE=false` |

For a multi-instance deployment, all API instances share the same PostgreSQL and Redis, and each API container must explicitly set `SINGLE_MODE: "false"` in its `environment` (the template does not pass this variable by default); sticky bindings, rate limit counters, and change notifications are then shared through Redis. Before scaling out on the same host, remove the fixed `container_name` and `5443` port mapping from the template.

## Related

- [Reverse proxy](/en/docs/deployment/reverse-proxy/)
- [Configuration reference](/en/docs/deployment/configuration/)
- [Operations](/en/docs/deployment/operations/)
- [Security hardening](/en/docs/deployment/security/)
