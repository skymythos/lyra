# 版本化模型发现

[English](model-catalog.md) · [简体中文](model-catalog.zh-CN.md)

`GET /v1/models` 接受个人或项目模型 API Key。响应只包含该 Key 获准访问且存在受支持路由的模型。集成管理 token 与 OIDC token 不能用于此接口。

兼容 OpenAI 的列表在根对象增加 `catalog_version: "ai-gateway.v1"`。消费方可以凭显式版本在任意部署地址解析扩展元数据，无须识别公网域名。版本缺失或不支持时，除非另行明确协商其他 profile，否则应按仅含 ID 的目录处理。模型配置仍由管理员决定，目录发现不会自动启用模型。

`ai-gateway.v1` 的模型字段如下：

| 字段 | 语义 |
| --- | --- |
| `id` | 此目录内稳定的模型标识。 |
| `capabilities` | 明确的布尔值，包括 `chat_completions`、`responses`、`anthropic_messages`；字段缺失表示未知。 |
| `context_window`、`max_input_tokens`、`max_output_tokens` | 已知时给出正整数 token 上限。缺失表示未知，不得按模型名称猜测。 |
| `billing_unit` | 价格单位。token 消费方识别 `per_1m_tokens` 和旧值 `1M` 为每百万 token 的美元价格；其他单位需要独立计费实现。 |
| `pricing_headline`、`price_items` | 发布的目录价格。缺失或 null 表示未知，消费方须将其与显式零价区分。 |
| `time_zone`、`utc_offset`、`time_range_prices` | 可选的分时价格上下文。不支持分时计费的消费方，不得把某时段优惠当成永久基础价。 |

协议能力来自可用路由与模型的 `exposed_protocols`。未设置时仅继承现有原生协议；`[]` 隐藏模型。显式列表可暴露原生路由，以及三条文本转换（支持流式；客户端入口 → 上游）：Responses → Messages、Responses → Chat Completions、Messages → Chat Completions。仅通过转换提供服务的模型，无须额外配置客户端入口的原生报价。Gemini 仅支持原生路由。启用决策投影后，显式入口还可暴露 OpenAI Decisions 和 TypeSafe System One 的原生路由或两个方向的纯文本转换。决策路由要求供给报价明确计费输入上限、采购与员工输出价格均为零；OpenAI Decisions 上游还须配置双方的 30m 缓存写入价格。这些能力标记不承诺支持任意请求字段；请求仍须通过适配器的字段检查。

文本缓存写入价格支持统一单价或按 TTL 分档。分档价格按照实际使用的上游协议选择：Messages 使用 5m 和 1h 价格，Responses 使用 30m 和 12h 价格。每个适用档位的采购价和零售价都必须配置；零是有效价格，未配置则表示未知。Chat Completions 无法提供分档计费所需的 TTL 证据。上游用量缺少一致的分档明细时，结算保留待核账状态，不推测档位。

只有已启用且权重大于零的报价，以及已启用、具备凭据、对应协议 URL 和正余额的供应商，才参与目录发现与 token 上限计算。显示元数据不会扩大 Key 获准访问的模型或工具范围。空目录是合法配置状态，包括尚未配置首个可用供应商的情况。

决策投影默认启用。只有模型在 `exposed_protocols` 中显式列出的协议才能投影为决策路由；未设置该列表不会自动增加决策协议。启动控制面时设置 `PLATFORM_SUPPLY_DECISION_PROJECTION_ENABLED=false` 可关闭决策投影。Gateway 也须启用决策路由，对应端点才能处理请求。

版本标记只声明数据合同，不是信任签名，也不保证上游推理健康。消费方仍需鉴权、校验值和边界，并单独验证推理。未来不兼容的元数据语义需要使用其他版本。
