# Contribution rules / 贡献规则

[English](#english) · [中文](#中文)

## English

- Use `luky116 <luky116@skymythos.ai>` for author and committer, configured through repository-local `user.name` and `user.email`; verify both identities with `git var` before every commit. Use the `github-enterprises` SSH alias for this repository's remote.
- Write all source, configuration and script comments in English. Write complete commit messages in English.
- Maintain equivalent English and Simplified Chinese documentation with explicit language links or sections.
- Preserve `AGPL-3.0-only` and the unmodified `LICENSE`. Do not publish secrets, private endpoints, production identifiers or historical deployment data.
- Keep HTTP routes in `internal/server/http.go`, use the server → service → biz → data layers, and preserve workspace authorization and data isolation.
- Keep `migrations/001_schema.sql` authoritative. Compose dependencies explicitly; do not add a dependency injection framework.
- Before publication run `python3 tools/check_open_source.py --base-ref <base-commit>`, `go vet ./...`, `go test ./...`, and `go build ./cmd/server`; verify `gofmt`. For the first commit use an all-zero base. Review prose and translation parity manually.
- Excluded orchestration and request-limiting features must not be reintroduced. Preserve monetary budgets and account security controls.
- Keep local handoffs and linked worktrees beneath `.handoff/` and `.worktree/`, excluded through `.git/info/exclude`.

## 中文

- Author 和 Committer 使用 `luky116 <luky116@skymythos.ai>`，通过仓库本地 `user.name` 与 `user.email` 配置；每次提交前用 `git var` 验证两个身份。本仓库远端使用 `github-enterprises` SSH 别名。
- 源码、配置和脚本中的所有注释使用英文；完整提交信息使用英文。
- 维护语义等价的英文与简体中文文档，提供明确的语言链接或章节。
- 保持 `AGPL-3.0-only` 与未修改的 `LICENSE`。不得发布密钥、私有端点、生产标识或历史部署数据。
- HTTP 路由放在 `internal/server/http.go`，遵循 server → service → biz → data 分层，保留 Workspace 授权和数据隔离。
- `migrations/001_schema.sql` 是 Schema 权威来源；依赖必须显式组装，不得添加依赖注入框架。
- 发布前执行 `python3 tools/check_open_source.py --base-ref <base-commit>`、`go vet ./...`、`go test ./...`、`go build ./cmd/server` 并验证 `gofmt`。首次提交使用全零 base；人工检查文案和翻译等价性。
- 不得重新引入已排除的编排与请求限流功能。保留金额预算和账号安全控制。
- 本地交接文档与 linked worktree 分别放在 `.handoff/` 和 `.worktree/` 下，通过 `.git/info/exclude` 排除。
