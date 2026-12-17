# 第三方组件 / Third-party notices

第三方组件适用各自的许可证。以下列出随 XSI 分发的内嵌源码和静态资源。Go 模块的确切版本见 [go.mod](api/go.mod)，官方 API 镜像另附 Go 及其依赖的许可文本 `/usr/share/licenses/xsi/GO-NOTICES.txt`。

Third-party components retain their own terms. The following notices cover embedded sources and assets. [go.mod](api/go.mod) identifies Go modules. The API image includes the Go and dependency license texts at `/usr/share/licenses/xsi/GO-NOTICES.txt`.

Both documentation sites include [AdiDoks](xsi-docs/themes/xabc/LICENSE.adidoks) and [Bootstrap](xsi-docs/themes/xabc/sass/bootstrap/LICENSE) under their accompanying MIT licenses.

## Embedded MIT-licensed components

- [GJSON](https://github.com/tidwall/gjson), [Match](https://github.com/tidwall/match) and [SJSON](https://github.com/tidwall/sjson), adapted in `api/pkg/gjson` and `api/pkg/sjson`. Copyright (c) 2016 Josh Baker. Copyright 2024 Joshua J Baker. All rights reserved.
- [Pretty](https://github.com/tidwall/pretty), adapted in `api/pkg/gjson/pretty.go`. Copyright (c) 2017 Josh Baker.
- [Chart.js 4.4.9](https://github.com/chartjs/Chart.js/blob/v4.4.9/LICENSE.md). Copyright (c) 2014-2024 Chart.js Contributors. (c) 2025 Chart.js Contributors.
- [@kurkle/color](https://github.com/kurkle/color), bundled with Chart.js. Copyright (c) 2018-2024 Jukka Kurkela.
- [Tailwind CSS 3.4.17](https://github.com/tailwindlabs/tailwindcss/blob/v3.4.17/LICENSE). Copyright (c) Tailwind Labs, Inc.
- [QRCode.js](https://github.com/davidshimjs/qrcodejs). Copyright (c) 2012 davidshimjs. QRCode for JavaScript, copyright (c) 2009 Kazuhiko Arase.

The MIT License (MIT)

Permission is hereby granted, free of charge, to any person obtaining a copy of
this software and associated documentation files (the "Software"), to deal in
the Software without restriction, including without limitation the rights to
use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
the Software, and to permit persons to whom the Software is furnished to do so,
subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
