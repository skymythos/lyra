# Lyra 模型

[English](lyra.md)

Lyra 组合或自动选择已有供给模型。新装默认在同一个 `tclaw-gateway` 进程内执行编排，分离部署使用同一个镜像启动两个进程。

## 配置与使用

1. 新装从仓库根目录执行 `make init` 和 `make up`。已有部署先按[升级指南](deployment.zh-CN.md)迁移配置。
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

本地开发用 `make dev` 启动整套服务。仅分离布局使用 `python3 scripts/dev.py lyra-engine` 单独启动 Engine。

## 用量、报告与恢复

每次底层模型尝试都经过 Gateway 正常的供给预留与同步用量回报，并遵循既有结算及失败语义；多次尝试可能产生多笔费用。Engine 执行报告只汇总执行，不会再次收费。执行费用反映关联的已结算用量；显示为零也可能表示尚未结算。

Engine 在投递前将执行报告写入 `engine.report_dir`，投递失败后可重放持久积压。Compose 为该目录挂载 `lyra-data` 卷。重启和升级期间应保留此卷，直到报告送达或核对完成。该 outbox 只承载执行报告，不能替代 Gateway 同步用量回报，也不能恢复 Gateway 进程崩溃时丢失的用量。日常重启不要删除此卷。

## 升级已有安装

升级前备份 PostgreSQL、Redis、活动配置、密钥和报告卷。旧版先按[部署指南](deployment.zh-CN.md)迁移。`control-plane/migrations/001_schema.sql` 定义全新安装所需的 Lyra 模型版本、报告和用量关联。Compose 仅在空数据库卷上执行初始化。`make up` 和 `make up-prebuilt` 会先启动 PostgreSQL，再执行 Lyra 增量升级，随后启动应用服务。可用 `python3 scripts/upgrade_lyra.py` 预览事务 SQL，或用 `make upgrade-lyra` 单独执行。升级只补充缺失的 Lyra 表、索引和可空用量关联列，重复执行会保留已有记录。不要用全新安装脚本覆盖已有数据库。回滚镜像不会撤销 Schema 变更。详见[部署与升级](deployment.zh-CN.md)。

本地测试和健康检查不证明真实供应商生成、计费验收、部署环境中的报告重放或容器部署验收已经完成。
