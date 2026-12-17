+++
title = "Claude Sonnet 5.5"
description = "Anthropic's Sonnet 5.5 for everyday coding, document creation, and rapid iteration, with adaptive thinking enabled by default"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-sonnet-5-5"
category = "llm"
apis = ["messages", "claude-code"]
featured = true

[[extra.specs]]
label = "Context Length"
value = "1M tokens; standard rates across the full window"

[[extra.specs]]
label = "Max Output"
value = "128K tokens"

[[extra.specs]]
label = "Multimodal"
value = "Text and image input; text output"

[[extra.specs]]
label = "Adaptive Thinking"
value = "On by default; omit thinking and use output_config.effort to control depth (Claude API default: high)"

[[extra.specs]]
label = "Tool Calling"
value = "Use tool_choice=auto; forced any/tool choices are unsupported"

[[extra.specs]]
label = "Turn Off Up-front Thinking"
value = "Set thinking.type=between_tools with low, medium, or high effort; disabled is unsupported"

[[extra.specs]]
label = "Release Date"
value = "September 28, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "June 2026"

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
export ANTHROPIC_AUTH_TOKEN=YOUR_API_KEY
export ANTHROPIC_BASE_URL=https://api.xsirouter.com
claude --model claude-sonnet-5-5
'''

+++

Official references (verified September 30, 2026): [Claude Sonnet 5.5](https://platform.claude.com/docs/en/models/sonnet-5-5/overview) · [Anthropic Pricing](https://platform.claude.com/docs/en/about-claude/pricing).

For existing integrations, review the [Sonnet 5.5 thinking and tool-calling changes](https://platform.claude.com/docs/en/models/sonnet-5-5/whats-new-sonnet-5-5).
