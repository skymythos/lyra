# LLM 模型供应商协议与端点配置调研

> 调研日期：2026-09-14
> 目的：为 ai-gateway 的供应商（Supply Provider）配置模型提供选型依据——**协议与 Base URL 应该配置在哪个粒度（供应商 / 模型）**，以及市场上有哪些协议与端点形态需要兼容。

---

## 1. 背景与问题

ai-gateway 的控制台允许运营者"新建供应商"，每个供应商需要配置：

- 名称、启用状态
- API 地址（Base URL）
- API Key
- 模型列表（自动获取或手动导入）

当前实现是：**一个供应商持有 `openai / anthropic / gemini` 三个协议族（family）各一个 Base URL，共享一把 API Key**，协议能力从已填写的 URL 派生（`control-plane/internal/biz/supply.go` 的 `SupplyProtocolsForBaseURLs`）。

本次调研回答两个问题：

1. 市场上的模型供应商和第三方网关，**协议和 URL 都是什么形态**？
2. 有没有谁是**按模型（per-model）配置协议/URL** 的？我们的供应商级设计是否站得住？

## 2. LLM 模型 API 协议分类

先统一"协议"这个词。业界说的模型协议主要指**请求/响应的报文形状（wire format）**，主流的就四种端点形状：

| 协议族 | 端点形状 | 代表 |
|---|---|---|
| **OpenAI Chat Completions** | `POST /v1/chat/completions`，`messages:[{role,content}]` | OpenAI，及绝大多数国内厂商的兼容端点（事实标准） |
| **OpenAI Responses** | `POST /v1/responses` | OpenAI 2025 年新 API，统一对话/工具/推理状态 |
| **Anthropic Messages** | `POST /v1/messages`，`content` 为 block 数组 | Claude 全系；流式为自定义 SSE 事件 |
| **Google Gemini** | `POST /v1beta/models/{model}:generateContent` | Gemini；流式为 JSON 数组流或 gRPC |
| **Embeddings** | `POST /v1/embeddings` | OpenAI 定义，各家向量维度不同但形状沿用 |

关键事实：**同一个供应商经常同时提供多个协议族的端点**（典型如"OpenAI 兼容 + Anthropic 兼容"两个入口），同一批模型、同一把 Key。这正是把 URL 按协议族配置的动机。

## 3. 一手模型供应商端点形态

调研结论先行：**没有任何一家"按模型配 URL"**。所有厂商的 URL 都是"协议 × 供应商"维度，模型永远只是请求体里的一个字段。

| 供应商 | OpenAI 兼容端点 | Anthropic 兼容端点 | URL 随模型变？ |
|---|---|---|---|
| OpenAI | `https://api.openai.com/v1` | —（原生即 OpenAI 协议） | 否 |
| Anthropic | `https://api.anthropic.com`（v1 起兼容 OpenAI 形状） | `https://api.anthropic.com` | 否 |
| Gemini | `https://generativelanguage.googleapis.com` | — | 否（模型名在 path，主机唯一） |
| **DeepSeek** | `https://api.deepseek.com` | `https://api.deepseek.com/anthropic` | 否，**同一把 Key** 通吃两个端点 |
| **Kimi (Moonshot)** | `https://api.moonshot.cn/v1` | `https://api.moonshot.cn/anthropic` | 否，同 Key |
| **GLM (智谱)** | `https://open.bigmodel.cn/api/paas/v4`（Responses 走 `/api/v1`） | `https://open.bigmodel.cn/api/anthropic` | 否，同 Key |
| **MiniMax** | `https://api.minimax.io/v1`（国内 `api.minimaxi.com/v1`） | `https://api.minimax.io/anthropic` | 否，同 Key；但国内/国际站 Key 互不通用 |
| **火山方舟** | `https://ark.cn-beijing.volces.com/api/v3` | `https://ark.cn-beijing.volces.com/api/compatible` | 否；`model` 字段传 Model ID 或 `ep-xxx` 接入点 ID |
| **阿里云百炼** | `{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1` | `…/apps/anthropic` | 否；URL 按**地域/业务空间**变，不按模型变 |
| **apigo（本项目）** | `https://api.apigo.ai` | `https://api.apigo.ai/anthropic` | 否（见 `control-plane/configs/supply_provider_templates.yaml`） |

URL 上真正会"变"的只有三种情况，全部与模型无关：

1. **协议路径**：`/anthropic`、`/compatible`、`/compatible-mode/v1`
2. **地域/集群**：阿里各 Region、MiniMax 国内（minimaxi.com）/国际（minimax.io）
3. **业务空间**：阿里 WorkspaceId 专属域名

## 4. 第三方中转站 / 聚合平台

| 平台 | 端点形态 | 按模型配 URL？ |
|---|---|---|
| **OpenRouter** | 单端点 `openrouter.ai/api/v1`，400+ 模型全走同一个 URL，模型以 `厂商/模型名` 命名空间区分 | 否 |
| **硅基流动** | 单端点 `api.siliconflow.cn/v1`，200+ 模型 | 否 |
| **ApiTopMix / APIRouter 等中转站** | 同一把 Key 发两个 Base URL：OpenAI 兼容 `/v1` + Anthropic 兼容（裸 host） | 否 |
| **one-api / new-api（开源自建）** | 渠道（channel）= 供应商类型 + **一个 Base URL + 一把 Key + 模型列表**；"模型重定向"只是改名映射，URL 不动 | 否 |
| **apigo（本项目对外形态）** | 与中转站同构：`api.apigo.ai`（OpenAI）+ `api.apigo.ai/anthropic` | 否 |

## 5. 网关产品的配置粒度

| 产品 | 配置粒度 | 说明 |
|---|---|---|
| **one-api / new-api** | **供应商（渠道）级** | 一个渠道一个 Base URL + Key；多 Key 采购 = 建多个渠道 |
| **LiteLLM** | 按条目（model_list） | 每条模型自带 `api_base`/`api_key`，同一模型名可挂多个 `api_base` 做负载均衡——粒度是"**部署**"而非"协议"。因重复配置太多，官方后续补了 `credential_list` 做凭据集中管理，等于绕回供应商级 |
| **Kong ai-proxy-advanced** | 按 target（model_alias） | 每个别名一条 target，挂 provider + auth；解决的是"别名→上游"路由，不是协议差异 |
| **Portkey** | **供应商（Virtual Key）级** | Key 按 provider 建并集中复用；路由 target 上只挂 `override_params.model` |

**规律**：按条目配置的两个代表（LiteLLM、Kong），动机都是**负载均衡和别名路由**，而非"协议因模型而异"。能力上与本项目 offer 层的 `upstream_model` + `weight` 等价。

## 6. 真正的例外："URL 由模型决定"的只有两家

1. **Azure OpenAI 经典 API**：URL 里嵌 deployment 名（`…/openai/deployments/{deployment}/chat/completions`），一个 deployment 通常对应一个模型，所以 URL 随模型变。这被公认为 Azure 的历史怪癖，微软 2025 年的 v1 API 已统一为 `/openai/v1/chat/completions` + `model` 参数的标准形态。
2. **Hugging Face Serverless Inference**：`https://api-inference.huggingface.co/models/{model_id}`，每个模型一个 URL。

两家都是**供应商端点形态特殊**，届时在 family URL 上加一个 path 模板变量（`{model}`）即可吸收，不值得为此把协议配置下沉到模型层。

## 7. 结论

1. **"协议 + URL"配在供应商层、"模型只配名字"是市场 100% 的一致做法**——一手厂商（DeepSeek/Kimi/GLM/MiniMax/火山/阿里）、中转站（OpenRouter/硅基流动）、开源网关（one-api/Portkey）全部如此。
2. 本项目的 `base_urls{openai, anthropic, gemini}` + 共享 Key 设计，与 DeepSeek（`api.deepseek.com` + `/anthropic` 同 Key）等主流形态**完全同构**。
3. 套餐 Key 与按量 Key 不通用的问题，用"一个采购渠道 = 一个供应商"表达，反而与按供应商结算余额的财务模型对齐。
4. 火山 `ep-` ID、Azure deployment、HF per-model URL 等特例，都属于"模型字段"或"path 模板"层面的差异，由 offer 层的 `upstream_model` 或 family URL 模板吸收。
5. **不建议**把协议/URL 配置下沉到模型层：同一供应商接 N 个模型就要重复 N 遍 URL 和 Key，配置量与出错面随模型数线性增长，表达能力没有任何增加。

## 8. 附录：数据来源

- Kimi 开放平台 Messages API：https://platform.kimi.com/docs/api/messages
- 智谱 GLM Coding Plan 接入端点：https://docs.bigmodel.cn/cn/coding-plan/quick-start
- 智谱 Claude API 兼容：https://docs.bigmodel.cn/cn/guide/develop/claude/introduction
- MiniMax API 文档：https://platform.minimax.io/docs/guides/quickstart-preparation
- MiniMax 国内/国际站 Key 不通用（issue #79）：https://github.com/MiniMax-AI/MiniMax-M2/issues/79
- 火山方舟接入三方工具：https://www.volcengine.com/docs/82379/2160841
- 火山方舟在线推理（Endpoint ID）：https://www.volcengine.com/docs/82379/2121998
- 阿里云百炼地域与专属域名：https://www.alibabacloud.com/help/zh/model-studio/regions
- 阿里云百炼 Anthropic 兼容：https://help.aliyun.com/zh/model-studio/anthropic-api-messages
- 阿里云百炼 Claude Code 接入（Coding Plan 端点）：https://help.aliyun.com/zh/model-studio/claude-code
- DeepSeek 端点对照：https://apirouter.chat/en/blog/deepseek-api-base-url
- 国产大模型 Anthropic 兼容端点速查：https://www.vance.xin/2026/04/26/202604262259/
- claude-code-model-router（Qwen Token Plan 独立接入点）：https://libraries.io/npm/claude-code-model-router
- OpenRouter 接入指南：https://codewords.ai/blog/https-openrouter-ai-api-v1-chat-completions
- 硅基流动 API 指南：https://www.getmodelkey.com/zh/guides/silicon-flow-api-key-complete-guide/
- LiteLLM 配置文档（model_list / credential_list）：https://docs.litellm.ai/docs/proxy/configs
- Kong AI Gateway 基础 LLM 路由：https://developer.konghq.com/cookbooks/basic-llm-routing/
- Portkey Gateway：https://github.com/portkey-ai/gateway
- one-api 模型重定向 issue：https://github.com/songquanpeng/one-api/issues/1054
- NewAPI 渠道实操：https://www.cnblogs.com/zer0Black/p/20005825
- Azure OpenAI v1 API 端点讨论：https://github.com/danny-avila/LibreChat/discussions/10193
- Hugging Face Inference 端点说明：https://theneuralbase.com/huggingface-api/learn/beginner/endpoint-url/
- 本项目内置供应商模板：`control-plane/configs/supply_provider_templates.yaml`
