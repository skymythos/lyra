# Lyra models

[简体中文](lyra.zh-CN.md)

Lyra combines existing supply models or selects among them with Auto. Fresh installs embed orchestration in `tclaw-gateway`. Split deployments start two processes from the same image.

## Set up and use

1. For a new installation run `make init` and `make up` from the repository root. For an existing deployment [migrate the configuration](deployment.md) first.
2. Sign in as an administrator. Configure a provider, its credential and procurement funds, then import and enable supply models and offers. A selectable model needs an enabled provider with a credential and an enabled, positive-weight offer supporting the selected API.
3. Open **Lyra models** in the console and create a named model. Choose supported APIs and either **Composition**, with a synthesizer and up to four candidate models per API, or **Auto**, with a router model per API. Auto's candidate set is captured from available supply when saved. Save again to include newly added supply. Auto skips unavailable candidates for each API and requires that API's router to remain available and authorized. Save and enable the model. Changes publish a new definition version.
4. Ensure the member's API key permits the Lyra model and the underlying supply models, and that the relevant supply is available. Use the member's key with `GET /v1/models` to check discovery. In the console, an authorized member can select the model in Chat and see their own Lyra executions; administrators can inspect executions across users.
5. Call `lyra/<slug>` using `/v1/chat/completions`, `/v1/responses`, or `/v1/messages` as configured. For example, replace the placeholder key and slug:

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H 'Authorization: Bearer YOUR_API_KEY' \
  -H 'Content-Type: application/json' \
  -d '{"model":"lyra/my-model","messages":[{"role":"user","content":"Hello"}]}'
```

A listed model does not guarantee its upstream provider, balance or credentials remain available. Errors should be resolved at the relevant supply, authorization or service boundary.

All three creation endpoints support text generation in JSON and SSE. Responses Composition rejects function tools. Lyra Responses uses caller-supplied conversation history; it does not support `previous_response_id` or retrieving a response by ID. The Lyra creation APIs accept text input. A request carrying `lyra.hard_cost_cap_usd` is rejected before any model call. Use the existing member or API key spending limits for budget controls.

Use `make dev` for the complete development stack. Only the split layout uses `python3 scripts/dev.py lyra-engine` to start the Engine separately.

## Usage, reports and recovery

Each underlying model attempt goes through Gateway's normal supply reservation and synchronous usage reporting, including its existing settlement and failure semantics. Multiple attempts can incur multiple charges. The Engine's execution report summarizes the execution; it does not create a second charge. Execution cost reflects associated settled usage; a displayed zero can also mean settlement has not yet occurred.

Engine writes execution reports to `engine.report_dir` before delivery and replays its durable backlog after delivery failures. Compose mounts `lyra-data` for this directory. Preserve this volume through restarts and upgrades until reports are delivered or reconciled. This outbox carries execution reports only: it does not replace Gateway's synchronous usage reports or recover Gateway usage lost in a process crash. Do not delete the volume as a routine restart.

## Upgrading an existing installation

Back up PostgreSQL, Redis, active files, secrets and the report volume. Follow the [deployment guide](deployment.md) to migrate legacy settings. The canonical `control-plane/migrations/001_schema.sql` defines fresh installations, including Lyra model versions, reports and usage associations. Compose's database initialization runs only on an empty volume. `make up` and `make up-prebuilt` start PostgreSQL first and apply the additive Lyra upgrade before starting the application services. Preview the transactional SQL with `python3 scripts/upgrade_lyra.py`, or apply it independently with `make upgrade-lyra`. The upgrade creates missing Lyra tables and indexes and adds nullable usage associations; repeating it preserves existing records. Do not overwrite an existing database with the fresh-install script. Image rollback does not undo schema changes. See [deployment and upgrades](deployment.md).

Local tests and health checks do not establish real-provider generation, billing acceptance, report replay in a deployed environment, or container deployment acceptance.
