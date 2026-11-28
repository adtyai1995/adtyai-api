# 检查基线状态

记录 `scripts/adty/check.sh` 与 GitHub Actions CI 的现行静态检查基线与门禁范围。

## 现行基线清单

`scripts/adty/ratchet.mjs` 负责将前端 `lint` 与 `copyright:check` 结果与两份入库基线清单比较，拦截清单以外的新增问题：

| 清单 | 作用 | 当前基线 |
| --- | --- | --- |
| `scripts/adty/baseline-lint.txt` | 上游历史 `oxlint` error 白名单（路径相对 `web/`） | **0 个文件，0 个 error**（已清零） |
| `scripts/adty/baseline-copyright.txt` | 上游历史 AGPL 文件头豁免清单（路径相对 `web/`） | **0 个文件**（已清零） |

- 两份基线清单目前均为空：仓库内任何新增或修改的前端文件出现 `oxlint` error 或缺失 AGPL 文件头，均会直接阻断门禁。
- 合并上游后若上游文件新引入历史告警且需暂时豁免，可在 Linux/WSL 副本中执行 `node scripts/adty/ratchet.mjs --update`，再用 `git diff scripts/adty/` 核对仅包含上游文件，严禁将 ADTY 自研文件写入基线清单。

## CI 与本地检查门禁

- **后端（`.github/workflows/ci.yml`、`.github/workflows/adty-ghcr.yml`、`scripts/adty/check.sh --backend`）**：
  - 根模块、`relaykit/`、`tokenkit/` 均在 `GOWORK=off` 下执行 `go vet ./...` 与 `go build ./...`；
  - 无外部数据库依赖的独立子模块 `relaykit/` 与 `tokenkit/` 同步执行 `go test ./...` 纯单元测试。
- **前端与文档（`--frontend`）**：
  - `web/`：`bun install --frozen-lockfile`、`make check-plugins`、`bun run typecheck`、`bun run build`、`node scripts/adty/ratchet.mjs lint`、`node scripts/adty/i18n-check.mjs`、`node scripts/adty/ratchet.mjs copyright`；
  - `docs-site/`：`bun install --frozen-lockfile` 与 `VITEPRESS_BASE=/docs/ VITEPRESS_OUT=../dist bun run build`；
  - 文档一致性：`make check-docs`（`node scripts/adty/doc-refs.mjs`，校验核心文档文件引用与 `docs/adty/deleted-paths.txt` 守卫）。
- **数据库验收**：ADTY 正式运行与资金/迁移验收统一在隔离的 **PostgreSQL 18.x**（校验 `180000 <= server_version_num < 190000`）与 **Redis** 实例上通过 `ADTY_TEST_PG_DSN` 显式执行，不以 SQLite/MySQL 替代。

## 本地运行说明

- `scripts/adty/check.sh` 默认拒绝在 WSL 的 `/mnt` 挂载盘或使用 `/mnt/c/*` 下的 Windows 工具运行，避免向宿主机工作树写入 Linux `node_modules` 或构建产物；如确需覆盖，可显式设置环境变量 `ADTY_ALLOW_MNT=1`。
- 可通过 `ADTY_CHECK_TOOLS` 自定义工具版本预检列表（默认检查 `git go bun node`）。
