# Gateway builds and storage / 网关构建与存储

[English](#english) · [中文](#中文)

## English

### Build modes

Run product commands from the repository root. `make build-gateway` keeps the
normal debug build. `make build-gateway-quick` uses an additional `quick` profile
with 16 codegen units and LTO disabled. Published images retain the release
profile and default AWS runtime secret support.

To omit AWS Secrets Manager from a local build, use:

```sh
cargo build --locked --profile quick -p ai-gateway --bin tclaw-gateway --no-default-features
```

A build without `aws-runtime-secret` rejects a configured runtime secret source;
it never silently skips loading configured credentials. OpenTelemetry remains
available. Removing RocksDB does not remove the native TLS crypto dependency,
so a C toolchain and CMake are still required.

The Gateway image uses cargo-chef to store dependency sources and compiled
artifacts in ordinary image layers. The shared chef layer installs the toolchain's
Clippy and rustfmt components before source changes invalidate the planner.
The final application compilation uses `cargo build --offline` with BuildKit
`RUN --network=none`; missing dependencies fail the build instead of downloading
them. Dependency changes are resolved by the earlier cook step.

CI exports and restores the intermediate layers with BuildKit `mode=max`; it
does not rely on exporting cache-mount contents. The GitHub Actions cache scope
includes runner OS and architecture. CI loads the built image and starts Compose
with `--no-build`. The normal `make up` workflow still builds images.

The standalone legacy converter has its own workspace and lockfile. Normal
Gateway builds, tests, and images do not compile RocksDB, bindgen, or native LZ4.
Use `make verify-outbox-migration` when changing the converter or shared format.
Use `make verify-gateway` for both default and no-default-feature builds.

### Synchronous usage reporting

At request completion, Gateway awaits one usage-report request to Platform.
Delivery uses at most three attempts, with 200 ms and 400 ms backoffs, within a
10 second total budget. Gateway accepts a report only for an HTTP-success response
with `recorded=true` and a matching `request_id`; `settled=true` is not required.
Platform's existing transaction and `request_id` idempotency behavior are
unchanged. There is no local outbox, batch delivery, background retry, or recovery
of unreported requests after process failure.

Non-streaming responses are buffered in memory up to 64 MiB and are not returned
successfully before report acknowledgement. Streaming content is forwarded as it
arrives. From the first terminal hint, at most 4 MiB or 1,024 tail frames are held
while final usage is collected; the success terminal frame or EOF waits for
acknowledgement. On report failure, the body ends with an error and is not marked complete; bytes
already sent cannot be withdrawn. After client disconnect, Gateway attempts a
bounded in-process upstream drain and report. A process crash has no durable local
recovery path. A report failure does not prove that upstream inference was not
executed or charged.

### Legacy outbox conversion (older versions only)

The current Gateway does not create, read, or deliver from an outbox. The
standalone converter remains only to convert historical data for older Gateway
versions; it is not used by the current runtime and does not migrate old queues
into the new synchronous reporting path. Before upgrading from an older version,
use that version to drain its queue or manually reconcile pending reports. Do not
assume automatic migration or replay, and preserve old volumes and data until
they have been drained or checked.

The procedure below applies only to maintaining outbox data between older
versions. Stop every writer and consumer of that legacy outbox. Preserve an
independent backup of that directory. Do not delete pending or dead-letter data.
The older Gateway refuses legacy RocksDB directories rather than creating an
empty redb database beside them.

Build and run the separate converter on a machine with Rust 1.94.0, C++20,
CMake, and Clang/libclang:

```sh
cargo run --manifest-path tools/usage-outbox-migrate/Cargo.toml --locked -- \
  /srv/gateway/usage-outbox-rocksdb /srv/gateway/usage-outbox-redb
```

The source must exist. The converter holds the RocksDB engine lock, copies raw
keys and values into a temporary redb file, and verifies byte equality before
publishing the destination atomically. Opening RocksDB may recover its WAL;
no application record is rewritten or deleted. Keep source writers stopped
throughout conversion and cutover. Existing unrelated destination data is never
overwritten. Interrupted conversion can be retried with the same source and
destination; do not start Gateway on an unfinished destination.

For an older Gateway version that uses redb, after successful verification, set
`USAGE_OUTBOX_DIR` to the new directory,
ensure the Gateway user can access it, and restart that instance. Container
users must mount the new directory at the configured path. Preserve the old
source and backup until migration acceptance is complete. Rolling back the
binary alone does not convert new redb writes back into RocksDB; do not point
an old binary at a stale source after accepting new reports.

### Validation and measurement

`make verify` includes the real settlement regression. To run it separately:

```sh
make verify-usage-settlement
```

The target builds the current services and starts isolated PostgreSQL and Redis
containers, the real Platform and Gateway, and a local mock provider. It checks
database transactions and retry idempotency using deliberately lost committed
acknowledgements. Temporary services and containers are cleaned up on exit.

| Boundary | Regression evidence |
| --- | --- |
| HTTP reporting | [Reporter tests](../gateway/src/runtime/usage_reporter/tests.rs): retryable/permanent HTTP statuses, lost/truncated/invalid acknowledgements, identical retry payloads, backoff, and total deadline. |
| Protocol delivery | [Protocol tests](../gateway/src/gateway/engine/sync_boundary_tests.rs): acknowledgement gates, fragmented terminal/usage frames, trailers, exact/overflow tail limits, cancellation, and reads after errors. |
| Process lifecycle | [Unix lifecycle tests](../gateway/tests/usage_lifecycle/mod.rs): real TCP reset observed by Gateway, request-owned reporting, SIGTERM before/after submission, and failed shutdown on deadline. |
| Transaction settlement | [Full-stack test](../scripts/test_usage_settlement_e2e.py): committed acknowledgement loss, concurrent exact replay, one usage/settlement record, precise member/key budgets, and real Platform rejection retaining unresolved reservations. |

The provider is a deterministic local fixture. These checks do not establish
compatibility with a real external provider or deployment acceptance.

Capture compiler timings with `cargo build --locked --release -p ai-gateway
--bin tclaw-gateway --timings`. Use separate empty target directories for cold
comparisons; do not run concurrent compilers while measuring. Compare the same
release profile before and after, and measure quick builds separately. A warm
no-change build is not evidence of the cost of compiling a source change.

To validate exported Docker caches, build the complete release image with a
task-owned `docker-container` builder and `--cache-to type=local,dest=PATH,mode=max`.
Remove that builder and its state, create another builder, and confirm that
`docker buildx du --builder NAME` initially reports zero bytes. Build the same
source using only `--cache-from type=local,src=PATH`, then change application
source and rebuild. Check that the cook step is cached, only the application
recompiles, and the resulting binary exhibits the source change. Compare binary
hashes as well as image startup; a cached no-change build alone is insufficient.
Do not apply global `--network none` just to the consumer build: network mode
affects all RUN cache keys, including online package installation steps.

Local validation on Linux ARM64 and emulated Linux AMD64 covers independent
BuildKit state and OCI local
cache export/import, complete image loading, non-root startup, health/readiness,
metrics, authentication rejection, and redb reopening after container restart.
It does not establish GitHub-hosted runner execution, the GitHub Actions cache
service, a different physical host, or native execution on an AMD64 host.
Validate those separately
when the corresponding CI workflow is run.

Recovery tests cover process termination around transaction boundaries,
storage-backend failures, lease replay, sequence recovery, and offline migration
interruption. Process-kill tests establish process-crash behavior; they do not
simulate physical power loss or prove a particular filesystem's guarantees.

## 中文

### 构建模式

产品命令从仓库根目录执行。`make build-gateway` 保留普通 debug 构建；
`make build-gateway-quick` 使用新增的 `quick` profile，设置 16 个 codegen
unit 并关闭 LTO。正式 release profile、默认 AWS runtime secret 支持以及
发布镜像构建方式保持原有功能。

不需要 AWS Secrets Manager 的本地构建可以使用：

```sh
cargo build --locked --profile quick -p ai-gateway --bin tclaw-gateway --no-default-features
```

未启用 `aws-runtime-secret` 的构建会拒绝已配置的 runtime secret 来源，
不会静默跳过凭据加载。OpenTelemetry 继续可用。移除 RocksDB 不会移除 TLS
原生加密依赖，因此仍需 C 工具链和 CMake。

Gateway 镜像通过 cargo-chef 将依赖源码和编译产物保存在普通镜像层中。
共享 chef 层提前安装工具链的 Clippy 和 rustfmt 组件，避免源码变化导致 planner
失效后重复下载。最终应用编译使用 `cargo build --offline` 和 BuildKit
`RUN --network=none`；依赖缺失会让构建失败，不会临时下载。依赖变更由前面的
cook 步骤处理。

CI 使用 BuildKit `mode=max` 导出和恢复中间层，不依赖导出 cache mount 内容。
GitHub Actions 缓存 scope 包含 runner 操作系统与架构。CI 加载已构建镜像，
再以 `--no-build` 启动 Compose；普通 `make up` 仍然构建镜像。

独立的旧库转换工具拥有自己的 workspace 和锁文件。普通 Gateway 构建、测试
和镜像不编译 RocksDB、bindgen 或原生 LZ4。修改转换工具或共享格式时执行
`make verify-outbox-migration`；通过 `make verify-gateway` 验证默认及关闭默认
feature 两种构建。

### 同步用量上报

每个请求结束时，网关等待向 Platform 发出的一条用量报告。最多尝试三次，
退避间隔为 200 ms 和 400 ms，总预算为 10 秒。只有收到 HTTP 成功响应，且
`recorded=true`、`request_id` 匹配时才接受报告；不要求 `settled=true`。
Platform 原有事务和 `request_id` 幂等行为保持不变。没有本地 outbox、批量送达、
后台重试，也不能在进程崩溃后恢复未上报的请求。

非流式响应最多缓冲 64 MiB 内存，报告确认前不会作为成功返回。流式内容会逐段
转发；从首次终态提示起，最多暂存 4 MiB 或 1,024 帧尾部以收集最终用量，成功终帧
或 EOF 会等待报告确认。上报失败时，响应 body 以错误结束且不标记
为完成；已发送的字节无法撤回。客户端断开后，网关会尝试在进程内有界地排空上游
并完成上报。进程崩溃后没有本地持久恢复路径；上报失败不代表上游未执行推理或未产生费用。

### 旧版 outbox 转换（仅用于旧版本维护）

当前网关不会创建、读取或从 outbox 送达报告。独立转换工具仅保留用于旧版网关
历史数据转换；当前运行时不使用它，也不会把旧队列迁移到新的同步上报流程。升级
旧版本前，请使用旧版本排空队列或人工核对待上报记录。不要假定会自动迁移或补报；
排空或核对完成前保留旧卷和数据。

下述流程仅适用于在旧版之间维护 outbox 数据。停止旧版 outbox 的全部写入方和
消费方，独立备份目录，不删除 pending 或 dead-letter 数据。旧版 Gateway 遇到
RocksDB 目录时会拒绝启动，不会在旁边创建空 redb。

在具备 Rust 1.94.0、C++20、CMake 和 Clang/libclang 的机器上构建并运行独立工具：

```sh
cargo run --manifest-path tools/usage-outbox-migrate/Cargo.toml --locked -- \
  /srv/gateway/usage-outbox-rocksdb /srv/gateway/usage-outbox-redb
```

源目录必须存在。转换工具持有 RocksDB 引擎锁，将原始 key/value 复制到临时
redb 文件，逐字节验证一致后原子发布目标。打开 RocksDB 可能执行 WAL 恢复，
不会改写或删除业务记录。转换及切换期间始终停止源库写入。不会覆盖目标目录
中已有的无关数据；转换中断后可以使用同一组源和目标参数重试，不要让 Gateway
启动到未完成的目标目录。

对于使用 redb 的旧版 Gateway，验证成功后，将 `USAGE_OUTBOX_DIR` 指向新目录，
确认 Gateway 用户有访问权限，
再启动该实例。容器用户需要将新目录挂载到配置的路径。迁移验收完成前保留源库
和备份。仅回滚二进制不会将新的 redb 写入转换回 RocksDB；已经接收新上报记录后，
不能让旧二进制继续使用过期源库。

### 验证与测量

`make verify` 包含真实结算回归；也可单独运行：

```sh
make verify-usage-settlement
```

该目标构建当前服务，启动独立的 PostgreSQL 与 Redis 容器、真实 Platform 和
Gateway，以及本地模拟供应商。测试主动丢弃已提交事务的确认，验证数据库事务和
重试幂等；退出时清理临时服务和容器。

| 边界 | 回归证据 |
| --- | --- |
| HTTP 上报 | [上报器测试](../gateway/src/runtime/usage_reporter/tests.rs)：可重试与永久拒绝状态、丢失/截断/无效确认、重试报文一致性、退避及总时限。 |
| 协议交付 | [协议测试](../gateway/src/gateway/engine/sync_boundary_tests.rs)：确认门禁、分片终态与用量、trailer、尾部容量恰好达到/超过上限、取消及错误后读取。 |
| 进程生命周期 | [Unix 生命周期测试](../gateway/tests/usage_lifecycle/mod.rs)：网关已观测的真实 TCP 复位、请求拥有的上报、提交前/后的 SIGTERM，以及超时失败退出。 |
| 事务结算 | [全栈测试](../scripts/test_usage_settlement_e2e.py)：已提交确认丢失、原报文并发重放、单条用量/结算记录、成员和 Key 的精确预算，以及真实 Platform 拒绝后保留待核对预留。 |

供应商为确定性的本地夹具。这些检查不代表真实外部供应商兼容性或部署验收通过。

通过 `cargo build --locked --release -p ai-gateway --bin tclaw-gateway --timings`
记录编译耗时。冷构建对比使用独立空 target 目录，测量期间不并发运行编译器。
前后对比使用同一正式 release profile，quick 构建单独测量；无源码变化的热构建
不能证明源码修改后的重编译成本。

验证 Docker 缓存导出时，使用任务独占的 `docker-container` builder，通过
`--cache-to type=local,dest=PATH,mode=max` 构建完整 release 镜像。删除该 builder
及其状态后，创建另一个 builder，确认 `docker buildx du --builder NAME` 初始
报告零字节。仅通过 `--cache-from type=local,src=PATH` 恢复相同源码构建，再修改
应用源码并重新构建。检查 cook 步骤命中缓存、只有应用重新编译，且产出二进制
表现出源码变化。除启动检查外还须比较二进制哈希；只有无修改构建命中缓存不足以
验收。不要仅给消费方构建追加全局 `--network none`：网络模式影响全部 RUN 的缓存
键，包括需要联网的系统依赖安装步骤。

本地验证覆盖 Linux ARM64 和在 ARM64 主机上模拟执行的 Linux AMD64，包括独立
BuildKit 状态、OCI 本地缓存导出/导入、完整镜像
加载、非 root 启动、健康/就绪检查、指标、鉴权拒绝及容器重启后 redb 重开。
不代表已经执行 GitHub 托管 runner、GitHub Actions 缓存服务、另一物理主机或
AMD64 主机上的原生执行；对应 CI 工作流运行时还需独立确认。

恢复测试覆盖事务边界前后终止进程、存储 backend 故障、lease 重放、序号恢复和
离线迁移中断。进程强杀证明的是进程崩溃行为，不模拟物理断电，也不证明特定
文件系统的保证。
