+++
title = "Tenant Configuration API"
description = "Read and write tenant-level routing, mapping, limits, pricing and email configuration (/x-config), runtime control and tenant member sync (/x-conf), and look up accounts in your tenant (/x-info)"
updated = 2026-12-16T00:00:00+08:00
weight = 6
sort_by = "weight"
draft = false

[extra]
toc = true
top = false
+++

Each tenant (owner) has its own configuration, stored in Redis and automatically synchronized across all XSI instances (via publish/subscribe notifications, plus a version check every 3 minutes). All endpoints require the caller to be a **tenant owner** and act only on the caller's own tenant.

```bash
export XSI_BASE_URL="https://api.xsicontrol.com"   # Or your own API domain
export XSI_API_KEY="sk-Xvs..."                     # Key of the tenant owner
```

| Endpoint | Purpose |
|---|---|
| `GET/PUT/POST/DELETE /x-config` | Read, write in full and reset tenant configuration (recommended) |
| `GET/POST /x-conf` | View runtime state, apply incremental mapping changes synced to sub-accounts, and run operational commands |
| `GET /x-info?u=<ID or name>` | Look up an account in your tenant. `user` is an alias for `u` |

## Configuration keys

| Key | Format | Description |
|---|---|---|
| `MODEL_MAPPER` | `from=to,from2=to2` | Model rewriting; `from` may contain `*` wildcards; circular references are detected on write |
| `LEVEL_MAPPER` | `model=level,...` | Selects the key pool group by model; `model` may contain `*`; when several wildcards match, the longest wins |
| `SWITCH_OVER` | `fromLevel=toLevel,...` | Group-level failover; self-references and cycles are rejected |
| `MODEL_FAILOVER` | `model=fallback,...` | Model-level failover replacement; `fallback` must be a priced model; circular references are detected |
| `STICKY_LEVELS` | `1,2,3` | When global sticky scheduling is off (`STICKY_SCHEDULER=false`), only these Levels use sticky sessions; `*` clears the list |
| `MODEL_LIMITS` | JSON | Model-level limits `{"<upstream model name>": {"rpm": N, "rph": N, "rpd": N, "tpm": N, "tph": N, "tpd": N}}`; `*` clears all, `-a,b` removes the given models |
| `PRICING` | JSON | Price overrides with the same structure as `api/pricing.json`, see below |
| `RESOURCES` | Path list | Tenant-level resource allowlist. **In the current version it is only stored and displayed; the proxy enforces the account-level `Resources`** |
| `XAI_MAIL` | Email | Tenant notification recipient (unknown models, failover, etc.) |
| `EMAIL_SMTP`, `EMAIL_PORT`, `EMAIL_AUTH`, `EMAIL_PASS`, `EMAIL_SENDER` | String | Tenant's own SMTP; the deployment's default email configuration is used when not set. `EMAIL_PASS` is write-only |
| `SIGNUP_ALLOW_DOMAINS`, `SIGNUP_DENY_DOMAINS` | Domain rules | Email domain allowlist and denylist for self-service signup; readable and writable by **root only** |

Separators: `,`, `;` or the full-width Chinese comma `，`. For semantic details, see [Routing and Failover](/en/docs/concepts/routing/) and [Billing and Pricing](/en/docs/concepts/billing/).

## Read configuration

```bash
curl "$XSI_BASE_URL/x-config" -H "Authorization: Bearer $XSI_API_KEY"
```

```json
{
  "success": true,
  "oid": 1,
  "configs": {
    "MODEL_MAPPER": {"gpt-latest": "gpt-6.2-sol"},
    "MODEL_FAILOVER": {},
    "LEVEL_MAPPER": {"gpt*": 1, "claude*": 2},
    "SWITCH_OVER": {"1": 3},
    "STICKY_LEVELS": "",
    "STICKY_SCHEDULER": true,
    "RESOURCES": {},
    "MODEL_LIMITS": {"gpt-6.2-sol": {"rpm": 60, "rph": 3600, "rpd": 86400, "tpm": 1000000, "tph": 999999999999999999, "tpd": 999999999999999999}},
    "PRICING": "",
    "XAI_MAIL": "ops@example.com",
    "EMAIL_PORT": "465",
    "EMAIL_SMTP": "smtp.example.com",
    "EMAIL_AUTH": "noreply@example.com",
    "EMAIL_SENDER": "XSI <noreply@example.com>"
  }
}
```

- `STICKY_SCHEDULER` reflects the global environment variable and is read-only.
- `PRICING` is returned as a raw JSON string.
- Email fields that are not configured return the deployment defaults.

## Write configuration

`PUT` and `POST` accept a JSON object with string values. Each supplied key replaces its existing value. For `MODEL_LIMITS`, use `*` to clear all limits or `-a,b` to remove specific models. The response omits `EMAIL_PASS` from `updated`.

```bash
curl -X PUT "$XSI_BASE_URL/x-config" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "LEVEL_MAPPER": "gpt*=1, claude*=2, deepseek*=3",
    "MODEL_MAPPER": "gpt-latest=gpt-6.2-sol",
    "SWITCH_OVER": "1=3",
    "MODEL_LIMITS": "{\"gpt-6.2-sol\":{\"rpm\":60,\"tpm\":1000000}}"
  }'
```

```json
{"success": true, "updated": {"LEVEL_MAPPER": "gpt*=1,claude*=2,deepseek*=3"}, "message": "Config updated successfully"}
```

- Each key is validated individually; valid keys are written in a single atomic operation.
- If some keys are invalid, the API still returns `200` but with `success` set to `false` and the errors in `errors`; if all keys are invalid, it returns `400`.
- Common errors: `Invalid config key`, `Circular reference detected: a → b → a`, `Invalid switch configuration: ...`, `Invalid MODEL_LIMITS format: ...`, `Invalid sender address`, `Only root can modify this config`.

### PRICING

The value of `PRICING` has the same structure as `api/pricing.json` (top-level `ChatPricing`, `ImgPricing`, `VideoPricing`, `AudioPricing`, `RerankPricing`, `CallPricing`, `FineTuningPricing`). It **replaces the system default price per model as a whole entry** and can also add new models:

```json
{
  "ChatPricing": {
    "gpt-6.2-sol": {"InputText": 2, "CachedText": 0.1, "CacheWrite": 2.5, "OutputText": 10, "Rates": 8}
  }
}
```

- Raw text ≤ 128 KiB, ≤ 1024 entries; unknown fields are rejected; values must be finite and non-negative.
- **Whole-entry replacement** means any field not written in the override entry becomes 0. Always include `Rates`, or the model's token cost will be 0.
- For field meanings, see [Billing and Pricing](/en/docs/concepts/billing/).

### Signup domain rules (root only)

```json
{"SIGNUP_ALLOW_DOMAINS": "example.com, *.example.org", "SIGNUP_DENY_DOMAINS": "mailinator.com"}
```

- `*.example.org` or `.example.org` matches all subdomains as well as `example.org` itself; `@` and a trailing `.` are stripped.
- When the allowlist is non-empty, the email domain must match it; a domain that matches the denylist cannot sign up.

## Reset to defaults

```bash
curl -X DELETE "$XSI_BASE_URL/x-config" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"keys": ["MODEL_FAILOVER", "STICKY_LEVELS"]}'
```

Response: `{"success": true, "deleted": ["MODEL_FAILOVER", "STICKY_LEVELS"], "message": "Config deleted successfully"}`.

## Runtime control `/x-conf`

### View

```bash
curl "$XSI_BASE_URL/x-conf" -H "Authorization: Bearer $XSI_API_KEY"
```

Returns `Resources`, `LevelMapper`, `ModelMapper`, `ModelFailover`, `ModelLimits` and `SwitchOver`, plus:

| Field | Description |
|---|---|
| `SleepingKeys` | Keys currently sleeping on this instance (including plaintext upstream keys) |
| `DisabledKeys` | Disabled keys (including plaintext upstream keys) |
| `UserMinBalance`, `UserApiBalance` | Suspension threshold and manager balance threshold (global environment variables) |

### Modify

Mapping values in `POST /x-conf` are **incremental commands** that only affect accounts in the same tenant.

| Field | Syntax | Scope |
|---|---|---|
| `ModelMapper` | `"a=b, c*=d"` sets; `"-a"` removes; `"*"` clears | Tenant `MODEL_MAPPER`, the owner and members of the same tenant |
| `LevelMapper` | Same as above, with integer Level values; nonexistent Levels are ignored | Tenant `LEVEL_MAPPER` and tenant members with `Gear ≤ 0` |
| `ModelLimits` | A JSON object, or `"-model"`, `"*"` | Account-level limits of the owner and members of the same tenant |
| `ModelFailover` | `"a=b"`, replaced as a whole | Tenant `MODEL_FAILOVER` |
| `Resources` | Path list, replaced as a whole | Tenant `RESOURCES` |
| `Gear`, `Level` | Integer | Targeted: if `ModelMapper` is given with `Gear` or `Level`, only matching tenant members are modified and the tenant configuration is unchanged; `LevelMapper` is targeted only when `Level` is given (`Gear` can narrow further) |
| `LoadKeys` | `true` | Reload this tenant's key pool |
| `DelKeys` | `true` | Wake all of this tenant's sleeping keys on this instance (no keys are deleted) |
| `SaveCache` | `true` | Persist cached user state to storage immediately |

```bash
curl -X POST "$XSI_BASE_URL/x-conf" \
  -H "Authorization: Bearer $XSI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"ModelMapper": "gpt-latest=gpt-6.2-sol, -legacy-model", "LoadKeys": true}'
```

The response includes only the fields processed in this call. Fields are processed in a fixed order; if an error occurs partway, the API returns `500` and changes already applied are not rolled back.

<div class="infobox">
<b>When to use each endpoint</b> Use <code>/x-config</code> to save tenant configuration. Use <code>/x-conf</code> to apply mapping and limit changes to existing accounts. XSI selects members by tenant ID (<code>OID</code>), regardless of their depth in the account tree. The same scope applies to root. Changes never propagate to other tenants.
</div>

## Account details `/x-info`

```bash
curl "$XSI_BASE_URL/x-info?u=dev-a" -H "Authorization: Bearer $XSI_API_KEY"
```

- The `u` (or `user`) parameter is an account ID or account name; if missing, the API returns `400 User parameter is required`.
- Any account at any depth in your tenant can be queried (including the owner); accounts in other tenants return `404 User not found`.
- The response has the same structure as `GET /dashboard/live` (snake_case), including usage for the current day and month.

## Related docs

- [Provider Key API](/en/docs/api-reference/admin-api/)
- [Routing and Failover](/en/docs/concepts/routing/)
- [Billing and Pricing](/en/docs/concepts/billing/)
- [Configuration Reference](/en/docs/deployment/configuration/)
