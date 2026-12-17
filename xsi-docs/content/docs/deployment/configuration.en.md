+++
title = "Configuration Reference"
description = "Site addresses, database connections, mail, signup, billing, limits, and routing settings for an XSI deployment"
date = 2026-11-19T00:00:00+08:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 3
sort_by = "weight"

[extra]
toc = true
top = false
+++

XSI configuration has three layers:

| Layer | Location | How it takes effect |
|---|---|---|
| Deployment | Environment variables in the deployment file | After editing `docker-compose.yml`, run `docker compose up -d` to apply the new values |
| Tenant | Tenant configuration in Redis, changed through `/x-config` or the configuration console | Immediately, synced to all instances automatically; see [Tenant configuration API](/en/docs/api-reference/tenant-config/) |
| Account | Account records, changed through `/x-users` or the account console | Immediately; see [Account management API](/en/docs/api-reference/manage-api/) |

**Parsing rules**: an environment variable takes effect whenever it is present, even as an empty string. Integer variables fall back to the default if they cannot be parsed or are below the minimum; duration variables accept `90m`, `2h`, or integer seconds and are raised to the minimum if below it; list variables are separated by `,` or `;`, and should omit spaces after the separator.

## Connections and initialization

| Variable | Default | Description |
|---|---|---|
| `PORT` | `3443` | HTTP listening port |
| `POSTGRES_DSN` | — | PostgreSQL connection string (GORM format); the process exits if the connection fails. Tables and indexes are created automatically on first start |
| `REDIS_ADDR`, `REDIS_PASS`, `REDIS_DB` | —, —, `0` | Primary Redis |
| `MAIL_REDIS_ADDR`, `MAIL_REDIS_PASS` | Same as primary Redis | Redis used for the mail queue |
| `MAIL_REDIS_DB` | `1` | Mail queue DB, minimum 1; must match the mail service's `REDIS_DB` |
| `INIT_USERS` | — | Use `name::email::key` for each account, separated by commas or semicolons. For an empty database, the first entry must be `root` (ID 1). You can omit this setting after root has been created. Additional initial accounts own separate tenants. Use the Manage Console for application sub-accounts. Each entry needs a name, an email address and a 51-byte key starting with `sk-Xvs`. Invalid entries stop startup. Accounts that already exist by name keep their credentials |

## Deployment mode

| Variable | Default | Description |
|---|---|---|
| `SINGLE_TENANT` | `true` | `true`: self-registered accounts join the root tenant; `false`: every registered user becomes an independent tenant |
| `SINGLE_MODE` | `true` | `true`: single instance, counters and notifications stay in process; `false`: multiple instances, shared through Redis. Only the literal value `false` turns it off |
| `TRUSTED_PROXY_CIDRS` | Loopback and RFC 1918 private ranges | Trusted reverse proxy ranges; the client IP is read from forwarding headers only for connections from these addresses |
| `TZ` | Image default | Determines when date-based statistics and daily quotas reset. The Compose template uses `Asia/Shanghai`. When changing `x-tz`, update `TimeZone` in `POSTGRES_DSN` to match |

## Site URLs

Used in email content, activation links, and console redirects. **Use hostnames only**, without a scheme or path.

| Variable | Default | Description |
|---|---|---|
| `XAI_SVC` | `xsirouter.com` | Primary site domain |
| `XAI_API` | `api.<XAI_SVC>` | API URL; the activation link is `https://<XAI_API>/x-sign/activate` |
| `XAI_ADMIN` | `admin.<XAI_SVC>` | Configuration console |
| `XAI_MANAGE` | `manage.<XAI_SVC>` | Account console |
| `XAI_DOCS` | `docs.<XAI_SVC>` | Docs site |
| `XAI_MAIL` | Empty | Set an administrator mailbox for platform notifications. Tenants can specify a different recipient |

## Self-hosted consoles

Set these optional variables in the `environment` of the `xsirouter-pages` service. The consoles send these values to the browser. Keep keys and passwords out of these fields.

| Variable | Default | Description |
|---|---|---|
| `BRAND_NAME` | `XSI` | Brand name used by both consoles |
| `XABC_SUPPORTER_ID` | Empty | Leave empty to hide the Official License Badge on a self-hosted console. [Annual License Holders](/en/license/) who opt into public listing can set their permanent ID (format `XABC-YYYY-NNNN`) during the term. The badge links to their Annual License Certificate |
| `XABC_PROMOTIONS_ENABLED` | `true` | The browser loads remote scripts for announcements and promotional cards by default. Set to `"false"` to disable both |

The consoles do not check the status of annual benefits. Clear this setting when your benefits expire or you withdraw consent. The Official License Badge and promotions work independently. Neither affects API startup or availability.

## Signup

| Variable | Default | Description |
|---|---|---|
| `SIGN_ENABLE` | `true` | The template enables public signup. Set to `"false"` until mail delivery is ready |
| `SAFE_ENABLE` | `true` | Signup protection switch |
| `XAI_CREDIT` | `2` single-tenant, `120` multi-tenant | Signup bonus (valid for 1 month); set to `0` in the deployment template |

## Accounts and billing

| Variable | Default | Description |
|---|---|---|
| `USER_FILTER` | `true` | Whether to run admission checks (IP, status, quota, rate limits, allowlists) and charge `XAPI_FEE`. `false` is only suitable for fully trusted internal environments; billing still runs as usual |
| `USER_MIN_BALANCE` | `1` (`2` in the Compose template) | Freeze threshold (the account is frozen when its balance falls below this value minus 0.01), also the minimum credit for a new sub-account; minimum 1 |
| `USER_API_BALANCE` | `100` | Minimum balance required for manager privileges; minimum 2 |
| `XAPI_FEE` | `0.012` | Fixed fee for non-model operations, capped at 0.24 |
| `MONTHLY_USER_CREDIT` | `3000` | Default monthly credit unit for subscription accounts (Role 3); minimum 100 |
| `STATS_INTERVAL` | `1000` | Account state flush frequency: synced to Redis every N requests and written to PostgreSQL every 10N; minimum 10 |
| `SYNC_ENABLE` | `false` | Sync account state to Redis on every request (for debugging; has a performance cost) |

## Requests and upstreams

| Variable | Default | Description |
|---|---|---|
| `REQUEST_BODY_LIMIT_BYTES` | `209715200` (200 MiB) | Maximum request body size; `0` means unlimited |
| `RESPONSE_HEADER_TIMEOUT_SECS` | `1800` | Maximum time to wait for upstream response headers (seconds) |
| `MASK_ERRORS` | `false` | Use a generic JSON body for upstream HTTP errors (status ≥ 400), except when creating Realtime and Live WebRTC sessions |
| `AZURE_AI_APIVERSION` | — | Default Azure `api-version` |
| `AZURE_AI_APIVERSION_CHAT`, `_RESPONSES`, `_EMBEDDINGS`, `_IMAGES`, `_AUDIO`, `_REALTIME` | — | Azure `api-version` per endpoint type; a key's `config.api_versions` takes precedence |

## Retries, sleep, and failover

| Variable | Default | Description |
|---|---|---|
| `NO_RETRY_STATUS` | `200,400,403,404,405,413,421,422,499,500` | Upstream status codes that are neither retried nor counted as model failures |
| `STATUS_CODES` | `429,401,402,503,408,524` | Upstream status codes that trigger key auto-sleep |
| `KEY_BACK` | `60` | Auto-sleep duration (minutes), minimum 3 |
| `AUTO_DISABLE_KEY_STATUS` | — | Status codes that trigger key auto-disable, for example `401` |
| `AUTO_DELETE_KEY_STATUS` | — | Status codes that trigger key auto-delete; deletion wins if a code also appears in the previous setting |
| `MODEL_FAILOVER_THRESHOLD` | `3` (`2` in the Compose template) | Number of consecutive model failures that triggers group switchover or model failover |
| `SWITCH_OVER_TTL` | `1h` | Group switchover duration, minimum 1 minute |
| `MODEL_FAILOVER_TTL` | `1h` | Model failover duration, minimum 1 minute |
| `STICKY_SCHEDULER` | `true` | Global sticky scheduling; when `false`, it applies only to the tenant's `STICKY_LEVELS` |
| `STICKY_BINDING_TTL` | `24h` | Retention time for session-to-key bindings |

## WebSocket

| Variable | Default | Description |
|---|---|---|
| `WS_MAX_CONN_DURATION` | `60m` | Maximum lifetime of a single WebSocket connection, minimum 5 minutes |
| `WS_WRITE_TIMEOUT` | `15s` | WebSocket write timeout, minimum 3 seconds |
| `WS_DASHSCOPE_REALTIME_MAX_CONN_DURATION` | `120m` | Maximum lifetime of a DashScope Realtime connection |
| `WS_RESPONSES_INITIAL_CONNECT_ATTEMPTS` | `3` | Number of keys tried when a Responses WebSocket first connects upstream |
| `WS_RELAY_QUEUE_BYTES` | `33554432` | Bytes of upstream messages queued per WebSocket for the client, at least 16 MiB; upstream messages are read and billed as they arrive, however slowly the client reads |

## Usage estimation and files

| Variable | Default | Description |
|---|---|---|
| `SESSION_USAGE_TTL` | `30m` | Retention time for a session's most recent actual usage, used to estimate usage for interrupted requests |
| `SESSION_USAGE_LIMIT` | `100000` | Maximum number of entries in that cache |
| `USAGE_ESTIMATE_ALERT_CREDIT` | `100` | Log an alert when an account's estimated charges for the day reach this amount |
| `USAGE_ESTIMATE_ALERT_SHARE` | `0.3` | Required together with the previous setting: the estimated portion is at least this share of the day's charges |
| `FILE_REGISTRY_TTL` | 3 years | Retention time for DeepSeek file ownership records |

## Mail

The API (`xsirouter-xsi`) queues messages in Redis. The mail service (`xsirouter-mail`, image `proxyxai/mail`) connects to SMTP and delivers them. Configure the environment of each service separately.

| API variable | Default | Purpose |
|---|---|---|
| `XAI_MAIL` | Empty | Set your operations mailbox for platform notifications |
| `EMAIL_SMTP`, `EMAIL_AUTH`, `EMAIL_PASS` | All empty | Default SMTP host, account and password for tenants. Leave these empty as in the template to use the mail service's own settings |
| `EMAIL_PORT` | `465` | Tenant SMTP port |
| `EMAIL_SENDER` | Derived from `EMAIL_AUTH`, empty when the account is empty | Tenant sender address. You can set an explicit value |

Tenants can override the API defaults in the console. The API includes tenant SMTP settings with a user's message only when the effective host, account and password are all present. For other messages, the mail service uses its own settings.

Set your own `EMAIL_SMTP`, `EMAIL_PORT`, `EMAIL_TLS`, `EMAIL_AUTH`, `EMAIL_PASS` and `EMAIL_SENDER` on **`xsirouter-mail`**. Use `Name <address>` for the sender and choose an address the SMTP account can send from. Other settings include `REDIS_ADDR`, `REDIS_DB` (`1` in the template), `EMAIL_WORKERS` and `REDIS_POP_TIMEOUT`.

## Price table

The API image includes `pricing.json` in its working directory, `/home/nonroot`. When running the binary directly, start the process in the directory that contains `pricing.json`; if the file is missing, XSI falls back to a minimal built-in price table and system-level fuzzy matching stops working (models customized by tenants can still be matched). For routine price changes, use the tenant `PRICING`, which requires no restart.

## Related

- [Docker Compose deployment](/en/docs/deployment/docker-compose/)
- [Tenant configuration API](/en/docs/api-reference/tenant-config/)
- [Security hardening](/en/docs/deployment/security/)
