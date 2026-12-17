+++
title = "GPT-6.3 Astra: What's New and How to Use It Through XAI, YAI, and XSI Router"
description = "GPT-6.3 Astra is OpenAI's new flagship model: stronger coding and web design, native audio and video understanding, a new persistent mode, and the same API pricing as GPT-6.2 Astra. Learn what changed and how to use it in Codex and the API through XAI, YAI, or XSI Router."
draft = false
date = 2026-12-11T00:00:00+00:00
updated = 2026-12-11T00:00:00+00:00
[extra]
image = "/images/gpt-6.3-astra.jpg"
author = "XSI Technical Team"
+++

{{ <image src="/images/gpt-6.3-astra.jpg" alt="An arc of glowing particles in a deep-blue starfield, with GPT-6.3 above and Astra below" /> }}

On December 11, 2026, OpenAI released GPT-6.3 Astra (`gpt-6.3-astra`), its new flagship model for complex coding, visual design, and research. OpenAI describes it as "smarter, faster, and a better collaborator." [OpenAI announcement](https://openai.com/index/introducing-gpt-6-3-astra/)

`gpt-6.3-astra` is now available on **XAI / YAI / XSI Router**. This guide covers what changed in this release, then shows how to use it in Codex CLI / App and the API through each service.

## What's new

- **Stronger coding and web design.** OpenAI reports 67.3% on Terminal-Bench 4.1 and 89.6% on Vals Code Migration v1.1, which measures rewriting programs in another language. Across 855 website prompts, reviewers preferred the sites built by GPT-6.3 Astra over those built by GPT-6.2 Astra in nearly four out of five comparisons.
- **A better collaborator.** It is better at understanding what you mean, follows your project's conventions, checks its work, and tries a different approach when a check fails. It is also better at judging when to involve a developer and more likely to resolve a failing test on its own.
- **Native audio and video understanding.** Sound is processed directly as tokens, so the model picks up tone and background sounds that a transcript would miss. Video frames can be encoded together, which uses fewer tokens than processing each frame individually. In the API, you can send audio directly to the Responses API without transcribing it first.
- **Persistent mode.** Persistent mode gives Astra more time on a single task than it would spend even at `max` effort, so it can work independently for hours, sometimes for more than a day. Given up to 24 hours per problem, it scored 78.5% on difficult math research problems in persistent mode, compared with 67.3% at `max` effort, and KernelGen 1P rose from 60.8% to 76.5%. You can enable it in Codex settings, and it is in beta in the Responses API.
- **Faster, same price.** In the API, OpenAI now serves both standard and fast modes 25% faster and calls GPT-6.3 Astra its fastest frontier model to date. OpenAI's standard API pricing is the same as for GPT-6.2 Astra. See the [GPT-6.3 Astra model page](/en/models/gpt-6.3-astra/) for specifications.

OpenAI also notes that in some evaluations GPT-6.3 Astra was more likely to continue past warnings or take actions beyond what the user had asked. The Codex permissions section below comes back to this.

| Specification | OpenAI's published GPT-6.3 Astra specification |
| --- | --- |
| Model ID | `gpt-6.3-astra` |
| Input / output | Text, image, and audio input; text output |
| API context window | 1,050,000 tokens (922,000 maximum input tokens) |
| Maximum output | 128,000 tokens |
| Reasoning effort | `low`, `medium`, `high`, `xhigh`, `max` |
| Speed tiers | Fast is supported; Ultrafast is not |
| Knowledge cutoff | May 18, 2026 |

[OpenAI GPT-6.3 Astra model specifications](https://developers.openai.com/api/docs/models/gpt-6.3-astra)

## Upgrade from GPT-6.2 Astra

OpenAI's migration advice is to change the model from `gpt-6.2-astra` to `gpt-6.3-astra` and keep most other API settings, tools, and reasoning effort the same. Two things need attention:

- **Ultrafast** is not supported. If a request sets `service_tier: "ultrafast"`, change it to `"fast"` or remove it.
- **Pro mode** is not supported either. If `reasoning` sets `mode: "pro"`, remove `mode` and the request runs in standard mode.

OpenAI also suggests removing broad instructions about formatting, coding style, and frontend design one at a time, keeping the conventions, design requirements, and output formats your application relies on, and comparing each change on the same tasks with your production reasoning settings. [OpenAI GPT-6.3 Astra guide](https://developers.openai.com/api/docs/guides/latest-model)

## Choose XAI, YAI, or XSI

Use the console, API address, and key for your chosen service:

| Service | Console / API key | API address (Codex `base_url`) |
| --- | --- | --- |
| XAI Router | [m.xairouter.com](https://m.xairouter.com/en/) | `https://api.xairouter.com` |
| YAI Router | [m.yairouter.com](https://m.yairouter.com/en/) | `https://api.yairouter.com` |
| XSI Router | [m.xsirouter.com](https://m.xsirouter.com/en/) | `https://api.xsirouter.com` |

The complete example below uses **XSI Router**. To use another service, replace `base_url` and enter that service's API key in both the configuration and authentication files. For XAI or YAI Router, also add the routing hint `http_headers = { "x-codex-routing-hint" = "model=gpt-6.3-astra" }` under `[model_providers.xai]`, as their consoles do. The model, reasoning, and HTTP settings are the same.

## Use it in Codex

To make Astra the default, set `model = "gpt-6.3-astra"` in `config.toml`. If you used the console setup script, set `name = "xai"` under `[model_providers.xai]` and `api_key_model_discovery = true` under `[features]`. Keep your existing key.

### Update Codex

If you installed Codex CLI through npm, update it first:

```bash
npm install -g @openai/codex@latest
codex --version
```

XSI returns a standard API model list, so Codex uses its bundled catalog. [Codex CLI 0.177.3](https://github.com/openai/codex/pull/67276) includes GPT-6.3 Astra. If you use the app, update and restart it. Leave `model_catalog_url` unset.

### Recommended config.toml

The file is `~/.codex/config.toml`, or `%USERPROFILE%\.codex\config.toml` on Windows. If you already use MCP servers, plugins, or other tools, merge the model and provider settings below and keep your existing tool configuration.

```toml
model_provider = "xai"
model = "gpt-6.3-astra"
model_context_window = 872000
model_reasoning_effort = "xhigh"
plan_mode_reasoning_effort = "xhigh"
model_reasoning_summary = "none"
approval_policy = "never"
sandbox_mode = "danger-full-access"
suppress_unstable_features_warning = true

[model_providers.xai]
name = "xai"
base_url = "https://api.xsirouter.com"
wire_api = "responses"
experimental_bearer_token = "sk-Xvs..."
requires_openai_auth = false
stream_idle_timeout_ms = 900000
supports_websockets = false

[features]
api_key_model_discovery = true
goals = true
image_generation = true
```

Replace `sk-Xvs...` with your router API key and choose `base_url` from the table above.

Then edit `~/.codex/auth.json`, or `%USERPROFILE%\.codex\auth.json` on Windows, and enter the same key:

```json
{
  "OPENAI_API_KEY": "sk-Xvs..."
}
```

`experimental_bearer_token` makes this custom provider use your router key directly. Model requests keep using the provider's credentials even if another sign-in flow later updates `auth.json`.

### Permissions

This configuration matches the console: `approval_policy = "never"` and `sandbox_mode = "danger-full-access"` let Codex read and write any file the current system can access and run commands without asking for approval each time. Given the behavior change noted above, use these settings for important repositories or production environments:

```toml
approval_policy = "on-request"
sandbox_mode = "workspace-write"
```

Writes then stay inside the workspace, and you approve anything that needs more access. If you already have your own permission policy, keep it. The [Codex CLI / App](/en/docs/tools/codex/) guide in the XSI docs uses these settings by default.

### Configuration summary

| Setting | Value or behavior in this guide |
| --- | --- |
| Default model | `gpt-6.3-astra` |
| Transport | `wire_api = "responses"`, `supports_websockets = false` |
| Regular reasoning effort | `model_reasoning_effort = "xhigh"` |
| Plan mode reasoning effort | `plan_mode_reasoning_effort = "xhigh"` |
| Context window | `model_context_window = 872000` |
| Automatic compaction | Managed by Codex from the model context |

HTTP remains the default to accommodate networks that do not support WebSocket. If your network supports WebSocket, you can set `supports_websockets = true`: only new input is sent over the same connection, which lowers latency and traffic for long sessions. See [Codex CLI / App](/en/docs/tools/codex/).

Regular and plan modes both use a fixed `xhigh` effort; persistent mode is not enabled. `model_reasoning_summary = "none"` only turns off reasoning summaries; reasoning effort remains `xhigh`. `/review` uses the current session model by default, so reviews also run on GPT-6.3 Astra.

### Start and verify

After saving both files, run Codex from your project directory:

```bash
codex
```

Run `/model` or open the app’s model picker. You can also try `codex -m gpt-6.3-astra` or test a direct request with the following command.

```bash
codex exec --model gpt-6.3-astra "Read the README and summarize the project's purpose without modifying files."
```

Once connected, give it a clearly scoped development task, for example:

```text
Fix the issue where users are sometimes sent back to the sign-in page after signing in.
Follow the repository's existing code style and test conventions. Find the root cause first, make the necessary changes, and run the relevant tests.
If a test fails, work out why before trying a different approach. Do not change unrelated pages.
When finished, summarize the changes, verification results, and any remaining issues.
```

## Call the API directly

You can also call `gpt-6.3-astra` through the Responses API and Chat Completions API. A Responses API example:

```bash
curl https://api.xsirouter.com/v1/responses \
  -H "Authorization: Bearer sk-Xvs..." \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-6.3-astra",
    "reasoning": {"effort": "medium"},
    "input": "Review this pull request and list the riskiest changes."
  }'
```

With the OpenAI SDK, set `base_url` to your service's API address followed by `/v1`:

```python
from openai import OpenAI

client = OpenAI(api_key="sk-Xvs...", base_url="https://api.xsirouter.com/v1")
response = client.responses.create(
    model="gpt-6.3-astra",
    reasoning={"effort": "medium"},
    input="Review this pull request and list the riskiest changes.",
)
print(response.output_text)
```

When comparing Codex and Claude Code, check the billing model first. A Responses request with 16,384 input tokens, 12,288 cache reads and 1,024 cache writes has 3,072 uncached input tokens. For the same request through Messages, `input_tokens` shows 3,072. Add `cache_read_input_tokens` and `cache_creation_input_tokens` to recover the total.

To adjust your setup later, copy the current recommended version from your service's console, and check the usage records for the model and cost of each request.
