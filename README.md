# ![Lyra](context-kg/assets/lyra-banner.png)

<div align="center">

[简体中文](README.zh-CN.md) · [Releases](https://github.com/skymythos/lyra/releases) · [Docker&nbsp;Compose](#self-host-lyra) · [Kubernetes](#kubernetes) · [Connect&nbsp;an&nbsp;app](#connect-an-app)

</div>

**Lyra is a self-hosted AI gateway for teams.** Use models from multiple providers in your browser, Codex, Claude Code or your own apps. When you switch models, you can keep the same gateway URL and personal API key.

Administrators keep provider keys private, manage model access and spending limits, and track usage and costs by team member.

## Get started

**Already have a team instance?** Ask your administrator for your console URL and account. Sign in, open Chat, choose a model, and send a message. To use your own tools, see [Connect an app](#connect-an-app).

**Setting up your own instance?** Bring an account and API key from a model provider. Calls through Lyra consume your provider credits.

### Self-host Lyra

On a machine with Docker and Docker Compose v2.20 or later, download `lyra-compose.tar.gz` from [GitHub Releases](https://github.com/skymythos/lyra/releases), then run these commands. Alpha releases are previews for testing.

```sh
tar -xzf lyra-compose.tar.gz
cd lyra-compose
docker compose up -d
docker compose ps
```

The package uses images for Linux amd64 and arm64. Once the services are healthy, open the [local console](http://localhost:18888) and connect a model.

1. Create the first administrator on the sign-in page and sign in. There is no default password.
2. Add a provider, enter its **provider API key**, and sync or record a positive procurement balance.
3. Import a model, enable the model and its offer, set a positive offer weight, and grant the intended users access.
4. In Chat, select the model and send “Hello”. Chat with a regular provider model consumes upstream credits without creating a gateway billing record. To check billing, [make an API call](#connect-an-app).

By default, the console and gateway listen only on your machine. Use `docker compose logs` to inspect logs and `docker compose down` to stop services while keeping data volumes. The release package currently supports new installations only. Do not use it to replace an existing installation in place. See the [deployment and backup guide](context-kg/technical/operations/deployment.md) for release verification, layouts, configuration and data preservation.

### Kubernetes

If you have a cluster, PostgreSQL and Redis, you can deploy with Helm. Download `ai-gateway-<version>.tgz`, `images.yaml` and `SHA256SUMS` from the same [release](https://github.com/skymythos/lyra/releases). Follow the [Kubernetes guide](context-kg/technical/operations/kubernetes.md) to prepare secrets, initialize an empty database and verify both services.

## Connect an app

Copy your personal **Lyra API key** from the API Keys page in the console. The examples use a local installation. For a team instance, replace the local address with the gateway URL from your administrator.

Replace `YOUR_LYRA_KEY` with your key and list the models available to you.

```sh
curl -fsS http://127.0.0.1:8080/v1/models \
  -H "Authorization: Bearer YOUR_LYRA_KEY"
```

Pick a model with `capabilities.chat_completions` set to `true`. Replace `MODEL_ID` with its `id` and supply your key again.

```sh
curl -fsS http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer YOUR_LYRA_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"MODEL_ID","messages":[{"role":"user","content":"Hello"}]}'
```

Look for the reply in `choices[0].message.content`. Then find this gateway request in the console’s usage records by model and time. If the model list is empty, ask your administrator to check model access, provider balance and offer status.

| Client | Local base URL | Model selection |
| --- | --- | --- |
| OpenAI-compatible apps | `http://127.0.0.1:8080/v1` | Choose Chat Completions or Responses to match your app |
| Codex | `http://127.0.0.1:8080/v1` | Choose a model that supports Responses |
| Claude Code | `http://127.0.0.1:8080` | Choose a model that supports Messages |

The gateway also supports native Gemini requests. Protocols, tools and reasoning options vary by model. See the [model catalog](context-kg/technical/contracts/model-catalog.md).

## Use multiple models together

Create an **Auto** model to choose a model for each task. For a second opinion, use **Composition** to gather independent suggestions from several models and have another model synthesize the answer.

Once an administrator configures the model, select it in Chat or change the model ID in your app to `lyra/<slug>`. One request can trigger multiple model calls. Each call counts toward usage. [Set up and call a Lyra model](context-kg/business/lyra.md)

## Guides

[Members and costs](context-kg/business/platform-console.md#english) · [Deployment and HTTPS](context-kg/technical/operations/deployment.md) · [Kubernetes](context-kg/technical/operations/kubernetes.md) · [Monitoring and Grafana](deploy/observability/README.md#english) · [Contributing](CONTRIBUTING.md#english) · [All guides](context-kg/index.md#english)

## Internal use, commercial services and source code obligations

Lyra uses [AGPL-3.0-only](LICENSE). **Businesses may host and modify Lyra and charge for services built on it.** Charging a fee alone does not determine when you must offer source code.

| How you use Lyra | Who must be offered the source code? |
| --- | --- |
| Run unmodified Lyra solely as an internal or public API service | Running the unmodified service alone does not trigger the source offer requirement in section 13, even if you charge for API calls. |
| Modify Lyra for employees to use over an internal network | Offer the source to every employee who interacts with the modified version over the network. You do not need to publish it to the general public. |
| Modify Lyra and offer it as a gateway service to customers | Offer the source to everyone who interacts with the modified version over the network, including both free and paying users. |
| Distribute Docker images or binaries to customers | Whether or not you modified Lyra, retain the license and applicable notices and provide recipients with the Corresponding Source or a way to obtain it that complies with sections 4–6. |

For a modified network service, section 13 requires a prominent offer to download the complete Corresponding Source at no charge. For example, place a download link in the console or API documentation. The source must match the running version and include your changes and the scripts needed to build, install and run it. A link to the unmodified upstream repository alone is insufficient.

An independent application generally does not have to disclose its own source just because it calls Lyra through an API. The scope depends on how the application integrates with Lyra. See the [licensing notes](LICENSING.md#english).
