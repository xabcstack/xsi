+++
title = "GPT Image 2"
description = "OpenAI GPT Image 2 for image generation and editing with text and image input, flexible sizes, and high-quality output"
template = "model-detail.html"

[extra]
icon = "/images/models/openai.svg"
provider = "OpenAI"
model_id = "gpt-image-2"
category = "image"
apis = ["images"]

[extra.examples.images]
python = """from openai import OpenAI
import base64

client = OpenAI(
    base_url="https://api.xsirouter.com",
    api_key="YOUR_API_KEY"
)

result = client.images.generate(
    model="gpt-image-2",
    prompt="A vertical poster for a modern tea brand, glass cup, grapefruit slices, fresh white and green background",
    size="1024x1536",
    quality="high",
    output_format="png",
)

image_base64 = result.data[0].b64_json
with open("poster.png", "wb") as f:
    f.write(base64.b64decode(image_base64))"""
curl = """curl -s https://api.xsirouter.com/images/generations \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -d '{
    "model": "gpt-image-2",
    "prompt": "A vertical poster for a modern tea brand, glass cup, grapefruit slices, fresh white and green background",
    "size": "1024x1536",
    "quality": "high",
    "output_format": "png"
  }' | jq -r '.data[0].b64_json' | base64 --decode > poster.png"""

[[extra.specs]]
label = "Model Type"
value = "General-purpose image generation and editing"

[[extra.specs]]
label = "Input / Output"
value = "Text and image input, image output"

[[extra.specs]]
label = "API Endpoints"
value = "Supports Image API generations and edits"

[[extra.specs]]
label = "Sizes"
value = "Supports 1024x1024, 1024x1536, 2048x2048, 3840x2160, and more; max side 3840px, total pixels up to 8,294,400"

[[extra.specs]]
label = "Quality"
value = "low / medium / high / xhigh / max / auto"

[[extra.specs]]
label = "Output Format"
value = "PNG by default, JPEG / WebP optional; Image API returns base64 images"

[[extra.specs]]
label = "Background"
value = "Transparent PNG/WebP output with background=transparent"

[[extra.specs]]
label = "Model Notes"
value = "Designed for general image generation, editing, and reference-image workflows"

[[extra.specs]]
label = "Doc Status"
value = "Updated from OpenAI's official image generation guide and pricing page"
+++
