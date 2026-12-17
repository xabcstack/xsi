+++
title = "Text Embedding 3 Large"
description = "OpenAI text embedding model that converts text into vectors for semantic search, knowledge retrieval, and text similarity analysis"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "text-embedding-3-large"
category = "embedding"
apis = ["embeddings"]

[[extra.specs]]
label = "Model Type"
value = "Text Embedding Model"

[[extra.specs]]
label = "Input / Output"
value = "Text input, vector output"

[[extra.specs]]
label = "API Endpoint"
value = "POST /embeddings"

[[extra.specs]]
label = "Billing"
value = "Billed by input tokens; no output charge"
+++
