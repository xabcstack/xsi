# 私下报告安全问题

简体中文 · [English](#english) · [返回首页](README.md)

如果发现可能导致凭据泄露、越权访问、数据丢失或其他安全影响的问题，请通过 [ywgx@xabcloud.com](mailto:ywgx@xabcloud.com?subject=XSI%20security%20report) 私下联系维护者。修复和披露方案确认前，请勿在公开 Issue、讨论或拉取请求中披露细节。

邮件主题建议使用 `XSI security report`。为帮助定位问题，请尽可能提供以下信息。

- 受影响的组件、版本或提交号，以及单租户或多租户等相关配置。
- 在自己有权测试的环境中观察到的行为、预期结果和潜在影响。
- 使用虚构数据的最小复现步骤，以及已去除敏感信息的日志片段。

请移除应用密钥、上游密钥、登录链接、Cookie、个人信息、请求正文和数据库连接凭据。若需要传递敏感材料，请先通过邮件商定方式。一般的安装和使用问题请参考[贡献指南](CONTRIBUTING.md)。

## English

Report suspected credential exposure, unauthorized access, data loss or other security issues privately to [ywgx@xabcloud.com](mailto:ywgx@xabcloud.com?subject=XSI%20security%20report). Please keep details out of public issues, discussions and pull requests while maintainers coordinate a fix and disclosure.

Use `XSI security report` as the subject. Where possible, include the following information.

- The component, version or commit and relevant settings, such as tenancy mode.
- Observed and expected behavior in an environment you are authorized to test, and the potential impact.
- Minimal reproduction steps using synthetic data and a short, redacted log excerpt.

Remove application and provider keys, sign-in links, cookies, personal data, request bodies and database credentials. If sensitive material is essential, contact the maintainers first to arrange how to share it. For general setup and usage questions, see [Contributing](CONTRIBUTING.en.md).
