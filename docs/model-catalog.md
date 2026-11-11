# Versioned model discovery

[English](model-catalog.md) · [简体中文](model-catalog.zh-CN.md)

`GET /v1/models` accepts a personal or project model API key. The response contains only models authorized for that key and supported by configured routes. Integration management tokens and OIDC tokens do not authorize this endpoint.

The OpenAI-compatible list adds `catalog_version: "ai-gateway.v1"` at its root. Consumers may use this explicit version to parse additional metadata at any deployment URL, without recognizing a public hostname. An absent or unsupported version must be treated as an ID-only catalog unless another profile was explicitly negotiated. Model configuration remains an administrator decision; discovery does not enable models automatically.

The `ai-gateway.v1` item fields are:

| Field | Meaning |
| --- | --- |
| `id` | Stable model identifier within this catalog. |
| `capabilities` | Explicit booleans, including `chat_completions`, `responses`, and `anthropic_messages`. A missing capability is unknown. |
| `context_window`, `max_input_tokens`, `max_output_tokens` | Positive integer token limits when known. Missing values are unknown and must not be invented from model names. |
| `billing_unit` | Pricing unit. Token consumers recognize `per_1m_tokens` and legacy `1M` as USD per million tokens. Other units require a separate billing implementation. |
| `pricing_headline`, `price_items` | Published catalog prices. Missing or null prices are unknown; consumers must preserve that distinction from an explicit zero. |
| `time_zone`, `utc_offset`, `time_range_prices` | Optional time-based pricing context. Consumers that do not implement scheduled pricing must not present a time discount as the permanent base price. |

Supported protocol flags are derived from usable routes and each model's `exposed_protocols`. An unset list inherits existing native protocols only; `[]` hides the model. An explicit list can expose native routes and three text conversions, including streaming (client entry → upstream): Responses → Messages, Responses → Chat Completions, and Messages → Chat Completions. A conversion-only model needs no native offer for its client entry. Gemini remains native-only. When decision projection is enabled, explicit entries may also expose native OpenAI Decisions and TypeSafe System One or their two text-only conversion directions. Decision routes require an offer-owned billable-input ceiling, zero purchase and retail output prices, and 30m cache-write prices for an OpenAI Decisions upstream. These flags do not promise support for every request field; requests must pass the adapter's field checks.

Text cache-write prices can use a flat rate or explicit TTL tiers. TTL pricing uses the actual upstream protocol: Messages uses 5m and 1h rates, and Responses uses 30m and 12h rates. Both purchase and retail prices for each applicable tier must be configured; zero is a valid price, while an unset price is unknown. Chat Completions cannot provide the TTL evidence needed for tiered pricing. When upstream usage lacks consistent tier details, settlement remains pending review rather than guessing a tier.

Only enabled offers with positive weight and an enabled supplier with a configured credential, matching protocol URL, and positive balance contribute to discovery and token limits. Display metadata never expands the key's authorized models or tools. An empty catalog is a valid configuration state, including before the first usable supplier is configured.

Decision projection is enabled by default. Only protocols explicitly listed in a model's `exposed_protocols` can be projected as decision routes; an unset list does not add decision protocols. Set `PLATFORM_SUPPLY_DECISION_PROJECTION_ENABLED=false` when starting the control plane to disable decision projection. The Gateway decision route must also be enabled for those endpoints to serve requests.

The version is a data contract marker, not a trust signature or a guarantee that upstream inference is healthy. Consumers must still authenticate the endpoint, validate values and bounds, and verify inference separately. Future incompatible metadata semantics require a different version.
