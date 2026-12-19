# 侧边栏待办角标口径与清零规则登记表

本文件为仓库内工程口径登记表，逐项记录每个已上线侧边栏/顶栏待办角标的 **待办定义、数据来源、角色范围、计数规则、清零条件与刷新机制**，对应实现位于 `controller/adty_sidebar_badges.go`、`service/adty_sidebar_badges.go`、`model/adty_badge_seen.go` 与 `web/src/hooks/use-sidebar-badges.ts`。

尚未确认正式数字口径的候选待办列在「第二部分：未确认口径」中，未拍板前不得自行编造数值或实现为角标。

## 通用刷新与清零机制

除非单项另有说明，以下规则适用于所有已确认角标：

- **只读实时重算与 `singleflight` 隔离**：每次成功请求 `GET /api/adty/badges` 时按后端实时数据计算，读取接口不自动清零任何角标；前端配 `staleTime: 30_000` 节流，后端 `singleflight` 并发合并键按调用者身份（`user_id`、`site_id`、`role`、`auth_version` 与会话/PAT 有效 scope）隔离，撤权或改权即时隔离。
- **高优财务 / 风控 / 审批 / 处理人待办状态驱动（不随点开清零）**：`site_withdrawals_pending`、`fund_anomalies_open`、`pending_partner_leads`、`payment_orphans_pending_review`、`referral_withdrawals_pending`、`referral_withdrawals_approved`、`referral_commissions_frozen`（统计 `risk_held`）、`invite_withdrawals_pending`、`site_invite_commissions_pending_coverage` 及处理人待办工单（`tickets_pending`、`platform_tickets_pending`、`owner_tickets_pending`）均直接按后端真实未处理数驱动，**点击或进入路由绝不通过 `seen_at` 清零**，仅在实际审核、打款、覆盖、释放/作废、结案或工单状态流转后自然减少至 0。
- **普通提醒类点击即清零（`clear-on-view`）**：仅面向普通提醒类角标（如客户侧 `tickets_waiting_user`）生效；点击菜单或进入路由时前端乐观清零并调用 `POST /api/adty/badges/seen`（`{ "keys": [...] }`），后端在 `adty_user_inbox_states` 表（`scope = 'badge'`）按 `(user_id, scope, site_id, item_key)` 单调递增推进 `seen_at` 水位线，后续过滤 `<time_col> > seen_at`，直到出现更新记录前保持清零。
- **业务写操作刷新**：审批、打款、覆盖、已读、工单状态变更、异常处置复核等写操作完成后，前端调用 `invalidateSidebarBadges` 触发重拉，确保角标与列表/详情一致。
- **通知未读例外**：顶栏收件箱未读数 `notification_unread` 不走 `scope = 'badge'` 的 `seen_at` 水位线，仅通过正式的通知已读/隐藏接口在 `adty_user_inbox_states`（`scope = 'read' / 'hide'`）中标记清零。
- **降级保护**：后端单个子查询异常时记录日志并将该项降级为 `0`，不拖垮整包响应；前端请求失败时静默隐藏角标，不展示过期数字或报错胶囊。

## 角色与团队权限矩阵（含 `team_id`）

| 角色 | 角标统计范围 | `team_id` 边界 |
| --- | --- | --- |
| **Root** | 平台全局（限 Root 具备审核/处理职责的类别）。 | 工单角标涵盖全部团队；通知无 `team_id` 字段（见第二部分）。 |
| **普通主站管理员** | 仅限主站（`users.site_id = 0` / `site_id = 0`），且受对应后台权限（财务读取、推广读取、工单管理等）约束；无权限类别直接省略，不返回 0。 | 主站范围内工单（含其 `team_id`）。 |
| **分站站长** | 仅限本人所属分站。 | 本分站工单（含其 `team_id`）。 |
| **分站员工（已启用）** | 仅限获授权分站及获授权职责范围；已停用或无权限员工不得获知他站或未授权数据是否存在及数量。 | 获授权分站工单（含其 `team_id`）。 |
| **团队负责人** | 本人及当前活跃团队（单一活跃成员关系的 `team_id`）。 | 工单范围取 `participant`：`(user_id = self AND COALESCE(team_shared, false) = false) OR team_id = this team`。 |
| **团队成员** | 本人未共享工单 + 当前活跃团队已共享工单。 | 工单范围取 `(user_id = self AND COALESCE(team_shared, false) = false) OR (team_id = self.team_id AND team_shared = true)`，不计其他成员未共享工单。 |
| **普通客户** | 仅限本人。 | 非团队角色。 |

顶栏通知未读数与财务、订单、工单角标严格分立，互不累加。

---

## 第一部分：已确认并上线的角标口径

### 1. 通知未读（`notification_unread`）

- **待办定义**：当前账号在当前站点可见的未读通知总数，合并汇总未读官方通知发布（`adty_notifications`）、未读工单通知与未读渠道巡检通知（`countAdtyNotificationUnreadWithHost`）。
- **数据来源**：`countAdtyNotificationUnreadWithHost`（统计 `adty_notifications` 与 `adty_user_inbox_states`（`scope IN ('read', 'hide')`），并叠加工单收件箱未读与渠道巡检未读，按 `user_id` + 当前 `site_id` 隔离）。
- **角色范围**：所有已登录账号（仅本人当前站点，无跨账号泄露）。
- **计数规则**：三类收件箱未读总数整数值。
- **清零条件**：仅通过正式通知已读或隐藏接口标记后减少，不随菜单点击清零。
- **刷新机制**：通用规则；独立于侧边栏业务角标。

### 2. 平台推广提现待审核（`referral_withdrawals_pending`）

- **待办定义**：主站推广提现处于 `ReferralWithdrawalStatusPending` 的申请，及关站后移交主站推广财务处理的分站客户邀请佣金 `pending` 提现。
- **数据来源**：`adty_withdrawals`（`domain = main_referral`，关联 `users.site_id`）及已关站分站 `adty_withdrawals`（`domain = site_invite`，状态 `pending`）。
- **角色范围**：Root（全局）；具推广读取+审核权限的普通主站管理员（仅主站）。站长、员工、客户省略。
- **计数规则**：范围内当前处于 `pending` 状态的真实未审核记录条数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：完成审核使记录状态离开 `pending` 后自然减少/归零（点击或访问 `/admin-referral` 不清零）。
- **刷新机制**：通用规则。

### 3. 平台推广提现待打款（`referral_withdrawals_approved`）

- **待办定义**：主站推广及关站移交的已审核通过待打款提现（`ReferralWithdrawalStatusApproved`）。
- **数据来源 / 角色范围 / 计数规则**：与第 2 项同范围（需具备推广读取+打款权限），直接统计当前 `approved` 条数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：标记打款或驳回/取消使状态离开 `approved` 后自然归零（访问 `/admin-referral` 不清零）。
- **刷新机制**：通用规则；与第 2、7 项同属推广管理菜单项。

### 4. 分站收益提现待审核（`site_withdrawals_pending`）

- **待办定义**：站长收益提现及退保证金申请处于 `AdtySiteWithdrawPending` 的待审记录（处理入口 `/site-admin/withdrawals`，`GET /api/adty/admin/site-withdrawals`）。打款中状态 `paying` 不计入待审核。
- **数据来源**：`adty_withdrawals`（`domain IN ('site_owner', 'site_owner_margin_refund')`，`status = 'pending'`）。
- **角色范围**：仅 Root（主站，PAT `option:read`）。站长、员工、普通用户省略。
- **计数规则**：当前所有处于 `pending` 状态的待审条数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：完成审核/推进状态离开 `pending` 后自然归零（点击或访问 `/site-admin` 不清零）。
- **刷新机制**：通用规则；不与第 2、5 项合并。

### 5. 分站邀请佣金提现待审核（`invite_withdrawals_pending`）

- **待办定义**：本站客户邀请佣金外部提现处于 `AdtySiteInviteWithdrawPending` 的申请（由站长审核 `ReviewAdtySiteInviteWithdrawal`）。
- **数据来源**：`adty_withdrawals`（`domain = site_invite`，按 `site_id` 隔离，`status = 'pending'`）。
- **角色范围**：所属分站站长（PAT `site_owner_order:read`）。非该站站长的 Root、员工、用户省略。
- **计数规则**：本站当前 `pending` 条数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：审核/处置后离开 `pending` 自然归零（访问 `/site-owner/commissions` 不清零）。
- **刷新机制**：通用规则。

### 6. 分站返佣待覆盖（`site_invite_commissions_pending_coverage`）

- **待办定义**：本站客户邀请佣金处于 `pending_coverage`（`AdtySiteCommissionPendingCoverage`）待站长补足资金覆盖的记录。
- **数据来源**：`referral_commissions`（`program_kind = site_invite`，按 `site_id` 隔离，`status = 'pending_coverage'`）。
- **角色范围**：所属分站站长（覆盖接口 `/api/adty/site/referral/cover-pending`，PAT `site_owner_order:read`）。
- **计数规则**：本站当前 `pending_coverage` 行数（不拼接金额；**状态驱动，不吃 `seen_at`**）。
- **清零条件**：完成资金覆盖离开 `pending_coverage` 后自然归零（访问 `/site-owner/commissions` 不清零）。
- **刷新机制**：通用规则。

### 7. 推广风控待审佣金 — 平台推广（`referral_commissions_frozen`）

- **待办定义**：平台推广佣金因风控暂停结算而进入 **`risk_held`**（`ReferralCommissionStatusRiskHeld`）待管理员核查释放或作废的记录（注：`ReferralCommissionStatusFrozen` 为提现冻结现行状态而非废弃状态，侧边栏风控待审角标口径统一按 `risk_held` 统计，API 键名暂保持兼容；三条返佣链路处于正常可配置冻结期默认 7 天的 `pending`/`covered` 待到期释放佣金**不计入**本角标）。
- **数据来源**：`referral_commissions`（`program_kind IN ('', 'main_referral')` 且 `status = 'risk_held'`，关联 `users.site_id`）。
- **角色范围**：Root（全局）；同时具备推广读取与推广调整权限（`adty_referral:read` + `adty_referral:adjust`）的普通主站管理员（仅主站）。站长、员工、客户省略。
- **计数规则**：范围内当前 `risk_held` 条数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：管理员在「佣金明细」执行释放或作废使状态离开 `risk_held` 后自然归零（访问 `/admin-referral` 不清零）。
- **刷新机制**：通用规则；归属推广管理菜单项，绝不并入财务/工单角标。

### 8. 财务异常（`fund_anomalies_open`）

- **待办定义**：资金异常工作台已登记且处于 `open` 或 `reviewing` 状态的处置单（`CollectAdtyFundAnomalies` / `AdtyAnomalyDisposition`），包含定期/手动对账检测写入的资金异常、整点扣减触发的 `operating_shortfall` 以及站长提现跨站防套利检测自动写入的 **`partner_payout_overlap`**（推荐站与被推荐站共用站长提现/退保证金收款账号时由 `detectAdtyPartnerPayoutOverlap` 实时登记为 `open`）。
- **数据来源**：`adty_anomaly_dispositions.status`。
- **角色范围**：仅 Root（主站，PAT `option:read`）。站长、员工、普通用户严格不可见。
- **计数规则**：`status IN ('open', 'reviewing')` 的真实未结案条数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：Root 在异常处置工作台复核关闭（`closed`）后自然归零（点击或访问 `/site-admin` 不清零）。
- **刷新机制**：通用规则；与第 4、14 项同属主站「分站管理」（`/site-admin`）菜单项。

### 9. 客服工单待处理 — 员工工作台与兼容汇总（`tickets_pending`）

- **待办定义**：待处理工单队列（`new` + `pending_assignment`，兼容未指派旧 `open`）。直接服务于员工工作台（`/site-staff`），并与拆分后的 `platform_tickets_pending`、`owner_tickets_pending` 并存兼容。
- **数据来源**：`countAdtyTicketBadges` / `adty_tickets`。
- **角色范围**：具备对应范围工单处理权限的启用员工（以及兼容填充的平台管理员/站长）。普通客户与非处理人团队账号不返回此项。
- **计数规则**：对应范围内当前待处理工单数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：工单指派/回复/流转离开待处理状态后自然归零（访问 `/site-staff` 不清零）。
- **刷新机制**：通用规则。

### 10. 平台工单待处理（`platform_tickets_pending`）

- **待办定义**：主站平台处理人视角下的待处理工单队列（`new` + `pending_assignment`，`platform` 范围）。
- **数据来源**：`countAdtyTicketBadges` / `adty_tickets`（`platform` 范围）。
- **角色范围**：主站请求（`requestSite == nil`）且具备平台工单处理权限（Root 或获授 `adty_ticket:manage` / `adty_ticket:manage_all`）。
- **计数规则**：当前平台待处理工单数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：工单状态流转离开待处理后自然归零（访问 `/admin-tickets` 不清零）。
- **刷新机制**：通用规则；挂载于平台「工单管理」（`/admin-tickets`）。

### 11. 分站站长工单待处理（`owner_tickets_pending`）

- **待办定义**：分站站长视角下本站待处理工单队列（`new` + `pending_assignment`，`owner` 范围）。
- **数据来源**：`countAdtyTicketBadges` / `adty_tickets`（`owner` 范围）。
- **角色范围**：具备本站工单权限的站长（严格限本人所属分站）。
- **计数规则**：当前本站待处理工单数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：工单状态流转离开待处理后自然归零（访问 `/site-owner/tickets` 不清零）。
- **刷新机制**：通用规则；挂载于站长中心「工单管理」（`/site-owner/tickets`）。

### 12. 客服工单等待用户（`tickets_waiting_user`）

- **待办定义**：调用方现有工单可见范围内状态为 `waiting_user` 的工单（详见上方权限矩阵的 `participant` 与 `staff` 范围）。
- **数据来源**：`countAdtyTicketBadges.WaitingUser`（`adty_tickets`，`updated_at > seen_at`）。
- **角色范围**：任何具备读取上述工单权限的已登录账号（含团队负责人/成员及启用员工）。
- **计数规则**：可见范围内 `updated_at > seen_at` 的 `waiting_user` 条数（普通提醒类，支持 `clear-on-view`）。
- **清零条件**：访问「支持中心」（`/support` 或 `/support/*`）触发 `clear-on-view`，或工单状态离开 `waiting_user`。
- **刷新机制**：通用规则；挂载于「支持中心」（`/support`）。

### 13. 支付异常 — 待审核孤儿事件（`payment_orphans_pending_review`）

- **待办定义**：订单管理异常队列中处于 `PaymentOrphanStatusPendingReview` 的待人工核实支付事件。
- **数据来源**：`adty_payment_orphan_events.status`；按 `reference_id` 关联 `payment_orders.trade_no` 确定 `site_id`，未关联到订单的事件仅 Root 可见。
- **角色范围**：Root（全部）；同时具备财务读取与人工核查权限（`adty_finance:read` + `adty_finance:manual_credit`）的普通管理员（仅主站订单）。站长、员工、普通用户省略。
- **计数规则**：范围内当前 `pending_review` 条数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：结案/补单/忽略后离开 `pending_review` 自然归零（访问 `/recharge-audit` 不清零）。
- **刷新机制**：通用规则。

### 14. 分站合作开站申请待审核（`pending_partner_leads`）

- **待办定义**：通过主站公开分站合作入口（`/partner`）提交且处于 `pending`（`AdtyPartnerLeadStatusPending`）待 Root 审核的开站申请（涵盖自助提交站长账密的新版申请单及历史无凭据意向单，列表自动标注跨站同源风控 `SameSourceRisk`；处理入口 `/site-admin/partner-leads`）。
- **数据来源**：`adty_partner_leads.status`（`status = 'pending'`）。
- **角色范围**：仅 Root（主站，PAT `option:read`）。普通管理员、站长、员工、客户严格省略。
- **计数规则**：当前处于 `pending` 状态的待审开站申请条数（**状态驱动，不吃 `seen_at`**）。
- **清零条件**：Root 执行一键审核自动开站（`POST /api/adty/admin/partner-leads/:id/approve`）、历史意向单手动开站关联或审核驳回（`POST /api/adty/admin/partner-leads/:id/reject`）使状态离开 `pending` 后自然归零（点击或访问 `/site-admin` 不清零；前端审批或驳回成功后调用 `invalidateSidebarBadges` 立即刷新）。
- **刷新机制**：通用规则；与第 4、8 项同属主站「分站管理」（`/site-admin`）菜单项。

---

## 第二部分：未确认口径（当前不作为角标实现）

下列候选项尚无正式产品口径，当前接口刻意不输出，待明确定义后再纳入实现：

1. **充值订单待处理**：未明确应统计全部 `pending` 待支付订单、仅需人工补单订单还是失败/过期组合，及对应角色范围。
2. **孤儿事件外的其他支付异常**：未明确无 `PaymentOrphanEvent` 记录的失败/过期/金额不符充值是否独立出角标。
3. **团队通知未读的 `team_id` 过滤**：当前公告表与回执表按 `user_id + site_id` 存储，不含 `team_id`。
4. **分站待处理事项**：旧版站内自助建站（`POST /api/adty/site/apply`）已退役，现行 `/partner` 合作申请统一由 `pending_partner_leads` 统计；未明确 `AdtySiteStatusPending` 或关站中状态是否需独立 Root 角标。
5. **分站邀请佣金「冻结中」派生状态与常规冻结期返佣**：分站邀请佣金为派生冻结额（`FrozenUSD`），未明确按行数或金额计标；三条返佣链路处于正常可配置冻结期（默认 7 天）的待到期佣金（主站 `pending`、分站邀请 `covered`、老站长推荐 `pending`）均由定时任务自动释放，不作为人工待办角标，禁止与平台 `referral_commissions_frozen`（`risk_held`）混算。
6. **分站收益提现 `paying` 状态**：当前仅统计 `pending` 待审核，未决定是否单独展示「待打款」角标。
7. **统一轮询间隔**：当前仅在页面聚焦、路由切换与写操作失效时刷新（前端配 `staleTime: 30_000`），未约定强制全局高频轮询周期。

---

## 侧边栏菜单挂载与清零机制映射

| 导航入口 / 路由 | 对应角标键 | 清零机制 |
| --- | --- | --- |
| 顶栏通知中心 | `notification_unread` | 不走 `scope = 'badge'` 水位线，经通知已读/隐藏接口写入 `adty_user_inbox_states` 清零 |
| 支持中心（`/support`、`/support/*`） | `tickets_waiting_user` | `clear-on-view`（访问路由发送 `POST /api/adty/badges/seen` 清零 `tickets_waiting_user`） |
| 平台工单管理（`/admin-tickets`、`/admin-tickets/*`） | `platform_tickets_pending` | **状态驱动**（不随点击清零，工单处置离开待处理后归零） |
| 站长工单管理（`/site-owner/tickets`、`/site-owner/tickets/*`） | `owner_tickets_pending` | **状态驱动**（不随点击清零，工单处置离开待处理后归零） |
| 站长推广管理（`/site-owner/commissions`、`/site-owner/commissions/*`） | `invite_withdrawals_pending`、`site_invite_commissions_pending_coverage` | **状态驱动**（不随点击清零，审核或补足覆盖后归零） |
| 员工工作台（`/site-staff`、`/site-staff/*`） | `tickets_pending` | **状态驱动**（不随点击清零，工单处置离开待处理后归零） |
| 推广管理（`/admin-referral`、`/admin-referral/*`） | `referral_withdrawals_pending`、`referral_withdrawals_approved`、`referral_commissions_frozen`（`risk_held`） | **状态驱动**（不随点击清零，审核/打款/释放或作废后归零） |
| 订单管理（`/recharge-audit`、`/recharge-audit/*`） | `payment_orphans_pending_review` | **状态驱动**（不随点击清零，结案/补单/忽略后归零） |
| 分站管理（`/site-admin`、`/site-admin/*`） | `site_withdrawals_pending`、`fund_anomalies_open`、`pending_partner_leads` | **状态驱动**（不随点击清零，提现审核/异常闭环/意向审核后归零） |

多职责菜单项（推广管理、分站管理、站长推广管理）绝不把不同语义的数字强行相加：仅单项大于 0 时显示该数字，多项同时大于 0 时显示非数字待办提示（`mixedLabel`）。
