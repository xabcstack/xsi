+++
title = "Claude Haiku 5.5"
description = "Anthropic's latest Haiku for low-latency, high-volume workloads, with 1M context and pricing tiers at 100K input tokens"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-haiku-5-5"
category = "llm"
apis = ["messages", "claude-code"]
featured = true

[[extra.specs]]
label = "Context Length"
value = "1M tokens"

[[extra.specs]]
label = "Max Output"
value = "128K tokens"

[[extra.specs]]
label = "Multimodal"
value = "Text and image input; text output"

[[extra.specs]]
label = "Adaptive Thinking"
value = "On by default; omit thinking or use adaptive, and control depth with output_config.effort (default: medium)"

[[extra.specs]]
label = "Pricing Threshold"
value = "Total input includes uncached input, cache reads, and cache writes; exactly 100,000 tokens still uses short-context rates"

[[extra.specs]]
label = "Sampling Parameters"
value = "Omit temperature, top_p, and top_k; replace thinking.type=enabled and budget_tokens with adaptive thinking"

[[extra.specs]]
label = "Tool Calling"
value = "Supports auto, any, and named tools; forced tool calls return without a thinking block"

[[extra.specs]]
label = "Release Date"
value = "October 7, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "June 2026"

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
export ANTHROPIC_AUTH_TOKEN=YOUR_API_KEY
export ANTHROPIC_BASE_URL=https://api.xsirouter.com
claude --model claude-haiku-5-5
'''

+++

Official sources (verified October 8, 2026): [Claude Haiku 5.5](https://platform.claude.com/docs/en/models/haiku-5-5/overview) · [Anthropic Pricing](https://platform.claude.com/docs/en/about-claude/pricing).

When upgrading from Haiku 4.5, follow the [official migration guide](https://platform.claude.com/docs/en/models/haiku-5-5/migration-guide). Responses may start with thinking blocks, so the example selects text by `type`; allow room for both thinking and text in `max_tokens`.
