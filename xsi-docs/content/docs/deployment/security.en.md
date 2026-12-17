+++
title = "Security Hardening"
description = "Security checklist for production deployments: secret management, network exposure, upstream key protection, mail, logs, and access control"
date = 2026-11-19T00:00:00+08:00
updated = 2026-11-19T00:00:00+08:00
draft = false
weight = 5
sort_by = "weight"

[extra]
toc = true
top = false
+++

## Built-in security mechanisms

| Mechanism | Description |
|---|---|
| Encrypted upstream key storage | Each tenant has a random tenant key that encrypts upstream keys and Vertex private keys with XChaCha20-Poly1305; the tenant key is in turn encrypted with the account's own API key |
| Credential isolation | Applications hold only XSI keys; all caller credentials and client IP headers are stripped before forwarding, and upstream keys are never returned to regular accounts |
| Admission pipeline | IP, status, quota, rate limits, and resource and model allowlists are checked layer by layer |
| Tenant isolation | Keys, configuration, and pricing are isolated per tenant; account management only applies to the operator's own subtree |
| Memory protection | Core dumps are disabled at process startup |

## Deployment checklist

### Secrets

- [ ] The root key and database password use randomly generated values, and `docker-compose.yml` has permissions `600`.
- [ ] The root key is used only for administration, never for model calls or distribution to applications.
- [ ] Applications use dedicated sub-account keys, split by environment and purpose.
- [ ] If a leak is suspected, rotate the key with `POST /x-self`; the old key is invalidated immediately.

### Network

- [ ] Ports stay bound to `127.0.0.1`, so only the reverse proxy can reach the API and console ports.
- [ ] PostgreSQL and Redis are not published to host ports (the template default).
- [ ] HTTPS is enabled on every entry point.
- [ ] `TRUSTED_PROXY_CIDRS` contains only your own proxy addresses, so clients cannot spoof their IP.
- [ ] Block utility paths that need no public exposure at the proxy: `/x-gkey`, `/x-ekey/`, `/x-dkey/`. They require no authentication, only generate and encode/decode keys, and serve no purpose for external users.

```nginx
location ~ ^/x-(gkey|ekey|dkey) { return 404; }
```

- [ ] If the configuration console is not meant for the public, restrict access to it by source IP.

### Mail

- [ ] Replace the example values on `xsirouter-mail` with your own SMTP host, port, TLS setting, account, password and sender.
- [ ] In the API, `EMAIL_SMTP`, `EMAIL_AUTH` and `EMAIL_PASS` default to empty. `EMAIL_PORT` defaults to `465`. Supply API-side credentials only if you need a default tenant SMTP account.
- [ ] The API defaults `XAI_MAIL` to empty. Set it to your operations mailbox and verify delivery of notifications about unknown models and failovers.
- [ ] Welcome emails and key rotation emails contain the API key in plaintext, so make sure the mail path uses TLS.

### Upstream keys

- [ ] Use `fields=summary` when querying keys; `full` mode and the sleeping/disabled lists in `GET /x-conf` return plaintext.
- [ ] Set `AUTO_DISABLE_KEY_STATUS=401` so keys revoked by the upstream drop out of rotation automatically.
- [ ] Rotate upstream keys regularly, and set usage caps in the upstream consoles as a last line of defense.

### Access control

- [ ] Accounts that need quotas and rate limits enforced use Role 2 or 3 (Role 0/1 skips quota and rate limit checks).
- [ ] Set `AllowIPs` on production accounts; set `AllowModels` and `Resources` on accounts distributed externally.
- [ ] Keep `USER_FILTER=true`.
- [ ] For deployments without open signup, set `SIGN_ENABLE=false`; with open signup, configure `SIGNUP_ALLOW_DOMAINS` or `SIGNUP_DENY_DOMAINS`.

### Logs and errors

- [ ] For services facing end users, set `MASK_ERRORS=true` to hide upstream error details.
- [ ] Redact the `Authorization` and `x-api-key` request headers in proxy and application logs.

### Data

- [ ] Copy PostgreSQL and Redis backups to another machine, and rehearse restores regularly.
- [ ] Restrict access to the `backups/` directory on the host.

## Reporting vulnerabilities

If you find a security issue, email [ywgx@xabcloud.com](mailto:ywgx@xabcloud.com). Do not disclose details in a public issue.

## Related

- [Architecture](/en/docs/concepts/architecture/#encryption-model)
- [Reverse proxy](/en/docs/deployment/reverse-proxy/)
- [Configuration reference](/en/docs/deployment/configuration/)
