# Open-source constraints / 开源约束

## English

- When publication is requested on `main` and the task branch is no longer wanted, merge the complete change into `main`, verify the pushed remote commit, and remove the merged local and remote task branches.

- Open-source consumption accounting does not imply prepaid wallets, OAuth, MFA, notifications, or scheduled business jobs. Keep only explicitly requested capabilities; derive daily and monthly statements directly from exact usage facts and settle reports within their request transaction.

- Removing tenant identity requires migrating query enablement, cache keys, mutations and permission branches together. Never replace a tenant ID with an empty or fixed value in a compatibility view; verify real authenticated browser requests and rendered data after type checks.

- A single-Workspace open-source product should be modeled as one instance with multiple users. Do not retain tenant membership joins, Workspace selection adapters, or historical multi-Workspace adoption merely to reuse enterprise code. Preserve user and API key authorization, monetary budgets, and accounting relations explicitly.
- Keep tables only for the approved open-source product capabilities. Existing references in inherited code are deletion dependencies, not proof that a feature belongs in the product. Remove excluded content, discount and segmentation features across source, schema and tests; use one usage table when account tiers are not a product concept.
- After local acceptance, remove task-created test databases, accounts, Redis keys, credentials and background processes unless the user asks to keep the environment. Record cleanup evidence. Open-source schema review must check actual runtime dependencies and remove unused commercial definitions, not only UI entries.
- Verify commit identity and SSH authentication independently. This project routes GitHub access through `github-enterprises`; an absent remote is not permission to infer an owner or create a repository.
- This project uses `avatr-ai <avatr@skymythos.ai>` for Git author and committer identity. Load the project `.gitconfig` through the repository-local include and verify both effective identities before committing; global defaults are not authoritative for this project.
- Verify inherited rules individually: English comments, English commit subjects and bodies, bilingual documents and language links, local checks and CI. A check that omits commits does not cover the complete contract.
- Preserve the approved AGPL-3.0-only choice in package metadata, container notices and documents. Explain corresponding-source obligations without claiming that all independent customer software must be disclosed.

## 中文

- 用户要求发布到 `main` 且不再保留任务分支时，应将完整改动合并到 `main`、核验远端提交，并删除已合并的本地与远端任务分支。

- 开源消费记账不意味着需要充值钱包、OAuth、2FA、通知或定时业务任务。按用户明确范围保留能力；日/月账单直接来自精确消费事实，上报在请求事务内完成结算，不能为沿用企业实现保留已排除功能。

- 移除租户身份时，必须同时迁移查询启用条件、缓存键、写操作和权限分支；不能在兼容视图中把租户 ID 换为空值或固定值。类型检查之后，还要验证已登录浏览器实际发起请求并显示数据。

- 开源产品只有一个 Workspace 时，应按单实例、多用户建模，不因复用企业代码而保留多租户成员关联、Workspace 选择适配或历史多 Workspace 接管。必须明确保留用户与 API Key 权限、金额预算和账本业务关系。
- 只按已确认的开源产品能力保留表；继承代码仍有引用是需要清除的依赖，不是功能应该保留的理由。法律文档、资讯、公告、折扣等排除功能要从源码、schema 和测试一起删除；产品不区分个人/企业用量时统一用量表。

- 本地验收结束后，除非用户要求保留环境，应清理本任务创建的测试数据库、账号、Redis 数据、凭据与后台进程，并记录证据。开源审查必须核对 schema 与实际运行依赖，删除无用商业化定义，不能只移除界面入口。

- 2026-09-11 用户明确本产品尚未发布，逻辑模型重构不需要旧 ID 迁移、兼容别名或双轨读写。直接按新契约设计数据结构、接口及测试；不要把未发布项目套入存量生产系统兼容流程。这不构成删除本地数据或覆盖其他未提交工作的授权。

- 2026-09-11 用户确认 API Key 与逻辑模型的持续亲和性优先于实际请求量按权重均衡。首次请求必须在调用上游前建立共享黏性绑定，不能等成功后才写入；同一组合并发首次请求必须原子收敛到唯一绑定。权重只用于无有效绑定时的初次分配；故障迁移需要版本检查，防止旧请求完成后覆盖新绑定。

- 成员开通由管理员直接创建姓名、邮箱和初始密码，管理员交付凭据，员工登录后自己改密；不要用邀请、邮件注册或等待接受替代这一流程。只有登录的产品必须同时关闭公开注册及邀请开通旁路，并保留空库首次管理员初始化。

- 全局模型目录使用“价格”，不要把内部员工定价术语暴露到界面。参考目录布局时保留筛选、搜索与分列价格，管理员通过添加按钮和抽屉管理；同行操作统一控件高度并垂直居中，不能混用未对齐的裸链接和按钮。

- 供应商管理只配置标识、名称、各协议 Base URL、API Key 与余额；不要让用户重复选择协议类型、勾选允许协议或填写重复名称。协议能力来自已配置地址和模型绑定，实际请求必须选择对应地址。

- 用户说“只有登录，没有注册”是在限定产品入口，不能当成缺失注册功能。首次管理员初始化不等于公开注册；登录页的注册标签、底部创建账户入口、页面标题和后端自主注册能力必须按同一约束审查。

- 仅提供登录入口时，必须验收空数据库首次启动：无用户应自动进入管理员初始化；初始化成功后回到登录，服务器原子关闭初始化，刷新或直接访问也不能重新开放。

- 接口健康必须支持 API Key 与完整调用模型 ID 的组合筛选；所有指标、趋势和供应商汇总使用同一筛选范围，API Key 只展示归属和脱敏标识。

- 不支持 RPM、TPM、并发限流不代表不展示这些指标；运行观测保留在接口健康，移除的仅是限额配置和拦截逻辑。Token 分类趋势也属于健康监控能力。

- 全局模型目录面向调用：以完整调用 ID 为主，保持单行；采购成本与上游配置只在供应商管理中呈现。供应商属于平台管理，不放在接入管理分组。

- 参照企业界面时必须按开源能力删减：当前开源只管理金额额度，不提供 RPM、TPM 或并发管理；团队使用流程必须包含明确的成员管理入口，不能以密钥列表替代成员管理。

- 供应商接入模型与全局调用目录需要独立入口。2026-09-11 用户修订：对外模型 ID 是不含供应商标识的稳定逻辑模型 ID，通过独立绑定关联供应商与上游模型 ID；同一逻辑模型可有多个供应商。不能仅凭上游同名自动合并，必须核对模型版本和能力。路由设计需同时覆盖 API Key 与逻辑模型亲和性、多供应商切换、流式响应边界及逐次采购结算。
- 2026-09-11 用户明确供应商平等，使用权重均衡分配，不采用默认主备；故障兜底在剩余可用供应绑定中按权重从高到低尝试。权重建议归属逻辑模型与供应商的绑定。保留 API Key 与模型亲和性时，必须说明权重控制新绑定分配，不能承诺请求数严格按比例；不把供应商切换扩展为未经授权的模型降级。

- 当用户要求参照现有产品体验时，先登录指定页面核对实际导航、布局与详情交互，再结合新需求修改原型；源码分析和通用管理台设计不能替代真实页面体验。
- 分别验证提交身份和 SSH 认证账号。本项目通过 `github-enterprises` 连接 GitHub；远端为空时不能推断 owner 或擅自创建仓库。
- 本项目 Git Author 与 Committer 固定使用 `avatr-ai <avatr@skymythos.ai>`。通过仓库本地 include 加载项目 `.gitconfig`，提交前核验两项实际身份；不能直接沿用全局默认身份。
- 逐项验证继承规则：英文注释、英文 commit 标题与正文、双语文档及语言入口、本地检查和 CI；遗漏 commit 的检查器不能代表约束完整覆盖。
- 将已确认的 AGPL-3.0-only 同步到包声明、容器许可声明和文档；准确说明对应源码义务，不宣称客户所有独立软件都必须公开。
