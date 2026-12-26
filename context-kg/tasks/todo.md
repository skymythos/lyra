---
type: Task Plan
title: Lyra tasks and reviews / Lyra 任务与验收
description: Implementation plans, progress and verification history / 实现计划、进度与验证记录。
tags: [tasks, review]
---

# Lyra tasks and reviews / Lyra 任务与验收

## Composition output limits / 组合模型输出上限

### English

- [x] Use the same output limits for composition calls with and without tools. Accept legacy candidate limits without applying them.
- [x] Verify requests at the test supplier in both deployment layouts. The two models used their individual limits of 8192 and 4096 when the caller omitted the limit. Both received 3072 when specified.
- [x] Compare captured requests with reservation records in one live execution with tools. Both candidates and the synthesizer preserved the requested 4096.

### 中文

- [x] 带工具和不带工具的组合请求遵循同一输出上限规则。兼容旧配置，停用额外的候选上限。
- [x] 在两种部署模式下核对测试供应商收到的请求。调用方未设置上限时，两个模型分别使用各自的 8192 和 4096。指定 3072 时，两者均收到 3072。
- [x] 在一次带工具的真实调用中比对请求快照和预留记录。两个候选模型和合成模型均保留了调用方指定的 4096。

## Composition call content / 组合调用内容

### English

- [x] Record the sanitized request and public answer of each successful composition call with an opt-in Redis TTL. Keep ordinary logs and billing independent.
- [x] Show scoped input, output, candidate sources and billing in the execution drawer. Verify disabled, expired and unavailable snapshots and compare a live synthesis request against its candidates.
- [x] Fail empty or whitespace-only candidates before counting successful attempts or collecting citations. Keep usage and send only valid answers to synthesis. Preserve native tool calls that have no accompanying text.
- [x] Use the Lyra attempt status in request details. Keep successful candidates inspectable on the timeline when synthesis fails.
- Regression tests covered mixed and all-empty candidates, search replacement, research retries, empty synthesis and tool calls. In a live run, both candidate answers matched the synthesis input in order and in full. The final answer matched the client response. All three calls settled without a duplicate parent charge.

### 中文

- [x] 按需启用 Redis 限时记录，保存每个成功组合子调用脱敏后的请求和公开回答，普通日志和计费保持独立。
- [x] 在执行抽屉中按权限展示输入、输出、候选来源和计费，验证关闭、过期与存储不可用场景，并比对一次真实合成请求和候选回答。
- [x] 在统计成功次数和收集引用之前，将空回答和纯空白候选判为失败。保留实际用量，只把有效回答传给合成模型。保留没有附带文本的原生工具调用。
- [x] 请求详情展示 Lyra 子调用状态。合成失败时，仍可在时间线查看成功候选的输入和输出。
- 回归测试覆盖部分或全部候选为空、搜索补位、研究重试、合成空回答和工具调用。实调中，两条候选回答与合成输入的内容和顺序完全一致，最终回答与客户端收到的结果一致。三笔子调用均已结算，父请求未重复扣费。

## Coverage baseline / 覆盖率基线

### English

- [x] Keep the required CI check distinct from the release check.
- [x] Collect separate Gateway, Engine, control plane and console reports without enforcing coverage thresholds.
- [x] Review the repository-relative paths and reject missing or empty reports in the coverage workflow.

### 中文

- [x] 区分合并必需的 CI 检查与发布检查。
- [x] 分别采集 Gateway、Engine、控制面和控制台报告，不设覆盖率门槛。
- [x] 核对仓库相对路径，并在覆盖率工作流中拒绝缺失或空白的报告。

## Code quality findings / 代码质量检查

### English

- [x] Review all 14 warnings and 8 notes. Keep the production console on the real supply API and let browser fixtures select mock data at build time.
- [x] Verify both supply data paths and legacy pricing in the browser. Confirm that the PostgreSQL health check and migration fixture still pass each command as one argument.
- [x] Exercise process exit races and client disconnects. Confirm that unrelated failures remain visible.

### 中文

- [x] 逐一核对 14 条警告和 8 条提示。生产控制台使用真实供应 API，浏览器测试在构建时选择是否使用模拟数据。
- [x] 在浏览器中验证两种数据路径和旧版计价兼容性。确认 PostgreSQL 健康检查和迁移测试仍将每条命令作为单个参数传递。
- [x] 模拟进程退出竞态和客户端断连，确认其他错误仍能暴露。

## Alpha releases / Alpha 预发布

### English

- [x] Align the Rust packages, console and Helm chart with the Alpha version.
- [x] Validate stable and Alpha tags and direct installers to the releases list.
- [ ] Verify the published archives and both architectures before retiring previous versions.

### 中文

- [x] 统一 Rust 软件包、控制台与 Helm Chart 的 Alpha 版本。
- [x] 校验正式版和 Alpha 标签，将安装入口指向发布列表。
- [ ] 在移除旧版本前验证新发布的安装包和两种架构的镜像。

## Kubernetes installation and first request / Kubernetes 安装与首次调用

### English

- [x] Document the Helm installation path and distinguish Chat from gateway billing.
- [x] Check PostgreSQL readiness before launching the migration session. Never replay migration SQL.
- [x] Verify isolated Compose and Helm installs, provider routing and usage with a local test provider.

### 中文

- [x] 说明 Helm 安装步骤以及控制台试聊与网关计费的区别。
- [x] 启动迁移会话前检查 PostgreSQL 就绪状态，不重放迁移 SQL。
- [x] 用本地测试供应商验证隔离的 Compose 和 Helm 安装、请求路由与用量记录。

## Docker Compose releases / Docker Compose 版本交付

### English

- [x] Separate the first model request and self-hosting paths from developer instructions.
- [x] Package three layouts with pinned application images and persistent credentials.
- [x] Gate releases on main CI, anonymous pulls, clean installs and restart checks.

### 中文

- [x] 分开介绍首次调用、自托管安装与开发流程。
- [x] 为三种布局提供固定应用镜像并保留凭据的安装包。
- [x] 发布前检查主分支 CI、匿名拉取、全新安装和重启。

## Tool turns and supply outcomes / 工具续轮与供应商结果

### English

- [x] Preserve compatible effort and final output constraints across tool calls.
- [x] Limit tool candidate output without changing the final answer budget.
- [x] Verify incomplete native deliveries, metering evidence and isolated clients.

### 中文

- [x] 工具调用和续轮保留可转换的强度与最终输出约束。
- [x] 限制工具候选输出，保留最终回答预算。
- [x] 验证原生交付中断、计量证据和隔离客户端。

## Structured output and reasoning / 结构化输出与思考参数

### English

- [x] Preserve portable effort and structured output constraints across conversions.
- [x] Separate candidate data from the final schema in Lyra synthesis.
- [x] Verify JSON, SSE, CLI use and settlement evidence.

The portable effort and schema cases passed over JSON and SSE. The original single-field example and intentional JSON-in-string output both passed. Candidate timeouts can still cause slower, degraded answers and leave upstream costs pending review.

### 中文

- [x] 在协议转换时保留可映射的思考强度和结构化输出约束。
- [x] 在 Lyra 综合阶段区分候选数据和最终输出结构。
- [x] 复测 JSON、SSE、CLI 和结算证据。

可转换的思考强度与 Schema 请求已通过 JSON 和 SSE 测试。原先出错的单字段样例和有意将 JSON 放进字符串的样例均通过。候选超时仍可能引起延迟、降级和上游费用待核。

## Dual-protocol agent compatibility / 双协议智能体兼容

### English

- [x] Check the native routes, client request shapes and session binding.
- [x] Adapt portable requests and preserve native composition tools for both APIs.
- [x] Verify real model traffic, CLI tool continuations and per-attempt settlement.

The core JSON and SSE scenarios and isolated CLI file reads passed for the tested routes. That round did not support cross-protocol reasoning controls. Structured output can match the schema but contain the wrong value. Some supplier calls still need billing review.

### 中文

- [x] 核对原生路由、客户端请求形态和会话绑定。
- [x] 适配可转换的请求，在两个编排入口保留原生工具。
- [x] 实测跨协议请求、CLI 工具续轮和各次底层调用的结算。

已测路由的核心 JSON、SSE 场景和隔离 CLI 文件读取通过。该轮尚未支持跨协议思考参数。结构化输出可能符合 Schema 但字段值有误，部分上游调用仍待核账。

## Protocol and settlement regression / 协议与结算回归

### English

- [x] Trace provider request IDs, catalog capabilities, HTTP body completion and malformed JSON errors.
- [x] Keep supplier IDs independent, constrain discovered protocols and correct delivery and error reporting.
- [x] Run isolated regressions and verify real streaming, non-streaming, CLI and settlement results.

Review covered replay after protocol revocation, response body completion, Messages input corrections and settlement evidence. The final run covered all 368 model, protocol and streaming combinations. Two Chat responses included extra text. The isolated CLI profiles passed. Earlier cases with missing supplier evidence or cache pricing remain under review.

### 中文

- [x] 定位上游请求标识、目录能力、响应完成判定与非法 JSON 错误路径。
- [x] 分离供应商与网关标识，收窄已发现协议，修正交付记录及错误分类。
- [x] 执行隔离回归，核对真实流式、非流式、CLI 与结算结果。

复核覆盖协议撤销后的重放、响应体完成判定、Messages 输入量更正和结算证据。最终回归覆盖模型、协议及流式模式的全部 368 个组合。两次 Chat 响应包含额外文本。隔离 CLI 配置验证通过。此前缺少供应商证据或缓存写入价格的请求仍待核对。

## Console chat controls / 对话设置与附件

### English

- [x] Trace the local history, provider selection and chat request formats.
- [x] Connect per-conversation reasoning, model capabilities, attachments and message history.
- [x] Check request payloads, responsive layout and failure recovery with isolated fixtures.

Review covered channel-specific protocols, request size limits, cancellation, IndexedDB restoration and model changes. Console tests and build, Go tests, vet and build passed. Browser checks used simulated responses. Live E2E awaits configuration.

### 中文

- [x] 核对本地历史、供应商选择及聊天接口。
- [x] 接入会话思考强度、模型能力、文件选择与历史上下文。
- [x] 用隔离夹具检查请求、响应式布局及异常恢复。

复核覆盖渠道协议差异、请求体大小限制、取消生成、IndexedDB 恢复和切换模型。控制台测试与构建、Go 测试、vet 和构建均通过。浏览器检查使用模拟响应，真实业务 E2E 待配置后进行。

## File-based startup and execution safety / 文件启动与执行可靠性

### English

- [x] Identify existing deployment, configuration sources and release constraints.
- [x] Cover quota cancellation, stream termination and execution state lifetimes.
- [x] Implement file-only startup for both services and support the three Rust modes.
- [x] Test unit, build and deployment contracts. Defer end-to-end tests until configuration is confirmed.

Review covered configuration validation for all layouts, permit cancellation, member updates, stale routing assignments, isolated database and Redis checks, plus image builds. Live traffic, dashboard import, billing reconciliation and performance comparison remain pending.

### 中文

- [x] 核实当前部署、配置来源及发布约束。
- [x] 覆盖许可取消、流式终态及执行状态生命周期。
- [x] 两端按文件启动，Rust 支持三种模式。
- [x] 验证单元、构建与部署契约。完成配置并确认后再执行端到端验证。

复核覆盖三种布局的文件校验、许可取消、成员写入、过期路由版本、隔离数据库与 Redis 测试及镜像构建。真实调用、面板导入、账务核对和性能对比仍待验收。

## OrbStack isolated MaaS deployment / OrbStack 独立 MaaS 部署 · 2026-10-30

### English

Deploy the current open-source source snapshot to namespace `maas-oss` on context `orbstack`. Preserve existing workspace changes and other namespaces. Use independent PostgreSQL, Redis, secrets and persistent volumes. No commit, remote push or real provider calls.

- [x] Inspect deployment inputs, first-run flow and target cluster.
- [x] Build task-owned ARM64 images from a fixed source snapshot.
- [x] Initialize a fresh database and deploy the isolated workloads.
- [x] Verify readiness, console assets, authentication and resource isolation.

### 中文

将当前开源代码快照部署到 `orbstack` 的 `maas-oss` namespace；保留工作区已有改动及其他 namespace。数据库、Redis、密钥和持久卷独立。不提交、不推送、不调用真实供应商。

- [x] 检查部署输入、首次初始化流程和目标集群。
- [x] 从固定源码快照构建本任务 ARM64 镜像。
- [x] 初始化新数据库并部署隔离工作负载。
- [x] 验证就绪、控制台资源、认证与资源隔离。

### Review / 验证结果

The control plane, Gateway, PostgreSQL and Redis are Ready in `maas-oss`; three independent PVCs are Bound. Application images use immutable digests. The deployment uses NodePort 31888/31880 without changing the existing shared Gateway. The empty database contains 30 tables and no users; the first-administrator form renders in the browser. Listener, SPA assets/routes, unauthenticated rejection, Redis, persistent outbox and authenticated callback capability checks passed. Other namespaces' Deployment/StatefulSet/DaemonSet/Service/ConfigMap/Secret/PVC/Gateway/HTTPRoute specifications and existing tracked source/staging match the baseline. No real provider inference, account creation, Git commit or remote Git push was performed.

控制面、Gateway、PostgreSQL 与 Redis 在 `maas-oss` 全部就绪，三个独立 PVC 已绑定；应用镜像使用固定 digest。通过 NodePort 31888/31880 访问，未修改现有共享 Gateway。空库包含 30 张表且无用户，浏览器已展示首个管理员初始化表单。监听器、SPA 资源与路由、匿名拒绝、Redis、持久 outbox 及认证回调能力验证通过。其他 namespace 的上述资源配置、已有受跟踪源码及暂存区与基线一致。未调用真实供应商、创建账号、提交或远程推送 Git。

Build adaptation: dependency downloads timed out in the original image build. The control plane was built from the fixed snapshot through the root Make target using Go 1.27.1 with GOOS=linux/GOARCH=arm64/CGO_ENABLED=0, then packaged with the repository runtime stage. Gateway used the repository Dockerfile with a local read-only registry cache mounted into its offline cook/build steps. Repository Dockerfiles were preserved. Local evidence and matching source archive are under `.local/orbstack-maas-oss-20261030/`.

构建调整：原始镜像构建的依赖下载超时；控制面从固定快照经根 Make 入口使用 Go 1.27.1 交叉编译 Linux ARM64，再按仓库运行时阶段打包。Gateway 在原 Dockerfile 的离线 cook/build 步骤只读挂载本机依赖缓存。仓库 Dockerfile 保持原样。本地证据和对应源码归档位于 `.local/orbstack-maas-oss-20261030/`。

Current changes pass the open-source checker with `--base-ref HEAD`. Its default historical check reports an existing non-English commit `fa6b38bd2948568f4baee418eba0f2938ca068a9`; no history was rewritten. Full unit/lint suites and real provider business acceptance were not run for this deployment-only task.

当前改动通过 `--base-ref HEAD` 开源检查。默认历史检查报告既有提交 `fa6b38bd2948568f4baee418eba0f2938ca068a9` 的英文文案不合规，未改写历史。本次仅部署，未重跑全量单测/lint，也未执行真实供应商业务验收。

### Local domain follow-up / 本地域名调整

- [x] Configure `maas-oss.localhost` for the console and its `/v1` API entry; preserve the existing shared Gateway and routes.
- [x] Persist the named backend ReferenceGrant, CORS origin and domain routing manifests; verify real HTTP responses and the browser page.
- [x] 将控制台域名设为 `maas-oss.localhost`，API 使用同域名 `/v1`；保留现有共享 Gateway 与既有路由。
- [x] 持久化指定后端的 ReferenceGrant、CORS 与域名路由清单，并验证实际 HTTP 请求和浏览器页面。

Review: one HTTPRoute was added in the existing ingress namespace `tidemind`, with a named-Service ReferenceGrant in `maas-oss`; all application and datastore workloads remain in `maas-oss`. CORS permits the requested origin. The route is Accepted with ResolvedRefs, health and nine console assets return 200, unauthenticated console/API calls return 401, and CORS preflight returns 204. SPA deep links and the rendered first-administrator page pass. Existing Gateway and HTTPRoute specifications remain unchanged. Local evidence also records unrelated concurrent Fusion release changes; these are not part of this operation.

验证：在既有入口 namespace `tidemind` 新增一条 HTTPRoute，`maas-oss` 内添加限定公开 Service 名称的 ReferenceGrant；应用和数据库工作负载仍在 `maas-oss`。CORS 已允许指定 Origin。路由 Accepted/ResolvedRefs、健康及九个控制台资源 200、控制台/API 未认证请求 401、CORS 预检 204 均通过；SPA 深链和首个管理员页面实际渲染正常。既有 Gateway 和 HTTPRoute 规格保持不变。本地证据另记录了无关的并行 Fusion 发布变化，不属于本操作。

## Console audit and polish / 控制台全页面审计与精修

### English

Scope: audit and refine all existing console pages, sign-in and setup. Preserve the current brand, product copy, roles and authorization. Preserve the untracked PRODUCT.md and Impeccable configuration from initialization. Use isolated local services and synthetic data; do not call paid models, commit, push or deploy.

- [x] Inspect the routes, implementation and rendered desktop/mobile, light/dark baseline.
- [x] Record verified accessibility, performance, theme, responsive and implementation integrity findings.
- [x] Repair shared and page-specific defects and add regression coverage without redesigning the product.
- [x] Revisit every page, representative dialogs, member/admin access, keyboard and touch paths, languages and themes; run project checks and the detector.

Implementation integrity: **Pass** within the audited scope. The existing purple brand, information architecture and data-oriented layouts remain coherent. Findings: **P0 0 / P1 4 / P2 5 / P3 1**, all ten finding groups addressed. Scores are an engineering assessment, not a WCAG certification or performance benchmark.

| Dimension | Before / 4 | After / 4 | Evidence |
| --- | --- | --- | --- |
| Accessibility | 2 | 3 | Accessible field/dialog names, native actions, focus handling and contrast fixes; automated and keyboard checks below. |
| Performance | 2 | 3 | Hidden and reduced-motion auth canvases stop continuous drawing; existing route lazy loading retained. |
| Theming | 2 | 3 | Separate brand text and solid background tokens; verify light/dark rendered states. |
| Responsive | 3 | 3 | Desktop/tablet/mobile layouts and emulated touch pass; device and browser coverage remains bounded. |
| Implementation integrity | 2 | 3 | Repair inert selectors and history restoration; reduce decorative chrome without changing the product. |
| **Total** | **11/20 — Acceptable** | **15/20 — Good** | No claim of exhaustive browser, assistive technology or model acceptance. |

| Severity | Location | Verified impact and completed remedy | Standard / basis |
| --- | --- | --- | --- |
| P1 | `components/ui/forms.tsx`, `Field`, `Checkbox`, `Switch` | Anonymous toggles were not linked to their field labels. Link direct toggles, preserve explicit IDs and caller ARIA attributes, keep grouped controls independent, and forward both switch callbacks. | WCAG 1.3.1, 4.1.2 |
| P1 | `features/console/views/AuditView.tsx:684` | The detail dialog lacked its accessible title relationship. Use `DialogTitle`. | WCAG 4.1.2 |
| P1 | `styles/tokens.css`, brand text consumers, `styles/chat.css` user messages | Muted text, dark selected/link states and populated dark chat bubbles failed contrast. Use readable text tokens and a matched brand background/foreground pair; retain solid button backgrounds. | WCAG 1.4.3 |
| P1 | `features/console/views/ChatView.tsx:169` | Cancelled history restoration could permanently show an empty history. Retry cancelled reads and commit a complete result. Account changes invalidate old reads; late restoration retains the list without overriding a new user selection. | Observed history loss in production assets; async state integrity |
| P2 | `ChatView.tsx`, `AuditView.tsx`, `styles/chat.css` | Conversation actions and audit details lacked consistent native keyboard behavior. Use sibling native conversation/open-delete buttons and a native audit detail action. Hide the closed mobile sidebar from focus, manage open/close focus, and give mobile deletion a 44px target. | WCAG 2.1.1, 2.4.3, 2.4.7 |
| P2 | `ConsoleLayout.styles.css`, `AuditView.styles.css`, `LogsView.styles.css`, `LlmRequestDetailDrawer.styles.css` | Spaces before pseudo-classes made intended hover/focus selectors ineffective. Repair selectors and add explicit navigation focus treatment. | Keyboard focus visibility and intended interaction feedback |
| P2 | `SupplyView.tsx:2184`, `2255`, `2331` | Provider/protocol filters could lack a name while loading. Add localized explicit accessible labels. | WCAG 4.1.2 |
| P2 | `root.tsx:38` | An outer main landmark wrapped page-owned main landmarks. Remove the redundant wrapper. | HTML landmark semantics |
| P2 | `components/auth/SphereBackground.tsx:228` | The hidden mobile canvas continued scheduling animation. Gate drawing by viewport, visibility and live reduced-motion preference, with complete cleanup. | Reduced-motion preference and unnecessary background work |
| P3 | `styles/auth.css`, `pages/LoginPage.tsx`, `ConsoleLayout.styles.css` | Repeated grid decoration, heavy card shadow and an active-item stripe added visual noise. Simplify surfaces and move the unchanged brand label into its own header; preserve clear active navigation. | Impeccable integrity review |

Verification:

- Production assets, with 38 asset resources and no Vite source modules, were served locally against an isolated real control plane, PostgreSQL and Redis. Providers, models, users, balances, usage and chat messages were synthetic. No upstream inference was requested.
- The 14 admin page types are overview, API keys, providers, supply models, model catalog, chat, provider ledger, members, projects, health, call logs, audit, billing and profile. The matrix covers EN/ZH × light/dark × 1440px desktop, 1024px tablet and 390px mobile: **168 captures**, no document overflow, one main landmark per page, correct locale/theme and no captured page errors. All 12 chat captures were refreshed after the final chat fixes.
- The provider-specific model deep link, sign-in/setup states, provider dialog, audit detail and mobile log filters were inspected separately. Setup layout used a bootstrap-status fixture after initial real bootstrap; the final layout fixture did not submit setup again.
- **34 page/theme axe checks** across the 14 admin pages, login, setup and provider-model deep link have zero reported WCAG A/AA tag violations after targeted rechecks. This does not establish complete WCAG conformance.
- An independent member session visited all eight member pages. Admin navigation was absent, direct admin navigation returned to API keys, and the provider API returned the existing permission-denied envelope (`HTTP 200`, `code 40301`). Member UI made no provider/model management queries. Chromium touch emulation opened and closed the global and chat drawers.
- Label click and Space toggle the provider switch. Space opens audit details and conversations; dialog/sidebar close restores focus. Mobile conversation deletion is independent and 44×44px. A 1.2-second delayed IndexedDB read preserves a newly started chat while retaining history; normal reload restores messages. A 600px-high dialog and 200% CSS zoom remain usable without document overflow; CSS zoom is not browser zoom.
- In separate 300ms canvas samples: desktop 36 draws, hidden mobile 0, reduced motion 0, and motion resumed 37. These samples confirm scheduling behavior, not a performance benchmark.
- `CHECK_BASE_REF=HEAD make verify-control-plane` passed, including Go checks, frontend lint/typecheck/build and tests. The final frontend lint, typecheck, production build and **68 tests** passed again after the localized fixes. Three new server-rendered form contract tests cover label/ID association, grouped controls and caller ARIA preservation. `git diff --check` and the open-source checker passed. Independent read-only review found no blocking regression.

Detector disposition: one scan returned nine findings. Two current-page decorations were removed. The Markdown blockquote border remains as a semantic quote marker. Six findings concern unused legacy selectors in `globals.css` or unimported `token-factory.css`; no current route references those surfaces. These are explicit dispositions, not a claim of a zero-finding detector run. Future cleanup can remove the legacy styles as a separate task.

Evidence: local scripts and JSON results are in `.local/ui-polish-20261030/`; before/after captures are in `output/playwright/console-polish/`. Neither directory is published. The task-owned services, containers and browser were stopped; pre-existing services and initialization files were preserved. Physical devices, WebKit, screen readers, true browser zoom, live provider inference and production deployment were not tested. Keep the current route-based layouts, scoped authorization, local conversation storage and bilingual copy. For future UI changes, run `$impeccable audit`, address verified findings, then finish with `$impeccable polish`.

### 中文

范围：审计并精修全部现有控制台页面、登录和初始化页面，保留当前品牌、产品文案、角色和授权规则；保留初始化留下的未跟踪 PRODUCT.md 和 Impeccable 配置。使用隔离本地服务及合成数据，不调用付费模型，不提交、推送或部署。

- [x] 检查路由、实现，以及桌面/移动端、亮色/暗色渲染基线。
- [x] 记录已验证的无障碍、性能、主题、响应式和实现完整性问题。
- [x] 修复共享和页面局部缺陷，补充回归验证，不重设计产品。
- [x] 回访全部页面、代表弹窗、成员/管理员权限、键盘和触控路径、语言和主题，执行项目检查和检测器。

实现完整性：审计范围内**通过**。现有紫色品牌、信息架构和数据型布局保持一致。发现问题组：**P0 0 / P1 4 / P2 5 / P3 1**，共十组，均已处理。评分属于工程判断，不等于 WCAG 认证或性能基准。

| 维度 | 修复前 / 4 | 修复后 / 4 | 证据 |
| --- | --- | --- | --- |
| 无障碍 | 2 | 3 | 修复字段/弹窗命名、原生操作入口、焦点和对比度；自动与键盘检查见下文。 |
| 性能 | 2 | 3 | 隐藏或减少动态效果时，鉴权画布停止持续绘制；保留现有路由懒加载。 |
| 主题 | 2 | 3 | 分离品牌文字和实心背景 token，验证亮暗主题的实际状态。 |
| 响应式 | 3 | 3 | 桌面、平板、手机布局及模拟触控通过；设备与浏览器覆盖仍有限。 |
| 实现完整性 | 2 | 3 | 修复失效选择器和历史恢复，减少装饰，保留产品原貌。 |
| **总分** | **11/20 — Acceptable** | **15/20 — Good** | 不宣称完成所有浏览器、辅助技术或模型业务验收。 |

| 严重程度 | 位置 | 已验证影响与完成的修复 | 标准 / 依据 |
| --- | --- | --- | --- |
| P1 | `components/ui/forms.tsx` 的 `Field`、`Checkbox`、`Switch` | 无自身标签的开关未关联字段标签。关联直接子开关，保留显式 ID 和调用方 ARIA 属性，保持组合控件独立，并转发两种开关回调。 | WCAG 1.3.1、4.1.2 |
| P1 | `features/console/views/AuditView.tsx:684` | 详情弹窗缺少可访问标题关系，改用 `DialogTitle`。 | WCAG 4.1.2 |
| P1 | `styles/tokens.css`、品牌文字使用处、`styles/chat.css` 用户消息 | 次要文字、暗色选中/链接状态及有内容的暗色聊天气泡对比度不足。使用可读文字 token 与配对的品牌背景/前景，保留实心按钮背景。 | WCAG 1.4.3 |
| P1 | `features/console/views/ChatView.tsx:169` | 历史恢复被取消后可能永久显示空列表。允许被取消的读取重试，完整读取后统一提交；账户变化使旧读取失效，迟到的恢复仍填充列表，但不覆盖用户的新选择。 | 生产产物中复现的历史不可见问题；异步状态完整性 |
| P2 | `ChatView.tsx`、`AuditView.tsx`、`styles/chat.css` | 会话操作和审计详情缺少一致的原生键盘行为。使用并列原生打开/删除按钮和审计详情按钮；关闭的移动会话栏退出焦点路径，管理开关焦点，并将移动删除目标扩大至 44px。 | WCAG 2.1.1、2.4.3、2.4.7 |
| P2 | `ConsoleLayout.styles.css`、`AuditView.styles.css`、`LogsView.styles.css`、`LlmRequestDetailDrawer.styles.css` | 伪类前的空格使预期 hover/focus 选择器失效。修正选择器，补充明确的导航焦点样式。 | 键盘焦点可见性和预期交互反馈 |
| P2 | `SupplyView.tsx:2184`、`2255`、`2331` | 供应商/协议筛选器在加载时可能无名称，补充本地化可访问标签。 | WCAG 4.1.2 |
| P2 | `root.tsx:38` | 外层 main 包裹页面已有 main，移除冗余包装。 | HTML 地标语义 |
| P2 | `components/auth/SphereBackground.tsx:228` | 手机隐藏画布仍持续调度动画。按视口、页面可见性和动态变化的减少动态效果偏好控制绘制，并完整清理监听。 | 减少动态效果偏好及无效后台工作 |
| P3 | `styles/auth.css`、`pages/LoginPage.tsx`、`ConsoleLayout.styles.css` | 重复网格装饰、厚重卡片阴影和导航色条增加视觉噪声。简化表面，将不变的品牌名称移到独立页头，保留明确的导航选中状态。 | Impeccable 完整性审查 |

验证：

- 本地提供生产构建产物，观察到 38 个产物资源且无 Vite 源码模块，连接隔离的真实控制面、PostgreSQL 和 Redis。供应商、模型、用户、余额、用量和聊天消息均为合成数据，未发起上游推理。
- 14 类管理员页面为概览、API 密钥、供应商、供应模型、模型目录、对话、供应商账本、成员、项目、健康、调用日志、审计、用量账单和个人资料。覆盖中英文 × 亮暗主题 × 1440px 桌面、1024px 平板、390px 手机，共 **168 份截图**；无文档级横向溢出，每页一个 main，语言/主题正确，未捕获页面异常。最终 Chat 修复后已刷新其全部 12 份截图。
- 另行检查供应商模型深链、登录/初始化状态、供应商弹窗、审计详情和移动日志筛选。初次真实初始化之后，最终初始化布局使用 bootstrap 状态夹具展示，未再次提交初始化。
- 14 类管理员页面、登录、初始化和供应商模型深链共 **34 组页面/主题 axe 检查**，针对性复检后 WCAG A/AA 标签下报告的违规为零；这不等于完整 WCAG 合规证明。
- 独立成员会话访问全部八个成员页面：无管理员导航，直接访问管理员页面回到 API 密钥；供应商 API 返回原有权限拒绝业务信封（`HTTP 200`、`code 40301`）。成员界面未查询供应商/模型管理接口。Chromium 模拟触控完成全局菜单和会话抽屉开关。
- 点击标签和空格键均可切换供应商开关；空格可打开审计详情和会话，关闭弹窗/侧栏恢复焦点；移动会话删除独立且为 44×44px。IndexedDB 延迟 1.2 秒时，新会话不被迟到历史覆盖且保留历史列表；正常重载恢复消息。600px 短窗口弹窗和 200% CSS 缩放仍可操作且无文档横向溢出；CSS 缩放不等于浏览器缩放。
- 分别采样 300ms：桌面绘制 36 次、手机隐藏状态 0 次、减少动态效果状态 0 次、恢复动态效果后 37 次。这只证明调度行为，不构成性能基准。
- `CHECK_BASE_REF=HEAD make verify-control-plane` 通过，包含 Go 检查、前端 lint/typecheck/build 和测试；局部修复后再次通过最终前端 lint、typecheck、生产构建及 **68 项测试**。新增三个服务端渲染表单合同测试，覆盖标签/ID 关联、组合控件和调用方 ARIA 保留。`git diff --check` 和开源检查通过；独立只读复核未发现阻断性回归。

检测器处置：运行一次得到九条提示。已移除两处当前界面装饰；Markdown blockquote 边框保留为语义引用标记；六条来自 `globals.css` 未使用的旧选择器或未导入的 `token-factory.css`，当前路由未引用这些界面。这里记录的是明确处置，不宣称检测器零提示；旧样式可作为独立任务清理。

证据：本地脚本和 JSON 结果位于 `.local/ui-polish-20261030/`，前后截图位于 `output/playwright/console-polish/`，两者均不发布。本次专用服务、容器和浏览器均已关闭，原有服务及初始化文件保持不变。未验证物理设备、WebKit、屏幕阅读器、真正浏览器缩放、真实供应商推理或生产部署。保留现有按路由组织的布局、授权隔离、本地会话存储和双语文案。后续界面变更先用 `$impeccable audit` 检查并处理实证问题，最后以 `$impeccable polish` 收尾。

## Model discovery metadata parity / 模型发现元数据对齐

### English

Scope: align `/v1/models` metadata fields with the commercial response while preserving open-source authorization. Project catalog metadata through API-key Redis snapshots. `owned_by` prefers the imported model manufacturer over the catalog family, or `unknown` when unavailable. Do not introduce commercial geography or orchestration rules. The user subsequently authorized a task-only commit and push to main; do not deploy.

- [x] Add the control-plane metadata projection with exact JSON prices and refresh/clear coverage.
- [x] Consume the additive snapshot field and extend model discovery without changing authorization.
- [x] Verify shared Go/Rust fixtures, regression tests and product checks; review the complete diff.

### 中文

范围：对齐 `/v1/models` 元数据字段并保留开源版授权规则，通过 API Key Redis 快照投影目录元数据。`owned_by` 优先使用导入模型的厂商信息，再使用目录厂商分类，缺失时为 `unknown`。不引入商业版地域或编排规则。用户随后授权仅将本任务内容提交并推送 main，不部署。

- [x] 补充控制面元数据投影，覆盖价格原文、刷新与清空。
- [x] 消费新增快照字段并扩展模型发现响应，不改变授权。
- [x] 验证 Go/Rust 共享样例、回归测试与产品门禁，复核完整 diff。

Review / 复核：Catalog and supply metadata now flow through Redis snapshots to Gateway. Shared fixtures preserve exact prices; tests cover authorization, legacy snapshots, refresh, clearing, failure retention and authenticated model discovery without provider calls. Independent review found no blockers. `CHECK_BASE_REF=HEAD make verify`, final all-feature Clippy, formatting and route regression pass. The default history check rejects pre-existing commit `fa6b38bd2948568f4baee418eba0f2938ca068a9` for its non-English message; history was preserved. No commit, push, deployment or live business acceptance. / 目录与供给元数据已通过 Redis 快照传至 Gateway。共享样例保留价格精度，测试覆盖授权、旧快照、刷新、清空、失败保留旧值以及不调用供应商的鉴权模型发现。独立复核未发现阻断项。`CHECK_BASE_REF=HEAD make verify`、最终全功能 Clippy、格式检查和路由回归通过。默认历史检查因已有提交 `fa6b38bd2948568f4baee418eba0f2938ca068a9` 的非英文提交信息失败，保留历史。未提交、推送、部署或进行线上业务验收。

## Dependency security remediation / 依赖安全修复

### English

Scope: remediate the current dependency alerts without changing product boundaries, release profiles or default AWS support. The current GitHub snapshot contains 75 open alerts, including three critical alerts. Trace both Rust TLS branches, nested npm instances and the Go exporter graph; do not dismiss alerts or suppress audit findings. Publish the verified task changes to main using the existing authorization; do not deploy.

- [x] Retrieve the complete alert set and independently inspect entry points, dependency ownership, compatibility and existing tests.
- [x] Update affected npm, Go and Rust dependencies; retain compatible branches and pin the Go security patch consistently in the module, CI, image and paired instructions.
- [x] Verify resolved advisory ranges, audits, tracing/export compatibility and required product checks; review the candidate independently.
- [x] Prepare the task-only patch and publication checks; confirm GitHub's refreshed alert state after publication and report evidence gaps explicitly.

### 中文

范围：修复当前依赖告警，不改变产品边界、release profile 或默认 AWS 支持。当前 GitHub 快照包含 75 条未关闭告警，其中三条 critical。追踪 Rust 双 TLS 分支、npm 嵌套实例和 Go exporter 依赖图；不 dismiss 告警或忽略审计发现。沿用已有授权，将验证后的任务改动发布 main，不部署。

- [x] 获取完整告警，独立调查入口、依赖归属、兼容约束及现有测试。
- [x] 更新受影响 npm、Go 和 Rust 依赖，保留兼容分支，并同步模块、CI、镜像及成对说明中的 Go 安全补丁版本。
- [x] 验证解析后的告警版本范围、审计、遥测/导出兼容性与必需产品门禁，独立复核候选补丁。
- [x] 准备任务补丁及发布检查，发布后确认 GitHub 告警刷新状态，并明确报告证据缺口。

Review / 复核：All 75 GitHub ranges resolve safely: 74 patched and one dependency absent. npm audit and cargo audit report zero vulnerabilities; govulncheck reports zero called/imported vulnerabilities and one unimported OpenPGP module-only advisory without an upstream fix. Both Rust feature matrices pass 260 tests each; frontend 65 tests, full Go checks and product builds pass. Independent review found an OTLP default-path regression, reproduced before repair and covered by default/custom/root path controls after repair. Ready for authorized main publication; refreshed remote alert state is verified separately. / 75 条 GitHub 告警对应范围均已处理：74 条达到修复版本，1 条依赖不存在。npm audit 和 cargo audit 漏洞为零；govulncheck 可调用/已导入包漏洞为零，保留未导入且上游无修复的 OpenPGP 模块级提示。Rust 两种 feature 各 260 项测试、前端 65 项测试、完整 Go 检查及产品构建通过。独立审查发现 OTLP 默认路径兼容回归，先复现再修复，并覆盖默认、自定义及根路径对照。已准备按授权发布 main；远端告警刷新状态另行核验。

## AMD64 image validation and main publication / AMD64 镜像验证与 main 发布

### English

Scope: complete Linux AMD64 Gateway image, runtime smoke and independent-runner OCI cache transfer validation using the current source; publish only this task's redb/build changes to main after all checks pass. AMD64 execution uses emulation on the ARM64 Docker host. Preserve unrelated local resources; do not deploy or migrate live data.

- [x] Build the complete AMD64 release image and run non-root, HTTP, library and persistent-volume restart smoke checks.
- [x] Transfer mode=max cache to an empty independent BuildKit runner and verify offline source-edit recompilation with binary and behavior controls.
- [x] Review the complete patch, bilingual documentation and required checks; verify repository-local identity and prepare the task-only patch for a normal main push.

### 中文

范围：以当前源码补齐 Linux AMD64 Gateway 镜像、运行时冒烟及独立 runner OCI 缓存传递验证；全部检查通过后，仅将本任务 redb/构建改动发布到 main。AMD64 在 ARM64 Docker 主机上模拟执行。保留无关本地资源，不部署或迁移运行数据。

- [x] 构建完整 AMD64 release 镜像，验证非 root、HTTP、运行库和持久卷重启。
- [x] 将 mode=max 缓存传入独立空 BuildKit runner，通过二进制和行为对照验证离线源码增量编译。
- [x] 复核全部补丁、双语文档与必需检查，核验仓库本地身份并准备仅含本任务改动的普通 main 推送。

Review / 复核：AMD64 image/runtime checks and independent OCI cache restoration pass: full build 718.967s, restored build 9.266s, source-edit build 98.791s (Cargo 60s). Only the application recompiles offline; binary hashes and behavior controls pass. Independent code review found no blockers. Ready for authorized main publication. Hosted GHA and native AMD64 hosts remain unverified. This authorization supersedes the earlier no-push boundary for the current task only. / AMD64 镜像、运行时和独立 OCI 缓存恢复均通过：完整构建 718.967 秒，恢复构建 9.266 秒，源码修改后构建 98.791 秒（Cargo 60 秒）。仅应用离线重编译，哈希与行为对照通过；独立代码复核未发现阻断项，已准备按授权发布 main。GitHub 托管缓存与 AMD64 原生主机尚未验证；本次授权仅对当前任务覆盖前文不推送的阶段边界。

## Docker image and exported cache validation / Docker 镜像与导出缓存验证

### English

Scope: complete the pending Gateway Docker validation from the frozen current source. Preserve all existing edits. Use task-owned builders, cache artifacts, images, containers, and volumes. Do not commit, push, or change global Docker settings.

- [x] Build the complete release image and verify startup, runtime libraries, non-root ownership, and redb reopen using temporary services and storage.
- [x] Export mode=max cache from builder A, restore it in empty builder B with independent state, and prove dependency reuse after a source-only edit.
- [x] Record commands, timings, image/source digests, and validation boundaries; clean up only temporary task resources.

### 中文

范围：以当前冻结源码补齐 Gateway Docker 验证，保留全部已有改动；仅使用本任务的 builder、缓存、镜像、容器和卷。不提交、推送或修改全局 Docker 设置。

- [x] 构建完整 release 镜像，使用临时服务与存储验证启动、运行库、非 root 权限和 redb 重开。
- [x] 从 builder A 导出 mode=max 缓存，在状态独立且为空的 builder B 恢复，并验证仅修改源码后依赖复用。
- [x] 保存命令、耗时、镜像/源码摘要与验收边界，只清理任务临时资源。

Review / 复核：Linux ARM64 image and runtime smoke pass. Independent empty BuildKit consumer restores OCI mode=max cache in 7.215s; a source edit rebuilds only the application offline in 65.192s including image load (Cargo: 32.46s). Binary hashes and a behavior probe verify both reuse and recompilation. Temporary resources removed; no commit/push. Hosted GitHub Actions cache and different physical hosts remain unverified. / Linux ARM64 镜像与运行时冒烟通过；独立空 BuildKit 消费方通过 OCI mode=max 缓存 7.215 秒恢复。源码修改后仅离线重编译应用，含镜像加载 65.192 秒（Cargo 32.46 秒），哈希及行为探针确认缓存复用与真实重编译。临时资源已清理，未提交推送；GitHub 托管缓存与另一物理主机尚未验证。

## Gateway redb and build optimization / 网关 redb 与构建优化

### English

Scope: replace the gateway usage outbox engine and optimize its builds; preserve synchronous durability, payloads, release behavior, and default AWS support. The required feature matrix exposed an existing quota ACK race; a bounded contract repair and deterministic regressions were included. No commit, push, deployment, or live data migration is authorized.

- [x] Replace RocksDB with redb and test atomic commits, failed writes, concurrency, and process-crash recovery.
- [x] Add an isolated offline migration tool with source locking, byte-preserving conversion, atomic publication, and interruption tests.
- [x] Add a quick profile, optional AWS integration, and reusable Docker dependency layers without weakening existing checks.
- [x] Fix the in-flight quota-demand race exposed by the feature matrix; retain authoritative 429, failure 503, and the original deadline.
- [x] Measure comparable builds, run repository/Rust/migration checks, review bilingual documentation and final diff.

### 中文

范围：替换网关用量 outbox 引擎并优化其构建，保留同步持久性、原始载荷、正式 release 行为和默认 AWS 支持。必需 feature 矩阵暴露既有配额 ACK 竞态，因此纳入有界的合同修复及确定性回归。未授权提交、推送、部署或迁移实际运行数据。

- [x] 替换 RocksDB 为 redb，验证原子提交、写入失败、并发和进程崩溃恢复。
- [x] 增加隔离的离线迁移工具，验证源库锁定、字节等价转换、原子发布与中断恢复。
- [x] 增加 quick profile、可选 AWS 集成和可复用 Docker 依赖层，保留现有门禁。
- [x] 修复 feature 矩阵暴露的配额在途需求竞态，保留权威拒绝 429、故障 503 和原等待期限。
- [x] 对比构建效果，执行仓库/Rust/迁移检查，复核双语文档和最终 diff。

Review / 复核：Both feature matrices (260 tests each), migration tests (9), Clippy, formatting, and current-change checks pass. The previously failing E2E passes 12 consecutive runs. Final release cold build: 143.74s → 83.80s (41.7% reduction); quick source rebuild: 15.67s versus release 50.98s. The Docker follow-up above now verifies the complete ARM64 image and isolated-runner local cache transfer. / 两种 feature 配置各 260 项测试、9 项迁移测试、Clippy、格式及当前改动检查通过；原失败 E2E 连续 12 次通过。最终正式 release 冷构建 143.74s → 83.80s，缩短 41.7%；quick 源码重编译 15.67s，正式 release 为 50.98s。上方 Docker 后续任务已补齐完整 ARM64 镜像与隔离 runner 本地缓存传递验证。

## 供应商目录预览与创建闭环真实化 · 2026-09-13

- [x] 新增 `POST /supply/providers/catalog-preview`：供应商未保存时凭 base_url + api_key 拉取上游 `/v1/models` 目录，复用 SSRF 校验与安全抓取链。
- [x] 前端关闭 mock（`USE_SUPPLY_MOCK=false`），新建抽屉「自动获取上游模型」接入真实端点；错误按层级展示：获取失败走居中弹窗（透出上游原始报错），抽屉操作走红条，不污染列表页。
- [x] 获取按钮启用门控：API 地址与 API Key 双填才可点击，tooltip 分缺失项提示，代码层有兜底守卫。
- [x] 裸目录默认值兜底：上游不返回协议/价格/上下文窗口时（如 Kimi），报价草稿默认 `openai_chat_completions`、价格 0、token 窗口 128000/16384，创建不再被校验拦截；导入向导行为对齐。
- [x] 待导入模型从 chip 重设计为可编辑卡片：协议/价格摘要、「价格未设置」amber 警示、「设置报价」显式入口；编辑抽屉已保存报价同款组件。

规格：拉取模型只负责拿模型清单，价格可后补（模型管理页）。上游报错原文透传（`provider catalog returned HTTP 401: …`）。`PLATFORM_DATA_PROVIDER_UPSTREAM_ALLOWED_HOSTS` 为启动必配项。

### Review

后端 `ProviderCatalogPreview` 复用 `fetchOpenAIModelCatalog`（允许列表 + `PublicDialContext` + 4MB 响应上限 + 上游错误摘录 ≤200 字符）。无头 Chrome E2E（真实登录、CDP 拦截模拟 Kimi 裸目录）验证：按钮门控四态、401 弹窗居中、裸目录两模型默认全选直接创建成功、供应商/逻辑模型/报价真实落库后已清理。Go vet/test/gofmt、前端 lint/test/build 全绿。真实模式下连通性测试、复制供应商、余额刷新、当前密钥显示因无后端端点保持隐藏。

## 供应商模板配置化 · 2026-09-13（已完成）

- [x] 新增 `configs/supply_provider_templates.yaml`（首批 OpenAI/Anthropic/Gemini/DeepSeek），启动加载并校验（结构性错误 fail fast，白名单不匹配仅 warn）。
- [x] 新增 `GET /api/v1/supply/provider-templates` 下发模板（仅需登录）；vendor 落库链路经评审确认本已存在，补 biz 层空 vendor 归一化 `'custom'` + 格式校验。
- [x] 前端新建入口改为模板卡片选择层（4 模板 + 固定「自定义」），选中预填名称（重名自动加后缀）/base_urls/vendor，含 key_hint 与 docs 链接；列表名称旁显示品牌标识。
- [x] 顺手修两个 bug：① 编辑供应商会把 vendor 刷成空串；② `/v1` 拼接 bug——base 尾段已是版本段（/v4、/v1beta 等）时不再强制追加 `/v1`，智谱类带路径地址可用（配置化扩展目标达成）。
- [x] 验证：Go vet/test/gofmt、前端 lint/test(58)/build 全绿；无头 Chrome E2E（模板卡片→预填→401 弹窗→custom/deepseek vendor 落库与列表标识）通过；测试数据已清理，KIMI 数据完好。

规格：方案定稿于 `.local/ai-gateway-供应商模板方案设计.md`；评审修正：删去 YAML 的 fetch_models/protocols 字段（无消费点，获取按钮沿用 openai 族地址门控）、不加 Cache-Control 覆盖。新增模板 = 改 YAML 重启，零代码。注意模板默认 host 需在 `PLATFORM_DATA_PROVIDER_UPSTREAM_ALLOWED_HOSTS` 内（缺失时启动 warn）。

## 模型配置与展示信息设计 · 2026-09-13（待确认）

- [ ] 与用户确认模型两级字段设计后实施（见下方规格）。

规格：逻辑模型（`supply_models`）= slug + 显示名 + 员工价三项；报价（`supply_model_offers`）= 上游模型名 + 协议多选（openai_chat_completions/openai_responses/openai_embeddings/anthropic_messages/gemini_generate_content，已支持）+ 采购价三项 + 权重 + max_input/max_output_tokens + 启停。协议配置已存在于报价编辑弹窗。与系统链路的对应：路由（权重/启停/亲和性可重置）、准入（token 窗口/协议/供应商余额）、结算（采购价与员工价分别按请求冻结）、观测（接口健康按实际供应商归因）。不引入限流/编排类配置（AGENTS.md 边界）。

## 待办清单 · 2026-09-13

- [ ] 并发协调：另一会话在同一工作树开发（新增 /supply/model-offers/status 路由），其重启服务两次未带 PLATFORM_DATA_PROVIDER_UPSTREAM_ALLOWED_HOSTS。2026-09-14 已由主会话带完整 env 重启（PID 见后台任务）。后续重启服务必须统一带该 env。
- [ ] supply 表字段审计结论（2026-09-13，已向用户汇报）：配置面已齐（供应商 5 项 / 模型 6 项 / 报价 8 项全可配）；值得补充的仅两处只读展示——① supply_affinities 绑定状态（API 密钥详情或模型行展开）② supply_offer_cooldowns 冷却状态列（报价表格）。supply_reservations 属审计流水不进配置页；supply_providers.protocol/base_url 两个 legacy 列择机随代码清理删除。均待用户拍板后实施。
- [ ] provider-ledger 独立页面收敛：供应商管理已含余额列、充值与流水抽屉，独立账本页（代码已标记 legacy）建议从导航移除，待用户确认。
- [ ] mock-only 功能后端化（按优先级与用户确认）：连通性测试、复制供应商、余额点击刷新、当前密钥显示/复制。
- [ ] 供应商模板默认 host 与 `PLATFORM_DATA_PROVIDER_UPSTREAM_ALLOWED_HOSTS` 合并为单一配置来源。

## 模型模态（Modalities）与目录页重设计 · 2026-09-13

- [x] `supply_models` 增加 `modalities` 字段（text/image/file/audio/video，默认 text，至少一项），schema/biz/service 链路贯通。
- [x] 模型新建/编辑弹窗支持模态多选配置。
- [x] /workspace/models 目录页参考 apigo 设计重做：FEATURES 模态图标列、MODALITIES 筛选、CONTEXT WINDOW 档位筛选、协议筛选、供应商家族侧边栏。
- [x] 验证：模态配置保存与回显、筛选联动、中英文、真实浏览器截图。

规格：模态是逻辑模型级属性（不随供应商报价变化）；输入容量沿用报价级 max_input_tokens（目录取启用报价最小值），不新增逻辑模型级上下文字段。参考图为 api.apigo.ai 模型目录（家族/模态/上下文/协议四组筛选 + FEATURES 列）。

### Review

schema CHECK 约束（非空数组、值域子集）+ biz `normalizeSupplyModalities`（空默认 text、拒绝未知/重复）+ data 层空值兜底三重防护；目录与模型管理两个视图均投影 modalities。前端 `normalizeModalities` 对旧后端缺省字段按 ["text"] 兼容。顺带修复全应用潜伏 bug：`Checkbox` 组件 `{...props}` 后写死内部 `onCheckedChange` 导致外部 handler 被遮蔽（协议多选、目录选择弹窗、登录页保持登录全中招），已改为双 API 转发并补回归测试。真实环境 E2E：k3-256k 配置 text+image 落库回显、目录页 FEATURES 双图标、Image 筛选命中单行、恢复现场。Go vet/test/gofmt、前端 lint/test(57)/build 全绿。

## 供应商闭环全面审计与缺口修复 · 2026-09-14

- [x] 全面审计：供应商管理/模型管理/供应商账本/workspace 模型目录四页逐交互元素盘点（功能矩阵），无头 Chrome 全链路 E2E（每步 DB 落库核对），后端端点覆盖双向核对。结论：核心闭环真实可用，mock-only 入口真实模式已全隐藏，无半吊子暴露。
- [x] G1 修复（数据丢失 bug）：/workspace/models 编辑模型会清空 modalities——后端 UpsertModel 缺省时保留原值（新增 SupplyRepo.GetModel），前端 ModelEditorDrawer 补 modalities 复选框（ModalityCheckboxes 抽为共享组件）。
- [x] G2/G3 删除闭环：新增供应商/模型/报价三类删除（data 事务内清理 affinities/cooldowns；biz 前置引用检查，阻断返回中文原因；3 条 POST delete 路由走审计过滤器）；前端行菜单/行内删除入口 + 确认对话框（阻断时显示原因且确认键禁用）；原「Remove offer」软停用改为真删除。
- [x] G4-G8 体验修复：「员工价」文案统一为「调用价格/Calling prices」；模型弹窗按钮区分创建/保存；账本页加供应商筛选+分页（20/页）；导入向导错误态不再叠加空态文案；死 class `bg-ui-brand/10` 改 `bg-ui-primary/10`。
- [x] G9 死代码清理：删 `/platform/models/pricing` 端点、handler、biz/data UpdateEmployeePrices、前端 platformModelPricingUpdate。
- [x] 验证：Go vet/test/gofmt、前端 lint/test(59)/typecheck/build 全绿（新增 G1 三场景 + 三删除阻断/放行 biz 测试）；E2E 截图 /tmp/fix-*.png（modality 保留、删除阻断中文原因、账本分页筛选、文案）；核心闭环回归通过；测试数据清零，KIMI 数据完好；18888 带完整 ALLOWED_HOSTS 重启。

规格：删除规则——有报价不可删供应商/模型、有流水（supply_reservations）不可删供应商、有预留/结算记录不可删报价；均返回可操作的中文原因。审计发现并发会话干扰（见待办清单首条）。

## 报价协议自动派生 · 2026-09-14

- [x] 用户拍板：offer 协议不再手选，由供应商已配 base_urls 协议族自动派生（biz.DeriveOfferProtocols，biz/supply.go:283）；UpsertOffer 忽略入参 protocols 派生覆盖；ImportModels 同逻辑。
- [x] embedding 启发式：上游模型名含 "embedding"（大小写不敏感）→ 收窄为 [openai_embeddings]（catalog-preview/catalog/import 全链路一致）。
- [x] 前端删全部协议勾选（报价弹窗/导入向导/协议-URL 门控），报价表格协议列改只读 Badge，文案「协议由已配置的 API 地址自动派生」。
- [x] 验证：Go/前端测试全绿（新增派生 9 例 + embedding 收窄 + upsert 覆盖测试）；E2E（无勾选 UI、SQL 验证派生全量/收窄、编辑后仍正确、ErrorDialog 正常）；测试数据清理，KIMI 4 报价 protocols 未动。

## 报错弹窗化与「操作冲突」排查 · 2026-09-14
- [x] 项目 55「操作冲突」根因：非乐观锁——项目本身停用，后端规则（biz/apikey.go:347）拒绝为停用项目启用 Key 返回 40901，前端通用映射为「操作冲突」。修复：项目停用时 Key「启用」按钮置灰 + 引导文案；兜底给出具体中文原因。
- [x] 全局报错统一为 ErrorDialog（console/src/components/ui/ErrorDialog.tsx，居中带「知道了」）：改造 17 个文件（登录/项目/成员/API 密钥/供应商/模型/账本/路由/审计/日志/个人资料等）；字段级校验提示与整页加载失败空态保留行内（非操作报错）。
- [x] 用户要求「前端操作全部不加锁」：全库排查结论——控制台 CRUD 本为 last-write-wins（所有写 SQL 按 id 更新、version 服务端自增不校验、DTO 不含 version），无锁可删；补两条回归测试（routing/supply 连续写后写覆盖）。保留：结算链路版本、幂等键、40901 业务规则（重名/停用启用 Key 等）、UNIQUE 约束。
- [x] E2E：项目连续保存两次无冲突、启停失败走弹窗、结算接口正常；测试数据还原，KIMI 未动。

## 历史提交身份统一 · 2026-09-11

- [x] 核对本地与远端全部分支、提交身份和当前未提交改动。
- [x] 备份并验证全部 Git 引用、配置、索引及未提交文件。
- [x] 在隔离裸仓库修正历史身份，验证每条提交的文件树、消息与父子关系。
- [x] 使用明确旧 SHA 的 lease 更新远端，并同步本地引用，复核身份及未提交内容。

规格：历史 Author 与 Committer 统一为 `avatr-ai <avatr@skymythos.ai>`。只修正身份导致的提交元数据，不创建产品代码提交；备份保存在本地忽略目录。已确认唯一不符项为最新提交的 Committer；已有签名不能在改变身份后继续有效，重写会产生新的 SHA。

### Review

已核验远端所有分支的 9 条历史提交：Author 全部符合约定，只有最新提交的 Committer 需要修正。隔离裸仓库重写后逐条比较文件树、提交消息、作者与提交时间及父子关系，均保持一致，仅该条提交 SHA 改变。开源提交范围检查通过；使用明确旧 SHA 的 force-with-lease 更新远端 main，再通过远端引用查询确认新 SHA，本地 main、当前工作分支与远端跟踪引用已同步。其他远端分支无需改写。

已在本地忽略目录保留并验证全部引用 bundle、Git 配置、索引、差异补丁和 959 个工作文件归档。更新引用前后逐文件及 staged/unstaged 补丁比对通过；同时保留另一任务更新的设计笔记。未创建产品代码提交，现有未提交改动保持原样。提交身份变化使原提交签名失效，替换提交未重新签名。

## 管理员直接创建成员账户 · 2026-09-11

- [x] 核对成员创建、注册、固定 Key 和本人修改密码链路，关闭邀请式开通旁路。
- [x] 实现管理员设置姓名、邮箱与初始密码直接创建启用成员及固定个人 Key。
- [x] 成员管理改为创建账户，提供初始凭据交付；员工在个人信息中自行修改密码。
- [x] 验证管理员创建、重复邮箱、成员越权、首次登录、改密后旧密码失效及公开注册关闭，更新本地预览。

规格：管理员设置初始密码并负责交给员工；系统不发送邀请邮件，不要求员工注册或邮件验证，不为新员工自动登录。员工可以主动修改自己的密码，不新增强制首次改密或管理员查看已存密码功能。创建时自动获得唯一固定个人 Key，保留现有金额额度及启停管理。公开注册和邀请开通停止，空库首次管理员初始化保留。

### Review

管理员在成员管理右侧抽屉中填写姓名、邮箱、初始密码与确认密码，事务式创建启用账户、成员及唯一固定个人 Key；历史未接受成员记录可复用并撤销旧邀请。成功后可显隐和复制刚输入的初始凭据，关闭抽屉即清除界面中的初始密码。员工通过个人信息修改密码，服务器撤销登录会话，浏览器返回登录页显示成功提示。公开注册、发送注册验证码、邀请与接受邀请路由已关闭；OAuth 不再自动创建未知用户，首次管理员初始化保持可用。

验证：前端 68 项测试、lint、typecheck、生产构建；Go 全量 test、vet、server build；独立 PostgreSQL 集成测试、开源检查及 diff 检查通过。真实浏览器验证管理员创建、密码确认不一致、成功信息复制、关闭后初始密码清空、390px 无横向溢出、员工首次登录、本人修改密码、旧密码拒绝、新密码登录及固定 Key 页面。API 验证重复邮箱返回 40004 且不覆盖原密码，普通成员创建返回 40301，公开注册及邀请路由返回 404，已有平台初始化保持关闭，服务器日志不含测试密码。修改密码跳转验证捕获并修复了认证状态更新覆盖成功提示的竞态；连续回归触发测试员工的登录频率限制，仅清理本地该测试账户计数后完成 API 验证，未修改产品频控配置。

双语产品说明及纠正经验已更新。无需新增数据库迁移；已更新本地正式嵌入构建，未提交、推送或外部部署。

## 全局模型目录布局与抽屉管理 · 2026-09-11

- [x] 核对目录数据、模型新增与编辑契约及管理员权限。
- [x] 改为筛选栏、搜索和分列价格目录，统一价格文案及行内操作对齐。
- [x] 增加管理员添加模型与右侧编辑抽屉，保留真实供应商绑定与精确金额。
- [x] 验证新增、编辑、筛选、权限、桌面与窄屏；更新本地预览并记录 Review。

规格：参考用户截图的目录结构，沿用现有控制台外壳。仅提供真实数据可支持的供应商、请求协议与输入容量筛选，不臆造模型厂商或模态能力。价格按输入、输出、缓存读取分列，展示文案不再出现员工价。管理员可新增并编辑，普通成员仅浏览。新增模型复用供应商绑定，成本字段仍由供应商模型配置管理，价格命名调整不改变现有结算口径。

### Review

CodeGraph 索引同步完成，入口为 `PlatformModelsView → platformModels → globalModels`；新增复用事务式 `providers/import`，编辑复用 `model-offers/upsert`，没有修改模型 ID 与结算规则。新增独立只读目录用例供活跃成员读取，仅安全投影可用模型的协议、容量与调用价格；采购信息和写接口继续使用已有管理鉴权。

目录改为左侧筛选、搜索、输入/输出/缓存读取三列价格、ID 复制与排序。排序和展示保留精确十进制；协议显示在完整调用 ID 下方。行内只保留垂直居中的编辑按钮，管理员添加及编辑通过右侧抽屉，供应商模型入口位于编辑抽屉。新增要求明确采购成本；编辑保留已存成本。供应商模型页相关价格文案一并统一。

验证：前端 67 项测试、typecheck、lint、生产构建；Go 全量 test、vet、server build；开源检查及 diff 检查通过。真实浏览器完成新增、独立协议与容量填写、精确价格、编辑后刷新持久化及采购成本不变；搜索/供应商/容量筛选、桌面及 390px 窄屏、抽屉右侧定位及底部按钮同高对齐均通过，中英文目录及编辑抽屉已验证。实际普通成员能读安全目录，管理写入返回权限业务码 40301，采购接口拒绝访问。修正了隐藏表头绝对定位绕过表格滚动容器造成的窄屏页面溢出；抽屉定位验证等待入场动画完成后测量。

本地正式嵌入构建及健康检查已更新，仅本地验证，未提交、推送或外部部署。

## 全局模型目录后端契约核验 · 2026-09-11

- [x] 通过 CodeGraph 核验平台模型列表、价格、供应商导入及更新的实际请求链路和权限边界。
- [x] 对照目录筛选需求确认上下文上限字段；补充真实的输入/输出 token 上限投影及 Go 测试。
- [x] 运行受影响 Go 测试与 vet，记录接口契约和验证结果。

### Review

`GET /api/v1/platform/models` 改为独立的成员只读目录链路：普通成员只能获得供应商和模型绑定均启用的条目；既有管理角色可保留停用状态。响应只投影调用 ID、供应商、协议、三项员工价格、启用状态和真实 `max_input_tokens`/`max_output_tokens`，不返回采购价格、供应商密钥或余额。管理写入仍由原 `authorizeManagement` 保护，`POST /workspace/providers/import` 的事务冲突策略仍为保留已存在绑定及管理员价格，编辑应使用完整 offer 上行更新。

验证：`go test ./internal/biz ./internal/service`、`go vet ./internal/biz ./internal/service` 与 `git diff --check` 通过。CodeGraph 受影响测试命令未覆盖新建 Go 文件，只返回既有 Rust 合约候选；已直接执行对应 Go package 测试。

## 供应商配置收敛 · 2026-09-11

- [x] 核对供应商、模型绑定、目录与请求预留链路，明确 Base URL 契约。
- [x] 后端增加 OpenAI、Anthropic、Gemini 各自 Base URL，并保持历史数据、Key 和余额兼容。
- [x] 供应商界面仅展示标识、名称、各协议 Base URL、API Key 与余额，移除协议选择、允许协议、重复名称和状态配置。
- [x] 验证按请求协议选择正确地址、修改后重开、凭证与余额不变、真实页面及本地预览更新。

契约：`base_urls` 按协议族保存地址，至少填写一项；不再由供应商表单独立选择协议族或允许的请求协议。模型仍明确自身支持的请求协议，网关使用该协议族配置的地址；未配置地址不可隐式使用其他协议族地址。余额继续通过原有账本操作，不把供应商编辑变成直接覆盖余额。供应商名称只保留 name，slug 保持不可变，API Key 编辑留空保留已有密钥。

后端验证：canonical Schema 与增量 `002_provider_base_urls.sql` 已加入 `base_urls` 对象约束；旧行仅按原 `protocol/base_url` 回填单一真实协议族，迁移会报告已有模型绑定缺少对应协议族 URL 的数量。请求预留与重放按协议族读取当前配置，不跨族回退；目录只使用 OpenAI URL。完整 Go test/vet/build、隔离 PostgreSQL 集成测试、增量迁移重复执行、开源检查及 diff 检查通过。

### Review

供应商列表及编辑表单已收敛，保留独立模型管理入口。三个 Base URL 分别保存，表单不再发送旧协议、允许协议、重复名称与单一地址字段；新契约显式空地址对象不能被旧字段回退覆盖。API Key 留空保留原密钥，余额只读，增加余额仍使用账本操作。英文与中文说明同步。

前端 64 项测试、typecheck、lint、生产构建通过。真实浏览器验证新增、至少一项地址校验、三个地址保存与重开、单项修改持久化、不可修改标识、密钥不回显及留空保留、余额不变，桌面与 390px 窄屏截图已检查。迁移前备份本地数据库并成功恢复至独立验证库，再完成迁移和本地嵌入构建更新。PostgreSQL 集成测试验证不同请求协议及重放选择正确地址、使用中的地址不可移除、未使用地址可移除和非零余额保持。仅更新本地预览，未提交、推送或外部部署。

## 登录页移除公开注册入口 · 2026-09-11

- [x] 删除注册标签、底部创建账户入口及登录页内注册状态，保留正常登录与首次初始化。
- [x] 用户已选择管理员直接创建账户；后端公开注册及邀请开通的关闭由“管理员直接创建成员账户”任务统一实现与验证。
- [x] 验证中英文登录与真实管理员登录，更新本地预览及 Review。

### Review

圈选的注册标签与创建账户入口已删除，登录页面完整移除了注册状态、表单、验证码发送与注册提交分支，页面标题为“登录 | Mars”。保留已有登录、MFA、忘记密码与首次管理员初始化。前端 62 项测试、typecheck、lint、生产构建、开源检查及 diff 检查通过。正式嵌入构建已更新本地预览；浏览器验证中英文均无注册入口/注册标题、390px 无横向溢出，并使用隔离测试管理员实际登录进入 API Key 页面。后端注册策略尚未调整，避免在账户开通方式确定前切断现有成员加入流程。

## 首次启动管理员初始化 · 2026-09-11

- [x] 复现空库只能登录的问题，核对认证与首次管理员创建链路。
- [x] 增加公开初始化状态查询和只能成功一次的管理员初始化接口，覆盖并发与已有用户。
- [x] 增加初始化页面与登录自动跳转，完成后回到正常登录并关闭初始化入口。
- [x] 验证空库初始化、登录、刷新/直达初始化页、重复请求和现有用户行为，记录 Review。

契约：服务器以持久化用户及初始化状态判断是否允许首次初始化；不能由浏览器缓存决定。初始化创建管理员及固定个人 Key，不依赖邮件验证码；不自动登录，完成后返回正常登录。已有用户不得再开放初始化，旧登录/邀请流程保持兼容。

### Review

新增 `/setup`、公开初始化状态及一次性初始化接口。服务器查询主库所有用户与平台记录，在同一 PostgreSQL 事务锁内复查并创建管理员、平台与固定 Key；不依赖邮箱验证码，不创建登录会话。初始化成功回到登录并保留原目标页面；登录及初始化页面每次进入重新检查服务器状态，状态不可用时提供重试。双语产品说明已同步。

验证：前端 62 项测试、lint、typecheck、生产构建；Go 全量测试、vet、build；PostgreSQL 空库、已有非活跃/closed 用户、已有平台、并发仅一个成功及默认 Key 验证；开源检查与 diff 检查均通过。浏览器使用正式嵌入构建，验证空库自动跳转、表单校验、成功提示、正常登录管理员、固定 Key、重复初始化业务码 40901、退出后直达 `/setup` 返回登录、刷新不再显示初始化，以及 390px 页面无横向溢出。独立空库完成后 SQL 计数为用户/管理员/自动 Key/平台各 1；当前预览数据库已有用户，状态返回 required=false。

初始浏览器测试捕获缺失跳转；集成过程中修复初始化状态缓存更新引起的二次跳转和成功提示丢失。浏览器测试按账户 Cookie 传输协议验证退出，测试数据、日志、截图位于 Git 忽略目录。仅本地更新，未提交、推送或外部部署。

## Mars V7 前后端产品实现 · 2026-09-11

- [x] 核对现有模块、Schema、认证权限和真实调用路径，形成实施契约。
- [x] 落地固定平台空间、成员管理、唯一固定个人 Key 与金额额度的后端约束。
- [x] 扩展供应商目录/多协议模型/完整调用 ID、ApiGo 导入、采购与员工双价格及结算。
- [x] 补齐真实运行观测与 API Key/模型/供应商筛选、管理员日志留存配置。
- [x] 改造现有 React 控制台，按 V7 页面和权限完成所有 API 对接与中英文文案。
- [x] 完成 Schema/数据兼容、后端与前端测试、Rust/Go检查、实际本地链路和浏览器联调。
- [x] 记录实现与验收证据，交付可运行前后端。
- [x] 复验长窗口并发峰值和低频 RPM 的小数显示。

已批准范围以本文件前述 V1–V7 验收及 `prototypes/mars/index.html` 为参照。使用现有 Rust Gateway、Go 控制平面和 React 控制台，前端移除 Workspace 切换/命名，后端保留内部空间隔离作为实现边界。普通成员限本人 Key/日志/资料；个人 Key 唯一固定；仅金额限额，不新增运行限流。供应商归平台管理；供应商模型维护采购价，独立全局列表使用 supplier/modelid 并仅显示员工价。真实监控不可使用 Demo 生成数据替代。供应商凭证加密保存，目录导入不将未知/复杂报价默认为免费；保留精确十进制与幂等结算。

当前阶段只实现和本地验证，不包含外部发布或云端部署。保留已有未提交 Demo 与任务文档。

实施契约：所有成员共享服务器持久化的唯一内部平台空间；初次注册建立管理员，后续成员使用唯一固定 Key。历史多空间不得隐式合并，必须明确迁移。供应商标识不可更改；模型绑定以完整命名空间区分，协议只能来自供应商支持集。每次请求冻结采购价与员工价，两套预留、实际金额分别结算。调用日志默认可查询 7 天，独立于审计策略，超期清理内容但保留必要结算事实。

阶段验证：供应商 Go biz/data/service 现有测试通过；隔离 PostgreSQL 已验证导入重试不重复、跨供应商同名模型、绑定协议投影、拒绝未绑定协议、改价后已预留请求不重定价、采购余额与员工金额分别结算及重放幂等。

### 最终 Review

前后端已完成并在隔离环境交付可运行构建。管理员与普通成员浏览器验证通过：固定 Key 本人明文与他人脱敏、管理路由隔离、供应商子模型入口、完整命名空间、全局仅员工价、成员额度保存与重开保留及主动清空、真实健康筛选、Token 图例、390px 局部滚动与无页面横向溢出。修复了首次加载的 hydration 不一致、新注册及邀请成员错误继承零额度、成员额度修改后缓存未刷新、网关必需的无限制兼容字段缺失以及默认启动配置漏掉 Key 冷加载端点。

检查通过：`make check`；Go 全量单元测试、vet、格式检查；前端 60 项测试、lint、typecheck 和生产构建；Rust fmt、全目标全特性 Clippy 与 236 项测试（含 Docker 集成）；PostgreSQL/Redis 的 data 集成测试通过，命令使用 `-tags=integration -skip MiniStack`，两个对象存储 MiniStack 专项未运行。扩展验证同时修复了两个过时的账务导出测试夹具，保持原业务断言。

真实本地网络链路已证明首次 Key 回填、完整 ID 到上游模型改写、采购与员工双价冻结/结算、只落一条结算流水，以及 Prometheus 通用 hashmod 采集和 Key/模型/供应商/时间四维查询。具体数值见文末 E2E Review。验收使用本地模拟上游；没有连接真实 ApiGo 供应商，也没有提交、推送或云端部署。该次验收要求显式迁移旧多空间与旧模型目录。当前控制台的功能范围见[控制台指南](../business/platform-console.md#中文)。

本地运行配置、测试登录信息、日志和截图均在 Git 忽略目录中；`.handoff/` 与提交边界已核对。保留原有原型和既有工作区改动。

## Mars 接口健康 API Key 与模型筛选 · 2026-09-11

- [x] 确认筛选范围：API Key、完整调用模型 ID、供应商与时间共同作用于整页监控。
- [x] 增加筛选栏、统一示例数据维度和聚合、清除筛选及空状态。
- [x] 验证组合筛选、同名模型区分、各指标同步、API Key 脱敏与窄屏。

规格：API Key 下拉展示成员归属和脱敏标识；模型使用供应商/模型 ID。供应商切换时清除不兼容模型；新增成员尚无示例监控历史时显示空状态，不编造历史用量。Token、运行观测、请求量/成功率/缓存率、耗时分位与供应商健康表统一使用所选范围；保留仅观测、不作运行限流的边界。

### 验收

第七版接口健康新增 API Key、供应商、模型筛选栏与当前范围说明。API Key 使用成员姓名加脱敏标识；模型使用完整调用 ID。清除筛选保留当前时间范围，供应商变化时清除不兼容模型，切换图例保留筛选状态。

示例监控以 Key/模型/供应商维度组织，整页使用同一组数据聚合；耗时分位按示例分布合并计算。验证管理员 Key 与成员 Key 请求量合计等于全部请求量；按模型筛选后的供应商表请求数与卡片一致。Token、运行曲线和耗时曲线随 Key 改变，完整调用 ID 可分别筛选同名上游模型。时间范围、空历史、清除筛选、API Key 脱敏、1512px 和 390px 布局通过浏览器验证。开源检查、内联脚本语法、diff whitespace 检查通过。仍为独立模拟监控数据。


## Mars 接口健康运行观测 · 2026-09-11

- [x] 明确监控与限流的边界：展示 Token、RPM、TPM、并发趋势，不提供运行限额配置或拦截。
- [x] 接口健康新增 Token 分类趋势及三项运行观测曲线，与供应商、时间范围筛选联动。
- [x] 验证曲线/图例、范围切换、空状态、窄屏和金额管理边界。

规格：保留已有分位耗时、缓存命中与供应商健康。新增 Token 总量、输入、缓存读取、缓存写入 5 分钟/1 小时、输出、推理图例开关；展示 RPM、TPM 与并发的当前观测和范围峰值。运行图表仅为观测示例，不出现限额、阈值线或配置按钮，不参与请求拒绝。

### 验收

第六版 `#health` 新增 Token 用量趋势和运行观测趋势，置于原有分位耗时与供应商健康表上方。七项 Token 图例均可独立勾选，全部取消时显示选择提示；RPM、TPM、并发各展示曲线、最新采样及范围峰值。图表采用独立本地示例数据，随供应商和最近 1 天/7 天筛选变化，提供采样提示；无运行限额配置、阈值线或限流逻辑。

浏览器验证七条 Token 曲线、图例状态保持、供应商与时间过滤、示例无数据时显示破折号和空状态、桌面三列与窄屏单列布局均通过。图表在窄屏使用独立坐标宽度确保刻度可读。密钥页无运行配额，默认额度表单仍只有三个金额字段。开源检查、内联脚本语法和 diff whitespace 检查通过。


## Mars 全局模型列表精简 · 2026-09-11

- [x] 对照标注截图确认：全局模型只显示完整调用 ID，所有内容单行，采购价归供应商。
- [x] 精简全局模型行与定价弹窗，将供应商导航移动到平台管理。
- [x] 验证全局单行、采购字段边界、价格保存和供应商入口。

规格：全局模型行保留调用 ID、供应商、协议、员工结算价、状态和操作；移除模型显示名、上下文、重复上游 ID 和采购成本。员工价格以输入/输出/缓存顺序在一行内展示，完整说明放在表头/表尾。全局定价仅编辑员工价；供应商内部继续管理采购价。宽表仅在窄屏局部滚动。

### 验收

第五版全局表格每行约 61px，仅使用完整调用 ID 标识模型，协议与三项员工价格保持单行；供应商移动至平台管理分组，子模型页仍归属供应商。全局定价弹窗仅编辑员工价，供应商模型页保留采购成本及原定价能力。

浏览器验证六个模型含重复上游 ID 和双协议模型均为单行；1512px 桌面操作列完整可见，390px 页面无外层横向溢出。全局员工输入价改为 1.234 后保存成功，供应商采购价保持不变；供应商页面和弹窗继续显示采购字段。供应商分组、模型筛选、完整调用 ID 搜索和试调用选择均通过，未出现页面脚本错误。开源检查与 diff whitespace 检查通过。


## Mars 成员管理与金额额度收敛 · 2026-09-11

- [x] 确认仅修改交互原型：管理员管理成员；开源额度仅支持金额。
- [x] 新增成员管理及添加、编辑、启停、金额额度操作，与固定个人密钥和日志联动。
- [x] 移除运行配额字段、界面、默认值和模拟限流，验证成员隔离及金额拦截。

规格：成员页展示姓名、邮箱、角色、状态、已用金额和日/7日/30日额度。新增普通成员自动获得固定个人密钥并复制当前默认金额额度；成员停用阻止模拟调用，恢复后密钥内容不变。管理员可编辑成员资料与金额额度，普通成员仅查看个人范围。保留 Token 用量记录，但不提供运行配额配置。

### 验收

第四版入口 `#members` 已添加到管理员“平台管理”分组；新增、编辑、停用/恢复、金额额度、固定密钥和成员日志入口均可交互。成员数据与 API 密钥、总览人数、模拟调用归属、日志成员筛选联动；新增成员只保存在原型本地，不发邀请邮件。成员停用与密钥自身状态分别保留，成员停用时不能通过启用密钥绕过限制。

移除主原型内全部 RPM、TPM、并发字段、默认值、配置表单、表格列、详情区块和模拟限流逻辑，旧本地数据加载时收敛到三个金额字段。保留金额为零禁止消费、留空不限、按员工结算价累计的行为。

浏览器验证：重复邮箱拒绝；默认日额度改为 25 后新成员应用 25、已有成员仍为 50；新增和编辑后仅生成一把固定个人密钥；金额为零拒绝调用，留空恢复后正确归属新成员并累计 0.002520 USD；停用成员阻断调用，恢复和刷新后身份与密钥不变；普通成员没有成员管理入口，直接访问也回到个人密钥，只能查看个人日志。桌面成员/密钥表与 390px 成员页完成布局检查。内联脚本语法、开源检查和 diff whitespace 检查通过。未修改 Rust/Go 或真实业务服务。


## Mars 供应商模型与全局目录调整 · 2026-09-11

- [x] 确认两层入口和标识规范：供应商内展示接入模型，全局使用 `供应商标识/上游模型id`。
- [x] 增加供应商模型专页和入口，更新全局模型列表及调用相关展示。
- [x] 验证跨供应商同名模型、协议与定价隔离、刷新和窄屏布局。

规格：供应商模型页仅展示所属供应商，可绑定模型及配置采购与员工价格；全局列表独立导航，支持供应商筛选、复制完整 ID、模拟调用。上游模型 ID 保持原值，公共 ID 使用稳定供应商标识前缀；密钥可用模型和日志使用公共 ID，不再按上游 ID 跨供应商合并。

### 验收

供应商表的模型数量和“查看模型”均进入 `#providermodels/<供应商标识>`；详情抽屉也提供同一入口，支持刷新恢复和返回供应商。全局 `#models` 独立展示所有供应商模型，支持供应商/文本筛选、配置双价格、复制完整 ID 和指定模型试调用。自定义供应商要求唯一且固定的标识，作用于调用前缀；保留上游 ID，兼容已有本地演示日志。

浏览器验证：ApiGo 导入后全局展示 6 条绑定，Moonshot/ApiGo 的 Kimi 分开保留；修改 ApiGo 员工价格后，Moonshot 价格保持不变。指定 ApiGo Kimi 模拟调用的完整 ID、采购成本 0.002100 USD、员工结算 0.004000 USD 与日志筛选及上游 ID 均一致。成员密钥可用模型保留两种前缀；复制 ID、重复供应商标识拒绝、自定义绑定、刷新持久化、停用供应商禁止试调用均通过。1512px 桌面操作列完整可见，390px 全局/供应商页面无外层横向溢出。全部为原型模拟，未修改业务服务。


# Open-source publication documentation / 开源发布文档

## Mars 交互原型第二版 · 真实 Workspace 对照

- [x] 使用本地 `.env` 登录指定页面，只读检查真实 Workspace 导航、API Key 列表及详情、资料等设计。
- [x] 提炼现有界面保留项与会议纪要要求的删改项，重做独立 HTML 体验。
- [x] 验证接入、模型与协议、余额与价格、角色权限、日志和布局，提供新的体验入口。

本次按用户指定的真实产品设计作为参照；仅修改原型，不修改实际服务数据。凭证不得进入原型、截图输出或文档。

第二版规格：沿用顶部产品栏、264px 分组侧栏、独立页面标题、单层白卡表格及右侧详情抽屉；以 API 密钥为默认页。移除顶部/侧栏 Workspace 切换、默认 Workspace、账户关联及联系人字段；个人资料只保留姓名、邮箱、安全和设备。管理员使用全成员密钥表并配置日/7日/30日结算额度及 RPM/TPM/并发；成员仅自己的固定密钥和调用日志。采购余额属于供应商，员工结算价独立编辑；目录协议仍从企业接口 capabilities 映射。

### 第二版验收

已通过 `.env` 登录用户指定的本地页面，实际检查 API 密钥表、详情抽屉、个人资料和接口健康；仅查看数据及设计，没有编辑实际平台配置。当前健康页显示数据暂不可用，原型图表使用明确标识的独立示例，不代表真实监控状态。

交付：`prototypes/mars/index.html` 为第二版，`prototypes/mars/v1.html` 保留第一版便于对比。第二版独立使用本地存储，支持 `#keys`、`#providers` 等页面入口。移除工作空间选择及多密钥创建入口，保留默认配额、管理员成员表格、个人密钥内容遮罩/复制、右侧三页签详情；供应商接入、模型协议绑定、余额流水、独立采购和员工定价、分位耗时大盘、日志筛选及精简资料均可操作。

验证：浏览器确认结算额度为零时拒绝模拟调用，TPM 不足时拒绝调用，停用密钥阻止调用而不改变密钥内容；普通成员不展示供应商和管理员日志，也无配额修改入口。自定义员工输入/输出价格 1.5/5 USD 每百万 Tokens 后，输入 1000、输出 500 的示例产生采购 0.002100 USD、员工结算 0.004000 USD。ApiGo 接入、调用、余额流水、新增余额、供应商健康范围、采购明细、30 天配置刷新保持、个人资料保存、重置均通过。1512px 桌面与 390px 窄屏检查通过，页面不横向溢出，宽表在容器内滚动。浏览器无 JavaScript error。

源码对照：Website `ConsoleLayout.tsx` 的分组导航、`ApiKeysView.tsx` 的默认模板/表格/右侧抽屉及配额语义、`workspacePermissions.ts` 的个人范围规则。CodeGraph 索引 sync complete；真实登录页面用于验证当前已呈现的设计。`python3 tools/check_open_source.py`、内联 JavaScript 语法和 `git diff --check` 通过。未提交或部署业务实现。

## Mars 交互原型 · 2026-09-11

- [x] 对照企业版模型目录契约与开源供应商逻辑，确认导入字段和未覆盖能力。
- [x] 制作独立 HTML：ApiGo 一键接入、供应商与模型绑定、双价格、个人固定密钥、角色权限、日志和监控。
- [x] 浏览器验证关键流程、窄屏布局、状态保存与重置，交付本地预览入口。

视觉方向：浅灰底色、白色工作面、紫色主操作，采用紧凑表格和清晰留白。
内容结构：供应商作为首页，接入向导作为主流程，模型定价、密钥、日志、监控和个人设置作为可切换页面。
交互方向：侧栏页面过渡、接入步骤切换、详情抽屉；尊重减少动态效果设置。
范围：仅交互原型，模拟目录、调用、余额与权限，不连接实际供应商或修改生产业务。

### 原型验收

交付：`prototypes/mars/index.html`，单文件、无外部资源依赖，可直接打开。模拟状态保存在浏览器本地，平台设置支持重置。不保存真实供应商密钥，不请求实际模型服务。

源码核对：企业版 `src/gateway/models.rs` 的目录响应通过 `capabilities` 表达协议，内部 `api_protocols` 不直接输出；报价保留 `pricing_headline`、`price_items` 与 `time_range_prices`，不含供应商余额。开源版 `control-plane/console/src/api/endpoints/workspaceSupply.ts` 已有账户、报价、余额流水契约，但供应商的单一协议字段与当前三项基础采购价不足以直接表达聚合商多协议和完整复杂报价。此次只交付交互方案，不宣称已完成后端重构。

CodeGraph：两仓索引均为 complete；企业版 sync，开源版 init。开源版语义查询对供给模块召回不足，补充读取上述契约及 `control-plane/internal/biz/workspace_supply.go`；未修改产品运行路径。

浏览器验收：ApiGo 接入、401/无授权模型提示、模拟调用与独立采购/员工结算、厂商直连与模型下拉绑定、定价保存、限额拒绝、成员导航及日志隔离、留存配置刷新保持、数据重置均通过。1440px 桌面及 390px 窄屏完成截图检查；窄屏表格在容器内横向滚动，页面无横向溢出。模拟 Kimi 请求（输入 1000、输出 500）采购扣款 0.002100 USD，员工结算 0.002520 USD。

检查：内联 JavaScript 语法、`python3 tools/check_open_source.py`、`git diff --check` 通过。未修改 Rust/Go，无实际服务调用、部署、提交或推送。浏览器截图与快照经本地 Git exclude 排除。

## English

- [x] Compare both repositories' `main` and `origin/main` before the release change.
- [x] Verify the supply-reservation request path against the Gateway source.
- [x] Update paired READMEs to remove customer retail, wallet, and top-up wording.
- [x] Preserve legacy routing and frozen procurement-cost boundaries.
- [x] Complete release identity, open-source checks, commit, and push on `main`.

### Review

For `workspace_supply_enabled`, Gateway requires an authenticated reservation and uses only the returned request snapshot. The reservation identifies one inference call, freezes the provider offer cost, and is carried in the durable usage report. A missing or rejected reservation fails closed; Workspaces without the flag retain legacy routing behavior. The public console and supply-path contract have no customer retail price, wallet debit, recharge, payment, or subscription flow.

## 中文

- [x] 在发布改动前比对两个仓库的 `main` 与 `origin/main`。
- [x] 按 Gateway 源码核对供给预留请求路径。
- [x] 更新成对 README，移除用户零售、钱包和充值表述。
- [x] 保留既有路由及冻结采购成本边界。
- [x] 在 `main` 完成发布身份、开源检查、提交和推送。

### 验收

当 `workspace_supply_enabled` 启用时，Gateway 必须获得经过认证的预留，并且只使用返回的单请求快照。预留对应一次推理调用，冻结供应商报价成本，并随持久化用量报告传递。预留缺失或被拒绝时直接失败；未启用该标志的 Workspace 保留既有路由行为。公开控制台及供给路径的契约不包含用户零售价、钱包扣款、充值、支付或订阅流程。
# Mars V7 canonical platform identity backend · 2026-09-11

- [x] Add a persisted singleton canonical workspace context with safe fresh/bootstrap and legacy adoption rules.
- [x] Resolve canonical scope server-side for protected APIs and reject explicit cross-workspace scope.
- [x] Make fresh registration atomically join the canonical platform as first admin or later member with one fixed key.
- [x] Add platform context and personal-key reads; enforce admin/member member, key, secret, and amount-limit boundaries.
- [x] Cover concurrency, migration-required, invite acceptance, fixed-key lifecycle, and cross-scope authorization with tests.
- [ ] Run focused Go tests, full control-plane tests/build/vet, formatting, and open-source checks; record review evidence.

规格：平台只有一个持久化 canonical workspace，前端不展示或选择 Workspace。fresh 第一个注册账号原子创建 canonical workspace 并成为 admin，后续注册账号成为 member；只有一个历史 Workspace 时可安全采用，多 Workspace 返回 `migration_required` 且不改数据。服务端从数据库真实 membership 解析 admin/member，拒绝显式非 canonical scope，不信任 JWT role。每个成员只有一个固定 Key，禁止 create/delete/rotate；只有管理员可启停和修改金额额度，所有人只能 reveal 自己的 Key。成员新增继续使用 email invite，接受后成为 canonical member 并在同一事务取得固定 Key。

### Review

已实现持久化 singleton 平台空间、数据库 membership 身份解析、受保护 API canonical scope 注入，以及跨 query/body/default workspace 拒绝。首次并发注册由 PostgreSQL advisory transaction lock 串行化，只产生一个 enterprise Workspace 与一个 admin；后续账号成为 member。单历史 Workspace 原 ID 接管，多 Workspace 返回 `migration_required` 且不写 singleton、不改 owner 角色。

## Mars V7 控制台密钥与成员页 · 2026-09-11

- [x] 核对 Platform/Personal Key、成员页、既有密钥抽屉与真实 API 契约。
- [x] 将旧详情抽屉和金额编辑对话框复用于平台与个人固定 Key，保留本人明文边界。
- [x] 完成员名单、邀请状态、资料/金额分开保存、成员状态保护和默认金额模板。
- [x] 为固定 Key、个人明文和未改额度保存补充前端回归测试。
- [ ] 已通过 Console typecheck、lint 和 test；由根任务统一执行最终 build，避免嵌入产物竞争。

成员邀请仅管理员可发起且角色固定为 member；匹配邮箱注册会在同一事务接受邀请、激活原成员行并创建唯一固定 Key。成员可修改本人姓名/邮箱，状态修改必须独立提交。固定 Key 复制 Workspace 当时的金额默认额度；停用成员不会覆盖 Key 自身状态，Redis runtime projection 强制为 disabled，恢复后原 active Key 自动恢复，管理员单独 disabled 的 Key 不会误恢复。

验证通过：middleware scope 单测；隔离 PostgreSQL 的并发注册、单空间接管、多空间迁移边界、注册接受邀请；PostgreSQL + miniredis 的成员 active/suspended/active 投影与 Key 数据库状态独立性。完整 Go 套件与构建待其它并行模块收敛后统一执行；当前 `cmd/server` 还需要先生成 `console/dist/client`。

## Mars V7 真实四维接口健康监控 · 2026-09-11

- [x] 核对 Gateway 真实指标、标签与现有 Prometheus 查询边界。
- [x] 建立 API Key、供应商、完整模型和时间范围统一查询规格。
- [x] 实现供应商到模型的数据库精确映射，并拒绝未知供应商或模型不匹配。
- [x] 实现 Token、请求/成功率、缓存、耗时分位、RPM/TPM、并发和供应商汇总查询。
- [x] 覆盖 matcher、组合筛选、空分位、多 Pod 并发与供应商分母测试。
- [x] 运行聚焦 Go 测试、格式化、静态检查和开源检查，补充 review 证据。

规格：`GET /api/v1/usage/observability` 仅允许 canonical workspace 的数据库管理员访问；`api_key_id` 使用公开编码 ID，`provider_id` 使用十进制 supply provider ID，`model` 使用完整 `supplier/model` 调用 ID。所有数据区块共享同一过滤范围。供应商筛选通过 `workspace_supply_models`、`workspace_supply_model_offers`、`workspace_supply_providers` 的 workspace 内等值连接解析真实模型，不做字符串猜测。Prometheus 未配置返回显式错误；真实空样本返回空点或 `null` 分位，不生成占位数据。

### Review

`GET /api/v1/usage/observability` 已改为单一真实查询链：canonical workspace 与公开编码 API Key、数据库解析的供应商模型集合、完整模型 ID、统一时间窗口共同生成 PromQL selector。固定 `1h/1d/7d` 接受与 preset 时长严格相等的显式 `from/to`，custom 继续使用服务端受限范围；缺失边界、时长不匹配和未来结束时间均拒绝。请求与成功率读取 `tclaw_gateway_workspace_model_requests_total`，Token 与缓存读取 API Key 模型 Token/观测指标，P50/P95/P99 读取请求耗时直方图，并发读取 API Key 模型 in-flight gauge 且对多 Pod 求和。无直方图样本时分位输出 `null`；Prometheus 未配置保留 `metrics_not_configured` 错误；不生成模拟或占位数值。

供应商模型映射使用 `workspace_supply_models m`、`workspace_supply_model_offers o`、`workspace_supply_providers p` 的 workspace 与 ID 双条件内连接，返回 `m.slug`。未知供应商、未知模型及 provider/model 不匹配均在 Prometheus 前拒绝。供应商汇总仅聚合其映射模型，成功率按各供应商自身请求数计算。

验证：观测 biz/data/service 聚焦测试、完整 `go test ./...`、`go vet ./...`、`python3 tools/check_open_source.py` 与 `git diff --check` 通过。使用 `postgres://postgres@127.0.0.1:55436/mars_test?sslmode=disable` 在独立临时 schema 运行 provider/model workspace 隔离集成测试通过，schema 已由测试清理。

## Mars V7 本地真实请求、结算与观测 E2E · 2026-09-11

- [x] 脱敏核对本地控制面、PostgreSQL、Redis、Gateway 与 metrics 端口及配置链。
- [ ] 启动仓库 mock LLM、当前 Gateway 与独立 Prometheus，确认 readiness 和指标抓取。
- [ ] 通过个人固定 API Key 发起真实 Gateway 请求，验证完整模型 ID 路由、mock 上游响应和用量上报。
- [ ] 从 PostgreSQL 核对供应商采购价与员工结算价的独立计算、预留释放、最终状态和账本。
- [ ] 验证管理员观测接口的 Workspace/API Key/供应商/完整模型/时间范围组合筛选、Token、RPM/TPM/并发、缓存与 P50/P95/P99；验证成员越权拒绝。
- [ ] 运行相关 Rust/Go 检查、开源检查和 diff whitespace 检查，记录 Review 证据与局限。

规格：全部服务仅使用 `.local/mars-v7` 隔离资源与本地端口；不输出供应商密钥、API Key、账号口令、数据库密码或完整 JWT。业务验收必须使用 Gateway 到 mock upstream 再到 Control Plane 的真实网络链路，不以单元测试或手工写入指标替代。

### Review

待 E2E 完成后补充。

## Mars V7 本地真实请求、结算与观测 E2E Review · 2026-09-11

隔离环境通过真实 `Gateway → mock upstream → Control Plane` 网络链完成验收。为允许本地 mock 路由，只修改两条隔离 fixture 供应商的数据库 `base_url`，没有扩大 SSRF 允许列表。修复后的 API Key Redis 投影补齐 Gateway v2 运行配额契约字段；删除单个测试 Key 的 Redis binding/cfg 后，Gateway 通过已配置的内部 hydrate API 冷加载并在首次请求返回 200，正常重建缓存绑定。

冷加载请求产生 24 个输入 Token、7 个输出 Token；数据库中的完整调用 ID 与 Usage 一致，上游模型正确改写为 `same-model`。采购成本精确结算为 0.000035400000000000 USD，员工成本为 0.000071000000000000 USD，Usage 成本使用员工价；Reservation 为 `settled/succeeded`，Usage 与 Billing 均为 settled，且只有一条 settle ledger。

本地 Prometheus 使用与生产契约一致的 `metric_relabel_configs`：按 `workspace_id` 做 modulus 4 hashmod 并生成 `workspace_bucket`。管理员全量、API Key、供应商、完整模型及四维组合查询均成功；组合快照为输入 27、输出 7、RPM 6、TPM 228、并发 1，P50/P95/P99 均有真实样本，缓存命中率为实测 0%，目标供应商请求 2/2 成功，Token、运行、延迟、缓存四类状态均为 complete。供应商与模型错配返回 42201，普通成员返回 40301。最终 Control Plane 重启后只读回归继续通过，四类状态保持 complete，组合 Token 总量为 82，并发峰值为 1。

脱敏证据保存在 Git 已忽略的 `.local/mars-v7/e2e-cold-hydrate-result.json`、`.local/mars-v7/e2e-cold-settlement-result.json`、`.local/mars-v7/observability-e2e-result.json` 和 `.local/mars-v7/final-control-plane-regression.json`。

### Mars V7 1d 并发峰值采样修复 · 2026-09-11

- [x] 将并发 PromQL 改为先跨 Pod、Key 和模型求和，再在每个 bucket 内取总并发峰值。
- [x] 覆盖查询顺序与子查询窗口契约，防止按序列分别取峰后相加。
- [x] 运行聚焦测试，并以本地 1d 观测接口验证短时并发峰值不丢失。

#### Review

并发趋势查询使用 `max_over_time((sum(metric{selector}))[bucket:5s])`：先按当前 Workspace、API Key、供应商模型范围跨 Pod、Key 和模型合并瞬时并发，再对总并发进行 bucket 内峰值采样；显式 5 秒子查询分辨率避免依赖 Prometheus 默认 evaluation interval，也避免分别取各序列历史峰值后相加造成虚高。查询合约测试直接断言完整 PromQL，并拒绝 `sum(max_over_time(...))` 结构；聚焦 data 测试通过。

最新 Control Plane 重启后，真实 1d 四维组合接口返回 144 个 600 秒 bucket，Token、运行、延迟与缓存状态均为 complete；短时流请求的并发峰值为 1，RPM 峰值 0.3、TPM 峰值 8.2，Token 总量 82，延迟分位仍有真实样本。脱敏结果保存在 Git 已忽略的 `.local/mars-v7/observability-1d-concurrency-regression.json`。
## 逻辑模型与多供应商路由设计核对 · 2026-09-11

- [x] 确认最新约束：对外使用逻辑模型 ID，供应商与上游模型 ID 通过独立绑定关联。
- [x] 核对目录导入、模型绑定、请求预留、亲和性和故障切换的现有链路。
- [x] 提出模型目录、供应商绑定、亲和性、切换及计费观测的一致设计。
- [x] 向用户收敛关键策略决策，记录最终约束和源码依据。

规格：本轮讨论设计，不修改产品实现；保留当前工作区其他改动。逻辑模型身份与采购来源分离，不能仅按名称推断不同供应商模型等价。亲和性与切换必须统一考虑协议、能力、供应商健康、余额、流式输出及重复执行。

### Review

CodeGraph sync complete；语义查询对新供给模块召回不足，补充直接源码读取。入口与链路：`globalModels → ListCatalogModels` 按 offer 展开目录；`GatewayEngine → SupplyClient.reserve → workspaceSupplyRepo.Reserve → execution` 完成实际调用。`control-plane/internal/data/supply_catalog.go:150` 导入时拼接供应商前缀，`workspace_supply.go:344` 对带协议绑定校验相同约束。`Reserve:427` 按 priority/id 过滤协议、地址、容量和余额后预留单个 offer。`gateway/src/gateway/engine.rs:479` 在供给模式清空 fallback；通用 fallback 只在同一上游切模型，不是供应商切换。未发现该路径 API Key 与模型亲和性状态；重复 request_id 由 Gateway 拒绝，不能直接用来实现供应商重试。

整合方案：全局目录一条逻辑模型；供应商管理维护凭据与协议地址；模型到供应商绑定维护上游模型 ID、采购成本、能力、权重及启停。按平台、API Key 内部 ID、逻辑模型 ID 建立共享亲和性，选择具体绑定，先筛资格再应用亲和性；切换成功后更新绑定，健康恢复不立即抢回。普通无状态请求仅在安全重放且响应尚未提交时有限切换；依赖供应商会话状态的请求需单独约束。逻辑请求与供应商 attempt 分离，分别冻结调用价格和采购价格，日志及指标记录实际 provider/offer/upstream model，不能再从模型字符串推断供应商。直接采用新的逻辑模型契约。

已确认方向：供应商平等，正常流量按权重分配；请求失败后，在剩余可用绑定中按权重从高到低兜底，不采用默认主备。建议权重配置在模型与供应商绑定上；无有效亲和绑定时按权重选择，已有有效绑定继续复用。同权重备用随机排列，单次请求不重复尝试同一失败绑定，并设总耗时与尝试次数上限。权重为零建议完全退出正常和兜底选择。保持亲和性意味着权重控制新绑定分配比例，不保证实际请求数比例；严格逐请求均衡与 API Key 加模型黏性不能同时保证。

已确认亲和性取舍：API Key 与逻辑模型持续命中同一供应商优先，首次请求即处理黏性会话。建议流程为鉴权与资格筛选后，原子读取或建立共享绑定，再对选定供应商进行采购预留及上游调用；并发首请求只能有一个选定结果，未赢得绑定的请求读取该结果，不可各自调用随机候选。供应商不可用时按照已确认权重降序兜底并协调迁移；更新携带绑定版本，旧请求完成不得覆盖较新的迁移。已有绑定不因权重调整或供应商恢复而主动重分配。验收需覆盖单首请求、跨实例并发首请求、后续复用、权重变化不迁移及故障迁移竞态。

用户已认可首请求黏性与持续绑定方案：有效绑定持续保留，直到供应商不可用或管理员主动重置，不以周期轮换打散。路由策略定稿；权重只用于新绑定分配，故障兜底按剩余可用供应商权重降序执行，并遵守安全重放边界。

用户已认可价格归属：调用价格归逻辑模型，采购价格归供应商绑定，切换供应商不改变调用价格。全局目录展示调用价格，供应商模型列表管理采购价格；请求与供应商尝试分别冻结适用价格，历史结算不受后续价格调整影响。

用户明确产品尚未发布，不考虑旧 ID 迁移兼容。取消兼容别名、旧 ID 映射及双轨过渡，直接按新逻辑模型与供应绑定结构修改 canonical schema、接口、目录和测试，不新增仅用于旧模型契约的迁移流程。

本轮设计已收敛，无待确认的上述产品决策；完成源码核对与设计记录，文档 diff 检查通过。业务代码尚未修改，运行时亲和性、故障切换及新计费链路尚未实现或验收。
## 逻辑模型与多供应商路由实现 · 2026-09-11

- [x] 核对工作区已有改动及已确认设计，划分 Go 供给事务、Rust 请求执行和控制台实现边界。
- [x] 实现逻辑模型统一价格、多供应商权重绑定及新的目录管理接口。
- [x] 实现跨实例原子首请求亲和、持久绑定和管理员重置。
- [x] 实现受限跨供应商故障切换及逐次采购预留、释放和最终结算。
- [x] 更新全局模型目录、供应商绑定管理、中英文文案和实际供应商观测。
- [x] 完成真实 PostgreSQL 并发及结算、Gateway 多上游网络、控制台浏览器验收和全量检查。
- [x] 更新双语产品说明和 Review，明确验证结果与未覆盖边界。

规格：用户已授权实现。对外只有逻辑模型 ID，不做旧 ID 迁移或兼容；新 API Key 与模型组合按权重分配，首次上游调用前共享原子绑定，已有有效绑定持续复用。失败仅在安全重放且尚未交付响应时按剩余权重降序兜底，流式已交付或执行结果不明不得重放。逻辑模型调用价与供应商采购价分离并按请求冻结；各 attempt 单独审计，用户请求只结算一次。保留其他任务工作，不提交或推送混合改动；不删除既有本地数据库。

### Review

实现已落地：逻辑模型统一调用价，offer 独立采购价、协议与权重；共享 PostgreSQL affinity、generation reset、prepared/claim/dispatch、未派发租期回收；Gateway 仅对安全无用量的 429/503 有限切换，采购按 attempt 记账、调用按逻辑请求结算，指标按实际供应商归因。对外目录仅返回逻辑模型和安全供应商摘要。

已通过 Rust 全 workspace/all-features/locked 246 项测试（218 lib、5 load、1 contract、14 Redis E2E、8 mock）、fmt 和 Clippy；Go 全量测试、vet、构建及真实 PostgreSQL Supply 集成；Console 70 项测试、lint、类型检查和生产构建；开源检查与 diff whitespace 检查。第一次并行 Redis 全量执行有一例预期 429 得到 503，单独完整串行复跑以及最终完整串行运行均通过，未将首轮结果当作通过。

本地隔离双 Gateway + 双控制面 + PostgreSQL/Redis + 两个真实 HTTP 测试上游：24 个并发首请求收敛到同一供应商；修改权重不漂移；503 切换到另一供应商并保持；请求中途改调用价，最终仍按 root 冻结价格 3/5/1 计费；失败 attempt 释放、成功 attempt 结算、同一逻辑请求只有一笔预算，27 条逻辑用量均落库，无残留 reserved。回收器在实际运行中释放 prepared 及对应预算；成员可以读取安全目录，管理端点拒绝。首次测试夹具遗漏上游 request ID，另有用量表断言误用 personal 表，修正后核对了 enterprise 用量与双方账本闭环。

跨 Key 双向切换、首次请求双供应商余额不足的锁序回归各连续 20 轮通过；候选供应商统一按 ID 顺序加锁，claim/reset/reaper 使用一致的亲和与预留锁序。最新二进制的双 Gateway 实际请求再次成功并完成结算，嵌入页面与最新生产构建字节一致。浏览器验收通过：目录一条逻辑模型关联两个供应商；统一调用价修改后刷新保留；供应商报价只选择单一协议也能保存，采购价和权重修改后刷新保留；管理员按 Key 重分配成功。修复了协议组将每个复选框标为 required 导致无法提交的问题，并允许权重 0。浏览器控制台无错误，桌面与 390px 窄屏已检查；横向滚动限制在模型表格内。双语产品说明已人工核对。保留原有工作区改动及既有本地数据库；本任务未提交、推送或部署外部环境。

# Supply affinity and failover backend · 2026-09-11

- [x] 将统一调用价格移动到逻辑模型，将采购价格、权重和上游能力保留在 offer。
- [x] 增加 PostgreSQL 持久亲和表及多 attempt 预留链，保证首次并发原子收敛。
- [x] 实现显式失败重试、采购预留释放、逻辑价格冻结及单次员工预算占用。
- [x] 增加管理员按 API Key 与逻辑模型重置亲和性的接口。
- [x] 补充 Go 单元与真实 PostgreSQL 并发、权重、故障迁移、竞态、价格及账本测试。
- [x] 运行聚焦测试、Go 格式检查并记录 review。

### Review

逻辑模型 ID 已与供应商标识解耦，统一调用价格只存逻辑模型；offer 仅保存供应商采购价、上游模型、协议、Token 上下界、权重和启用状态。平台成员目录使用独立安全投影，不暴露采购价、上游模型、密钥或余额。

PostgreSQL advisory lock 与持久 affinity 行保证同一 Workspace、API Key、逻辑模型的并发首次请求收敛到一个绑定。无绑定时按权重随机，已有绑定持续稳定；失效迁移按剩余权重降序、同权随机，权重零不参与。管理员重置保留 generation tombstone，避免删除重建产生 ABA。

预留采用 prepared、claim、dispatched 两阶段：Gateway 发上游前必须原子 claim；未 claim 的 30 秒 lease 由后台回收器释放，已 dispatched 不按超时归零。429/503 retry 使用 previous reservation 链，逐次采购预留、失败审计和 offer cooldown；统一价格与员工预算只从 root 冻结和占用一次。reply lost 时仅释放仍 prepared 的 child，禁止对已 dispatched child 作未知零成本推断。

验证通过：Go biz/data/service 聚焦单元测试；真实 PostgreSQL integration 覆盖并发亲和、weight 0、权重变更不漂移、claim 单赢家、管理员 reset、stateful 无亲和拒绝、prepared lease 回收、429/503 failover、价格冻结、单 root 预算、reply lost 清理、采购与员工账本及幂等结算。未运行根级开源检查，由根任务统一执行。

## 供应商报价权重 0 契约对齐 · 2026-09-12

- [x] 核对后端允许权重 0 且其退出新请求选择的契约。
- [x] 将报价编辑与目录导入的前端下限、校验和提示对齐为 0。
- [x] 运行前端测试、类型检查、静态检查与生产构建。

### Review

修正模型协议的组级校验：每个协议复选框不再被原生 required 阻止提交，显式要求至少选择一个协议。重嵌入后浏览器确认只选择 `openai_chat_completions` 仍可保存；采购输入价 1.01 和权重 101 在刷新后保留，报价更新与 API Key 重新分配均返回 200。桌面与 390px 截图已检查，控制台无错误。

规格：权重为 0 的已绑定供应商报价不参与新的请求分配和兜底；调整其他正权重不改变已有有效绑定的路由结果。

## 开源 SQL 与本地测试数据清理 · 2026-09-12

- [x] 核对本仓库测试进程、数据库、Redis 数据和本地凭据，清理可确认的测试资产。
- [x] 对照实际路由、后台任务和数据访问，界定核心 schema 与商业化残留。
- [x] 删除无用 SQL 与商业化数据库定义，同步必要的运行依赖和开源检查。
- [x] 验证空库初始化、核心账号/Key/供应路由/预算结算，以及 Go/Rust/开源检查。
- [x] 清理本轮验证生成的数据与进程，更新 Review 和纠正经验。

规格：用户要求清理测试数据，并避免公开无用或商业化数据库定义。保留已确认的供应商采购账本、逻辑模型调用价、金额预算和账号安全功能。删除只针对能确认归属本仓库的测试资源，不触碰其他项目资源；schema 以未发布产品的新库初始化为准，不保留商业旧表的兼容定义或重复历史 SQL。原有未提交改动继续保留，不提交或推送。

### Review

canonical `control-plane/migrations/001_schema.sql` 的逻辑表从 84 张减至 68 张。删除支付方式、订阅、充值、退款、发票、企业审批、账单导出，以及无调用的旧审计、邮件投递、路由事件、折扣视图、热度快照和幂等表，共 16 张；删除关联商业枚举、Stripe/发票/可退款余额等字段、历史 ALTER 兼容语句与回填种子。删除重复预算片段及已并入 canonical 的旧供应商 URL SQL，仓库只保留一个 schema SQL。保留 MFA、账号与固定 Key、采购账本、逻辑模型、USD 预算和精确用量结算。

服务装配不再创建支付、订阅、企业审批和账单导出模块；对应 HTTP 入口与 worker 已解绑。GC 和分区回收不再访问已删除表。旧商业仓储函数仅作未装配的编译兼容代码保留，本轮不声称已删除全部商业源代码。根开源检查新增 schema 边界校验，禁止商业表/列、样例数据、历史回填与重复 SQL；中英文 README 已同步说明新库初始化边界。

验证：新 PostgreSQL 空库初始化与重复执行成功，实查 68 张逻辑表；`go test ./...`、`go vet ./...`、服务构建通过；配置真实 PostgreSQL/Redis 后全 data integration 通过（13.627 秒）。Rust fmt、严格 Clippy 与 workspace 246 项测试通过；4 项 schema guard 回归及两套开源检查通过。双控制面与双 Gateway 的 24 个并发首请求绑定一致，权重变化不漂移，503 切换及流式调用成功，冻结价格、单笔 root 预算、管理员重置和成员权限均通过。最终含重置后请求共 28 条用量落库，采购与预算未结算预留均为 0；运行日志没有缺表或缺列错误。启动日志存在分区并发创建的 duplicate relation 记录，实际用量结算通过，不将本次结果表述为无错误日志。

旧测试 PostgreSQL、Redis、Prometheus 容器及其匿名卷已删除，旧 PostgreSQL 中 7 个测试数据库随之移除；旧本地服务、mock、测试凭据、RocksDB outbox、日志和截图已清理。本轮两个临时数据库、Redis、4 个服务进程、两个匿名卷及全部临时凭据/测试文件也已删除。最终检查：5 个旧/新测试容器均不存在，12 个本轮验证端口关闭，`.local` 剩余文件数为 0；未修改其他项目容器。未暂存、提交、推送或部署外部环境。

## 开源核心数据层移除商业表依赖 · 2026-09-12

- [x] API Key 创建仅接受余额结算，并移除 hydrate 中订阅语义残留。
- [x] usage 余额结算不再访问可退款余额列，明确拒绝旧 coding plan 结算。
- [x] 从 GC 接口、worker 与 data 实现中删除充值会话清理路径。
- [x] 同步 Wallet/BillingRecord 的最小 GORM 字段与 bootstrap 默认值。
- [x] 调整直接受影响测试并运行 `go test ./...`，记录 Review。

### Review

核心账户创建、固定 Key、hydrate、余额扣费、月消费、信用额度、金额预算与 supply 结算不再读取被删除的订阅、支付、充值或发票表。旧商业仓储函数仍仅作为未装配的编译兼容代码保留；已删除列在 GORM 模型中明确忽略，当前余额查询、创建、调账与账单流水均不读写这些列。API Key 创建和 usage 报告入口只接受 `credit_balance`，data 结算亦拒绝其它类型；充值会话 GC 已从接口、worker 和实现中完整删除。

受影响 biz、data、service 测试及 `go test ./...` 全部通过；`git diff --check` 通过。

后续 canonical PostgreSQL 集成清理删除了充值退款、账单导出、对象存储导出和充值对账单的失效用例；钱包 admission 用例保留通用调账与 usage 结算投影，日结算 fixture 只使用 `balance_adjustment`。分区回收不再查询已删除的账单导出任务表。给定 PostgreSQL 与 Redis 容器上的上述核心集成回归全部通过；spend budget fixture 已切换到 canonical schema，全 data integration 随后通过。


## 按开源产品范围收敛数据库 · 2026-09-12

- [x] 按实际产品能力核对剩余 schema，确认内容运营、商业折扣和用量分表依赖。
- [x] 删除法律文档、资讯、公告及折扣模块的源码、入口、数据库定义和失效测试。
- [x] 将个人/企业用量统一为 usage_records，同步查询、聚合、分区、结算和测试。
- [x] 审查其它外围表，仅保留当前功能所需定义，更新 schema 防回归检查和中英文说明。
- [x] 完成空库、真实 PG/Redis、Go/Rust 与开源检查；清理本轮全部临时测试资产。

规格：本产品尚未发布，直接修改唯一的空库 schema，不保留旧分表、兼容视图或迁移回填。Workspace 作为数据隔离键保留，但用量存储不按个人/企业划分。删除产品不提供的法律文档、资讯、公告和折扣模块，而非仅关闭 UI 或解绑服务。保留账号安全、管理员初始化、成员、固定 Key、逻辑模型、多供应商采购、金额预算、日志和运行观测。现有工作区修改保留，不提交或推送。

### Review

唯一 schema 的逻辑表从上一轮 68 张减至 52 张。删除法律文档及签署关系、资讯、公告及投放关系、广播、Workspace 模型折扣、旧模型兼容表、无本产品读写的通知渠道和成员邀请表；同时删除相关业务、仓储、服务、HTTP 路由、邮件、后台任务、控制台邀请入口及失效测试。移除折扣字段映射、折后金额别名与展示，保留唯一的实际费用。清理已解绑的旧结算消息实现及其过期元数据。

个人和企业用量合并为 `usage_records`，查询、日志、日聚合、日结算、分区和回收统一使用该表，并通过 `workspace_id` 隔离。明细统一保留 180 天，日志载荷的保留策略独立配置。真实 PostgreSQL 测试确认两个 Workspace 可以记录相同 request ID，分别扣费、查询与聚合，不串用量。成功但没有明确价格的记录标记为费用不可用且未结算，不能把未知金额当作免费。

空库首次及重复初始化均通过，实际 52 张逻辑表与 schema 定义逐项一致。Go 全量测试、vet 和服务构建通过；真实 PostgreSQL/Redis data integration 通过。控制台 70 项测试、类型检查、lint 和生产构建通过；Rust fmt、严格 Clippy 和 workspace 246 项测试通过。5 项 schema 防回归测试、根目录及控制面开源检查、diff 格式检查通过，中英文说明已同步核对。集成测试中一次既有并发 outbox 领取断言出现领取数 0，完整重跑通过，随后针对该用例连续 20 轮通过；未将重跑通过等同于已定位其偶发原因。

本轮 HTTP smoke 覆盖一次性管理员初始化、管理员登录和创建成员、固定 Key、供应商及逻辑模型、供应商余额调账幂等、reserve/replay/claim、重复用量上报与真实日志查询。验证统一用量只有一条，调用费用为 0.0031 USD、采购费用为 0.0011 USD，采购和预算预留均归零；成员无法查询管理员日志。此 smoke 使用模拟的上游用量事实，未将其表述为本轮真实 Gateway 发往上游的端到端验收。

最后补充了 Raw 用量携带工具费用仍缺模型价格，以及显式零值伴随价格不可用标记的回归；最终 Go 测试再次通过。两个专用 PostgreSQL/Redis 容器及其两个匿名卷已删除，其中三个测试数据库一并移除；临时服务已退出，两个数据库端口均关闭，`.local` 剩余文件数为 0。旧支付、订阅等模块仍有未装配的源码，本轮不宣称已清空全部商业源代码；既有工作区改动保留，未暂存、提交、推送或部署外部环境。


## 单 Workspace 领域模型简化评估 · 2026-09-12

- [x] 核对产品仅有单 Workspace 的约束及身份解析、初始化与请求适配链路。
- [x] 审查 Workspace 关联表，区分实例配置、多租户兼容与成员/交易业务关系。
- [x] 形成单实例目标模型、变更边界及验收建议。

规格：本轮先回应 Workspace 关联是否应继续简化的架构问题；以单实例、多用户、管理员/成员两种角色为目标，不再把多 Workspace 兼容性当作开源需求。方案保留用户与 Key 归属、成员额度、供应商采购、用量和审计权限；实现范围在目标模型明确后再收敛。

### Review

结论：当前实现是单 Workspace 的产品外观叠加旧多租户数据模型。`data/platform.go:40` 经 platform_contexts → workspace_members 解析身份；`middleware/platform_scope.go:28` 自动向 query 与 JSON 注入 workspace_id；`data/auth.go:160` 首次管理员仍创建 enterprise Workspace，随后创建 canonical 映射及成员关联。单实例并不需要这些租户选择与兼容层。

推荐目标：以单实例、多用户建模；合并 workspaces 与 platform_contexts 为一份实例配置，删除个人/企业类型、默认 Workspace 与历史接管；审查日志/审计策略后并入实例配置。身份只保留一个稳定用户标识：在没有账户跨平台加入/退出需求时，workspace_members 的角色、访问停用状态及额度职责可迁入 users 或按 user_id 关联的额度配置，而不必为了兼容 member_id 再造 platform_members。账户关闭与管理员暂停访问的状态语义仍需分别保留。API Key、日志、审计和预算统一引用用户，保留软删除后的历史归属与原子权限校验。

供应商、逻辑模型、offer、亲和、采购预留、账本和预算分配保留各自业务关系；移除它们的 Workspace 前缀、租户列和冗余复合键，不将有真实交易语义的关联误删。公开 API、JWT、Redis 快照/失效、Go 查询、Rust Gateway、SQL 约束和前端必须按同一契约收敛。幂等键需验证请求 ID 的作用域后选择，不能直接去掉列并假定全局唯一。未发布产品无需保留旧 schema 迁移兼容。

验收重点调整为：一次性初始化、管理员/成员权限、固定 Key 的唯一归属、停用即时失效、成员日志隔离、用户额度、供应商亲和与采购结算，以及重放幂等；不再把构造两个 Workspace 的测试作为开源核心边界。

CodeGraph：sync 完成，767 个文件、14720 个节点、45087 条边；查询覆盖 ResolveIdentity、初始化、PlatformScopeFilter 和 ResolveAccess 链路。SQL 为索引盲区，使用 schema 与直接源码读取补足。此轮仅完成架构评估与经验记录，未修改业务代码、schema 或创建运行环境；不承诺未经实现验证的目标表数。


## 单实例多用户模型重构 · 2026-09-12

- [x] 固化实例配置、用户身份、Key归属和幂等契约，核对并行修改边界。
- [x] 合并Workspace与成员结构，重构初始化、登录、成员权限和Key生命周期。
- [x] 移除供应、预算、用量、路由和观测的租户列及缓存/协议维度。
- [x] 收敛控制台与HTTP接口，更新唯一schema、防回归检查和中英文说明。
- [x] 验证新库初始化、角色与Key隔离、停用失效、额度与采购幂等，并运行Go/Rust/前端检查。
- [x] 清理临时测试资产并记录Review。

规格：用户确认按单实例、多用户收敛；不保留旧租户适配或数据迁移。用户ID是唯一成员身份，账户生命周期与访问停用分别保留；实例设置为单例。保留既有管理员保护、账号安全、固定Key、成员额度、采购和用量账本。既有未提交改动保留，不提交推送。

### Review

唯一空库 schema 从 52 张逻辑表收敛到 48 张。实例配置、日志及审计策略合并到 platform_settings；用户直接承载角色、访问状态和额度，Key 与用量归属统一使用 user_id。移除 Workspace 关联、租户列、ID 注入、旧内部供应路由与无生产者的 Gateway runtime/probe 链；采购、亲和、预算及账本关系保留，幂等按 API Key + request ID 隔离。首次与重复初始化通过，数据库实查旧身份列为 0。

控制台使用真实用户会话与设置就绪状态启用查询，不再伪造 Workspace ID/type；修复日志 user_name 映射与管理员月消费常量 0。成员月消费改用 SUM(cost_usd) 的精确金额读投影，避免逐条取整为分后的金额放大，未改变结算账本写入。真实浏览器确认概览、Key、成员与日志取数；管理员可见全部 4 条日志，成员登录后只见本人 3 条且无管理员导航。恢复成员访问不会隐式启用已停用的 Key。

验证通过：根 make check、6 项 schema 防回归测试、control-plane make check（Go 全量测试、vet、格式检查及前端检查）、服务构建；真实 PostgreSQL/Redis 全 data integration 最终 14.391 秒。Console 74 项测试、typecheck、lint 和生产构建通过。Rust fmt、严格 workspace Clippy、workspace all-features 测试通过（含 215 项 lib 与 14 项 Redis E2E）；指标最终 user 命名另经 13 项专项回归与主程序构建验证。最终 diff 格式检查通过。

真实 Rust Gateway → 本地 HTTP 模拟上游 → Go/PostgreSQL/Redis 链路覆盖非流与流式、两个用户共享请求 ID、暖缓存 Key 停用。3 次成功请求精确调用费用共 0.0093 USD、采购费用共 0.0033 USD，采购与金额预算预留均结清；停用后的第 4 次请求在上游前被拒绝，记录为不计费用的失败。测试夹具曾缺少上游请求 ID，以及报告用量超出输入预留，分别触发拒绝与待确认保护；补全真实协议要求后正常结算通过。没有连接真实供应商；Prometheus 未配置为本轮浏览器后端，不将指标查询单测或页面加载称为实时观测端到端证明。

本轮 4 个测试数据库随两个专用容器删除，两个匿名卷也已删除；临时 Go/Gateway/模拟上游/诊断代理与专用浏览器会话已关闭，8 个相关端口关闭，.local 剩余文件数为 0。临时凭据、日志、截图及 outbox 已清理；handoff 保持本地排除。保留既有工作区改动，未暂存、提交、推送或部署外部环境。

## 单实例 Go 供应与用量事务链 · 2026-09-12

- [x] 梳理供应、预算、用量、路由的 biz/data/service 契约与 SQL 表映射。
- [x] 删除 WorkspaceID、WorkspaceType、MemberID，统一归属为 API Key 的 UserID。
- [x] 将 workspace_supply、workspace daily settlement 等接口与 SQL 收敛为单实例表。
- [x] 保留供应账本、亲和、预算锁序、用量 exactly-once 与 Key+request 幂等。
- [x] 更新单元及集成测试，并完成相关 Go 回归。

规格：依据 `.handoff/2026-09-12-single-instance-contract.md`，直接面向新库重构，不增加旧 schema 或接口兼容层，不以固定平台 ID 替代 Workspace。根代理负责 schema、`data/models.go`、API Key 全链与主装配；本节负责供应、预算、用量、路由事务链。

## Console 默认 Workspace 清理 · 2026-09-12

- [x] 核对默认 Workspace 字段、创建/切换入口与 legacy state 的实际调用方。
- [x] 删除无效的创建/切换 UI 和认证测试夹具字段，收窄无调用方的 legacy state 接口。
- [x] 运行受影响 Console 测试、类型检查与静态检查，记录 Review。

### Review

删除未被引用的 Enterprise Workspace 创建/切换对话框和始终为空的顶部 Workspace 徽标；认证测试夹具不再伪造 `default_workspace_id`。旧状态适配器已由下述单例平台状态根治工作完整替换，工作区列表、活动 ID 与切换函数均已移除。`npm test`（70 项）、`npm run typecheck`、`npm run lint` 和 `git diff --check` 均通过。

## Gateway Workspace 协议收敛 · 2026-09-12

- [x] 核对 Gateway supply、准入、转发和配额中 Workspace 契约的生产调用链及测试边界。
- [x] 改用平台 supply 路径，删除失效的 Workspace 余额、配额 Scope、错误码和请求头兼容分支。
- [x] 运行受影响 Rust 测试、格式化和静态检查；协调 Go 路径改动后复验。
## Console 单例平台状态根治 · 2026-09-12

- [x] 梳理 `useConsoleState`、平台上下文及活跃页面的查询启用和缓存边界。
- [x] 移除伪造 Workspace ID/type 与 owner/manager 兼容，改为真实用户会话边界和平台设置就绪状态。
- [x] 将活跃页面迁移到平台视图、`ready` 与 `sessionKey`，删除未使用的旧商业状态入口。
- [x] 增加行为测试，验证登录用户在平台设置就绪后会真正启用查询，并验证切换用户隔离缓存。
- [x] 运行 Console 测试、typecheck、lint、生产构建和差异检查。

规格：单实例 Console 不生成或传播任何 Workspace/Platform ID 占位值。查询仅在真实 `userId`、平台 settings 和上下文加载完成后启用；React Query key 使用真实用户 ID 隔离会话。权限只有 `admin` 与 `member`，不保留 personal/enterprise、owner/manager 分支。页面保持现有 UI 与 API 行为。

### Review

CodeGraph 索引同步完成；确认根因是 `PlatformContext` 已获得真实用户身份，但旧适配器丢弃该身份并用空 `workspace.id` 同时充当请求启用条件和缓存范围。状态现统一返回平台视图、`ready` 与真实用户 `sessionKey`；平台 context/settings、概览、日志、路由、账单、API Key、用量、操作记录和供应商查询均按用户隔离，并只在身份与 settings 完成后执行。平台 Key 详情也不再使用固定 `platform` 缓存占位。

已删除 `legacyWorkspace.ts`、旧 Workspace permission 文件与 personal/enterprise 引导死文件；移除 personal/enterprise、owner/manager、Workspace service Key 分支，以及状态适配器中没有消费者的商业 setter。新增运行逻辑测试覆盖已认证用户查询启用、缺失身份/settings 时禁用及切换用户缓存边界变化。

验证通过：Console 73 项测试、TypeScript typecheck、oxlint、生产构建、`git diff --check`；精确扫描未发现 `legacyWorkspace`、`workspace.id`、`currentWorkspaceId`、personal/enterprise 类型分支、owner/manager 权限分支或固定 `platform` 查询占位。

真实浏览器复验确认 Overview 已发出 summary/trend/keys/member 请求，展示月消费 `$0.01`、1/2 Key、2 名成员和 4 次请求；没有模型的拒绝记录不再进入模型成本项。Logs 展示 4 行，三条成功请求分别为 `$0.0031`，管理员与成员名称均来自服务端 `user_name`。成员消费的小数金额由后端只读聚合修复，本前端任务未改变账本写入。最终前端验证为 74 项测试、typecheck、lint、生产构建及 diff 检查全部通过。


## 开源认证与消费账单收敛 · 2026-09-12

- [x] 固化删除范围、消费账单契约及并行修改边界。
- [x] 移除 OAuth、2FA、邮件通知及相关账号流程、接口、配置与表。
- [x] 删除平台充值钱包、信用余额准入和日结投影，按精确消费明细即时查询日/月账单。
- [x] 删除后台任务编排；请求上报直接幂等结算，用量查询不再依赖定时聚合或分区任务。
- [x] 收敛控制台、唯一 schema、防回归检查和双语说明。
- [x] 验证密码登录/权限、无钱包调用、日月账单金额与边界、同步结算重放及完整回归。
- [x] 清理临时测试资产，记录验收结果及未验证边界。

规格：保留空库管理员初始化、账号密码登录、管理员创建成员、本人修改密码、固定 API Key、用户及 Key 金额额度、供应商采购及模型路由。删除 OAuth 与 2FA 全链路、平台钱包/充值/信用额度、通知/邮件、后台任务框架及任务配置。保留请求生命周期所需并发处理与缓存机制，不以改名方式保留定时业务任务。消费记录作为账单事实，按平台 IANA 时区的自然日/月汇总，精确 SUM(cost_usd) 后展示；管理员查询全局账单，成员仅本人；当天/当月实时累积，不创建余额快照或日/月账单生成任务。内部消费上报在成功响应前完成数据库事务与幂等结算，不依赖 event_outbox。原有供应商余额代表采购资金，按此前明确需求保留；它不再作为用户充值钱包。无旧 schema 兼容迁移，不暂存提交推送；保留现有未提交成果。

### Review

已完整删除 OAuth、2FA、账号绑定、密码找回邮件、设备管理、通知和邮件模块；保留首个管理员初始化、管理员创建成员、密码登录、刷新与退出、个人资料和本人改密。控制台只展示密码登录与个人资料/改密，旧 OAuth、MFA、通知及日志留存配置 API 实际返回 404。

删除用户钱包、信用余额、钱包准入、日结投影、业务 event_outbox、任务框架及通知/聚合/分区/清理 worker。唯一 Schema 从本轮开始时的 48 张逻辑表减为 28 张，usage_records 为普通表。供应商采购余额、采购账本、成员及 Key 花费上限继续保留。Platform 收到消费报告后在同一 PostgreSQL 事务中完成采购/预算结算和事实写入，提交后确认；Gateway 的本地持久化送达队列及重试保留，不属于平台定时业务任务。未发出的过期采购预留在后续预留请求中回收，已发出的未知结果保留待确认。

消费账单直接按平台 IANA 时区的自然日/月聚合精确 usage_records.cost_usd，管理员读全局、成员只读本人。接口金额使用十进制字符串，控制台完整显示小数精度。同步结算覆盖 managed tool 费用、unknown 到 confirmed 的最终事实回填，以及终态精确重放；冲突结果、Token 和身份被拒绝。独立复核确认三处状态转换问题修复。额外修复模型列表跳过停用 Key 检查的缺口。

验证通过：Go 全量测试与 vet；完整 PostgreSQL/Redis internal/data integration；Rust fmt、clippy 和 workspace all-features 测试共 243 项；控制台 typecheck、lint、50 项测试及生产构建；双层开源检查、7 项 Schema 检查和 diff 检查。PostgreSQL 验证包含纽约夏令时 23 小时日界及成员范围，数据库 session 使用另一时区。

真实 Rust Gateway 与 Platform、PostgreSQL、Redis、本地模拟上游联合验收：普通/流式共 3 次调用、两把 Key 复用相同 request ID，消费总额 0.0093 USD、采购成本 0.0033 USD；预算预留归零，账单金额与用户范围一致。浏览器完成管理员/成员密码登录、日/月切换、中英文、精确金额和入口检查；管理员月账单 0.0093 USD，成员日/月账单 0.0031 USD。实际停用成员后，已有会话与已缓存的 Gateway Key 均被拒绝。

测试使用隔离数据库与本地模拟上游，未请求真实供应商、未验证外部指标服务或部署环境。临时进程、容器、匿名卷、凭据、日志、浏览器会话和本任务截图均已清理，原有参考截图保留。没有暂存、提交、推送或部署，既有未提交成果保留。


## 开源 Gateway 同步用量上报 · 2026-11-04

- [x] 核对请求结束、Platform 确认及取消后的用量收集边界。
- [x] 将上报器改为等待 Platform 单条报告确认，移除运行时 outbox、批处理与补报扫描。
- [x] 收敛非流式/流式响应生命周期及失败处理，覆盖延迟确认、拒绝、取消与重试。
- [x] 同步部署、配置、指标与双语文档，保留旧数据并说明升级前排空要求。
- [x] 执行相关测试、格式、lint、构建及仓库检查，记录 Review。

规格：用户明确要求开源版改为同步上报 Platform。非流式请求在确认前不返回成功；流式保持增量输出，确认后才发送成功终帧或结束。直接上报在同一次调用中最多三次、总预算十秒，以相同 request_id 幂等重试；不使用本地持久队列，不承诺进程崩溃后自动补报。recorded 与 settled 分别表达事实持久化及结算结果。客户端断开仍在当前进程中有界收集上游用量并上报。已有 UI 等未提交内容保留，不提交、推送或部署。


### Review

Gateway 已改为在请求生命周期内直接等待 Platform 的单条报告确认；三次尝试共用 request_id，总预算十秒，严格核对 HTTP 成功、recorded=true 和相同 request_id，不把 recorded 等同于 settled。移除主运行时的 redb outbox、磁盘补报、批处理探测、相关参数及指标，删除主 crate 的 redb 依赖和 Compose Gateway 数据卷挂载。旧存储转换工具仅用于旧版本历史维护，不读取、迁移或删除现有用量卷。

非流式响应最多缓冲 64 MiB，确认前不交付成功响应；流式从终态提示开始暂存最多 4 MiB / 1,024 帧尾部，继续读取独立 usage 帧，到真实结束后上报，确认后才交付成功终帧。上报失败返回非流式 502 或流式 body error。保留读取中断前可解析的原生用量和首帧时延。已准入执行及已构造报告以有计数、受监督的请求任务继续运行，父请求取消不会终止它们；进程关闭有界等待这些任务。进程崩溃或重试耗尽后没有本地队列自动补报，未知结果和已产生的费用需按业务事实核对。

独立只读复核推动修复了请求 panic 观测、提前拒绝报告的取消保护、非流式首帧时延与 partial usage 保留，并检查了后置 usage 帧的完整性。make verify-gateway 全部通过：两种 feature 配置均完成 217 项 lib 单元测试、14 项 Docker/Redis HTTP 集成测试及其它 workspace/工具测试；Rust fmt、严格 Clippy 和无默认 feature 主程序构建通过。make check（CHECK_BASE_REF=HEAD）、两层开源检查（同一基线）、Compose 基础/TLS 配置及 diff 格式检查通过。全历史检查先前已知的中文提交信息违规仍属历史问题，本轮没有重写历史。

集成测试的 Platform 端使用解析真实报告并返回匹配确认的本地 HTTP 夹具，不模拟真实 PostgreSQL 事务结算；未连接真实供应商，未进行新镜像构建或部署。测试镜像经本机已有 crane 从官方仓库拉取并导入本地 Docker，未改 Docker 全局配置。原有 UI、未跟踪 PRODUCT.md 等改动保留，没有暂存、提交或推送。


## 同步用量上报边界回归补全 · 2026-11-04

- [x] 对照已知覆盖缺口划分 HTTP、协议、进程生命周期与真实结算场景。
- [x] 补充真实 HTTP 重试状态分类、确认故障、请求一致性与退避时序断言。
- [x] 补充各协议、流式尾部容量与分片、错误后读取、取消边界，复现并修复缺陷。
- [x] 补充真实 TCP 断连与 SIGTERM 完成/超时测试。
- [x] 运行真实 Gateway/Platform/PostgreSQL/Redis 的丢确认、幂等结算及拒绝闭环。
- [x] 接入 Make/CI，执行完整检查并独立复核，记录剩余验证边界。

规格：用户明确要求补全前轮列出的边界测试。测试覆盖调用方可观察行为及真实业务事实，不以替身确认代替数据库事务结算；本地依赖全部为任务专属临时容器/进程，不使用现有数据库或卷。现有 UI 和同步上报改造保留，不提交、推送或部署。


### Review

本轮补齐同步上报的真实 HTTP 状态分类、确认丢失/截断/无效、同报文重试与退避时序；Gemini、Responses、embeddings 的确认门禁，分片用量/终帧、trailer、空帧、4 MiB 与 1,024 帧恰好/超限及错误后再次读取；非流式容量在零值、低于/恰好/超过上限、单帧/多帧均有行为断言。真实 TCP 生命周期测试以连接复位后代理连接计数归零作为断连屏障，覆盖普通请求和提前拒绝的上报、提交前/后的 SIGTERM、连接仍在和已断开两条路径，以及应用错误退出码、实际关闭时限和日志证据。测试没有用读到部分原始 SSE 前缀当作完整终帧。

新增全栈脚本实际运行 Rust Gateway、本地模拟供应商、回调故障代理、Go Platform 和独立 PostgreSQL/Redis。普通和流式报告在真实数据库提交后丢掉首次确认，所有后续确认共用门禁；验证内容可渐进到达、完整成功事件在确认前不可见、相同原报文重试、上游仅调用一次。另向真实 Platform 并发重放原报文，核对每请求仅一条供给预留、用量和采购结算、精确采购余额、成员/Key 六个预算桶的花费与零预留。真实 Go 400 拒绝后，花费不变且未知预留保留。测试自建随机容器、临时目录和配置，隔绝已有 dotenv；清理失败会失败退出。

边界测试复现并修复三类真实缺陷：流式最后一个数据帧声明结束时缺终态仍正常 EOF；错误后再次读取可能释放缓存成功终帧；Platform 两处将可空 UserID 指针地址当作用户身份比较，导致相同报告重试和未知确认被错误拒绝。用户身份回归先稳定复现四个失败子例，按值比较后通过，并保留 nil、显式零和不同用户的区别。

独立复核检查了实际测试与调用链，推动消除仅等待 EOF、忽略 trailer、重试观察窗口过短及仅用非零退出码判断 deadline 的假阳性；最终复核未发现本轮新增缺陷。Make 新增 verify-usage-settlement 并纳入 verify，CI 新增受影响路径触发的结算 job 并接入最终聚合门禁；本地验证路径匹配以及失败/取消会导致非零退出，远端 CI 尚未运行。

最终 CHECK_BASE_REF=HEAD make verify 全部通过：前端 68 项测试、lint/typecheck/build，Go 格式/vet/常规全量测试与构建；Rust 两种 feature 配置各 230 项 lib 测试及 20 项真实 HTTP/Redis 集成，严格 Clippy、格式和构建通过；真实 Go/PG/Redis 结算脚本通过，测试容器无残留。双语验证说明与覆盖矩阵已同步。全历史英文提交检查的既有问题未改写，真实外部供应商和部署仍未验证；未暂存、提交、推送或部署，原有 UI 和其它工作区改动保留。


## Lyra Engine 开源集成 · 2026-11-04

- [x] 导入完整 Rust Engine、协议与测试，沿用 AGPL-3.0-only，检查公开内容。
- [x] 接入 workspace、单二进制角色入口，核对并记录尚未接入的 Gateway/Platform 合同。
- [x] 补齐英文注释与中英文使用说明，明确可运行范围。
- [x] 执行构建、测试、开源检查及独立审查，记录证据与缺口。

范围：用户确认开源整个 Lyra Engine（含运行入口、协议与测试）。保留已有未提交改动；不暂存、提交、推送或部署。开源源码注释遵从目标仓库英文约定，用户交流与内部任务记录使用中文。

### 集成边界与 Review

完整公开 Engine crate、三协议 JSON/SSE、Auto schema5、会话、取消、执行报告及 Gateway/Platform/Redis 适配器；仅排除企业仓库专用 AGENTS.md。保留库中的组合监督实现，但 OSS 产品入口只接受 gateway（默认）与 engine。开源 Gateway/Platform 当前缺少受委托原子调用、组合快照与执行报告接口，本次不移植企业鉴权、目录和计费系统，不把源码导入描述成 Lyra 产品闭环。后续接入须先补齐这些合同及真实业务验收。

英文注释翻译经去注释后源码比较，未发现生产逻辑偏移；Rust lib 保留 forbid(unsafe_code)，Cargo manifest 与根许可统一 AGPL-3.0-only。根 workspace、锁文件、Gateway 入口、CI 路径与两个 Docker 构建上下文纳入新 crate，公开检查覆盖新增 crate 的许可及双语 README。独立复核发现 mock provider Docker COPY 缺失，已补齐；按 Docker COPY 集合重建临时目录，Cargo metadata 从退出 101 转为 0。

导入的断连测试原先以 drop(reqwest::Response) 充当已断连证据，在本机复现取消通知超时；改为真实 TCP 请求，确认响应和 attempt 启动后关闭 socket，验证取消、停服等待与迟到 usage 入 journal。定向连续十次及 Engine 全量通过，未修改生产实现。另使用专属临时 Redis/TLS 实例执行两项默认 ignored 测试并通过，容器与证书目录已清理。

最终 `CHECK_BASE_REF=HEAD make verify` 全部通过：Console 构建与检查、Go 检查和测试、Rust 两种 feature 配置的格式/严格 Clippy/测试及构建、真实 Gateway/Platform/PostgreSQL/Redis 丢确认和精确结算回归。每种 Rust 配置包含 Engine 81 项通过（另 2 项 Redis/TLS 单独通过）、新增启动进程测试 3 项通过，以及既有 Gateway 230 项 lib 测试和 20 项 HTTP/Redis 集成。开源检查、4 项检查器回归及 diff 检查通过。提交检查以 HEAD 为基线，本次未重写已有非英文提交历史。

未构建新容器镜像、未运行远端 CI、未连接真实供应商，未验证 Lyra 的真实业务或计费闭环；Docker 仅验证 COPY 目录集可解析完整 workspace。企业仓库源码未改动，两个工作区既有改动保留，未暂存、提交、推送或部署。

## Lyra 开箱即用闭环 · 2026-11-05

- [x] 固化公开模型配置、授权委托、原子调用与结算合同并复核设计。
- [x] 实现控制平面持久配置、目录发布、版本快照与执行报告，补充隔离和幂等测试。
- [x] 接通 Gateway 公共入口、Engine 委托原子调用和流式/非流式结果。
- [x] 接入管理员配置与成员模型选择，沿用现有组件与双语文案。
- [x] 配置默认部署和本地启动，补齐健康、排空与报告存储。
- [x] 完成真实 Gateway/Engine/Platform/PostgreSQL/Redis/模拟供应商全栈验收及完整门禁。

范围：用户明确要求将开源 Gateway 与控制平面的 Lyra 闭环接通，做到开箱即用。因此本任务覆盖控制面 AGENTS.md 中“不得重新引入已排除编排功能”的旧排除项；仍保留金额预算、账号安全与现有同步 usage 合同，不恢复企业 Workspace、套餐或充值钱包。配置真实供应商后应能从控制台创建 Lyra 模型并通过三种公开协议调用。测试使用任务专属临时依赖和模拟供应商，不请求真实付费供应商，不提交、推送或部署到现有环境。已有改动保留。


### Review

已接通管理员配置组合/Auto、版本快照与目录发布、成员 Chat 和三种公开协议、成员原子调用结算及执行记录。Engine 使用独立私网服务，与 Gateway 共用二进制及镜像；不开放 combined。没有恢复企业 Workspace、套餐或充值钱包。

本轮稳定复现并修复 Responses 字符串 input 在综合阶段追加 advisory 时失败：保留原文与 user 角色，规范化为消息数组后追加独立评审消息；真实 adapter 回归覆盖 JSON/SSE、数组消息与工具调用/结果 ID 保留，完整 Engine router 由全栈矩阵验证。复核同时修复 Chat 对 Gateway 502/503/504 自动重放造成重复执行的风险；Lyra Chat 使用经过归属、权限和状态检查的真实用户 API Key，不传虚拟 provider_id。

每个内部调用继续经过独立 listener、服务 token、HMAC 委托、身份和权限重读、Redis 原子调用预算，再进入现有 Supply reservation 与同步 usage。委托新增父 Lyra 模型、版本和原始协议绑定；单个模型停用、定义版本变化、父模型权限或协议撤销，在下一次成员调用 claim 前拒绝旧委托。父公开协议和内部模型协议允许按既有 Engine 合同转换，不强制两者相等。Engine 整体报告只记录事实，关联已结算成员费用，不修改采购或预算账本。

管理员页面已排除零余额供给，Auto 保存时校验每协议及跨协议去重候选总数最多 256，防止生成不可调用定义；文案说明候选取自保存时快照，新增供给需重新保存。执行记录加入分页、会话隔离与失败重试，成员只能查看本人的列表和详情。

真实 Rust Gateway/Engine、Go Platform、任务专属 PostgreSQL/Redis 与模拟供应商全栈验收通过：组合/Auto × Chat Completions/Responses/Anthropic Messages × JSON/SSE 共 12 项；真实 /api/v1/chat/message/send 两种模式也通过。每项正常执行有两笔成员结算，每笔精确 0.000055 USD，外层请求没有第二次收费。覆盖并发重放报告、冲突拒绝、成员隔离、分页、模型启停、供给失效和恢复；进行中停用/改版本通过真实供应商屏障验证后续调用不会到达供应商。带 Lyra 标签的真实超预留用量仍保留 unknown/overrun 采购预留和未结算记录，已结算费用、预算花费及 settle 账本数量不变；没有引入 overrun 伪装 settled 的特例。

CHECK_BASE_REF=HEAD make verify 完整通过：Console 72 项测试、lint/typecheck/build，Go 格式/vet/全量测试与构建；Rust 两种 feature 配置各 239 项 Gateway lib 测试、20 项真实 HTTP/Redis 集成及其余 workspace/启动测试，Engine 各 86 项通过、2 项默认 ignored；严格 Clippy、fmt 与构建通过。Redis 新增真实并发竞争断言，同 call 八次竞争仅一次成功、不同 call 八次竞争仅预算允许的两次成功；服务故障仍 fail closed。既有真实同步结算丢确认回归及新增 Lyra 全栈门禁均通过。两个默认 ignored 的专用 Redis/TLS 测试随后使用独立临时环境显式补跑，在 --all-features 与 --no-default-features 下各 2 项通过、0 失败、0 ignored；与主门禁已有 86 项合计覆盖 Engine 全部 88 项。

真实 Chromium 浏览器完成管理员创建组合/Auto、编辑、停用/启用，成员选择新建 Lyra 模型并收到回答、执行详情精确费用、55 条记录跨页查看；英文桌面和中文 390px 详情均已实际渲染并检查截图。初始未登录 refresh 返回 401 属预期认证行为，已认证 Lyra 流程未发现页面错误。

Compose 基础、TLS 和本地开发配置使用临时 env 解析通过；模拟旧 Schema 连续升级两次保留已有配置。Gateway/Engine 共用镜像及控制面镜像均通过原仓库 Dockerfile 实际构建；共用镜像的双角色入口、非 root Engine 健康/就绪及命名报告卷可写冒烟通过。控制面镜像的 --help 按现有主程序约定以 help requested 非零退出，不据此声称控制面容器业务启动验收。未执行完整 Compose 部署或真实供应商业务验收。

最终独立只读复核未发现未闭合的实现缺陷；其提出的模型发现负向等待已补 HTTP 200 校验，避免依赖错误导致假阳性。全历史英文提交检查的既有 fa6b38bd 问题未改写；门禁以 HEAD 为基线。测试仅使用一次性依赖和模拟供应商，不访问现有用户数据库；测试进程、容器及测试卷已清理，截图作为本地忽略资产保留。原有 UI、同步 usage 和其它未提交内容保留，未暂存、提交、推送或部署。


补充 Redis/TLS 验收：使用本地缓存 Redis 镜像新建普通与仅 TLS 两个一次性实例，随机容器名、随机 loopback 端口、独立测试口令及内存数据目录，不连接既有 Redis。临时自建 CA 签发带 127.0.0.1/localhost SAN 的服务证书，不修改系统信任库。显式执行 cargo test -p lyra-engine --lib <feature-flag> --locked adapters::sessionredis::tests::real_redis -- --ignored --nocapture --test-threads=1，分别使用 --all-features 和 --no-default-features。真实 Redis 测试验证 20 个并发 claim 仅一个成功、未完成父节点不可使用、完成记录不可覆写及客户端 owner 隔离；真实 TLS 测试验证受信 CA 下会话写读成功、未受信证书返回 SessionStoreUnavailable。两种配置全部通过，无需修改生产代码或测试。专属容器、内存数据和临时 CA/私钥/证书已清理，未提交、推送或部署。

提交整理补充：用户后续授权先单独提交同步 usage 前置，再提交 Lyra 闭环，其他 UI、初始化资产及本地部署历史继续保留在工作区。两份提交候选分别从干净基线在隔离工作树中完成 CHECK_BASE_REF=HEAD make verify；Lyra 候选的 Console 为 69 项测试，不含前轮其他 UI 修改新增的测试，Rust/Go 与真实结算、Lyra 全栈回归均通过。前轮浏览器和镜像证据对应完整工作区快照，本次没有重新构建与发布提交镜像。整理同时修订源码导入阶段遗留的许可说明及 combined 角色提示，并补上升级脚本的 CI 触发条件；不推送或部署。

## 文本及决策协议与 TDesign 迁移 · 2026-11-11

- [ ] 分离模型对外协议与供给上游协议，生成原生或转换执行路径并保持零权重过滤。
- [ ] 实现 Responses → Messages、Responses → Chat、Messages → Chat 与决策双向转换，明确不支持能力。
- [ ] 贯通模型管理、供应商价格、用量、结算与 JSON 日志和指标；不引入 Trace。
- [ ] 将控制台页面及共享交互控件迁移到 TDesign React，保持业务、双语、主题及权限。
- [ ] 运行相关自动检查及浏览器验证，记录真实供应商与计费验证缺口。

### Review / 验证结果

进行中；本任务从现有包含并行改动的工作区开始，保留已有改动。

阶段记录：模型 exposed_protocols 的 NULL/空列表/明确协议及同协议供给投影、Reserve 和控制台直连选择已实现；隔离 PostgreSQL/Redis 与本地 fixture Gateway 验证允许及拒绝路径，非真实供应商验收。004 迁移与初始化/升级脚本的重复执行和数据保留已验证。跨协议模块尚未接入请求与结算链路，TDesign 页面迁移仍在进行。
