# ![Lyra](context-kg/assets/lyra-banner.png)

[English](README.md) · [官方文档](https://skymythos.ai/zh/docs/lyra/) · [下载安装包](https://github.com/skymythos/lyra/releases)

**Lyra 是面向团队的自托管 AI 网关。** 通过同一个网关，
在控制台、Codex、Claude Code 或自己的应用中使用多家供应商的模型。
管理员在同一控制台管理模型访问权限、预算和用量。

## 开始使用

在安装了 Docker 和 Docker Compose v2.20 或更高版本的主机上，
从 [GitHub Releases](https://github.com/skymythos/lyra/releases) 下载
`lyra-compose.tar.gz` 并[校验安装包](context-kg/technical/operations/deployment.zh-CN.md#发布制品与前置条件)。
镜像支持 Linux amd64 和 arm64。Alpha 版本供预览和测试使用。

```sh
tar -xzf lyra-compose.tar.gz
cd lyra-compose
docker compose up -d
```

服务健康后，打开[本机控制台](http://localhost:18888)。

Compose 安装包**仅支持全新安装**。
已有安装请查阅[升级说明](context-kg/technical/operations/deployment.zh-CN.md#源码部署发布与升级)。

## 文档

[快速上手与 API 调用](https://skymythos.ai/zh/docs/lyra/quick-start/) ·
[多模型编排](https://skymythos.ai/zh/docs/lyra/lyra-models/) ·
[成员与费用](https://skymythos.ai/zh/docs/lyra/console-and-billing/) ·
[部署](https://skymythos.ai/zh/docs/lyra/deployment/) ·
[Kubernetes](https://skymythos.ai/zh/docs/lyra/kubernetes/)

## 许可证

[AGPL-3.0-only](LICENSE) · [许可说明](LICENSING.md#中文)

## 参与贡献

[贡献指南](CONTRIBUTING.md#中文) · [仓库资料](context-kg/index.md#中文)
