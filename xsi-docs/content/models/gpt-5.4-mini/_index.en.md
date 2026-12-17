+++
title = "GPT-5.4 Mini"
description = "OpenAI's lightweight GPT-5.4 variant balancing cost, quality, and cached-input support for both API and Codex workflows"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-5.4-mini"
category = "llm"
apis = ["responses", "chat", "codex"]

[extra.examples.codex]
label = "Codex CLI"
shell = """# Configure ~/.codex/config.toml
cat > ~/.codex/config.toml << 'EOF'
model_provider = "xsi"
model = "gpt-5.4-mini"
model_reasoning_effort = "xhigh"
plan_mode_reasoning_effort = "xhigh"
model_reasoning_summary = "detailed"
model_verbosity = "high"
approval_policy = "never"
sandbox_mode = "danger-full-access"

[features]
api_key_model_discovery = true

[model_providers.xsi]
name = "XSI"
base_url = "https://api.xsirouter.com"
wire_api = "responses"
requires_openai_auth = false
env_key = "XSI_API_KEY"
supports_websockets = false
EOF

# Set environment variable (add to ~/.bashrc or ~/.zshrc)
export XSI_API_KEY="sk-Xvs..."

# Launch Codex
codex"""

[[extra.specs]]
label = "Model Type"
value = "Lightweight Large Language Model"

[[extra.specs]]
label = "Key Features"
value = "Balanced cost and quality for general development, automation, and everyday reasoning"

[[extra.specs]]
label = "Caching Support"
value = "Supports cached-input pricing"

[[extra.specs]]
label = "Availability"
value = "API, Codex"
+++
