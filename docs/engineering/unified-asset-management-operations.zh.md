# 资产文件操作与联合恢复

适用工作分支 `codex/unified-assets`，2026-11-30。本文描述已经实现的操作入口；生产存储、保留期和 RPO/RTO 尚未验证。普通智能体只查询目录，以下导入由人工在节点运行，备份由数据库/存储运维账号运行。

## 数据放置

PostgreSQL 保存资产、版本、文件声明、来源、审计、上传与回收账本，以及 M3 训练授权、持久运行和评测。文件字节由独立的 `ASSET_STORAGE_BACKEND` 保存：开发或明确单主机部署可用 `local`，配置独立 `ASSET_STORAGE_LOCAL_DIR`；生产推荐独立私有 S3 bucket，通过 `ASSET_S3_*` 配置。对象 key 由服务端生成，不使用用户路径，不复用任务附件 bucket/公开目录。执行节点原始目录和任务附件仍是来源，导入不移动或删除它们。

文件托管成功只说明大小与 SHA-256 经存储读回核验。目录发布、人工审核、训练授权分别处理。不得把 `files_managed=true` 直接用于决定训练资格。

## 节点目录预览与确认

在能读取原始数据的节点安装本分支构建的 `multica` CLI，以人工成员身份登录对应工作区。浏览器不会提交服务器绝对路径，也没有远程读取任意 daemon 路径的接口。

节点运维在任务工作目录之外配置一个仅本人可读写的 JSON 文件（0600）：

```json
{
  "version": 1,
  "workspace_id": "工作区 UUID",
  "node_id": "节点标识",
  "roots": {
    "datasets": "/srv/approved-assets/datasets",
    "models": "/srv/approved-assets/models"
  }
}
```

根目录必须是明确授权的绝对目录，不接受 `/`、用户家目录或敏感系统目录；配置路径不能经过软链接。`node_id` 是人工来源提示，不是远端 daemon 身份认证或审核收据。平台未增加自动遍历节点磁盘、远程排队导入或将人工凭据交给智能体的能力。

先在页面登记资产及草稿版本，然后在同一节点执行：

```bash
multica asset import-directory preview \
  --roots-file /secure/operator/asset-roots.json \
  --root datasets --path reviewed-export --role data \
  --asset-id ASSET_UUID --version-id VERSION_UUID \
  --output /secure/operator/dataset-import.json

multica asset import-directory commit \
  --roots-file /secure/operator/asset-roots.json \
  /secure/operator/dataset-import.json
```

CLI 使用当前人工 profile 的服务器及工作区；计划绑定这一目标，切换 profile 后不能误导入其他工作区。预览只读目录和元数据，不修改目录声明、不分配上传、不复制字节。每次最多 1000 个普通文件；拒绝软链接、FIFO 等特殊文件及越界路径，流式计算摘要。请在预览后检查计划列出的文件、覆盖路径和目标版本。

确认时复核源文件集合和摘要，按捕获的修订更新草稿并保留其他文件、元数据及来源。源目录内容变化或版本被他人编辑时停止，需要重新预览。每文件使用确定性的幂等键及服务端分片账本；中断后使用**同一计划**重跑 `commit`，不会重传已经持久化的完成分片。计划不含登录 token、存储凭据和内部对象 key。

部分文件完成后整体仍可能失败；已成功的字节保留在目标草稿，失败不会自动发布。原始目录始终保留。到期/取消的上传需要按页面清理并重新预览，不伪装成可继续的会话。

## 备份格式与创建

使用与服务端相同的 `DATABASE_URL` 和独立资产存储配置，在任务环境外执行：

```bash
multica asset backup create --output /secure/backups/assets-20261130
multica asset backup verify /secure/backups/assets-20261130
```

目录必须不存在，创建权限为 0700，内容文件为 0600。需要兼容数据库服务器版本的 `pg_dump`；可用 `--pg-dump` 指定可执行文件。数据库口令通过子进程环境传递，不进入进程参数；不接受把口令放入数据库 URL 的 query 参数。

备份目录包含：

- `database.dump`：真实 `pg_dump --format=custom --snapshot=...` 输出的完整数据库快照。
- `manifest.jsonl`：当前存储身份、已核验且未物理删除的对象收据/key/大小/SHA-256；包括已脱离目录但仍在保留期内的对象。
- `objects/`：按收据 ID 保存的文件字节。
- `complete.json`：仅全部成功后写入的完成摘要，含 dump/manifest 的 SHA-256 与对象数量/字节数。

备份先取得可续期的存储回收保护租约，等待已经启动的回收结束，再保持 repeatable-read 导出快照事务，复制快照中的对象并逐个校验。保护租约丢失、对象变化或 dump 失败，不写成功标记。当前命令只处理一个资产存储身份；数据库包含其他身份的未删收据时直接拒绝，防止生成不完整资产备份。

**完整数据库可能包含其他业务的敏感记录。** 备份必须存放于受控目录并按部署政策加密、限制访问和传输；完整性摘要不提供备份来源认证或恶意篡改防护。任务附件、外部源目录及其他服务的文件不由此命令备份，需另行同步设计恢复策略。

## 联合恢复步骤

1. 停止目标环境 API、上传、执行与回收 worker，隔离恢复环境。核验备份来自可信运维来源，并运行 `asset backup verify`。禁止向有业务数据的库直接覆盖恢复。
2. 准备空 PostgreSQL 数据库。准备与快照**相同存储身份**的私有资产目录/bucket：local 需相同规范化绝对路径；S3 需相同 endpoint/bucket/region 配置，凭据可以轮换。迁移到新根目录/bucket 需要单独的元数据迁移，本工具不会静默改写收据、会话和清理 key。
3. 使用对应数据库配置恢复：`pg_restore --exit-on-error --no-owner --no-privileges --dbname=TARGET_DATABASE database.dump`。真实口令应放环境/受控凭据文件，避免写入 shell 历史或命令参数。
4. 使用目标私有存储配置执行 `multica asset backup restore-objects BACKUP_DIR`。逐个对象验证后恢复到原生成 key；已存在且内容一致的对象可重复恢复，内容冲突会停止。
5. 对 M3 环境，先按[训练恢复说明](unified-asset-management-training.zh.md)核对远端持久作业与恢复库，停止原环境执行器，并在恢复库清除训练短租约；不盲目重建远程作业。备份只保护已核验对象，**不保存上传 staging**。恢复库启动服务前，在该恢复库执行下方事务，使未完成会话到期，清除快照中的短租约；用户重新上传，不复用丢失的分片。该步骤只能在已停止服务的恢复库执行。
6. 运行迁移检查，启动隔离 API，授权下载固定版本；核对 manifest、对象数、大小与 SHA-256，并验证未批准审核/发布状态未被提升。通过后再恢复写入及回收，并记录实际恢复点与耗时。

以下 SQL 面向已包含迁移 637 的快照；更早的 M2 快照跳过 `asset_training_run` 语句，再按正常流程升级迁移。

```sql
BEGIN;
DELETE FROM asset_backup_pin;
UPDATE asset_training_run SET lease_token=NULL, lease_until=NULL, poll_at=now()
WHERE state IN ('queued','preparing','running','collecting','cancelling');
UPDATE asset_upload_part SET lease_token=NULL, lease_until=NULL;
UPDATE asset_upload_session
SET expires_at=LEAST(expires_at,now()), lease_token=NULL, lease_until=NULL
WHERE state IN ('initializing','uploading','sealing');
UPDATE asset_cleanup_intent SET lease_token=NULL, lease_until=NULL,
  state=CASE WHEN state='deleting' THEN 'pending' ELSE state END;
COMMIT;
```

联合恢复演练使用 `DATABASE_URL` 所指明的受管 PostgreSQL endpoint，新建两个有唯一名称的临时数据库，测试结束删除；只删除本测试创建的合成对象。需要显式设置 `MULTICA_RUN_ASSET_RECOVERY_DRILL=1`，然后执行：

```bash
cd server
MULTICA_RUN_ASSET_RECOVERY_DRILL=1 go test -race ./internal/assetbackup \
  -run '^TestBackupPostgresRecoveryDrill$' -count=1 -v
```

默认使用 `pg_dump/pg_restore`，可用 `MULTICA_TEST_PG_DUMP` 和 `MULTICA_TEST_PG_RESTORE` 指定隔离测试包装器。此演练已在开发环境通过，未对生产数据库、真实云 bucket 或 GPU 节点运行。

训练输入缓存、运行恢复和执行器部署见[受管训练执行与部署](unified-asset-management-training.zh.md)。
