# Contributing to XSI

[简体中文](CONTRIBUTING.md) · English · [Project overview](README.en.md) · [Architecture and code guide](docs/architecture.en.md)

Documentation fixes, small reproductions and regression tests are welcome. Feel free to open a pull request for a focused change. For changes to protocol compatibility, billing or stored data, consider sharing an example of the current and expected behavior first.

Please [report security issues privately](SECURITY.md#english), including exposed credentials and cross-tenant access. For other questions, open an issue or email [ywgx@xabcloud.com](mailto:ywgx@xabcloud.com).

## Where to start

| Change | Entry points | What to check |
| --- | --- | --- |
| Request proxying, routing and streaming | [Request handling](api/handler/proxy_handler.go), [field parsing](api/handler/request_body_fields.go) | Success, cancellation, upstream errors and settlement |
| Accounts, permissions and tenants | [Accounts](api/handler/user_handler.go), [tenant configuration](api/handler/config_handler.go) | Self, descendants, peers and other tenants |
| Database and cache | [Storage](api/repo/), [models](api/models/) | Retries, concurrent writes and reads after restart |
| Consoles | [Admin](pages/admin/), [Manage](pages/manage/) | Both languages, desktop and narrow screens |
| Docs and API examples | [Router](xsi-docs/content/docs/), [Control](xsicontrol-docs/content/docs/), [API summary](api/llms.txt) | Paths, permissions, parameters and expected output |

## Go API

Start at the repository root. Use the Go version in [go.mod](api/go.mod). SQLite tests need a native C compiler and cgo enabled. The regular suite uses temporary databases, local mock providers and an in-process Redis test server. It needs no provider credentials, SMTP account or running database server.

```sh
cd api
go build -o xsi .
go vet ./...
go test -count=1 ./...
```

Stay in `api/` to run a specific regression or the race detector on platforms that support it.

```sh
go test -count=1 ./handler -run '^TestProcessBodyKeepsRawGeminiPathModelWithoutInjectingJSONModelField$'
go test -race -count=1 ./...
```

The [outbox row-locking test](api/repo/notification_outbox_test.go) runs only when `YAI_RESET_OUTBOX_TEST_DSN` points to a dedicated PostgreSQL database named `yai_reset_outbox_test`. It modifies the database. See the [verification guide](docs/performance-review.zh-CN.md) in Chinese for additional benchmarks.

Running `./xsi` connects to the configured PostgreSQL and Redis services and initializes data. Use a separate development environment and review the [configuration reference](https://xsirouter.com/en/docs/deployment/configuration/). Start the binary in `api/` to load the bundled `pricing.json`.

## Consoles

Use Bash and Node.js from the repository root. No npm install is required. After editing scripts or styles, the first command refreshes asset versions in HTML. The other two commands only check the files.

```sh
bash pages/scripts/bump-assets.sh
bash pages/scripts/bump-assets.sh --check
node pages/scripts/check-pages.mjs
```

Include screenshots of the affected languages with synthetic accounts and data. When changing an endpoint, check how both consoles handle success, partial success and failure.

## Documentation

Chinese is the default. English pages use the `*.en.md` suffix in the same directory. Edit the [Router documentation](xsi-docs/content/docs/) first, then synchronize shared content. Control maintains its own introduction, deployment and bring-your-own-key pages. See the [sync script](xsicontrol-docs/sync-docs.sh) for the exceptions.

The script uses `rsync --delete` to replace shared content and remove discontinued pages. Save any work in the Control directory before running it. Both sites use Zola 0.23.6.

```sh
sh xsicontrol-docs/sync-docs.sh
git diff -- xsicontrol-docs
node scripts/check-docs.mjs
zola --root xsi-docs build
zola --root xsicontrol-docs build
```

For a change limited to the repository overview or development guides, run just `node scripts/check-docs.mjs`. In API examples, distinguish application keys, provider keys and public identifiers. State the permissions needed and flag requests that may incur charges.

## Before submitting

- Keep the pull request focused on one problem. Explain the user-visible change, reproduction steps, checks you ran and anything you could not verify.
- Run `gofmt` on changed Go files and `git diff --check` before submitting. Include a regression test for a bug fix where possible.
- Keep deployment files, tokens, sign-in links, real request bodies and database backups out of the repository. Use `example.com` and synthetic data in examples.
- Describe compatibility and upgrade steps for changes to defaults, responses or persisted data. Review [third-party notices](THIRD-PARTY-NOTICES.md) when adding dependencies.
