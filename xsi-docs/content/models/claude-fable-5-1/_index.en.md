+++
title = "Claude Fable 5.1"
description = "Anthropic's most capable widely released model — the first Mythos-class tier above Opus, built for the most demanding reasoning and long-horizon agentic work"
template = "model-detail.html"

[extra]
icon = "/images/models/anthropic.png"
provider = "Anthropic"
model_id = "claude-fable-5-1"
category = "llm"
apis = ["messages", "claude-code"]
featured = true

[extra.examples.claude-code]
label = "Claude Code"
shell = '''
# Set environment variables in terminal
export ANTHROPIC_AUTH_TOKEN=sk-Xvs...  # Your API Key
export ANTHROPIC_BASE_URL=https://api.xsirouter.com

# Start Claude Code
claude --model claude-fable-5-1

# Now you can use claude-fable-5-1 model directly for development
'''

[[extra.specs]]
label = "Context Length"
value = "1M tokens"

[[extra.specs]]
label = "Model Type"
value = "Large Language Model (LLM)"

[[extra.specs]]
label = "Multimodal"
value = "Text, Image Input"

[[extra.specs]]
label = "Adaptive Thinking"
value = "Always on (cannot be disabled)"

[[extra.specs]]
label = "Max Output"
value = "128K tokens"

[[extra.specs]]
label = "Release Date"
value = "September 1, 2026"

[[extra.specs]]
label = "Knowledge Cutoff"
value = "June 2026"

+++
