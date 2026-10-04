# Contributing / 贡献指南

[English](#english) · [中文](#中文)

## English

This project uses **AGPL-3.0-only**. Read [AGENTS.md](AGENTS.md) before changing code. Keep changes focused, preserve workspace isolation, and add tests for changed business behavior. Run `make check`, `make build`, and verify `gofmt -l cmd internal pkg` is empty. Schema changes must pass `make migrate` against a fresh local database.

All code comments and full commit messages must be English. Documentation must be equivalent in English and Simplified Chinese. The automated checker detects some violations but does not replace human review. Do not include credentials, private deployment files or operational history.

The repository does not ship Git configuration. Access GitHub over HTTPS or `git@github.com:` SSH URLs, and configure your author and committer identity with repository-local `user.name` and `user.email`. Verify `git var GIT_AUTHOR_IDENT` and `git var GIT_COMMITTER_IDENT` before committing. Commit identity and the account authenticated with GitHub are separate settings; verify both before publishing, and set `origin` only to the confirmed target repository. Before pushing, run `python3 tools/check_open_source.py --base-ref <base-commit>` to inspect every introduced commit. Use `0000000000000000000000000000000000000000` for an initial publication.

## 中文

本项目采用 **AGPL-3.0-only**。修改前阅读 [AGENTS.md](AGENTS.md)，保持改动聚焦、保留 Workspace 隔离，并为变更的业务行为添加测试。运行 `make check`、`make build`，确认 `gofmt -l cmd internal pkg` 没有输出。Schema 修改须在全新本地数据库上通过 `make migrate`。

所有代码注释和完整提交信息使用英文。文档须保持英文和简体中文语义等价。自动检查只能发现部分违规，不能替代人工审查。不得包含凭据、私有部署文件或操作历史。

仓库不附带 Git 配置。通过 HTTPS 或 `git@github.com:` SSH 地址访问 GitHub，并用仓库本地 `user.name` 与 `user.email` 配置 Author 和 Committer 身份，提交前验证 `git var GIT_AUTHOR_IDENT` 与 `git var GIT_COMMITTER_IDENT`。提交身份与 GitHub 认证账号属于两项独立配置，发布前须分别核验；`origin` 仅指向已确认的目标仓库。推送前运行 `python3 tools/check_open_source.py --base-ref <base-commit>`，检查所有新增提交。首次发布使用 `0000000000000000000000000000000000000000`。
