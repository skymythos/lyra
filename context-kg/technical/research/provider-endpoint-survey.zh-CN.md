---
type: Research
title: LLM 模型供应商协议与端点配置调研
description: 2026-09-14 对所列模型供应商和网关的协议、端点及配置粒度的调研快照。
tags: [research, providers, protocols, endpoints]
---

# LLM 模型供应商协议与端点配置调研

[English](provider-endpoint-survey.md) · 中文

> **调研快照 · 2026-09-14**
> 端点、模型数量和产品描述仅反映当时的调研样本，未重新核验。
> 本次调研评估了 ai-gateway 应该按供应商还是按模型配置协议和 Base URL，以及需要兼容哪些端点格式。

## 1. 背景与问题

调研时，运营者在 ai-gateway 控制台填写以下信息来新建供应商。

- 名称、启用状态
- API 地址（Base URL）
- API Key
- 模型列表（自动获取或手动导入）

当时，每个供应商为 `openai`、`anthropic`、`gemini` 三个协议族分别配置一个 Base URL，共享一把 API Key。[supply.go](../../../control-plane/internal/biz/supply.go) 中的 `SupplyProtocolsForBaseURLs` 根据已填写的 URL 判断支持哪些协议。

调研关注两个问题。

1. 市场上的模型供应商和第三方网关，**协议和 URL 都是什么形态**？
2. 哪些供应商按模型配置协议或 URL？按供应商配置能覆盖哪些场景？

## 2. LLM 模型 API 协议分类

本文中的“协议”指**请求与响应的报文格式**。下表汇总了样本中的端点形态。

| 协议族 | 端点形状 | 代表 |
|---|---|---|
| **OpenAI Chat Completions** | `POST /v1/chat/completions`，`messages:[{role,content}]` | OpenAI，及绝大多数国内厂商的兼容端点（事实标准） |
| **OpenAI Responses** | `POST /v1/responses` | OpenAI 2025 年新 API，统一对话/工具/推理状态 |
| **Anthropic Messages** | `POST /v1/messages`，`content` 为 block 数组 | Claude 全系，流式为自定义 SSE 事件 |
| **Google Gemini** | `POST /v1beta/models/{model}:generateContent` | Gemini，流式为 JSON 数组流或 gRPC |
| **Embeddings** | `POST /v1/embeddings` | OpenAI 定义，各家向量维度不同但形状沿用 |

调研观察到，**同一个供应商经常同时提供多个协议族的端点**（典型如“OpenAI 兼容 + Anthropic 兼容”两个入口），可以覆盖同一批模型并使用同一把 Key。这是按协议族配置 URL 的动机。

## 3. 一手模型供应商端点形态

下表中的供应商在同一协议族内为多个模型共用一个 Base URL。Gemini 将模型名放在请求路径中，其他与模型有关的 URL 例外见第 6 节。

| 供应商 | OpenAI 兼容端点 | Anthropic 兼容端点 | Base URL 随模型变？ |
|---|---|---|---|
| OpenAI | `https://api.openai.com/v1` | —（原生即 OpenAI 协议） | 否 |
| Anthropic | `https://api.anthropic.com`（v1 起兼容 OpenAI 形状） | `https://api.anthropic.com` | 否 |
| Gemini | `https://generativelanguage.googleapis.com` | — | 否（模型名在 path，主机唯一） |
| **DeepSeek** | `https://api.deepseek.com` | `https://api.deepseek.com/anthropic` | 否，**同一把 Key** 可用于两个端点 |
| **Kimi (Moonshot)** | `https://api.moonshot.cn/v1` | `https://api.moonshot.cn/anthropic` | 否，同 Key |
| **GLM (智谱)** | `https://open.bigmodel.cn/api/paas/v4`（Responses 走 `/api/v1`） | `https://open.bigmodel.cn/api/anthropic` | 否，同 Key |
| **MiniMax** | `https://api.minimax.io/v1`（国内 `api.minimaxi.com/v1`） | `https://api.minimax.io/anthropic` | 否，同 Key，但国内/国际站 Key 互不通用 |
| **火山方舟** | `https://ark.cn-beijing.volces.com/api/v3` | `https://ark.cn-beijing.volces.com/api/compatible` | 否，`model` 字段传 Model ID 或 `ep-xxx` 接入点 ID |
| **阿里云百炼** | `{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1` | `…/apps/anthropic` | 否，URL 按**地域/业务空间**变，不按模型变 |
| **apigo** | `https://api.apigo.ai` | `https://api.apigo.ai/anthropic` | 否（见 [control-plane/configs/supply_provider_templates.yaml](../../../control-plane/configs/supply_provider_templates.yaml)） |

样本中 Base URL 的差异主要来自三个方面。

1. **协议路径**包括 `/anthropic`、`/compatible` 和 `/compatible-mode/v1`。
2. **地域与集群**决定阿里云各区域的主机名，MiniMax 国内站和国际站分别使用 `minimaxi.com` 和 `minimax.io`。
3. **业务空间**的 WorkspaceId 是阿里云专属域名的一部分。

## 4. 第三方中转站 / 聚合平台

| 平台 | 端点形态 | 按模型配 URL？ |
|---|---|---|
| **OpenRouter** | 单端点 `openrouter.ai/api/v1`，400+ 模型全走同一个 URL，模型以 `厂商/模型名` 命名空间区分 | 否 |
| **硅基流动** | 单端点 `api.siliconflow.cn/v1`，200+ 模型 | 否 |
| **ApiTopMix / APIRouter 等中转站** | 同一把 Key 支持 OpenAI 兼容入口 `/v1` 和 Anthropic 兼容入口（裸主机名） | 否 |
| **one-api / new-api（开源自建）** | 每个渠道配置供应商类型、Base URL、Key 和模型列表。模型重定向只映射名称，URL 不变。 | 否 |
| **apigo** | 中转服务的 OpenAI 入口为 `api.apigo.ai`，Anthropic 入口为 `api.apigo.ai/anthropic`。 | 否 |

## 5. 网关产品的配置粒度

| 产品 | 配置粒度 | 说明 |
|---|---|---|
| **one-api / new-api** | 供应商（渠道）级 | 一个渠道配置一个 Base URL 和一把 Key，多把 Key 对应多个渠道。 |
| **LiteLLM** | 按条目（`model_list`） | 每个部署配置 `api_base` 和 `api_key`。同一模型可关联多个部署以分担负载，后来增加的 `credential_list` 可集中管理凭据，减少重复配置。 |
| **Kong ai-proxy-advanced** | 按目标（`model_alias`） | 每个别名映射到一个上游目标，目标包含供应商和认证设置。 |
| **Portkey** | 供应商（Virtual Key）级 | 同一供应商的多条路由共用 Key，每个路由目标只配置 `override_params.model`。 |

调研认为，LiteLLM 和 Kong 按条目配置主要是为了**负载均衡与别名路由**，与当时项目中供应商报价的 `upstream_model` 和 `weight` 能力相当。

## 6. 模型相关 URL 例外

以下两种服务将模型名或部署名放在 URL 中。

1. **Azure OpenAI 经典 API** 在 `…/openai/deployments/{deployment}/chat/completions` 中包含部署名。一个部署通常对应一个模型。据当时的调研记录，2025 年的 v1 API 已改用 `/openai/v1/chat/completions` 和 `model` 参数。
2. **Hugging Face Serverless Inference** 为每个模型分配独立 URL，格式为 `https://api-inference.huggingface.co/models/{model_id}`。

调研建议在协议族的 URL 路径模板中加入 `{model}` 占位符。该建议的实现情况不在本次调研范围内。

## 7. 结论

以下建议仅适用于调研样本和当时的项目设计。

1. 在列举的一手厂商（DeepSeek/Kimi/GLM/MiniMax/火山/阿里）、中转站（OpenRouter/硅基流动）及部分网关（one-api/Portkey）中，协议和 URL 通常按供应商或渠道管理，模型配置主要提供名称。LiteLLM、Kong 的逐条配置及第 6 节的 URL 例外须一并考虑，不能将样本外推为全市场规则。
2. 调研认为项目当时的 `base_urls{openai, anthropic, gemini}` + 共享 Key 设计，与 DeepSeek（`api.deepseek.com` + `/anthropic` 同 Key）等所列形态同构。
3. 套餐 Key 与按量 Key 不通用的问题，可以用“一个采购渠道 = 一个供应商”表达，并与按供应商结算余额的财务模型对齐。
4. 对于火山的 `ep-` ID、Azure 部署名和 Hugging Face 模型路径，建议使用报价中的 `upstream_model` 或协议族的 URL 模板。
5. **在供应商层配置协议和 URL。** 为每个模型重复配置 URL 和 Key 会让配置量和出错风险随模型数量增加。上述差异可以通过报价和路径模板表达。

## 8. 数据来源

原调研引用了以下资料。

- [Kimi 开放平台 Messages API](https://platform.kimi.com/docs/api/messages)
- [智谱 GLM Coding Plan 接入端点](https://docs.bigmodel.cn/cn/coding-plan/quick-start)
- [智谱 Claude API 兼容](https://docs.bigmodel.cn/cn/guide/develop/claude/introduction)
- [MiniMax API 文档](https://platform.minimax.io/docs/guides/quickstart-preparation)
- [MiniMax 国内/国际站 Key 不通用（issue #79）](https://github.com/MiniMax-AI/MiniMax-M2/issues/79)
- [火山方舟接入三方工具](https://www.volcengine.com/docs/82379/2160841)
- [火山方舟在线推理（Endpoint ID）](https://www.volcengine.com/docs/82379/2121998)
- [阿里云百炼地域与专属域名](https://www.alibabacloud.com/help/zh/model-studio/regions)
- [阿里云百炼 Anthropic 兼容](https://help.aliyun.com/zh/model-studio/anthropic-api-messages)
- [阿里云百炼 Claude Code 接入（Coding Plan 端点）](https://help.aliyun.com/zh/model-studio/claude-code)
- [DeepSeek 端点对照](https://apirouter.chat/en/blog/deepseek-api-base-url)
- [国产大模型 Anthropic 兼容端点速查](https://www.vance.xin/2026/04/26/202604262259/)
- [claude-code-model-router（Qwen Token Plan 独立接入点）](https://libraries.io/npm/claude-code-model-router)
- [OpenRouter 接入指南](https://codewords.ai/blog/https-openrouter-ai-api-v1-chat-completions)
- [硅基流动 API 指南](https://www.getmodelkey.com/zh/guides/silicon-flow-api-key-complete-guide/)
- [LiteLLM 配置文档（model_list / credential_list）](https://docs.litellm.ai/docs/proxy/configs)
- [Kong AI Gateway 基础 LLM 路由](https://developer.konghq.com/cookbooks/basic-llm-routing/)
- [Portkey Gateway](https://github.com/portkey-ai/gateway)
- [one-api 模型重定向 issue](https://github.com/songquanpeng/one-api/issues/1054)
- [NewAPI 渠道实操](https://www.cnblogs.com/zer0Black/p/20005825)
- [Azure OpenAI v1 API 端点讨论](https://github.com/danny-avila/LibreChat/discussions/10193)
- [Hugging Face Inference 端点说明](https://theneuralbase.com/huggingface-api/learn/beginner/endpoint-url/)
- [项目内置供应商模板](../../../control-plane/configs/supply_provider_templates.yaml)
