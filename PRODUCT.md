# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## English

### Users

The primary audience is a team running its own model gateway. This positioning was confirmed by the user during initialization.

- Administrators connect upstream providers, import models and offers, manage members and projects, configure routing, and inspect platform usage and operation.
- Members use their own API key, discover available models, use Chat, and inspect their own requests, usage and billing records.

### Product Purpose

Give a team a shared, self-hosted entry point for using models from multiple providers, with centralized access, supply configuration and usage visibility. The core successful workflow is to configure usable supply, make an authorized model request, and inspect the resulting usage.

### Positioning

This is internal team infrastructure rather than a customer-facing MaaS storefront. Its concrete mechanism combines a Rust inference gateway, a Go control plane and an embedded React console in one repository. Provider procurement and member usage belong to the same platform instance. No comparative performance or market-leadership claim was established during initialization.

### Operating Context

- A new installation starts with one-time administrator setup, followed by provider connection, procurement funding, model import and personal API-key use.
- Administrators manage provider accounts and offers. Provider procurement funds are an operational ledger, not member wallets or customer payments.
- A model manufacturer identifies the model's creator; a procurement provider is the channel supplying a request. These are separate concepts. Model discovery uses the imported manufacturer before catalog family for `owned_by`, with `unknown` when neither is available.
- The console is an authenticated web app under `/workspace`. It supports English and Simplified Chinese, plus light, dark and automatic theme modes.
- Deployment and native development commands run from the repository root. `make up` starts the Compose product; `make dev` starts local development with containerized PostgreSQL and Redis. Vite serves the console with HMR and proxies API calls to the Go control plane. See `README.md` for prerequisites and lifecycle details.

### Capabilities and Constraints

- Administrators and members have distinct access boundaries; member-visible keys, logs, usage and billing must preserve ownership and isolation.
- Existing workflows include providers, imported models and offers, model discovery, personal API keys, member and project administration, Chat, logs, audit, health and day/month billing records. Access varies by role.
- Gateway handles supported inference protocols and durable usage delivery. The control plane owns PostgreSQL, supply, identity, configuration and settlement; Redis carries gateway projections. Display metadata must not expand model authorization.
- Public registration, invitation acceptance, OAuth, MFA, password-recovery email, customer payments, subscriptions, invoices and customer wallets are outside the current product. Self-service profile and password changes exist.
- The product uses `AGPL-3.0-only`. Preserve the official license and the repository's contribution rules, including equivalent English and Simplified Chinese published documentation.
- Health checks and fixture tests do not establish successful real-provider inference, settlement or deployment acceptance.

### Brand Commitments

The repository and published product documentation use **AI Gateway**. Current console page titles and sign-in copy use **Mars Console** / **Mars**. Their intended long-term naming relationship remains an open decision; initialization does not authorize renaming either. Existing logos and assets are evidence of the incumbent implementation, not a newly approved brand direction.

### Evidence on Hand

- `README.md` and `README.zh-CN.md`: product boundaries, first-run workflow, build and deployment entry points.
- `docs/platform-console.md`: administrator/member responsibilities, authentication and billing boundaries.
- `control-plane/console/src/pages/ConsolePage.tsx`: console routes and role-dependent entry points.
- `control-plane/console/src/pages/LoginPage.tsx`: sign-in, administrator setup and current console naming.
- `control-plane/console/src/i18n/locale.ts` and `control-plane/console/src/theme/ThemeProvider.tsx`: implemented language and theme behavior.
- `control-plane/console/public/`: existing logo, favicon and product imagery; no new asset direction is confirmed here.
- `testdata/models_metadata.json` and the related Go/Rust tests: synthetic model metadata and precision/authorization regression evidence, not live-provider results.

### Product Principles

1. Make the path from provider setup to an authorized model call understandable and traceable.
2. Preserve member ownership and administrator boundaries across every workflow.
3. Separate manufacturers, procurement channels, procurement funds and member usage in terminology and behavior.
4. Prefer real operational facts; express missing metadata and unverified outcomes explicitly.
5. Preserve the confirmed self-hosted team scope when adding or refining product surfaces.

### Open Decisions

The formal relationship between AI Gateway and Mars Console, a product-specific accessibility conformance target, and any comparative positioning claims are unconfirmed. Do not turn these into established requirements or marketing facts without further evidence or a user decision.

## 中文

### 用户

主要用户是自行运行模型网关的团队。该定位已在初始化访谈中由用户确认。

- 管理员连接上游供应商、导入模型和报价、管理成员与项目、配置路由，并查看平台用量和运行情况。
- 成员使用自己的 API Key、发现可用模型、使用对话，并查看自己的请求、用量和账单记录。

### 产品目的

为团队提供统一、自部署的多供应商模型入口，集中管理访问、供给配置和用量可见性。核心成功路径是配置可用供给、完成一次已授权模型请求，并能查看对应的用量。

### 产品定位

本产品定位为团队内部基础设施，而非面向客户经营的 MaaS 商店。具体机制是在同一仓库中组合 Rust 推理网关、Go 控制面和内嵌 React 控制台；供应商采购与成员用量归属同一个平台实例。初始化未确立相对其他产品的性能优势或市场领先声明。

### 使用场景

- 新安装从一次性管理员初始化开始，随后连接供应商、登记采购资金、导入模型并使用个人 API Key。
- 管理员管理供应商账户与报价。供应商采购资金属于运行账本，不是成员钱包或客户支付。
- 模型厂商表示模型的原始开发者，采购供应商表示某次请求的供给渠道，两者是独立概念。模型发现的 `owned_by` 优先使用导入模型厂商，再使用目录厂商分类；均缺失时为 `unknown`。
- 控制台是位于 `/workspace` 下的鉴权 Web 应用，支持英文与简体中文，以及亮色、暗色和自动主题模式。
- 部署与原生开发命令在仓库根目录执行。`make up` 启动 Compose 产品，`make dev` 使用容器化 PostgreSQL 和 Redis 启动本地开发；Vite 提供控制台热更新并将 API 请求代理到 Go 控制面。依赖与生命周期细节见 `README.zh-CN.md`。

### 能力与约束

- 管理员和成员有不同的访问边界；成员可见的 Key、日志、用量和账单必须保留归属及隔离。
- 已有流程包括供应商、导入模型与报价、模型发现、个人 API Key、成员及项目管理、对话、日志、审计、健康状态和日/月账单记录，访问权限随角色变化。
- Gateway 负责支持的推理协议和可靠用量送达；控制面拥有 PostgreSQL、供给、身份、配置及结算，Redis 承载网关投影。展示元数据不得扩大模型授权。
- 公开注册、邀请接受、OAuth、MFA、密码找回邮件、客户支付、订阅、发票和客户钱包不属于当前产品；已有个人资料和密码修改能力。
- 产品使用 `AGPL-3.0-only`。保留官方许可证及仓库贡献规则，包括对外文档的英文和简体中文语义等价要求。
- 健康检查和夹具测试不能证明真实供应商推理、结算或部署验收成功。

### 品牌约束

仓库和对外产品文档使用 **AI Gateway**；当前控制台页面标题及登录文案使用 **Mars Console** / **Mars**。两者长期命名关系仍待确认，初始化不授权重命名。已有标志和素材仅作为当前实现的证据，不代表本次批准了新的品牌方向。

### 已有证据

- `README.md` 与 `README.zh-CN.md`：产品边界、首次使用流程、构建及部署入口。
- `docs/platform-console.md`：管理员与成员职责、鉴权及账单边界。
- `control-plane/console/src/pages/ConsolePage.tsx`：控制台路由及按角色区分的入口。
- `control-plane/console/src/pages/LoginPage.tsx`：登录、管理员初始化及当前控制台命名。
- `control-plane/console/src/i18n/locale.ts` 与 `control-plane/console/src/theme/ThemeProvider.tsx`：已实现的语言和主题行为。
- `control-plane/console/public/`：已有标志、favicon 及产品图像；本次未确认新的素材方向。
- `testdata/models_metadata.json` 与相关 Go/Rust 测试：合成的模型元数据及精度、授权回归证据，不是真实供应商运行结果。

### 产品原则

1. 让供应商配置到授权模型调用的路径容易理解、可以追踪。
2. 在所有流程中保持成员归属及管理员权限边界。
3. 在术语和行为上区分模型厂商、采购渠道、采购资金及成员用量。
4. 优先展示真实运行事实，明确表达缺失元数据和未经验证的结果。
5. 新增或改进产品界面时，保留已确认的团队自部署定位。

### 待确认事项

AI Gateway 与 Mars Console 的正式命名关系、产品专属的无障碍合规目标及竞品对比定位均未确认。未经进一步证据或用户决定，不得将其变成已确立的需求或宣传事实。
