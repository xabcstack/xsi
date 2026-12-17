+++
title = "GPT-5.4 Mini"
description = "OpenAI GPT-5.4 轻量版本，兼顾成本、质量与缓存支持，可用于 API 与 Codex 工作流"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-5.4-mini"
category = "llm"
apis = ["responses", "chat", "codex"]

[extra.examples.codex]
label = "Codex CLI"
shell = """# 配置 ~/.codex/config.toml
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

# 设置环境变量 (添加到 ~/.bashrc 或 ~/.zshrc)
export XSI_API_KEY="sk-Xvs..."

# 启动 Codex
codex"""

[[extra.specs]]
label = "模型类型"
value = "轻量级大语言模型"

[[extra.specs]]
label = "特色能力"
value = "平衡成本与质量，适合通用开发、自动化与日常推理"

[[extra.specs]]
label = "缓存支持"
value = "支持缓存命中计费（Cached Input）"

[[extra.specs]]
label = "可用方式"
value = "API、Codex"
+++
