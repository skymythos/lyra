# AI Gateway contribution rules

[English](#english) · [中文](#中文)

## English

- Product commands run from the repository root. Rust code belongs in `gateway/`; Go code and its embedded console belong in `control-plane/` and `control-plane/console/`. Keep the root Cargo lockfile and release profile. Use `make build`, `make verify`, and `make up` for the complete product.

- Use `avatr-ai <avatr@skymythos.ai>` as both author and committer. Load the project `.gitconfig` through repository-local `include.path`, and verify `git var GIT_AUTHOR_IDENT` and `git var GIT_COMMITTER_IDENT` before every commit.
- Use the local SSH alias `github-enterprises` for this project's GitHub remotes. Confirm the intended repository before configuring `origin`.

- Write all code comments in English, including comments in scripts,
  configuration, templates, and documentation examples.
- Keep published documentation equivalent in English and Simplified Chinese.
  `README.md` and `README.zh-CN.md` are paired documents; bilingual documents
  must retain explicit English and Chinese sections.
- Use English for every Git commit subject and body.
- Do not commit secrets, private URLs, account identifiers, historical
  deployment details, or environment-specific production claims.
- Validate changed code and documentation locally. Run
  `python3 tools/check_open_source.py` and the relevant Rust formatting, lint,
  and test commands before opening a pull request.
- The check script supports review but cannot establish prose quality or
  translation equivalence; review both language versions before publishing.
- Keep `AGPL-3.0-only` consistent with the unmodified `LICENSE`; consult [LICENSING.md](LICENSING.md) when packaging or publishing.
- Before pushing, run `python3 tools/check_open_source.py --base-ref <base-commit>` for every introduced commit, including merge messages. Review English prose and translation equivalence manually.

## 中文

- 产品命令在仓库根目录执行。Rust 代码归属 `gateway/`，Go 代码及其内嵌控制台归属 `control-plane/` 和 `control-plane/console/`。保留根 Cargo 锁文件和 release profile；通过 `make build`、`make verify` 和 `make up` 操作完整产品。

- Author 和 Committer 均使用 `avatr-ai <avatr@skymythos.ai>`。通过仓库本地 `include.path` 加载项目 `.gitconfig`，每次提交前使用 `git var GIT_AUTHOR_IDENT` 与 `git var GIT_COMMITTER_IDENT` 核验。
- 本项目 GitHub 远端使用本机 SSH 别名 `github-enterprises`；配置 `origin` 前须明确目标仓库。

- 所有代码注释必须使用英文，包括脚本、配置、模板和文档示例中的注释。
- 对外文档须保持英文和简体中文语义等价。`README.md` 与 `README.zh-CN.md` 是成对文档；同一文件中的双语文档必须保留明确的英文和中文章节。
- 每条 Git commit 的标题和正文都使用英文。
- 不要提交 secret、私有 URL、账号标识、历史部署细节或依赖特定环境的生产声明。
- 在本地验证改动的代码和文档。提交 Pull Request 前执行 `python3 tools/check_open_source.py` 以及相关 Rust 格式化、lint 和测试命令。
- 检查脚本仅辅助审查，不能证明文案质量或翻译等价；发布前请人工审查两个语言版本。
- 保持 `AGPL-3.0-only` 与未修改的 `LICENSE` 一致；打包或发布时查阅 [LICENSING.md](LICENSING.md)。
- 推送前执行 `python3 tools/check_open_source.py --base-ref <base-commit>`，检查全部新增提交及 merge 信息，并人工审查英文文案和翻译等价性。
