# Releasing Lyra / 发布 Lyra

[English](#english) · [中文](#中文)

## English

For the requirements of each release, see the [Compose appendix](../context-kg/technical/operations/deployment.md)
and [Kubernetes appendix](../context-kg/technical/operations/kubernetes.md). The release workflow accepts a new `vMAJOR.MINOR.PATCH` or `vMAJOR.MINOR.PATCH-ALPHA.N`
tag on a commit reachable from main. Start the Alpha sequence at
`v1.0.0-ALPHA.0` and increment N without leading zeros. Alpha builds are
GitHub prereleases. Git and GHCR use the full tag, while the Helm chart version
omits the leading `v`.
Restrict release tag creation to maintainers. Review the exact revision, the
changes to the pinned PostgreSQL and Redis images, and the
[source distribution requirements](../LICENSING.md#english) before tagging.

1. Push the reviewed commit to main and ensure CI runs on it. Create and push
   only the intended version tag. Do not move a published tag.
2. The workflow builds the gateway, control plane and migration images on
   native Linux AMD64 and ARM64 runners. After main CI succeeds, the workflow
   creates multi-platform indexes in GHCR. It records the index digests in
   `images.yaml` and packages the chart and three standalone Compose layouts.
3. On first publication, check the package contents and repository association.
   Set each of the three packages to public for anonymous pulls. Public
   visibility is permanent. If the install jobs ran before this change, rerun
   only failed jobs. Do not rebuild the images just to retry a download.
4. The install jobs use a fresh Docker configuration, check the files, pull
   images, run every layout, recreate the services, and check credential and
   database persistence. The release job uploads the tested archives and
   checksums. Check the published assets, source link and digests.

See [GitHub package visibility](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility).
Keep registry write access limited to the image jobs. Only the final job
needs permission to create a GitHub Release. A failed or incomplete release
does not authorize replacing previously published assets.

## 中文

各版本发布要求见 [Compose 附录](../context-kg/technical/operations/deployment.zh-CN.md)和 [Kubernetes 附录](../context-kg/technical/operations/kubernetes.zh-CN.md)。发布工作流接受指向 main 分支已有提交的新标签
`v主版本.次版本.修订号` 或 `v主版本.次版本.修订号-ALPHA.N`。Alpha 从 `v1.0.0-ALPHA.0` 开始，N 依次递增，不加前导零。
Alpha 在 GitHub 上标记为预发布。Git 和 GHCR 使用完整标签，Helm Chart 版本去掉开头的 `v`。
建议仅允许维护者创建发布标签。打标签前审查目标提交、
PostgreSQL 和 Redis 固定镜像的变更以及[源码分发要求](../LICENSING.md#中文)。

1. 将已审查的提交推送到 main 并确认触发 CI。仅创建和推送本次版本标签。不要移动已发布的标签。
2. 工作流在 Linux AMD64 和 ARM64 原生环境构建网关、控制面和迁移镜像。主分支 CI 通过后，
   工作流在 GHCR 生成多架构索引，将索引 digest 写入 `images.yaml`，打包 Chart 和三种独立 Compose 布局。
3. 首次发布时检查包内容和仓库关联，将三个包分别设为公开，允许匿名拉取。公开后无法恢复私有。
   如果安装检查早于可见性调整而失败，只需重跑失败的任务，无需为重试下载重新构建镜像。
4. 安装任务使用全新的 Docker 配置检查文件、拉取镜像、启动每种布局、重建服务并验证密钥和数据库持久性。
   发布任务上传通过验证的安装包和校验文件。发布后核对附件、源码链接和镜像 digest。

参见 [GitHub 包可见性](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility)。
仅镜像任务需要写入镜像仓库，仅最后一步需要创建 GitHub Release 的权限。
发布失败或中断时，不要覆盖此前已发布的制品。
