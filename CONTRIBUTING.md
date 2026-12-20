# Contributing

[English](#english) · [中文](#中文)

## English

Thank you for contributing to Lyra. Before opening a pull request, read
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

- Use Rust 1.94.0 from `rust-toolchain.toml`, Go 1.26.10 and Node.js 24+.
- Run product commands from the repository root; the console belongs to `control-plane/console/`.
- Keep code comments in English.
- Update English and Simplified Chinese documentation together. Paired README
  files must keep visible links to one another; bilingual documents must retain
  both language sections.
- Keep user guides in the [Lyra documentation](https://skymythos.ai/docs/lyra/).
  Keep versioned contracts, release notes and task records in the repository
  [knowledge base](context-kg/index.md#english). Update indexes and incoming
  links when adding or moving a page.
- Do not add private endpoints, credentials, account identifiers, deployment
  records, or environment-specific production claims.
- Do not infer a production deployment from a successful build, health check,
  or unit test.

Run the applicable checks before opening a pull request:

```bash
make build
make verify
python3 tools/check_open_source.py
```

Integration tests require Docker. Describe any omitted check and its reason in
the pull request. Use English commit subjects and bodies.

### Coverage

Run `make coverage` from the repository root with Docker running, the
`llvm-tools-preview` component installed for the pinned Rust toolchain,
and `cargo-llvm-cov` 0.9.4 on your path. This writes four reports to
`target/coverage/reports/` without uploading them. Rust runs with all features and counts inline test code in source files.
Go measures statements, and the console includes untested TypeScript files.
The separate Coverage workflow uploads the reports to Codecov. Coverage
percentages do not block merges or releases.

### Source installation

To run the product from source, install Git, Docker with Compose v2.20 or
later, Make, Python 3.11+ and PyYAML 6. The first start builds the application
images inside containers. Start with a fresh checkout.

```sh
git clone https://github.com/skymythos/lyra.git
cd lyra
make up
make smoke
```

`make up` prepares `.local/deployment/current/`, builds the images and starts
the services. `make smoke` checks the listeners, embedded console assets and
unauthenticated rejection without calling a model provider. Use `make status`,
`make logs` and `make down` to inspect or stop the source deployment. `make down` retains
named volumes. For first use, see the [Lyra quick start](https://skymythos.ai/docs/lyra/quick-start/).

### Repository and native development

Product commands run from the repository root. `gateway/` contains the Rust
gateway, `crates/lyra-engine/` its orchestration library, `control-plane/` the
Go server and `control-plane/console/` its embedded React console. `deploy/`
contains deployment files, `scripts/` contains development tools, and
`tools/mock-llm-provider/` contains a local protocol test upstream. The root
`Cargo.toml` and lockfile define the Rust workspace and release profile.

For native builds, also install a native C toolchain and CMake. The standalone
legacy outbox converter additionally requires C++20 and Clang/libclang. Docker
provides dependencies and container-backed tests. `make build` itself does
not need Docker.

```sh
make doctor
make build
make dev
```

`make build` compiles the console and embeds it in `control-plane/bin/server`,
then builds `target/debug/tclaw-gateway` and the Rust test tools. `make release`
builds the optimized gateway. `make dev` runs PostgreSQL and Redis in
containers, with the Go server, Rust data plane and Vite on the host. Vite
serves <http://127.0.0.1:5173> and proxies API calls to the Go server. Ctrl-C
stops the development processes but leaves the dependency containers running.
Stop the full container deployment before native development to free ports.

Use `make dev-control-plane`, `make dev-gateway`,
`python3 scripts/dev.py lyra-engine` or `make dev-console` for individual components. Go and Rust
changes require a process restart. Vite reloads frontend changes. Configure
native ports in `.local/deployment/current/native/` and Compose bindings in
`compose/settings.yaml`. Separate checkouts need distinct Compose project names
and host ports. See the [gateway](gateway/README.md), [control plane](control-plane/README.md),
[Engine](crates/lyra-engine/README.md) and [mock upstream](tools/mock-llm-provider/README.md)
guides, and the [gateway build and storage guide](context-kg/technical/operations/gateway-build-storage.md#english).

### License

Contributions to this project are provided under `AGPL-3.0-only`. Preserve the
unmodified [LICENSE](LICENSE); see [LICENSING.md](LICENSING.md) for source-offer obligations.

Before pushing, run `python3 tools/check_open_source.py --base-ref <base-commit>`
to check every introduced commit subject and body, including merge commits.
For the first publication, run without a base to inspect all existing commits.
Character checks supplement manual English and translation review.

## 中文

感谢你为 Lyra 贡献代码。提交 Pull Request 前，请阅读 `AGENTS.md`，并让每项改动集中在一个可审查的问题上。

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

- 使用 `rust-toolchain.toml` 中的 Rust 1.94.0、Go 1.26.10 和 Node.js 24+。
- 在仓库根目录运行产品命令；控制台归属于 `control-plane/console/`。
- 代码注释使用英文。
- 同步更新英文和简体中文文档。成对的 README 必须保留彼此可见的链接；同一文件中的双语文档必须保留两个语言章节。
- 用户指南统一维护在 [Lyra 官方文档](https://skymythos.ai/zh/docs/lyra/)。版本相关的接口契约、发布说明和任务记录归入仓库[知识库](context-kg/index.md#中文)。新增或移动页面时，同步更新索引和引用链接。
- 不要添加私有端点、凭证、账号标识、部署记录或依赖特定环境的生产声明。
- 不要把构建成功、健康检查成功或单元测试成功推断为已完成生产部署。

提交 Pull Request 前执行适用的检查：

```bash
make build
make verify
python3 tools/check_open_source.py
```

集成测试需要 Docker。请在 Pull Request 中说明未执行的检查及原因。commit 标题和正文使用英文。

### 覆盖率

启动 Docker，为仓库指定的 Rust 工具链安装 `llvm-tools-preview`，确保能在命令行运行
`cargo-llvm-cov` 0.9.4，再从仓库根目录执行 `make coverage`。四份报告会写入
`target/coverage/reports/`，本地命令不会上传报告。Rust 启用全部特性，统计包含源码文件内的内联测试。
Go 按语句统计，控制台计入未执行的 TypeScript 源文件。独立的 Coverage 工作流将报告上传至 Codecov。
覆盖率数值不影响合并或发布。

### 源码安装

从源码运行产品需要 Git、Docker 和 Compose v2.20 或更高版本、Make、Python 3.11+ 和 PyYAML 6。首次启动会在容器中构建应用镜像。按以下步骤获取源码并启动。

```sh
git clone https://github.com/skymythos/lyra.git
cd lyra
make up
make smoke
```

`make up` 准备 `.local/deployment/current/`、构建镜像并启动服务。`make smoke` 检查监听器、内嵌控制台资源和未鉴权拒绝，不调用模型供应商。使用 `make status`、`make logs` 和 `make down` 查看或停止源码部署。`make down` 会保留命名卷。首次使用步骤见官网的 [Lyra 快速上手](https://skymythos.ai/zh/docs/lyra/quick-start/)。

### 仓库与本地开发

产品命令在仓库根目录执行。`gateway/` 存放 Rust 网关，`crates/lyra-engine/` 存放编排库，`control-plane/` 存放 Go 服务，`control-plane/console/` 存放其内嵌 React 控制台。`deploy/` 存放部署文件，`scripts/` 存放开发工具，`tools/mock-llm-provider/` 存放本地协议测试上游。根目录的 `Cargo.toml` 和锁文件定义 Rust workspace 与 release profile。

本地构建还需原生 C 工具链和 CMake。独立的旧版 outbox 转换工具还需 C++20 和 Clang/libclang。Docker 用于依赖服务和容器测试，`make build` 本身不需要 Docker。

```sh
make doctor
make build
make dev
```

`make build` 先编译控制台并嵌入 `control-plane/bin/server`，再构建 `target/debug/tclaw-gateway` 和 Rust 测试工具。`make release` 构建优化版网关。`make dev` 在容器中运行 PostgreSQL 和 Redis，在宿主机运行 Go 服务、Rust 数据面和 Vite。Vite 使用 <http://127.0.0.1:5173> 并将 API 请求代理到 Go 服务。Ctrl-C 停止开发进程，但保留依赖容器。进行本地开发前先停止完整容器部署，释放端口。

使用 `make dev-control-plane`、`make dev-gateway`、`python3 scripts/dev.py lyra-engine` 或 `make dev-console` 启动单个组件。Go 和 Rust 改动需要重启进程，Vite 会重新加载前端。原生端口在 `.local/deployment/current/native/` 中配置，Compose 绑定在 `compose/settings.yaml` 中配置。不同工作副本需要使用不同的 Compose 项目名和宿主端口。更多信息见 [Gateway](gateway/README.zh-CN.md)、[控制面](control-plane/README.zh-CN.md)、[Engine](crates/lyra-engine/README.zh-CN.md)、[模拟上游](tools/mock-llm-provider/README.md)和[网关构建与存储](context-kg/technical/operations/gateway-build-storage.md#中文)。

### 许可证

本项目贡献采用 `AGPL-3.0-only`。保留未修改的 [LICENSE](LICENSE)；源码提供义务见 [LICENSING.md](LICENSING.md)。

推送前执行 `python3 tools/check_open_source.py --base-ref <base-commit>`，检查全部新增提交的标题和正文（含 merge）；首次发布不指定基点，检查全部已有提交。字符检查仅辅助人工英文和翻译审查。
