+++
title = "Claude Fable 5.1"
description = "Anthropic 最强公开可用模型，首个 Mythos 级（高于 Opus），面向最高难度推理与长程智能体任务"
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
shell = """# Linux/macOS
export ANTHROPIC_AUTH_TOKEN=sk-Xvs...  # 你的 API Key
export ANTHROPIC_BASE_URL=https://api.xsirouter.com

# Windows CMD
set ANTHROPIC_AUTH_TOKEN=sk-Xvs...
set ANTHROPIC_BASE_URL=https://api.xsirouter.com

# Windows PowerShell
$env:ANTHROPIC_AUTH_TOKEN="sk-Xvs..."
$env:ANTHROPIC_BASE_URL="https://api.xsirouter.com"

# 启动 Claude Code
claude

# 现在可以直接使用 claude-fable-5-1 模型进行开发"""

[[extra.specs]]
label = "上下文长度"
value = "1M tokens"

[[extra.specs]]
label = "模型类型"
value = "大语言模型 (LLM)"

[[extra.specs]]
label = "多模态"
value = "支持文本、图像输入"

[[extra.specs]]
label = "自适应思考"
value = "始终开启（不可关闭）"

[[extra.specs]]
label = "最大输出"
value = "128K tokens"

[[extra.specs]]
label = "发布时间"
value = "2026年9月1日"

[[extra.specs]]
label = "知识截止"
value = "2026年6月"

+++
