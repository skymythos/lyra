# Contributing

[English](#english) · [中文](#中文)

## English

Thank you for contributing to AI Gateway. Before opening a pull request, read
`AGENTS.md` and keep each change focused on one reviewable concern.

### Project Git configuration

This project uses `avatr-ai <avatr@skymythos.ai>` for both author and committer.
Git does not automatically load a project `.gitconfig`. In a new checkout, load
it explicitly before committing:

```bash
git config --local include.path "$(git rev-parse --show-toplevel)/.gitconfig"
git var GIT_AUTHOR_IDENT
git var GIT_COMMITTER_IDENT
```

The project config rewrites GitHub SSH and HTTPS URLs to the local SSH alias
`github-enterprises`. Configure that alias in your SSH config with
`HostName ssh.github.com`, `Port 443`, `User git`,
`PreferredAuthentications publickey`, `IdentitiesOnly yes`, and the appropriate
identity file. Verify account authentication with `ssh -T github-enterprises`.
Commit identity and the account authenticated by SSH are separate settings;
verify both before publishing. Set `origin` only to the confirmed target repository.

### Development requirements

- Use Rust 1.94.0 from `rust-toolchain.toml`.
- Keep code comments in English.
- Update English and Simplified Chinese documentation together. Paired README
  files must keep visible links to one another; bilingual documents must retain
  both language sections.
- Do not add private endpoints, credentials, account identifiers, deployment
  records, or environment-specific production claims.
- Do not infer a production deployment from a successful build, health check,
  or unit test.

Run the applicable checks before opening a pull request:

```bash
python3 tools/check_open_source.py
cargo fmt --all -- --check
cargo clippy --workspace --all-targets --all-features -- -D warnings
cargo test --workspace --all-features
```

Integration tests require Docker. Describe any omitted check and its reason in
the pull request. Use English commit subjects and bodies.

### License

Contributions to this project are provided under `AGPL-3.0-only`. Preserve the
unmodified [LICENSE](LICENSE); see [LICENSING.md](LICENSING.md) for source-offer obligations.

Before pushing, run `python3 tools/check_open_source.py --base-ref <base-commit>`
to check every introduced commit subject and body, including merge commits.
For the first publication, run without a base to inspect all existing commits.
Character checks supplement manual English and translation review.

## 中文

感谢你为 AI Gateway 贡献代码。提交 Pull Request 前，请阅读 `AGENTS.md`，并让每项改动集中在一个可审查的问题上。

### 项目 Git 配置

本项目 Author 和 Committer 均使用 `avatr-ai <avatr@skymythos.ai>`。
Git 不会自动加载项目 `.gitconfig`；新 checkout 提交前须显式加载：

```bash
git config --local include.path "$(git rev-parse --show-toplevel)/.gitconfig"
git var GIT_AUTHOR_IDENT
git var GIT_COMMITTER_IDENT
```

项目配置会将 GitHub SSH 和 HTTPS 地址改写到本机 SSH 别名 `github-enterprises`。
在 SSH 配置中为此别名设置 `HostName ssh.github.com`、`Port 443`、`User git`、
`PreferredAuthentications publickey`、`IdentitiesOnly yes`，并配置对应密钥文件。
使用 `ssh -T github-enterprises` 验证账号认证。提交身份与 SSH 认证账号属于两项独立配置，
发布前须分别核验。`origin` 仅指向已确认的目标仓库。

### 开发要求

- 使用 `rust-toolchain.toml` 中的 Rust 1.94.0。
- 代码注释使用英文。
- 同步更新英文和简体中文文档。成对的 README 必须保留彼此可见的链接；同一文件中的双语文档必须保留两个语言章节。
- 不要添加私有端点、凭证、账号标识、部署记录或依赖特定环境的生产声明。
- 不要把构建成功、健康检查成功或单元测试成功推断为已完成生产部署。

提交 Pull Request 前执行适用的检查：

```bash
python3 tools/check_open_source.py
cargo fmt --all -- --check
cargo clippy --workspace --all-targets --all-features -- -D warnings
cargo test --workspace --all-features
```

集成测试需要 Docker。请在 Pull Request 中说明未执行的检查及原因。commit 标题和正文使用英文。

### 许可证

本项目贡献采用 `AGPL-3.0-only`。保留未修改的 [LICENSE](LICENSE)；源码提供义务见 [LICENSING.md](LICENSING.md)。

推送前执行 `python3 tools/check_open_source.py --base-ref <base-commit>`，检查全部新增提交的标题和正文（含 merge）；首次发布不指定基点，检查全部已有提交。字符检查仅辅助人工英文和翻译审查。
