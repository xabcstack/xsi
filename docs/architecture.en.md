# From request to settlement

[简体中文](architecture.md) · English · [Overview](../README.en.md) · [Contributing](../CONTRIBUTING.en.md)

Follow a sub-account calling `POST /v1/responses` to see how XSI identifies the caller, selects a provider, returns the response and records usage. The source links below track the revision you are reading.

## Request path

| Stage | What happens | Code |
| --- | --- | --- |
| 1. Dispatch | One Go process serves both model requests and management endpoints. The two static consoles use the management API over HTTP. | [setupRoutes](../api/main.go), [consoles](../pages/) |
| 2. Authenticate | XSI identifies the account with an application key and reads account state and tenant settings. Provider keys stay at the gateway. | [Authentication](../api/handler/auth.go), [auth cache](../api/handler/auth_guard.go), [tenant configuration](../api/conf/owner_config.go) |
| 3. Parse | The gateway reads the model, streaming options and service tier. Routing, authorization and billing must agree on what each field means. | [Request fields](../api/handler/request_body_fields.go), [top-level JSON scanner](../api/pkg/gjson/toplevel.go) |
| 4. Route | `MODEL_MAPPER` can rewrite the model name. `LEVEL_MAPPER` selects a routing group, which may contain several provider keys. | [Proxy and retries](../api/handler/proxy_handler.go), [routing rules](https://xsirouter.com/en/docs/concepts/routing/) |
| 5. Respond and settle | HTTP, streaming and WebSocket requests finish under different conditions. Check successful responses, disconnects and retries for duplicate charges. | [HTTP settlement](../api/handler/proxy_handler.go), [Responses WebSocket](../api/handler/ws_openai_responses.go), [usage fallback](../api/handler/usage_fallback.go) |

When an HTTP body starts with a JSON object, XSI reads top-level routing and metering fields even if the declared media type differs. Optional fields can be absent. When present, they must use the expected case and appear only once. Test file uploads and other non-JSON bodies separately. Changes to the parser should also cover JSON events on the Responses WebSocket.

## Account hierarchy and tenants

Consider a root account with ID 1, a tenant owner with ID 8 and an application with ID 12.

| Account | ID | OID | DNA |
| --- | --- | --- | --- |
| root | 1 | 1 | `.` |
| Tenant owner | 8 | 8 | `.1.` |
| Application | 12 | 8 | `.1.8.` |

`DNA` stores a path of ancestor IDs. Both root and account 8 are ancestors of account 12. Accounts 8 and 12 have the same `OID`, so they share a tenant's key pool and pricing. Root can perform platform operations, but changes to its own tenant configuration apply only to members with `OID=1`.

- [isRoot, isOwner and isAncestor](../api/handler/user_handler.go) check platform privileges, tenant ownership and account management respectively. Operations that include the caller can use [canManageUser](../api/handler/user_resource_scope.go). Numeric IDs resolve globally, so handlers must still check the caller's relationship to the target.
- [Tenant membership](../api/repo/user.go) is selected by `OID`. [Bulk routing updates](../api/handler/key_handler.go) lock and recheck each member individually. Persist only the routing fields being changed so that a stale snapshot cannot overwrite concurrent usage.
- With the default `SINGLE_TENANT=true`, new signups join the root tenant. With `false`, each new signup owns a separate tenant. Creating a sub-account and signing up publicly follow different paths.

## Where state lives

| Component | Purpose |
| --- | --- |
| [Process memory](../api/handler/common.go) | Frequently accessed accounts, model matching and local request state |
| [PostgreSQL](../api/repo/postgres.go) | Accounts, provider key records, recharge ledger and notification outbox |
| [Redis](../api/repo/redis.go) | Account cache, usage, rate counters, tenant configuration and cross-node messages |
| [Mail queue](../api/internal/queue/email.go) | The API enqueues messages. A separate service in the deployment template delivers them via SMTP. |

To diagnose a call, compare its [route](../api/handler/key_handler.go) and [effective pricing](../api/handler/owner_pricing.go), then inspect the [error response](https://xsirouter.com/en/docs/api-reference/errors/) and usage. Check the catalog, account permissions and provider availability independently.

The [maintainer guide](maintainer-guide.zh-CN.md) and [performance and settlement checks](performance-review.zh-CN.md) provide more detail in Chinese.
