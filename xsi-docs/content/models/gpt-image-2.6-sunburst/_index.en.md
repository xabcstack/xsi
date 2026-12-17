+++
title = "GPT Image 2.6 Sunburst"
description = "OpenAI GPT Image 2.6 Sunburst for high-precision image editing and complex instructions"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-image-2.6-sunburst"
category = "image"
apis = ["images"]

[extra.examples.images]
python = """from openai import OpenAI
import base64

client = OpenAI(
    base_url="https://api.xsirouter.com/v1",
    api_key="YOUR_API_KEY"
)

result = client.images.generate(
    model="gpt-image-2.6-sunburst",
    prompt="A vertical poster for a modern tea brand, glass cup, grapefruit slices, fresh white and green background",
    size="1024x1536",
    quality="high",
    output_format="png",
)

image_base64 = result.data[0].b64_json
with open("poster.png", "wb") as f:
    f.write(base64.b64decode(image_base64))"""
curl = """curl -s https://api.xsirouter.com/v1/images/generations \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -d '{
    "model": "gpt-image-2.6-sunburst",
    "prompt": "A vertical poster for a modern tea brand, glass cup, grapefruit slices, fresh white and green background",
    "size": "1024x1536",
    "quality": "high",
    "output_format": "png"
  }' | jq -r '.data[0].b64_json' | base64 --decode > poster.png"""

[[extra.specs]]
label = "Model Type"
value = "High-precision image generation and editing"

[[extra.specs]]
label = "Input / Output"
value = "Text and image input, image output"

[[extra.specs]]
label = "API Endpoints"
value = "Supports Image API generations and edits"

[[extra.specs]]
label = "Sizes"
value = "Common sizes: 1024x1024, 1536x1024, 1024x1536; custom edges are multiples of 16 with an aspect ratio between 1:3 and 3:1"

[[extra.specs]]
label = "Quality"
value = "low / medium / high / xhigh / max / auto"

[[extra.specs]]
label = "Output Format"
value = "PNG / JPEG / WebP; generations also support SVG / GIF, with restrictions and billing notes in the Images API guide"

[[extra.specs]]
label = "Background"
value = "Transparent PNG/WebP output with background=transparent"

[[extra.specs]]
label = "Model Notes"
value = "Prioritizes editing precision for complex instructions, local changes, and reference-image consistency"

[[extra.specs]]
label = "Doc Status"
value = "Updated from OpenAI's official image generation guide and pricing page"

[[extra.specs]]
label = "Complexity"
value = "complexity: low / medium / high; defaults to high, independently of quality"

[[extra.specs]]
label = "Markup edits"
value = "edits accepts a transparent PNG markup layer matching the first input image's dimensions"
+++

[Images API parameters and billing](/en/docs/api-reference/proxy/) · [Official OpenAI model documentation](https://developers.openai.com/api/docs/models/gpt-image-2.6-sunburst)
