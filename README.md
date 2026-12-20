# ![Lyra](context-kg/assets/lyra-banner.png)

[简体中文](README.zh-CN.md) · [Documentation](https://skymythos.ai/docs/lyra/) · [Releases](https://github.com/skymythos/lyra/releases)

**Lyra is a self-hosted AI gateway for teams.** Use models from multiple providers
through one gateway in the console, Codex, Claude Code or your own applications.
Administrators manage model access, budgets and usage in the same console.

## Get started

On a host with Docker and Docker Compose v2.20 or later, download
`lyra-compose.tar.gz` from [GitHub Releases](https://github.com/skymythos/lyra/releases)
and [verify the archive](context-kg/technical/operations/deployment.md#release-artifacts-and-requirements).
The images support Linux amd64 and arm64. Alpha releases are previews for testing.

```sh
tar -xzf lyra-compose.tar.gz
cd lyra-compose
docker compose up -d
```

Open the [local console](http://localhost:18888) once the services are healthy.

The Compose package supports **new installations only**.
For existing installations, see the
[upgrade notes](context-kg/technical/operations/deployment.md#source-deployment-releases-and-upgrades).

## Documentation

[Quick start and API requests](https://skymythos.ai/docs/lyra/quick-start/) ·
[Multi-model orchestration](https://skymythos.ai/docs/lyra/lyra-models/) ·
[Members and costs](https://skymythos.ai/docs/lyra/console-and-billing/) ·
[Deployment](https://skymythos.ai/docs/lyra/deployment/) ·
[Kubernetes](https://skymythos.ai/docs/lyra/kubernetes/)

## License

[AGPL-3.0-only](LICENSE) · [Licensing notes](LICENSING.md#english)

## Contributing

[Contribution guide](CONTRIBUTING.md#english) · [Repository references](context-kg/index.md#english)
