+++
title = "Grok-4.7"
description = "xAI 最新旗舰，500K 上下文，强化长时间编程任务、自主验证与知识工作能力"
template = "model-detail.html"
aliases = ["/models/grok-4.6/"]

[extra]
icon = "/images/models/xai.svg"
provider = "xAI"
model_id = "grok-4.7"
category = "llm"
apis = ["responses", "chat", "messages"]

[[extra.specs]]
label = "上下文长度"
value = "500K tokens"

[[extra.specs]]
label = "模型类型"
value = "大语言模型 (LLM)"

[[extra.specs]]
label = "多模态"
value = "文本、图像输入；文本输出"

[[extra.specs]]
label = "输出长度"
value = "无单独的文本输出上限"

[[extra.specs]]
label = "特色能力"
value = "函数调用、Web / X 搜索、代码执行"

[[extra.specs]]
label = "推理"
value = "low / medium / high（默认）/ xhigh"

[[extra.specs]]
label = "发布时间"
value = "2026年9月21日"

[[extra.specs]]
label = "知识截止"
value = "2026年5月"
+++

## 模型特点

Grok 4.7 采用更大的基础模型，针对耗时较长的编程、智能体任务和知识工作进行训练，改进了自主检查、长上下文管理以及文档和演示文稿制作能力。详见 [官方发布公告](https://x.ai/news/grok-4-7)。

## API 使用说明

- 模型 ID 为 `grok-4.7`，支持 Responses API 和 Chat Completions。
- Responses API 会自动返回 `reasoning.encrypted_content`，无需在 `include` 中显式指定。手动管理多轮对话时，将推理条目原样放入下一次请求的 `input`。
- 输入达到 200K tokens 时，整次请求使用长上下文价格；本页示例与基础价格对应标准版。

Grok 4.7 Fast 仅在 Cursor 和 Grok Build 提供，尚未开放公共 xAI API。

参考：[模型说明](https://docs.x.ai/developers/grok-4-7)、[模型定价](https://docs.x.ai/developers/models/grok-4.7)。
