# 渠道来源与成本选路升级（PostgreSQL 18）

存量主库先在线加列、分批补录，再停写复核和切流。**回退窗口关闭后才执行 `finalize.sql`**。新库直接启动新版，`channels` 和 `abilities` 都不会创建 `weight`、`priority`。

以下命令从仓库根目录开始，用已配置好主库连接的 `psql`。保留 `lib/` 的相对位置，用 `-f` 执行单个入口。先确认库、schema 和可恢复的备份。操作前核对两张表原有的四个旧列，如果曾提前删列，需从备份恢复原值才能沿用旧配置回退。

```sh
cd deploy/adty/channel-routing
psql -X -v ON_ERROR_STOP=1 -c "SELECT current_database(), current_schema(), current_setting('server_version_num')" \
  -c "SELECT table_name, column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name IN ('channels','abilities') AND column_name IN ('weight','priority') ORDER BY 1,2"
```

## 1. 旧版在线时加列

```sh
psql -X -f prepare.sql
```

新增可空、无默认值的 `channel_source varchar(32)`。更早的库如果缺少 `supply_cost_multiplier numeric`，也会加上该列。重复执行保留已有值。加列需要短暂表锁，等待锁超过 5 秒会报错，避开长事务后重试。

## 2. 运营分批补录和核对

按渠道 ID 核对实际采购信息。下面导出当前启用的渠道，文件只含 ID、来源和成本。每批用新的工作目录，限制文件访问权限。

```sh
umask 077
work=$(mktemp -d)
psql -X -v ON_ERROR_STOP=1 -c "COPY (
  SELECT id, channel_source AS old_source, supply_cost_multiplier AS old_cost,
         channel_source, supply_cost_multiplier
  FROM channels WHERE status = 1 ORDER BY id
) TO STDOUT WITH (FORMAT csv, HEADER)" > "$work/channels.csv"
printf '%s\n' "$work/channels.csv"
```

保留 CSV 表头和前三列原值，只留下本批要处理的行。填好最后两列再导入。

- `channel_source` 只接受 `official_pool`（官方或自有号池）和 `upstream_relay`（上游中转站）。
- `supply_cost_multiplier` 填实际非负倍率，最多三位小数。明确的 `0` 有效，未知成本留待确认，不能用 `0` 代替。

```sh
psql -X -f backfill.sql < "$work/channels.csv"
psql -X -f check.sql
```

重复导入相同值会跳过。重复 ID、无效数据、渠道已删除或原值已变且与目标值不同，整批撤销。重新导出冲突行并核实后再导入。旧版仍能新增或修改渠道，按需重复本阶段。

`check.sql` 在同一快照中输出两份报告。核对完成会回滚临时对象，成功时打印 `Channel readiness check passed.`。**命令非零退出时停止切流**。

- 第一份列出来源、成本或分组模型配置不完整的渠道。`status=1` 的每条都要通过。停用渠道可以稍后补录，重新启用前补齐。
- 第二份按分组和模型列出 `channels` 声明数 `declared`、`abilities` 启用数 `db_enabled` 和两端一致且配置有效的 `ready`。每一行三者应相等且大于零。`missing_ids` 是缺失或未启用的映射，`extra_ids` 是多余的启用映射。核对渠道配置后用旧版修复能力映射并复查。

保存首次报告，对照业务需要保留的分组和模型复核最终报告。若两张表同时移除了某个组合，当前快照无法显示已消失的组合。

## 3. 停写复核、切流和回退

停止渠道编辑、自动状态变更和后台同步，排空旧节点请求。最后一次运行 `psql -X -f check.sql`。确认覆盖后，启动新版并让各节点重新加载缓存，再切流。避免两版同时处理流量或写渠道。

新版在缓存和数据库两条路径都先选 `official_pool`，再选 `upstream_relay`，同来源按成本升序。缺少有效来源或成本的渠道不参与选路。启动保留四个旧列及原值。新版编辑渠道时可能重建 `abilities`，新映射的旧列可能只剩数据库默认值。

**窗口内需要回退时**，先摘流、排空并停止全部新版节点和后台写入，再执行下面的独立操作。

```sh
psql -X -f rollback.sql
```

脚本锁定两张表，按 `channels` 当前分组、模型、状态、标签和保留的旧优先级、权重重建 `abilities`，清除过期及孤立映射。旧配置为 NULL 时按旧版缓存的取值规则映射为 0。脚本不改 `channels`，保留补录结果。事务内逐条核对，失败会整体撤销。成功后冷启动所有旧节点，确认缓存重载、代表性分组和模型选路正常再恢复流量。再次升级时重做第 2、3 阶段。

## 4. 关闭回退窗口后独立清理

确认旧节点已退出、无需再按旧配置回退并保留清理前备份。在低峰期单独执行，勿加入启动流程。

```sh
psql -X -f finalize.sql
```

脚本锁表后再次核对来源、成本和覆盖，在一个事务中仅删除两张表的 `weight`、`priority`。可以重复执行。清理后 `rollback.sql` 无法恢复旧值，恢复原配置需要清理前备份。

## 隔离演练

从仓库根目录运行 `bash deploy/adty/channel-routing/test.sh`。脚本新建无网络、无宿主数据库目录的 `postgres:18.1` 容器，演练分批导入、重复执行、切流拦截、回退失败与重试、最终清理，退出时移除容器。

另在专用空白 PG18 测试实例配置 `ADTY_TEST_PG18_DSN` 后，从仓库根目录运行 `go test ./model -run '^TestChannelRoutingColumnsMigrationPostgres18$' -count=1 -v`。该测试对存量和新建 schema 各运行两次主库启动迁移。
