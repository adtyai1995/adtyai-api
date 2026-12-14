# 成本排序渠道选路实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Each behavior change starts with a failing test.

**Goal:** 让渠道来源和显式供货成本决定排序，并为同步中转实现三轮组内故障重试。

**Architecture:** 在 Channel 保存来源与成本；缓存和数据库回退都构造同一来源/成本顺序。请求内维护固定候选序列及轮次游标，HTTP 中转与 Responses WebSocket 共用三轮语义。删除渠道专属 weight/priority 管理契约、存储列和所有读取这些列的查询，保留其他业务的同名字段。

**Tech Stack:** Go 1.26、GORM、React 19、TypeScript、React Hook Form、Zod、Bun、PostgreSQL。

**Spec:** `docs/superpowers/specs/2026-12-09-cost-based-channel-routing.md`

## Global Constraints

- `channel_source` 只接受 `official_pool` 和 `upstream_relay`，不设置数据库或应用默认值。
- 所有新建/更新渠道都必须显式提交来源和 `supply_cost_multiplier`；倍率仍为非负且最多三位小数。
- `official_pool` 在 `upstream_relay` 前；来源内按倍率升序；相同倍率每请求只随机打散一次。
- 上游同步错误最多运行 3 个重试轮次；首轮跳过初始失败渠道，第二、三轮包含它。
- 手动禁用、自动停用及本请求期间变为禁用状态的渠道会从候选队列跳过，不计为实际上游尝试。
- 渠道自身初始化失败也进入故障转移判定，并从本请求候选和后续队列移除；异步提交只遍历首轮剩余候选，不继承同步三轮提交次数。
- 余额不足且非 HTTP 429 停止重试；客户端取消、本地/计费前置失败、已发出响应、固定渠道、严格亲和及异步付费任务保持原约束。
- 本请求重试不得被全局冷却屏蔽；旧渠道空来源/成本不自动回填且不可路由。
- 正式数据库是 PostgreSQL；SQLite 仅可作为离线单元测试，不作部署验收依据。

## Review Focus

- 旧空来源/成本的渠道是否会意外被当成成本 0：通过缓存与 DB 回退两条路径断言其不参与候选。
- 首轮结束后的冷却是否阻止原失败渠道重试：断言本请求第二、三轮不受冷却影响。
- 错误预算是否仍被 `RetryTimes`、504/524 上限或旧排除集提前截断：覆盖普通错误、429、504/524 与三轮边界。
- 请求固定顺序是否在同成本候选过滤变化后保持：用同一请求随机种子断言 tie 顺序一致。
- 物理删除是否误删支付通道/工单 priority：全仓搜索后确认只有 Channel/Ability 路由字段和渠道专属接口被移除。

---

### Task 1: 渠道来源和成本模型、候选排序

**Files:** `model/channel.go`、`model/ability.go`、`model/channel_cache.go`、`model/channel_failover_select_test.go`、相关缓存初始化与选择测试。

- [x] 为两种选路后端添加回归测试：来源分层、成本升序、空来源/成本排除、同请求同成本顺序固定。
- [x] 添加来源常量和 Channel 字段；移除 Channel/Ability 中用于选路的 Weight/Priority 与选择器参数；缓存/数据库候选都按统一键排序。
- [x] 运行缓存与数据库选择测试，确认变绿。

### Task 2: 请求内三轮状态与同步中转错误策略

**Files:** `service/channel_select.go`、`service/relay_error.go`、`controller/relay.go`、`relay/responses_websocket.go`、相关 service/controller 测试。

- [x] 添加请求轮次与错误策略回归测试：首轮跳过 initial、后两轮重纳、冷却不阻断当前请求、余额不足非 429 停止而 429 重试、全组耗尽返回最后上游错误。
- [x] 实现按轮 visited 集和轮次推进；同步 HTTP 与 Responses WebSocket 使用相同预算，不改变异步付费任务策略。
- [x] 运行相关 service/controller 测试，确认取消、固定、严格亲和和已输出响应仍停止。

### Task 3: 渠道写入校验和渠道专属优先级/权重物理删除

**Files:** `controller/channel.go`、`controller/channel_write.go`、`controller/channel_batch.go`、`model/channel_write.go`、`router/channel-router.go`、`model/main.go`、迁移测试与渠道 CRUD 测试；原渠道优先级专属模型服务与控制器已删除。

- [x] 添加新建、更新和批量输入的必填/无默认测试，以及旧渠道数据库列删除测试。
- [x] 校验所有新写入显式来源和成本，不为 PATCH 空字段补数字；来源/成本缺失的历史渠道不可选路且可在后台修复。
- [x] 从 Channel、Ability、复制同步、tag 批量编辑、Priority REST 路由与访问令牌规则中删除渠道权重/优先级；迁移显式删除四个数据库列，不触碰支付/工单模型。
- [x] 清理模型探针、平台翻译渠道解析、模型归属查询、分组编辑与渠道列表排序中残留的旧列查询。
- [x] 运行模型、控制器、路由迁移测试。

### Task 4: 渠道管理前端

**Files:** `web/src/features/channels/**`、`web/src/i18n/locales/{zh-console.json,en.json}`、对应 channel feature 测试。

- [x] 添加表单 schema / payload 测试：来源和供货成本必填，初始表单不自动给成本赋值，历史空值显示为空并要求补录。
- [x] 在创建/编辑表单加入必填来源和成本倍率；删除渠道 weight/priority 列、卡片、编辑、批量处理及按 priority 默认排序；同步英文/简体中文文案。
- [x] 运行相关 Vitest、`bun run typecheck`、涉及文件 lint。

### Task 5: 总方案文档与整体验收

**Files:** `docs/adty/features.md`、本 spec 与 plan。

- [x] 用当前实现替换“最高权重、永久排除已失败渠道、504/524 两次切换、成本仅核算”的旧描述。
- [x] 执行对应 Go 测试、前端检查和全仓静态引用扫描；复核异步任务、冷却和用户现有未改代码的边界。
- [x] API 仓本功能实现与计划随项目提交；总方案及审查规则只保留为本地修改，不提交。

## 收尾审查与验证记录

- 独立审查发现的四项问题均已修复：部分更新缺必填字段、亲和渠道缺配置仍可用、删除模型仍查询旧列、精确候选过滤为空后未回退模型名称。收尾扫描另补固定渠道配置校验和上游模型更新共享查询中的旧列清理。
- 本轮观察回归先失败再通过：渠道行内成本更新、亲和/固定渠道配置缺失、缓存/数据库模型回退、删除模型元数据、手动批量/定时上游模型更新。更早实现阶段的红测输出未保留，不补写其运行结论。
- WSL 原生副本运行 `go test ./... -count=1` 全通过；设置 `ADTY_TEST_PG18_DSN`，覆盖 PostgreSQL 18.1 真库旧列删除、新库初始化及重复迁移。
- 前端全量 Vitest：119 个文件、581 项测试通过。`typecheck`、`lint`、`copyright:check`、`format:check`、国际化检查和生产构建均通过。测试环境输出一条 jsdom 页面导航未实现提示，测试退出码为 0。
- 本地验证使用现有 PostgreSQL 18.1 隔离测试实例；浏览器实际交互与线上发布验收尚未执行。

## 2026-12-10 调用链复查修复

- 修复异步提交继承分发阶段三轮队列的问题：即使队列已部分消费，也只保留首轮剩余候选。
- HTTP 分发、HTTP 重试、异步提交选渠及 Responses WebSocket 将选中渠道的初始化错误纳入重试决策。渠道自身不可用时从本请求候选及未消费队列删除、记录冷却，队列重建也不会将其恢复；固定渠道与严格亲和等停止条件继续生效。
- 候选耗尽时保留最后一次实际上游错误，后续无可用密钥错误不得将其覆盖；未发起上游调用时返回初始化错误。
- 回归覆盖部分消费队列的一轮限制、初始化失败渠道跨轮移除与冷却、队列重建不恢复不可用渠道，以及真实分发链路切换备用渠道和固定渠道停止。分发至任务提交的整段回归覆盖每个候选最多提交一次、提交前及重试中的初始化失败切换，以及最终错误保留。
- 独立复核补齐冷却与初始化切换的组合：控制器继承最后选中的渠道和队列游标，不重新按冷却选渠；异步的选渠次数与实际提交预算分开，初始化失败不消耗 `RetryTimes`。这两个组合的端到端回归均已观察到修复前失败、修复后通过。
