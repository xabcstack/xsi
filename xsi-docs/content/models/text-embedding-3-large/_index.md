+++
title = "Text Embedding 3 Large"
description = "OpenAI 文本嵌入模型，将文本转换为向量，适合语义搜索、知识库检索与文本相似度分析"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "text-embedding-3-large"
category = "embedding"
apis = ["embeddings"]

[[extra.specs]]
label = "模型类型"
value = "文本嵌入模型"

[[extra.specs]]
label = "输入/输出"
value = "文本输入，向量输出"

[[extra.specs]]
label = "API 端点"
value = "POST /embeddings"

[[extra.specs]]
label = "计费方式"
value = "按输入 token 计费，输出不收费"
+++
