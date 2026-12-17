+++
title = "Signup API"
description = "Self-service signup flow: email activation links, referral codes and signup domain policy"
updated = 2026-11-19T00:00:00+08:00
weight = 7
sort_by = "weight"
draft = false

[extra]
toc = true
top = false
+++

XSI has built-in self-service signup by email. Signup is completed through an **activation link**: the user submits an email address, opens the link in the email to confirm, and the account is created. The API key is shown on the confirmation page and also sent in a welcome email.

- Master switch: the `SIGN_ENABLE` environment variable (default `true`). When off, all `/x-sign` requests return `403 {"success": false, "message": "Self-registration is currently disabled"}`.
- Email service dependency: activation emails are handed to a separate mail service through a Redis queue for delivery, so configure email before opening signup.
- Where new accounts belong depends on the deployment mode; see [Account ownership](#zhang-hao-gui-shu).

## Flow

<div class="xd xd-steps">

1. `POST /x-sign`<small>Sends the activation email; the link is valid for 10 minutes</small>
2. `GET /x-sign/activate?token=...`<small>Opens the confirmation page, where the user clicks Confirm</small>
3. `POST /x-sign/activate`<small>Creates the account, shows the API key on the page and sends a welcome email</small>

</div>

Opening the link (GET) only shows the confirmation page and does not create the account, so that email security scanners prefetching the link cannot trigger an accidental activation.

## Send an activation email

```bash
curl -X POST "$XSI_BASE_URL/x-sign" \
  -H "Content-Type: application/json" \
  -d '{"email": "alice@example.com", "referral_code": "pk-Xvs..."}'
```

| Field | Required | Description |
|---|---|---|
| `email` | Yes | Email address; converted to lowercase automatically |
| `referral_code` | No | The referrer's public identifier (`pk-Xvs...`; see `public_key` in `GET /dashboard/status`). Ignored when referrals are disabled |

Successful response:

```json
{"success": true, "message": "Verification code sent successfully", "data": {"email": "alice@example.com"}}
```

All responses have the `{"success", "message", "data"}` structure. Business errors return `400` with the reason in `message`:

| `message` | Cause |
|---|---|
| `Invalid email address` | Invalid email format |
| `Email domain is not allowed for self-registration` | The signup domain policy is not satisfied |
| `Email already registered` | The email is already registered |
| `invalid referral code` | The referral code does not exist or the referrer is disabled |
| `Please wait before requesting another verification code` | Requests are too frequent; try again later |
| `Too many verification codes requested from this IP today` | Too many requests; try again later |
| `Failed to send verification email` | The email could not be queued |

Requests that are too frequent may also receive `429` with the body `{"success": false, "message": "..."}`, besides the `400` errors above.

## Activation

The link in the activation email is `https://<XAI_API>/x-sign/activate?token=<48-character token>`.

- `GET /x-sign/activate?token=...`: returns the HTML confirmation page.
- `POST /x-sign/activate` (form field `token`): creates the account and returns an HTML success page that shows the new account's API key and a button to open the console (pointing to `XAI_ADMIN` for multi-tenant deployments and `XAI_MANAGE` for single-tenant deployments).
- An invalid or expired token shows `Invalid or expired activation link`.

The created account:

| Attribute | Value |
|---|---|
| Account name | Random system name (`u_` prefix for single-tenant, `o_` prefix for multi-tenant) |
| Display name | Generated from the email's local part |
| API key | A newly generated 51-character `sk-Xvs` key, plus a public identifier `pk-Xvs...` |
| Signup bonus | `XAI_CREDIT` (code default: 2 for single-tenant, 120 for multi-tenant; 0 in the deployment template), valid for 1 month |
| Sub-account quota | 1 |

<a id="zhang-hao-gui-shu"></a>

## Account ownership

| Deployment mode | New account |
|---|---|
| Single-tenant (`SINGLE_TENANT=true`, default) | Becomes a regular account under the root tenant, inheriting root's Level, Gear, Role, prices and rate limits |
| Multi-tenant (`SINGLE_TENANT=false`) | Becomes a **new tenant owner** with its own key pool, configuration and prices; after signing in to the configuration console, the owner adds their own upstream keys |

## Signup domain policy

Set by root through `SIGNUP_ALLOW_DOMAINS` and `SIGNUP_DENY_DOMAINS` in `/x-config`, and applied to all signups. For the syntax, see [Tenant Configuration API](/en/docs/api-reference/tenant-config/#signup-domain-rules-root-only).

## Related docs

- [Configuration Reference](/en/docs/deployment/configuration/)
- [Account Hierarchy](/en/docs/concepts/user-hierarchy/)
