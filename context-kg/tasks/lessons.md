# Open-source constraints / 开源约束

## English
- Verify commit identity and SSH authentication independently. This project routes GitHub access through `github-enterprises`; an absent remote is not permission to infer an owner or create a repository.
- This project uses `avatr-ai <avatr@skymythos.ai>` for Git author and committer identity. Load the project `.gitconfig` through the repository-local include and verify both effective identities before committing; global defaults are not authoritative for this project.
- Verify inherited rules individually: English comments, English commit subjects and bodies, bilingual documents and language links, local checks and CI. A check that omits commits does not cover the complete contract.
- Preserve the approved AGPL-3.0-only choice in package metadata, container notices and documents. Explain corresponding-source obligations without claiming that all independent customer software must be disclosed.

## 中文
- 分别验证提交身份和 SSH 认证账号。本项目通过 `github-enterprises` 连接 GitHub；远端为空时不能推断 owner 或擅自创建仓库。
- 本项目 Git Author 与 Committer 固定使用 `avatr-ai <avatr@skymythos.ai>`。通过仓库本地 include 加载项目 `.gitconfig`，提交前核验两项实际身份；不能直接沿用全局默认身份。
- 逐项验证继承规则：英文注释、英文 commit 标题与正文、双语文档及语言入口、本地检查和 CI；遗漏 commit 的检查器不能代表约束完整覆盖。
- 将已确认的 AGPL-3.0-only 同步到包声明、容器许可声明和文档；准确说明对应源码义务，不宣称客户所有独立软件都必须公开。
