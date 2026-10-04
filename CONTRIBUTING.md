# Contributing

[English](#english) · [中文](#中文)

## English

Thank you for contributing to AI Gateway. Before opening a pull request, read
`AGENTS.md` and keep each change focused on one reviewable concern.

### Project Git configuration

The repository does not ship Git configuration. Access GitHub over HTTPS or
`git@github.com:` SSH URLs, and configure your author and committer identity
with repository-local `user.name` and `user.email`. Verify both before
publishing:

```bash
git var GIT_AUTHOR_IDENT
git var GIT_COMMITTER_IDENT
git ls-remote origin  # or, for SSH: ssh -T git@github.com
```

Commit identity and the account authenticated with GitHub are separate settings;
verify both before publishing. Set `origin` only to the confirmed target repository.

### Development requirements

- Use Rust 1.94.0 from `rust-toolchain.toml`, Go 1.26.5 and Node.js 24+.
- Run product commands from the repository root; the console belongs to `control-plane/console/`.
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
make build
make verify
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

仓库不附带 Git 配置。通过 HTTPS 或 `git@github.com:` SSH 地址访问 GitHub，
并用仓库本地 `user.name` 与 `user.email` 配置 Author 和 Committer 身份。
发布前分别核验：

```bash
git var GIT_AUTHOR_IDENT
git var GIT_COMMITTER_IDENT
git ls-remote origin  # or, for SSH: ssh -T git@github.com
```

提交身份与 GitHub 认证账号属于两项独立配置，发布前须分别核验。
`origin` 仅指向已确认的目标仓库。

### 开发要求

- 使用 `rust-toolchain.toml` 中的 Rust 1.94.0、Go 1.26.5 和 Node.js 24+。
- 在仓库根目录运行产品命令；控制台归属于 `control-plane/console/`。
- 代码注释使用英文。
- 同步更新英文和简体中文文档。成对的 README 必须保留彼此可见的链接；同一文件中的双语文档必须保留两个语言章节。
- 不要添加私有端点、凭证、账号标识、部署记录或依赖特定环境的生产声明。
- 不要把构建成功、健康检查成功或单元测试成功推断为已完成生产部署。

提交 Pull Request 前执行适用的检查：

```bash
make build
make verify
```

集成测试需要 Docker。请在 Pull Request 中说明未执行的检查及原因。commit 标题和正文使用英文。

### 许可证

本项目贡献采用 `AGPL-3.0-only`。保留未修改的 [LICENSE](LICENSE)；源码提供义务见 [LICENSING.md](LICENSING.md)。

推送前执行 `python3 tools/check_open_source.py --base-ref <base-commit>`，检查全部新增提交的标题和正文（含 merge）；首次发布不指定基点，检查全部已有提交。字符检查仅辅助人工英文和翻译审查。
