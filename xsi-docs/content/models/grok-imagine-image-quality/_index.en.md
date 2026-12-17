+++
title = "Grok Imagine Image Quality"
description = "xAI flagship image generation and editing model (Quality mode) with text-to-image, single/multi reference-image editing, selectable aspect ratios, and 1K/2K resolutions"
template = "model-detail.html"

[extra]
icon = "/images/models/xai.svg"
provider = "xAI"
model_id = "grok-imagine-image-quality"
category = "image"
apis = ["images", "edits"]

[extra.examples.images]
python = """from openai import OpenAI
import base64

client = OpenAI(
    base_url="https://api.xsirouter.com",
    api_key="YOUR_API_KEY"
)

result = client.images.generate(
    model="grok-imagine-image-quality",
    prompt="An orange cat wearing an astronaut helmet, cinematic lighting",
    n=1,
    response_format="b64_json",
    extra_body={"aspect_ratio": "1:1", "resolution": "1k"},
)

with open("grok-image.jpg", "wb") as f:
    f.write(base64.b64decode(result.data[0].b64_json))"""
curl = """curl --fail-with-body -sS https://api.xsirouter.com/images/generations \\
  -H 'Authorization: Bearer YOUR_API_KEY' \\
  -H 'Content-Type: application/json' \\
  -d '{
    "model": "grok-imagine-image-quality",
    "prompt": "An orange cat wearing an astronaut helmet, cinematic lighting",
    "n": 1,
    "aspect_ratio": "1:1",
    "resolution": "1k",
    "response_format": "b64_json"
  }' > grok-image-response.json

jq -er '.data[0].b64_json' grok-image-response.json \\
  | base64 --decode > grok-image.jpg"""

[extra.examples.edits]
label = "Image Edits"
endpoint = "POST https://api.xsirouter.com/images/edits"
curl = """# Image editing (single reference image via the image object)
REFERENCE_B64="$(base64 < reference.jpg | tr -d '\\r\\n')"

curl --fail-with-body -sS https://api.xsirouter.com/images/edits \\
  -H 'Authorization: Bearer YOUR_API_KEY' \\
  -H 'Content-Type: application/json' \\
  --data-binary @- <<JSON > grok-edit-response.json
{
  "model": "grok-imagine-image-quality",
  "prompt": "Keep the subject and composition, change the background to a rainy neon street at night",
  "n": 1,
  "resolution": "1k",
  "response_format": "b64_json",
  "image": {
    "url": "data:image/jpeg;base64,${REFERENCE_B64}"
  }
}
JSON

jq -er '.data[0].b64_json' grok-edit-response.json \\
  | base64 --decode > grok-edited.jpg"""

[[extra.specs]]
label = "Model Type"
value = "Image generation and editing"

[[extra.specs]]
label = "Input / Output"
value = "Text and image input, image output"

[[extra.specs]]
label = "API Endpoints"
value = "Supports Image API generations and edits"

[[extra.specs]]
label = "Editing"
value = "Single reference image via the image object, multiple references via the images array, blending subjects and styles across images"

[[extra.specs]]
label = "Resolution"
value = "resolution accepts 1k / 2k"

[[extra.specs]]
label = "Aspect Ratio"
value = "aspect_ratio accepts auto, 1:1, 16:9, 9:16, 3:2, 2:3, and more"

[[extra.specs]]
label = "Output Format"
value = "Use response_format b64_json; results are in data[].b64_json"

[[extra.specs]]
label = "Release"
value = "xAI released the Grok Imagine image generation API in January 2026; Quality mode is positioned by xAI as its most advanced image generation model, with enhanced detail and stronger text rendering"

[[extra.specs]]
label = "Doc Status"
value = "Updated from xAI's official model page and the XSI Router image endpoint docs"
+++
