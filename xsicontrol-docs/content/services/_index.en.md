+++
title = "Services"
description = "Compare the XSI Router pay-as-you-go API, managed XSI Control, self-hosted open-source XSI and coding plans from XAI Router and YAI Router."
template = "services.html"
draft = false

[extra]
class = "page single"
lead = "Choose a service based on who supplies the model provider keys and who runs the gateway."

[[extra.services]]
name = "XSI Router API"
keys = "Provider keys included"
serves = "Call models from your app"
text = "Sign up, add credit and use your XSI Router API key to call models. Pay only for usage."
links = [{ label = "xsirouter.com", url = "https://xsirouter.com/en/" }]

[[extra.services]]
name = "XAI Router / YAI Router"
keys = "Provider keys included"
serves = "Connect AI coding tools"
text = "Choose a plan for Codex CLI, the Codex app, Claude Code or Grok CLI."
links = [{ label = "xairouter.com", url = "https://xairouter.com/en/" }, { label = "yairouter.com", url = "https://yairouter.com/en/" }]

[[extra.services]]
name = "XSI Control"
keys = "Bring your own keys"
serves = "Manage keys on a hosted gateway"
text = "We host the gateway. Bring your own keys (BYOK) and pay your model providers directly."
links = [{ label = "xsicontrol.com", url = "https://xsicontrol.com/en/" }]

[[extra.services]]
name = "Self-hosted XSI"
keys = "Bring your own keys"
serves = "Run the gateway on your infrastructure"
text = "Build from source or deploy the official images. Apache-2.0 allows free commercial use, modification and redistribution."
links = [{ label = "Deployment docs", url = "https://xsirouter.com/en/docs/deployment/docker-compose/" }, { label = "Annual License", url = "https://xsirouter.com/en/license/" }]
+++

## How to choose

- Already have an app? Follow the [SDK guide](/en/docs/getting-started/sdk-integration/) to set your `base_url` and API key.
- Using a coding tool? See the setup guides for [Codex](https://xairouter.com/en/codex/) and [Grok](https://xairouter.com/en/grok/).
- XAI Router, YAI Router, XSI Router and XSI Control offer the same [enterprise service](/en/contact/). Get a dedicated AI gateway, issue keys to teams and applications, set budgets and track costs by model.

## What they share

- **APIs.** All options support OpenAI-compatible APIs, Anthropic Messages and the native Gemini API.
- **Team management.** Set credit, model access and limits for each sub-account. Review usage and bills by account.
- **Zero data retention (ZDR).** The gateway forwards requests and replies in memory. It never stores their contents or uses them for training. It keeps only the metering data needed for billing.

## FAQ

**Do accounts and API keys work across services?**

Each service has its own accounts, API keys and balances. On XSI Router, sign up and add credit to pay for model calls. XSI Control offers free and paid hosting plans. Your model providers bill you directly.

**What does it cost to self-host XSI?**

XSI is free under Apache License 2.0. You cover your infrastructure and model provider costs.

The [XSI Annual License](/en/license/) costs CNY 2,400 per individual or organization per year. It includes technical sessions and the right to display the Official License Badge during the term. Payment and renewal are voluntary. You can use and update XSI for free, including for commercial purposes, whether or not you pay or renew.

**Can I start with a hosted service and self-host later?**

Yes. Once your gateway is running, update the `base_url` and API key in your application.

For questions about the XSI Annual License or other services, email [ywgx@xabcloud.com](mailto:ywgx@xabcloud.com).
