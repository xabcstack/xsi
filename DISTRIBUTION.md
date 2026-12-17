<a id="zh-cn"></a>

# XSI 再分发与镜像核验指南

简体中文 · [English](#english) · [核验镜像](#verify-images)

**你可以销售基于 XSI 的镜像，也可以提供收费托管服务，无需向 XABC Labs 购买年度授权或支付分成。** 软件使用和分发适用 [Apache License 2.0](LICENSE)。本指南说明常见做法，不增加许可条件。

## 先确认客户收到了什么

| 交付方式 | 需要关注的事项 |
| --- | --- |
| 原样销售容器镜像、安装包，或在云主机镜像中预装 XSI | 向接收者提供许可证副本。保留随包声明是最简单的做法。说明由谁打包、收费和提供支持。 |
| 修改代码或控制台后交付 | 按下方清单处理修改标记与归属声明。Apache License 2.0 不要求公开修改后的源码，也不要求向上游提交修改。 |
| 仅提供在线 API，客户未收到后端软件副本 | 单纯远程调用通常不触发后端软件的再分发义务。另行检查发到浏览器的前端代码、SDK、客户端和部署工具。 |

## 再分发清单

依据 [Apache License 2.0 第 4 条](https://www.apache.org/licenses/LICENSE-2.0)，按实际交付内容处理以下事项。

1. 向每位接收原作品或衍生作品的人提供一份完整的 [LICENSE](LICENSE)，无论是否收费。
2. 在修改过的文件中显著标明你修改了该文件。建议注明修改者和日期。
3. 分发衍生作品的源码时，保留原源码中仍适用的版权、专利、商标和署名声明。
4. XSI 包含 [NOTICE](NOTICE)。分发衍生作品时，至少在随附的 NOTICE、随附的源码或文档、或程序通常展示第三方声明的界面之一，提供其中适用署名声明的可读副本。无须为此在控制台固定展示项目品牌。

官方镜像将许可材料放在 `/usr/share/licenses/xsi/`，其中包括 LICENSE、NOTICE、[COPYRIGHT](COPYRIGHT) 和[第三方许可说明](THIRD-PARTY-NOTICES.md)。API 镜像另含 `GO-NOTICES.txt`。重新打包时建议保留整个目录，同时检查基础镜像、新增依赖及其他组件各自的许可要求。

## 在云市场上架

建议使用「示例云 AI 网关，基于 XSI，由示例云打包、计费并提供技术支持」等表述。建议列明上游版本、修改内容、更新策略和售后联系方式。根据许可证第 9 条，额外的支持、保证和赔偿承诺由提供者以自己的名义承担，并须遵守该条对其他贡献者的保障要求。

[年度授权](SUPPORTERS.md)只证明所列主体的年度权益。销售镜像、持有证书或展示徽章均不代表获得官方代理、经销、云服务商认证或商品背书。通用镜像和部署模板请将 `XABC_SUPPORTER_ID` 留空。商标使用及合作咨询见[品牌规范](TRADEMARKS.md)。

<a id="verify-images"></a>

## 核验官方镜像

签名流程仅适用于官方仓库公开后由 `main` 分支构建、且签名和核验均成功的镜像。请在[官方构建记录](https://github.com/xabcstack/xsi/actions/workflows/build.yml)中选定提交，从 **Verified image digests** 表复制对应镜像的完整摘要（`sha256:` 后接 64 位十六进制字符）。没有该记录的历史版本，请勿假定已签名。

使用 [Cosign](https://docs.sigstore.dev/cosign/verifying/verify/) 3。API 使用 `xsi`，控制台使用 `xsi-pages`。分别替换镜像名和摘要，核验通过后再用相同的完整镜像引用部署，避免标签指向发生变化。

```sh
image='xsi'
digest='sha256:...'
cosign verify \
  --certificate-oidc-issuer=https://token.actions.githubusercontent.com \
  --certificate-identity=https://github.com/xabcstack/xsi/.github/workflows/build.yml@refs/heads/main \
  "docker.io/proxyxai/${image}@${digest}"
```

验签成功表明指定工作流签署过该摘要。它不保证软件没有漏洞，也不覆盖第三方重新打包的镜像、云主机中的其他文件、启动脚本或运行配置。若核验失败，请先核对镜像名、摘要和构建记录，再向实际发布者确认来源。

---

<a id="english"></a>

# XSI redistribution and image verification

[简体中文](#zh-cn) · [Verify official images](#verify-official-images)

**You may sell images based on XSI and charge for hosting without buying an Annual License or sharing revenue with XABC Labs.** The [Apache License 2.0](LICENSE) governs the software. This guide adds no license conditions.

## Identify what customers receive

| Delivery model | What to check |
| --- | --- |
| Reselling an unmodified container or installer, or preinstalling XSI in a VM | Give recipients a copy of the license. Keeping the bundled notices is the simplest approach. Identify who packages, bills for and supports the offering. |
| Shipping modified code or consoles | Follow the checklist below. Apache License 2.0 does not require you to publish your modified source or contribute changes upstream. |
| Providing API access without delivering a copy of the backend | Remote use alone generally does not trigger redistribution obligations for the backend. Check browser code, SDKs, clients and deployment tools delivered to users separately. |

## Redistribution checklist

Apply [Section 4 of the Apache License 2.0](https://www.apache.org/licenses/LICENSE-2.0) to what you ship.

1. Give every recipient of the work or a derivative work a complete copy of [LICENSE](LICENSE), including for paid distributions.
2. Place a prominent notice in each modified file stating that you changed it. Consider adding your name and the date.
3. In the source form of distributed derivative works, retain applicable copyright, patent, trademark and attribution notices from the original source.
4. XSI includes [NOTICE](NOTICE). For derivative works, provide a readable copy of the applicable attributions in at least one of the following places. Use a bundled NOTICE file, shipped source or documentation, or a generated display where third-party notices normally appear. A permanent console brand placement is optional.

Official images keep LICENSE, NOTICE, [COPYRIGHT](COPYRIGHT) and [third-party notices](THIRD-PARTY-NOTICES.md) under `/usr/share/licenses/xsi/`. The API image also contains `GO-NOTICES.txt`. When repackaging, keep the directory intact where possible and review the terms for the base image, added dependencies and other components.

## Cloud marketplace listings

For example, “Example Cloud AI Gateway, based on XSI. Packaged, billed and supported by Example Cloud.” Consider listing the upstream version, modifications, update policy and support contact. Under Section 9, offer additional support, warranty or indemnity commitments only on your own behalf and comply with its protections for other contributors.

An [Annual License](SUPPORTERS.md#english) confirms the named holder's annual benefits. Selling images, holding a certificate or displaying a badge does not confer official agent or reseller status, cloud provider certification or product endorsement. Leave `XABC_SUPPORTER_ID` empty in generic images and templates. See the [brand guidelines](TRADEMARKS.md#english) for trademark use and partnership inquiries.

## Verify official images

The signing workflow covers only successful signed and verified builds from `main` after the official repository becomes public. Select the intended commit in the [official build history](https://github.com/xabcstack/xsi/actions/workflows/build.yml) and copy the full digest for the relevant image from **Verified image digests** (`sha256:` followed by 64 hexadecimal characters). Older builds without this record may be unsigned.

Use [Cosign](https://docs.sigstore.dev/cosign/verifying/verify/) 3. Set the image to `xsi` for the API or `xsi-pages` for the consoles and substitute its digest. After successful verification, deploy that exact reference to avoid tag changes.

```sh
image='xsi'
digest='sha256:...'
cosign verify \
  --certificate-oidc-issuer=https://token.actions.githubusercontent.com \
  --certificate-identity=https://github.com/xabcstack/xsi/.github/workflows/build.yml@refs/heads/main \
  "docker.io/proxyxai/${image}@${digest}"
```

Successful verification identifies the workflow that signed the specified digest. It gives no assurance of vulnerability-free software and does not cover repackaged images, extra VM files, startup scripts or runtime settings. If verification fails, check the image name, digest and build record before confirming the source with the publisher.
