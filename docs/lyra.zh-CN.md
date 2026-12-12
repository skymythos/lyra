# Lyra 模型

[English](lyra.md)

Lyra 模型可组合现有供给模型，也可使用 Auto 从可用模型中选择。Lyra 使用与 Gateway 相同的 `tclaw-gateway` 二进制和镜像，将 Engine 作为独立服务运行。Compose 默认启动该服务；本版本不开放 `AI_GATEWAY_MODE=combined`。Engine、Gateway 内部监听器、控制面内部 API 和 Redis 均须保持私有访问。

## 配置与使用

1. 在仓库根目录运行 `make init` 和 `make up`。对于已有的普通 `.env` 文件，`make init` 仅补充缺失的 Lyra 密钥和端口设置，不替换已有值。随备份保留 `.env`，不要泄露其中的密钥。新增密钥为 `LYRA_ENGINE_TOKEN`、`LYRA_GATEWAY_TOKEN` 和 `LYRA_DELEGATION_KEY`；新增的本地开发端口为 `LYRA_ENGINE_PORT` 和 `LYRA_INTERNAL_PORT`。Compose 连接各服务，并将 Engine 报告持久保存在 `lyra-data` 卷。
2. 以管理员登录。配置供应商、凭据与采购资金，导入并启用供给模型和报价。可选模型需要供应商已启用且配置凭据，并有支持所选接口、已启用且权重大于零的报价。
3. 在控制台打开 **Lyra 模型**，创建命名模型，选择支持的接口和工作方式：**组合**为每种接口选择一个综合模型和最多四个候选模型；**Auto** 为每种接口选择一个路由模型，候选取自保存时的可用供给；新增供给后需重新保存。Auto 按接口跳过不可用候选，每种接口的路由模型必须保持可用且已授权。保存并启用模型。修改会发布新的定义版本。
4. 确保成员的 API Key 可访问该 Lyra 模型及其底层供给模型，且相关供给可用。使用成员 Key 调用 `GET /v1/models` 检查模型发现。获授权成员可在控制台 Chat 选用模型并查看自己的 Lyra 执行记录；管理员可查看所有用户的执行记录。
5. 根据配置，通过 `/v1/chat/completions`、`/v1/responses` 或 `/v1/messages` 调用 `lyra/<slug>`。例如，将下方占位 Key 和模型名替换为实际值：

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H 'Authorization: Bearer YOUR_API_KEY' \
  -H 'Content-Type: application/json' \
  -d '{"model":"lyra/my-model","messages":[{"role":"user","content":"Hello"}]}'
```

模型出现在列表中，不保证上游供应商、余额或凭据持续可用；发生错误时应检查对应的供给、授权或服务状态。

三个创建接口都支持 JSON 和 SSE 文本生成。Responses 组合模式拒绝函数工具。Lyra Responses 使用调用方提供的会话历史，暂不支持 `previous_response_id` 或按 ID 查询响应。Lyra 创建接口接收文本输入。携带 `lyra.hard_cost_cap_usd` 的请求会在调用任何模型前被拒绝。预算控制可使用已有的成员或 API Key 花费上限。

本地开发时，`make dev` 在宿主机运行控制面、Gateway、Engine 和控制台，并在容器中运行 PostgreSQL 与 Redis。构建并初始化环境后，`python3 scripts/dev.py lyra-engine` 可单独启动 Engine；依赖和其他服务需另行启动。各项集成设置与测试见 [Engine 参考](../crates/lyra-engine/README.zh-CN.md)。

## 用量、报告与恢复

每次底层模型尝试都经过 Gateway 正常的供给预留与同步用量回报，并遵循既有结算及失败语义；多次尝试可能产生多笔费用。Engine 执行报告只汇总执行，不会再次收费。执行费用反映关联的已结算用量；显示为零也可能表示尚未结算。

Engine 在投递前将执行报告写入 `LYRA_REPORT_OUTBOX_DIR`，投递失败后可重放持久积压。Compose 为该目录挂载 `lyra-data` 卷。重启和升级期间应保留此卷，直到报告送达或核对完成。该 outbox 只承载执行报告，不能替代 Gateway 同步用量回报，也不能恢复 Gateway 进程崩溃时丢失的用量。日常重启不要删除此卷。

## 升级已有安装

升级前备份 PostgreSQL、`.env`、Redis 数据和 Engine 报告卷。运行 `make init` 补充缺失的 Lyra 设置并保留已有密钥；检查结果并保证各服务使用一致的凭据。权威的 `control-plane/migrations/001_schema.sql` 定义全新安装所需的 Lyra 模型版本、报告和用量关联。Compose 仅在空数据库卷上执行初始化。`make up` 和 `make up-prebuilt` 会先启动 PostgreSQL，再执行 Lyra 增量升级，随后启动应用服务。可用 `python3 scripts/upgrade_lyra.py` 预览事务 SQL，或用 `make upgrade-lyra` 单独执行。升级只补充缺失的 Lyra 表、索引和可空用量关联列，重复执行会保留已有记录。不要用全新安装脚本覆盖已有数据库。回滚镜像不会撤销 Schema 变更。详见[部署与升级](deployment.zh-CN.md)。

本地测试和健康检查不证明真实供应商生成、计费验收、部署环境中的报告重放或容器部署验收已经完成。
