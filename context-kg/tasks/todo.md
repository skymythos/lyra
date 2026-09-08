# Open-source gateway extraction / 开源网关提取

## English

- [x] Inspect and copy the current source without Git history, deployment records or local artifacts.
- [x] Remove private orchestration, invocation endpoints, configuration, model projections, reporting and attempt claims.
- [x] Preserve ordinary provider protocols, identity, quota, usage, shared Web Search and signed client-IP metadata.
- [x] Add bilingual setup and contribution documentation, portable container packaging and local/CI checks.
- [x] Run formatting, strict lint, full tests and removal checks.

### Review

- CodeGraph synchronized the source index successfully; source inspection confirmed the runtime → request engine → private orchestration chain and the shared search boundary. Text scans supplemented the index for configuration and fixtures.
- Production code has no private orchestration module or configuration. The remaining legacy names appear only in negative tests that reject removed CLI flags and return 404 for the removed invocation endpoint.
- Shared search lives in `src/web_search.rs`; signed client-IP verification lives in `src/relay.rs`, without the former preview capability. Unknown relay metadata is stripped before forwarding.
- `cargo fmt --all -- --check` and strict all-target/all-feature Clippy passed.
- Full workspace tests passed: 229 tests, including 14 real Redis/container and gateway-process integration tests. Tests cover ordinary protocol forwarding, quota coordination, financial admission, streaming and usage reporting.
- The final relay-header stripping change also passed the provider transport regression tests.
- The comment/documentation check passed. No private ECR deployment or original local working artifacts were copied into the public source set.
- Container packaging was added, but a complete image build was not verified. `cargo audit` was unavailable locally. No remote publication or deployment was performed; AGPL-3.0-only is now selected (see the follow-up below).

## 中文

- [x] 检查并复制当前源码，不携带 Git 历史、部署记录或本地产物。
- [x] 移除专有编排、私有调用接口、配置、模型投影、上报与 attempt claim。
- [x] 保留普通 Provider 协议、身份、限流、usage、通用 Web Search 与客户端 IP 签名校验。
- [x] 添加双语运行及贡献文档、可移植容器配置和本地/CI 检查。
- [x] 执行格式、严格静态检查、全量测试和残留扫描。

### 验收

- CodeGraph 已成功同步原版索引；源码检查确认运行时 → 请求引擎 → 专有编排的调用链，以及通用搜索边界。配置和测试数据通过文本扫描补充核查。
- 生产代码已无专有编排模块及配置。遗留名称仅用于负向测试，验证旧 CLI 参数被拒绝、已移除的调用端点返回 404。
- 通用搜索独立到 `src/web_search.rs`；客户端 IP 签名校验独立到 `src/relay.rs`，不保留原预览能力。转发前会移除未知的 relay 元数据。
- `cargo fmt --all -- --check` 与覆盖全部 target/feature 的严格 Clippy 均通过。
- 工作区全量测试通过：229 项，包含 14 项真实 Redis 容器与网关进程集成测试，覆盖普通协议转发、配额协调、财务准入、流式传输及 usage 上报。
- 最后的 relay 请求头过滤变更另行通过 Provider transport 回归测试。
- 注释及双语文档检查通过。公开源码集合未包含私有 ECR 部署文件及原版本地产物。
- 已添加容器配置，但未验证完整镜像构建；本机未安装 `cargo audit`。未执行远端发布或部署，许可证已确定为 AGPL-3.0-only（见下方跟进）。

## License follow-up / 许可证跟进

### English
- [x] Recheck inherited open-source constraints and the official AGPL text.
- [x] Apply AGPL-3.0-only to packages, documentation and container artifacts.
- [x] Enforce commit-language and license consistency checks locally and in CI.
- [x] Verify positive/negative checks and record results.

### 中文
- [x] 重新核对继承的开源约束及 AGPL 官方正文。
- [x] 将 AGPL-3.0-only 落实到包、文档及容器产物。
- [x] 补齐本地和 CI 的 commit 语言及许可证一致性检查。
- [x] 验证正反例并记录结果。

### Follow-up review / 跟进验收

- English: The official AGPL v3 LICENSE, both Cargo package declarations, Docker notices and bilingual guidance are consistent. Four checker regression tests passed, covering strings versus comments, inline/nested comments, commit bodies and ranges, and license/metadata drift. Local publication checks, Cargo metadata and Rust formatting passed. CI now checks full Git history against the event base and runs the checker tests. The workspace has no actual commits or remote publication yet.
- 中文：AGPL v3 官方 LICENSE、两个 Cargo 包声明、容器许可及双语说明已一致。检查器 4 项回归测试通过，覆盖字符串与注释区分、行尾及嵌套注释、提交正文与范围、许可证及包声明漂移。本地发布检查、Cargo 元数据及 Rust 格式检查通过。CI 已获取完整 Git 历史，按事件基点检查新增提交并执行检查器测试。当前工作区尚无实际提交，也未远端发布。

## Git configuration / Git 配置

### English
- [x] Inspect repository identity, history, remotes and the SSH host alias.
- [x] Pin the project identity and route GitHub URLs through the requested alias.
- [x] Verify effective identity, URL rewriting and SSH authentication.

### 中文
- [x] 检查仓库身份、历史、远端和 SSH 别名。
- [x] 固定项目身份，并通过指定别名连接 GitHub。
- [x] 验证实际身份、URL 改写和 SSH 认证。

### Git review / Git 验收
- English: Author and committer both resolve to `avatr-ai <avatr@skymythos.ai>`. GitHub URL rewriting was verified for HTTPS, scp-style SSH and ssh:// forms. SSH authenticated as `avatr-ai` using the existing alias on port 443. No global settings changed. There are no historical commits; origin is configured as `git@github.com:apigo-labs/ai-gateway.git`, resolves through `github-enterprises`, and passed `git ls-remote` (no remote refs returned).
- 中文：Author 和 Committer 均确认为 `avatr-ai <avatr@skymythos.ai>`。已验证 HTTPS、scp 风格 SSH 及 ssh:// 三种 GitHub 地址改写。现有别名通过 443 端口成功认证为 `avatr-ai`。未修改全局配置。当前无历史提交；origin 已配置为 `git@github.com:apigo-labs/ai-gateway.git`，通过 `github-enterprises` 连接；`git ls-remote` 成功，远端尚无 refs。
