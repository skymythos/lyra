---
type: Research
title: LLM provider protocol and endpoint configuration survey
description: A 2026-09-14 snapshot of protocols, endpoints, and configuration granularity for the listed model providers and gateways.
tags: [research, providers, protocols, endpoints]
---

# LLM provider protocol and endpoint configuration survey

English · [中文](provider-endpoint-survey.zh-CN.md)

> **Survey snapshot · 2026-09-14**
> The endpoints, model counts and product descriptions reflect the providers surveyed on that date. They have not been rechecked.
> The survey examined whether ai-gateway should configure protocols and base URLs per provider or per model, and which endpoint formats it needed to support.

## 1. Background and questions

At the time of the survey, operators created a provider in the ai-gateway console by entering the following details.

- A name and enabled status
- An API address (Base URL)
- An API Key
- A model list, fetched automatically or imported manually

Each provider shared one API key across three protocol families, with a separate base URL for each family (`openai`, `anthropic`, `gemini`). The function `SupplyProtocolsForBaseURLs` in [supply.go](../../../control-plane/internal/biz/supply.go) derived protocol support from the configured URLs.

The survey focused on two questions.

1. What **protocol and URL shapes** do model providers and third-party gateways use?
2. Which providers configure protocols or URLs per model? How well would provider-level settings cover these cases?

## 2. Model API protocols

Here, “protocol” refers to the **wire format of requests and responses**. The table summarizes the endpoint formats in the sample.

| Protocol family | Endpoint shape | Examples |
|---|---|---|
| **OpenAI Chat Completions** | `POST /v1/chat/completions`, `messages:[{role,content}]` | OpenAI and compatible endpoints from the great majority of Chinese providers, a de facto standard |
| **OpenAI Responses** | `POST /v1/responses` | OpenAI's new 2025 API, unifying conversation, tools, and reasoning state |
| **Anthropic Messages** | `POST /v1/messages`, with `content` as an array of blocks | The Claude family. Streaming uses custom SSE events |
| **Google Gemini** | `POST /v1beta/models/{model}:generateContent` | Gemini. Streaming uses a JSON array stream or gRPC |
| **Embeddings** | `POST /v1/embeddings` | Defined by OpenAI. Providers retain the shape while vector dimensions differ |

**A provider often supported multiple protocol families.** For example, the same API key could access the same models through both OpenAI-compatible and Anthropic-compatible endpoints. That made a separate base URL for each protocol family useful.

## 3. First-party provider endpoints

The providers in this table shared a base URL across models within each protocol family. Gemini included the model name in the request path. Section 6 covers other ways that model selection affected URLs.

| Provider | OpenAI-compatible endpoint | Anthropic-compatible endpoint | Does the Base URL vary by model? |
|---|---|---|---|
| OpenAI | `https://api.openai.com/v1` | — (OpenAI protocol is native) | No |
| Anthropic | `https://api.anthropic.com` (OpenAI shape compatible from v1) | `https://api.anthropic.com` | No |
| Gemini | `https://generativelanguage.googleapis.com` | — | No. The model name appears in the path on a shared host. |
| **DeepSeek** | `https://api.deepseek.com` | `https://api.deepseek.com/anthropic` | No. **The same key** works for both endpoints |
| **Kimi (Moonshot)** | `https://api.moonshot.cn/v1` | `https://api.moonshot.cn/anthropic` | No. Same key |
| **GLM (Zhipu)** | `https://open.bigmodel.cn/api/paas/v4` (Responses uses `/api/v1`) | `https://open.bigmodel.cn/api/anthropic` | No. Same key |
| **MiniMax** | `https://api.minimax.io/v1` (`api.minimaxi.com/v1` in China) | `https://api.minimax.io/anthropic` | No. One key works for both protocols within a region. China and international sites use separate keys |
| **Volcengine Ark** | `https://ark.cn-beijing.volces.com/api/v3` | `https://ark.cn-beijing.volces.com/api/compatible` | No. `model` carries a Model ID or `ep-xxx` endpoint ID |
| **Alibaba Cloud Model Studio** | `{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1` | `…/apps/anthropic` | No. The URL varies by **region and workspace** |
| **apigo** | `https://api.apigo.ai` | `https://api.apigo.ai/anthropic` | No (see [control-plane/configs/supply_provider_templates.yaml](../../../control-plane/configs/supply_provider_templates.yaml)) |

Three factors accounted for differences in base URLs across these examples.

1. **Protocol paths** included `/anthropic`, `/compatible` and `/compatible-mode/v1`.
2. **Regions and clusters** determined the hostname for Alibaba Cloud and for MiniMax in China (`minimaxi.com`) and internationally (`minimax.io`).
3. **Workspace IDs** formed part of the dedicated domain on Alibaba Cloud.

## 4. Third-party relays and aggregation platforms

| Platform | Endpoint shape | Per-model URL configuration? |
|---|---|---|
| **OpenRouter** | One endpoint, `openrouter.ai/api/v1`, for 400+ models, distinguished by a `provider/model-name` namespace | No |
| **SiliconFlow** | One endpoint, `api.siliconflow.cn/v1`, for 200+ models | No |
| **ApiTopMix / APIRouter and similar relays** | One key for both the OpenAI-compatible `/v1` and the Anthropic-compatible bare host | No |
| **one-api / new-api (open-source, self-hosted)** | Each channel has a provider type, base URL, key and model list. Model redirection changes the name and keeps the URL. | No |
| **apigo** | The relay uses `api.apigo.ai` for OpenAI and `api.apigo.ai/anthropic` for Anthropic. | No |

## 5. Gateway product configuration granularity

| Product | Configuration granularity | Notes |
|---|---|---|
| **one-api / new-api** | Provider (channel) | Each channel has one base URL and one key. Multiple keys require multiple channels. |
| **LiteLLM** | Per entry (`model_list`) | Each deployment has `api_base` and `api_key`. A model can use several deployments for load balancing. The later `credential_list` setting centralizes credentials to reduce duplication. |
| **Kong ai-proxy-advanced** | Per target (`model_alias`) | Each alias maps to one upstream target with its own provider and authentication settings. |
| **Portkey** | Provider (Virtual Key) | Providers share keys across routes. Each routing target sets only `override_params.model`. |

The survey attributed per-entry configuration in LiteLLM and Kong to **load balancing and alias routing**. It compared these features to `upstream_model` and `weight` on the project’s provider offers.

## 6. Model-related URL exceptions

Two services used the model or deployment name in the URL.

1. The **classic Azure OpenAI API** included a deployment name in `…/openai/deployments/{deployment}/chat/completions`. Each deployment typically served one model. The survey recorded that the 2025 v1 API used `/openai/v1/chat/completions` with a `model` parameter.
2. **Hugging Face Serverless Inference** used one URL per model, `https://api-inference.huggingface.co/models/{model_id}`.

The survey proposed adding a `{model}` placeholder to the URL template for a protocol family. Implementation of this proposal was outside the survey’s scope.

## 7. Conclusions

These recommendations apply to the sample and project design at the time of the survey.

1. In the sample, first-party providers (DeepSeek, Kimi, GLM, MiniMax, Volcengine and Alibaba), relays (OpenRouter and SiliconFlow) and gateways such as one-api and Portkey managed protocols and URLs by provider or channel. Model configuration usually required only a name. LiteLLM, Kong and the exceptions in section 6 illustrate the limits of this pattern.
2. The project’s `base_urls{openai, anthropic, gemini}` configuration shared a key across protocol families. DeepSeek used a similar arrangement, accepting the same key at `api.deepseek.com` and its `/anthropic` endpoint.
3. If subscription and pay-as-you-go keys cannot be used interchangeably, represent each purchasing channel as a separate provider. This also keeps the balance for each channel separate.
4. Use the offer’s `upstream_model` or a protocol-specific URL template for Volcengine’s `ep-` IDs, Azure deployments and Hugging Face model paths.
5. **Keep protocol and URL settings on the provider.** Repeating a URL and key for every model increases the chance of errors as the catalog grows. In the cases above, offers and path templates could already express the differences.

## 8. Sources

The original survey cited the following sources.

- [Kimi Open Platform Messages API](https://platform.kimi.com/docs/api/messages)
- [Zhipu GLM Coding Plan endpoints](https://docs.bigmodel.cn/cn/coding-plan/quick-start)
- [Zhipu Claude API compatibility](https://docs.bigmodel.cn/cn/guide/develop/claude/introduction)
- [MiniMax API documentation](https://platform.minimax.io/docs/guides/quickstart-preparation)
- [MiniMax China/international site Keys are not interchangeable (issue #79)](https://github.com/MiniMax-AI/MiniMax-M2/issues/79)
- [Volcengine Ark third-party tool integration](https://www.volcengine.com/docs/82379/2160841)
- [Volcengine Ark online inference (Endpoint ID)](https://www.volcengine.com/docs/82379/2121998)
- [Alibaba Cloud Model Studio regions and dedicated domains](https://www.alibabacloud.com/help/zh/model-studio/regions)
- [Alibaba Cloud Model Studio Anthropic compatibility](https://help.aliyun.com/zh/model-studio/anthropic-api-messages)
- [Alibaba Cloud Model Studio Claude Code integration (Coding Plan endpoint)](https://help.aliyun.com/zh/model-studio/claude-code)
- [DeepSeek endpoint comparison](https://apirouter.chat/en/blog/deepseek-api-base-url)
- [Anthropic-compatible endpoint reference for Chinese models](https://www.vance.xin/2026/04/26/202604262259/)
- [claude-code-model-router (dedicated Qwen Token Plan endpoint)](https://libraries.io/npm/claude-code-model-router)
- [OpenRouter integration guide](https://codewords.ai/blog/https-openrouter-ai-api-v1-chat-completions)
- [SiliconFlow API guide](https://www.getmodelkey.com/zh/guides/silicon-flow-api-key-complete-guide/)
- [LiteLLM configuration documentation (model_list / credential_list)](https://docs.litellm.ai/docs/proxy/configs)
- [Kong AI Gateway basic LLM routing](https://developer.konghq.com/cookbooks/basic-llm-routing/)
- [Portkey Gateway](https://github.com/portkey-ai/gateway)
- [one-api model redirection issue](https://github.com/songquanpeng/one-api/issues/1054)
- [NewAPI channel walkthrough](https://www.cnblogs.com/zer0Black/p/20005825)
- [Azure OpenAI v1 API endpoint discussion](https://github.com/danny-avila/LibreChat/discussions/10193)
- [Hugging Face Inference endpoint explanation](https://theneuralbase.com/huggingface-api/learn/beginner/endpoint-url/)
- [Built-in provider templates](../../../control-plane/configs/supply_provider_templates.yaml)
