# ![Lyra](context-kg/assets/lyra-banner.png)

<div align="center">

[English](README.md) · [下载安装包](https://github.com/skymythos/lyra/releases) · [Docker&nbsp;Compose](#自己部署) · [Kubernetes](#kubernetes) · [接入应用](#接入应用)

</div>

**Lyra 是面向团队的自托管 AI 网关。** 你可以在浏览器、Codex、Claude Code 或自己的应用中使用多家供应商的模型。切换模型时，网关地址和个人 API Key 都可以保持不变。

管理员统一保管供应商密钥，设置模型访问权限和消费额度，并按成员查看用量和费用。

## 开始使用

**团队已经部署了 Lyra？** 向管理员获取控制台地址和账号。登录后打开「对话」，选择模型，发送第一条消息。想接入自己的工具，可以直接看[接入应用](#接入应用)。

**准备自己部署？** 你需要一个可用的模型供应商账号和 API Key。通过 Lyra 发起的调用会消耗供应商额度。

### 自己部署

在安装了 Docker 和 Docker Compose v2.20 或更高版本的机器上，从 [GitHub Releases](https://github.com/skymythos/lyra/releases) 下载 `lyra-compose.tar.gz`，按以下步骤启动。Alpha 版本供预览和测试使用。

```sh
tar -xzf lyra-compose.tar.gz
cd lyra-compose
docker compose up -d
docker compose ps
```

安装包使用支持 Linux amd64 和 arm64 的镜像。服务健康后，打开[本机控制台](http://localhost:18888)，接入模型。

1. 在登录页创建首位管理员，完成后登录。系统没有默认密码。
2. 添加供应商，填入**供应商 API Key**，同步或登记大于零的采购余额。
3. 导入一个模型，启用模型和报价，确认报价权重大于零，并给使用者授权。
4. 在「对话」里选择该模型，发送一句「你好」。普通供应商模型的试聊会消耗上游额度，但不会生成网关计费记录。要验证计费，请完成下方的[应用调用](#接入应用)。

默认只有本机能访问控制台和网关。用 `docker compose logs` 查看日志，`docker compose down` 停止服务并保留数据卷。发布包目前只支持新装，不要用它原地替换已有安装。校验发布文件、选择布局、配置及保留数据的方法见[部署与备份指南](context-kg/technical/operations/deployment.zh-CN.md)。

### Kubernetes

已有 Kubernetes 集群、PostgreSQL 和 Redis 时，可以使用 Helm 部署。从同一个 [Release](https://github.com/skymythos/lyra/releases) 下载 `ai-gateway-<version>.tgz`、`images.yaml` 和 `SHA256SUMS`，按照 [Kubernetes 安装指南](context-kg/technical/operations/kubernetes.zh-CN.md) 准备密钥、初始化空数据库并验证服务。

## 接入应用

在控制台的「API 密钥」页复制自己的 **Lyra API Key**。以下示例使用本机地址。使用团队实例时，把地址替换为管理员提供的网关地址。

先把 `YOUR_LYRA_KEY` 换成个人 Key，查看可用模型。

```sh
curl -fsS http://127.0.0.1:8080/v1/models \
  -H "Authorization: Bearer YOUR_LYRA_KEY"
```

选择一个 `capabilities.chat_completions` 为 `true` 的模型，把返回的 `id` 填入 `MODEL_ID`，再替换下方 Key。

```sh
curl -fsS http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer YOUR_LYRA_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model":"MODEL_ID","messages":[{"role":"user","content":"Hello"}]}'
```

在 `choices[0].message.content` 中查看回复，随后在控制台的用量记录中按模型和时间核对这次网关请求。若模型列表为空，请管理员检查模型授权、供应商余额和报价状态。

| 客户端 | 本机接入地址 | 如何选择模型 |
| --- | --- | --- |
| OpenAI 兼容应用 | `http://127.0.0.1:8080/v1` | 根据应用使用的接口选择 Chat Completions 或 Responses |
| Codex | `http://127.0.0.1:8080/v1` | 选择支持 Responses 的模型 |
| Claude Code | `http://127.0.0.1:8080` | 选择支持 Messages 的模型 |

网关也支持 Gemini 原生接口。不同模型支持的协议、工具和思考参数可能不同，详见[模型目录](context-kg/technical/contracts/model-catalog.zh-CN.md)。

## 让多个模型协作

如果想在不同任务间自动选模型，可以创建 **Auto** 模型。需要多份独立意见时，可以创建**组合模型**，由多个候选模型分别给出建议，再由一个模型综合回答。

管理员配置后，成员在对话中选择它，或在应用里把模型 ID 换成 `lyra/<slug>`。一次请求可能调用多个底层模型，每次调用都会计入用量。[配置与调用示例](context-kg/business/lyra.zh-CN.md)

## 更多指南

[成员与费用管理](context-kg/business/platform-console.md#中文) · [部署与 HTTPS](context-kg/technical/operations/deployment.zh-CN.md) · [Kubernetes](context-kg/technical/operations/kubernetes.zh-CN.md) · [监控与 Grafana](deploy/observability/README.md#中文) · [参与开发](CONTRIBUTING.md#中文) · [全部指南](context-kg/index.md#中文)

## 企业自用、商业化与源码义务

Lyra 采用 [AGPL-3.0-only](LICENSE)。**企业可以自行部署、修改 Lyra，也可以用它提供收费服务。** 是否收费本身不决定源码义务。

| 使用场景 | 需要向谁提供源码？ |
| --- | --- |
| 直接运行原版 Lyra，仅提供内网或对外 API 服务 | 仅运行原版服务不会触发第 13 条的源码提供义务，即使对 API 调用收费也一样。 |
| 修改 Lyra 后，仅供员工通过内网使用 | 向所有通过内网与修改版交互的员工提供源码，无需向公众发布。 |
| 修改 Lyra 后，对外提供网关服务 | 向所有通过网络与修改版交互的用户提供源码，包括免费用户和付费用户。 |
| 向客户交付 Docker 镜像或二进制文件 | 无论是否修改，都应保留许可和相关声明，并按第 4–6 条向接收方提供对应源码或合规的获取方式。 |

对于修改后的网络服务，第 13 条要求在显著位置提供完整对应源码的免费下载入口，例如在控制台或 API 文档中。源码须与实际运行的版本一致，包括修改内容和必要的构建、安装及运行脚本。仅链接到未修改的上游仓库不足以满足要求。

独立业务应用仅通过 API 调用 Lyra，通常无需因此公开自身源码。具体范围取决于应用与 Lyra 的集成方式。详见[许可说明](LICENSING.md#中文)。
