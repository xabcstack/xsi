+++
title = "FAQ"
description = "Frequently asked questions about integration, billing, limits, deployment, and licensing"
date = 2021-05-01T19:30:00+00:00
updated = 2026-12-16T00:00:00+08:00
draft = false
weight = 1
sort_by = "weight"

[extra]
toc = true
top = false
+++

## Integration

<details>
<summary>How much of the path should the base URL include?</summary>

The API domain itself does not include `/v1`. For the OpenAI SDK and most OpenAI-compatible clients, use `https://<API domain>/v1`; for the Anthropic SDK and Claude Code, use `https://<API domain>`; for the Gemini SDK, use `https://<API domain>`. A `404` usually means `/v1` is missing or duplicated.

</details>
<br/>

<details>
<summary>Why do I get a 401?</summary>

- `You didn't provide an API key...`: No key was sent, or the key is not a 51-character string starting with `sk-Xvs`.
- `Unauthorized`: The key does not exist or has been rotated.
- `Insufficient balance...`: The balance is below the freeze threshold and the account has just been frozen. It recovers after you top up.

If the error body is in an upstream provider's JSON format, the request was probably sent straight to the official endpoint. Check your `base_url`.

</details>
<br/>

<details>
<summary>Why am I told I can't use a model, or why is a different model called than the one I requested?</summary>

- `403 Access denied: You are not authorized to use the '<model>' model`: The account has a model allowlist.
- XSI rewrites models according to `MODEL_MAPPER`, and model names not in the price list are fuzzy-matched to the closest-versioned priced model in the same family. Use the exact names from `GET /v1/models` or the price catalog.

</details>
<br/>

<details>
<summary>Streaming output stalls or arrives all at once?</summary>

The reverse proxy is usually buffering the response. In Nginx, turn off `proxy_buffering` and set `proxy_read_timeout` long enough; if you go through a CDN, check its response timeout. See [Reverse Proxy](/en/docs/deployment/reverse-proxy/).

</details>
<br/>

<details>
<summary>What if an open-source project doesn't let me configure base_url?</summary>

Most SDKs accept the endpoint from an environment variable (such as `OPENAI_BASE_URL` or `ANTHROPIC_BASE_URL`). If it truly cannot be configured, the only option is to change the API address in the project's source code.

</details>
<br/>

## Billing and credit

<details>
<summary>How is usage billed?</summary>

Charges are deducted in real time based on the actual usage reported by the upstream, in CNY:

```text
Charge = list price × usage × model Rates × account Rates × account Factor
```

The price list records list prices in the provider's original currency; for models priced in USD, `Rates` defaults to 7. An account's final unit prices are shown in the `final` field of `GET /x-pricing` (sent with the key). See [Billing and Pricing](/en/docs/concepts/billing/).

</details>
<br/>

<details>
<summary>Are failed requests billed?</summary>

Regular HTTP requests for which the upstream returns an error directly and that produce no usage are not billed. Some requests rejected by XSI, as well as calls to unpriced models, incur a one-time `XAPI_FEE` (default ¥0.012), shown as `XAPI` in the bill. Interrupted or failed requests are settled according to the protocol and the usage obtained: reliable upstream usage takes precedence, and any missing part is estimated from the observed content and session history; input already accepted by the upstream may also be billed.

</details>
<br/>

<details>
<summary>Does credit expire?</summary>

Yes. Each credit grant has its own expiry: top-ups default to 1 year, signup bonuses to 1 month, and credit transferred to a sub-account keeps the expiry of the source credit. See `credit_balance` in `GET /dashboard/info`.

</details>
<br/>

<details>
<summary>My account still has a balance, so why does it say the balance is insufficient or the account is suspended?</summary>

When the balance is at or below the freeze threshold (`USER_MIN_BALANCE − 0.01`, ¥1.99 in the deployment template), the account is suspended: a request that first finds the balance insufficient returns `401`, and once the account has been frozen by background settlement, requests return `429`. It recovers automatically once a top-up brings the balance above the threshold.

</details>
<br/>

## Limits and rate limits

<details>
<summary>Why don't my RPM / DailyLimit settings take effect?</summary>

Credit limits and rate limits apply only to Role 2 (strict) and Role 3 (subscription) accounts. The root account created by `INIT_USERS` is Role 0; single-tenant self-signup accounts inherit root's Role (usually 0), multi-tenant signups default to Role 1, and sub-accounts inherit their parent's Role. Have the tenant owner set the accounts you want to limit to Role 2.

</details>
<br/>

<details>
<summary>How long until a 429 clears?</summary>

| Limit hit | Recovery |
|---|---|
| `RPM`, `TPM` | About 1 minute |
| `RPH`, `TPH` | About 1 hour |
| `RPD`, `TPD`, `DailyLimit` | Midnight the next day (server time zone) |
| `HardLimit` | Next month |

`RPD`/`TPD` are calendar-day limits, not rolling 24-hour windows. Clients should use exponential backoff instead of retrying continuously.

</details>
<br/>

<details>
<summary>Why does calling /x-users return 403?</summary>

Managing sub-accounts requires all of the following: `TPD > 800000000`, sub-account capability (`UserLimit > 0` or existing sub-accounts), and a balance above `USER_API_BALANCE` (default ¥100). The error body states which requirement is missing. Check the `manage` field of `GET /dashboard/status` in advance.

</details>
<br/>

<details>
<summary>Why can't a sub-account create its own sub-accounts?</summary>

When a parent account (other than root) has a `UserLimit` below 64, the sub-accounts it creates have `UserLimit` fixed at 0: they can use the service but cannot distribute it further.

</details>
<br/>

## Deployment

<details>
<summary>I can't sign in to the console, and the browser reports a CORS error?</summary>

XSI does not send CORS response headers. For the consoles to call the API cross-origin, the reverse proxy must add CORS headers for the API domain and answer `OPTIONS` preflight requests directly. Follow the Nginx example in [Reverse Proxy](/en/docs/deployment/reverse-proxy/).

</details>
<br/>

<details>
<summary>Requests return 500 No available key?</summary>

There is no usable key in the Level for the requested model. Check that `LEVEL_MAPPER` maps the model to the correct Level, and whether all keys in that Level are disabled or sleeping. Sleeping and disabled keys are listed under Model Providers in the Admin Console and in `GET /x-conf`.

</details>
<br/>

<details>
<summary>How do I change the default model prices?</summary>

Use a tenant `PRICING` override: it takes effect immediately with no restart. Editing `api/pricing.json` requires rebuilding the image or mounting the file, then restarting. See [Billing and Pricing](/en/docs/concepts/billing/).

</details>
<br/>

<details>
<summary>How do I scale out to multiple servers?</summary>

Point all instances at the same PostgreSQL and Redis, set `SINGLE_MODE=false`, and run them behind a load balancer. See [Operations](/en/docs/deployment/operations/#horizontal-scaling).

</details>
<br/>

## Open Source and the Annual License

<details>
<summary>Can I run a paid API service with XSI?</summary>

Yes. Apache License 2.0 allows individuals and companies to self-host, modify, redistribute and use XSI commercially for free. Model providers and hosted services charge separately.

</details>
<br/>

<details>
<summary>Do I have to pay the CNY 2,400 annual license fee?</summary>

No. Under Apache License 2.0 you can use and update XSI for free, including for commercial purposes, whether or not you pay or renew.

The optional [XSI Annual License](/en/license/) costs CNY 2,400 per individual or organization per year. Annual License Holders receive a permanent ID and an Annual License Certificate. During the term, they can display the Official License Badge, join the XABC Open Source Collaboration and Technical Support group and attend monthly sessions with access to recordings and materials. Directory listings require separate consent.

</details>
<br/>

<details>
<summary>Is there a hosted service if I don't want to deploy it myself?</summary>

- [XSI Router](https://xsirouter.com/en/) provides the official pay-as-you-go API. Sign up and add credit to call models without your own provider keys.
- [XSI Control](https://xsicontrol.com/en/) hosts XSI with your own provider keys. Choose a free or paid hosting plan. Your providers bill you directly for model usage.

</details>
<br/>
