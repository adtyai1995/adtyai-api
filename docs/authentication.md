# 用户鉴权与登录会话

面板鉴权采用短期 Access Token、HttpOnly Refresh Cookie 与服务端登录会话控制面的组合。面板请求不再依赖 Gin session，也不再要求 `New-Api-User` 请求头。

## 鉴权模型

- Access Token 是有效期 15 分钟的 JWT，只保存在浏览器内存中，通过 `Authorization: Bearer <token>` 发送。
- Refresh Token 是随机不透明值，有效期最长 30 天。浏览器只通过 `HttpOnly`、`SameSite=Strict` Cookie 持有它；服务端仅保存 HMAC 摘要，并在每次刷新时轮换。
- Refresh Cookie 名为 `adtyai_refresh`。`adtyai_has_session` 是 Refresh Cookie 的会话提示，值恒为 `1`，`Path=/`、非 `HttpOnly`，与 Refresh Cookie 同时写入、同时清除、同一过期时间。它只声明"曾签发过 Refresh Cookie"，不含任何凭据，也不参与任何鉴权判定；伪造它唯一的效果是自费一次注定失败的 refresh。它存在的原因是 Refresh Cookie 被 `HttpOnly` 和 `Path=/api/user/auth` 双重限制，`/` 上的页面无法判断自己是否匿名，避免公开页冷启动时无谓发送注定返回 401 的 refresh 请求。
- `user_sessions` 是登录会话控制面，记录设备、IP、登录方式、最后活跃时间、到期时间和撤销状态。数据库中的 Session 状态是最终权威；撤销传播速度取决于下文所述的 Redis 拓扑。
- 用户的密码、状态、角色、分组或安全因子发生安全相关变化时，`auth_version` 会递增并使旧登录会话失效，同时刷新授权缓存。
- Redis 缓存保存用户鉴权快照和登录会话快照。版本栅栏和撤销 tombstone 防止旧缓存重新授权；Session 快照使用跟随 `SYNC_FREQUENCY` 的短 TTL，缓存未命中或未启用 Redis 时回退到数据库校验。

`SESSION_SECRET` 用于派生 Access Token、Security Proof、Refresh Token 摘要和 AuthFlow 摘要的不同用途密钥。生产环境及多节点部署必须在所有节点配置相同的高强度随机值；更换该值会使现有登录、临时鉴权流程和 Security Proof 全部失效。

## 多节点 Redis 拓扑

多节点部署必须共用同一主数据库。登录 Session、账户级活跃 Session 上限和签发窗口计数都以数据库为权威，因此这些限制在应用节点间全局生效。Redis 中的 Session Hash（包含 `revoking`/`revoked` tombstone）只是缓存，其 TTL 为 Session 剩余寿命与有效 `SYNC_FREQUENCY` 中的较小值；`SYNC_FREQUENCY` 默认及非法值回退均为 `60` 秒。读取缓存不会续期，过期后会按 SID 回源数据库。延迟完成的 active 缓存回写只能使用其数据库观察窗口尚未消耗的 TTL，不能在撤销 tombstone 到期后重新启动一个完整缓存周期。

| Redis 部署方式 | Session 状态传播 | 认证防爆破语义（登录锁 / 单挑战错试计数） |
| --- | --- | --- |
| 所有节点共享 Redis | 正常撤销和版本发布通过同一缓存即时传播 | 登录失败锁定、邮箱 OTP 与 2FA TOTP 单挑战错试计数在所有节点间共享 |
| 每个节点使用独立 Redis | 最迟在该节点 Session 缓存 TTL 到期后回源收敛，即不超过有效 `SYNC_FREQUENCY`；版本轮换期间，新 Token 在持有旧缓存的节点上可能短暂返回 401 | 依赖 Redis 的防爆破计数按节点独立（应用层已移除业务频率限制） |
| 不使用 Redis | 每次 Session 校验直接读取数据库 | 登录锁定与验证挑战状态在进程内存内维护，按节点独立 |

`SYNC_FREQUENCY` 越大，独立 Redis 部署的陈旧窗口越长；值越小，每个活跃 SID 在每个节点上回源数据库的频率越高。默认配置下，持续活跃的 Session 每个节点最多约每 60 秒增加一次数据库主键点查。共享 Redis 时，撤销 tombstone 和版本发布仍保持即时传播。

所有节点必须使用相同的 `SESSION_SECRET`。当多个节点连接同一个 Redis 时，还必须使用相同的 `CRYPTO_SECRET`，否则节点生成的缓存键摘要不一致，无法正确共享缓存。上述保证只覆盖登录 Session 鉴权的有界陈旧语义；登录锁、验证挑战计数及其他 Redis 缓存仍会受到 Redis 拓扑影响，不能据此认为整个控制面与拓扑无关。

## 浏览器接口

> **Passkey 移除说明**：Passkey / WebAuthn 前后端代码（含前端 UI、路由、控制器、服务、模型、系统设置与 `go-webauthn` 依赖）均已彻底移除；产品对外提供的正式登录与二次验证方式为账号密码、邮箱验证与 TOTP。

登录成功后，密码登录与 2FA 登录均返回统一数据：

```json
{
  "success": true,
  "data": {
    "access_token": "...",
    "token_type": "Bearer",
    "access_expires_at": 1730000000,
    "user": {},
    "session": {
      "sid": "...",
      "current": true,
      "login_method": "password",
      "ip": "...",
      "user_agent": "...",
      "created_at": 1730000000,
      "last_active_at": 1730000000,
      "expires_at": 1732592000
    }
  }
}
```

会话相关接口：

| 接口 | 鉴权 | 用途 |
| --- | --- | --- |
| `POST /api/user/auth/refresh` | Refresh Cookie；Secure 模式附加 Origin 校验 | 轮换 Refresh Token 并签发新的 Access Token |
| `POST /api/user/auth/logout` | Refresh Cookie；Secure 模式附加 Origin 校验，可同时携带 Bearer | 撤销当前登录会话并清除 Cookie |
| `GET /api/user/sessions` | Bearer | 查看当前鉴权版本的有效登录会话，当前会话优先，最多 100 条 |
| `DELETE /api/user/sessions/:sid` | Bearer | 撤销指定登录会话，包括当前会话 |
| `POST /api/user/sessions/revoke-others` | Bearer | 保留当前会话并撤销其他会话 |

客户端内存中已有会话时，应在 refresh/logout 请求中发送 `X-Auth-Session: <sid>`。Refresh Cookie 与该 SID 不一致时，两个端点都返回 `409 AUTH_SESSION_MISMATCH`，且不会轮换、撤销或清除任何会话；客户端先通过 refresh 清除本标签页的旧 SID、恢复 Cookie 当前对应的会话，再重试 logout。冷启动尚无内存会话时可以省略该请求头。

并发使用同一个 Refresh Token 时，服务端通过确定性轮换恢复同一个后继 Token，多个浏览器标签页不会因丢失“胜者”响应而被迫退出。最近一代 Refresh Token 在短暂容错窗口结束后再次出现会撤销对应会话；无法识别的更早代或随机 Token 只会被拒绝，不会允许攻击者凭猜测踢掉会话。

前端使用 Web Locks 串行化同一浏览器配置文件中的刷新，并通过 BroadcastChannel（不支持时回退到 `storage` 事件）仅同步会话标识和登录/退出事件；Access Token 与 Refresh Token 都不会通过跨标签页消息传递或持久化到 Web Storage。

前端将冷启动状态与登录状态分开管理。网络或服务端临时故障允许后续导航重试 refresh；服务端确认 Refresh Cookie 无效时才进入已完成的匿名状态。内存 SID 与 Cookie SID 不一致时，客户端清除旧内存身份并在不携带旧 SID 的情况下重试一次。

公开页面的冷启动会先读 `adtyai_has_session`：提示不存在且内存中没有任何身份时跳过 refresh，直接按匿名渲染，且**不**把这次跳过记为已完成的匿名判定——跳过只是延后，不是服务端结论。会依据鉴权结果做跳转的位置（受保护路由与登录页）不看提示，内存为空时一律回源。因此提示缺失但 Refresh Cookie 有效的用户（该 Cookie 上线前建立的会话，或只清理了 `/` 站点数据的浏览器）会在公开页显示为匿名，并在进入上述任一位置时自动恢复登录态，不需要重新输入密码。提示因服务端撤销而过期时，那次 refresh 返回 401 并在同一响应里清除提示，浪费的请求只发生一次。

## Session 签发限额与保留策略

服务端在所有登录方式的统一 Session 签发出口执行两级账户限制：

- `USER_SESSION_ACTIVE_LIMIT`（默认 `50`）：单用户未过期且状态为 active 的 Session 上限。达到上限时新登录返回 `409 AUTH_SESSION_LIMIT`。
- `USER_SESSION_ISSUANCE_LIMIT`（默认 `100`）和 `USER_SESSION_ISSUANCE_WINDOW_SECONDS`（默认 `86400`）：统计窗口内该用户创建的所有 Session，包含已撤销和旧鉴权版本的记录。达到上限时返回 `429 AUTH_SESSION_ISSUANCE_LIMIT`。
- 这两次计数与插入不加跨数据库锁；极端并发登录可能出现少量超额，但计数失败会拒绝签发，不会降级放行。

升级时已经超过活跃上限的账户不会被自动下线或挤掉旧会话；限制只作用于后续的新 Session 签发。

`USER_SESSION_REVOKED_RETENTION_DAYS`（默认 `7`）控制 revoked 行的审计保留期。签发计数依赖窗口内的行仍存在，因此签发窗口不得超过 revoked 保留期。如果配置超出，启动时会记录告警并将实际窗口钳制到保留期，避免提前删除 revoked 行导致限流计数被低估。

定时清理即使发现 `expires_at` 已过期，也不会删除 `created_at` 仍落在实际签发窗口内的行；尚未达到 revoked 保留期的撤销记录同样会继续保留。这样在扩大配置窗口时，过期清理不会静默削弱签发计数或审计保留。

活跃数量仅统计当前鉴权版本（`user_auth_version` 匹配）且未过期、状态为 active 的会话，与设备列表口径一致。遇到 `AUTH_SESSION_LIMIT` 时，可在已登录设备上撤销不需要的会话或执行“撤销其他会话”；没有可用设备时可通过密码重置递增 `auth_version` 使全部旧会话失效。密码重置不会清空签发窗口计数。

仅 master 节点每小时分批删除过期 Session 和超过保留期的 revoked Session。`USER_SESSION_HOURLY_ALERT_THRESHOLD`（默认 `5000`）只在最近一小时全局签发量异常时记录告警，不会形成可被滥用的全站登录拒绝开关。

## Refresh/Logout 的 Origin 校验

refresh/logout 的 Origin 防护与 Refresh Cookie 的 Secure 模式绑定：

- **生产默认 Secure 模式**：在未开启 `DEBUG=true` 且未设置 `DEV_INSECURE_COOKIES=true` 的生产环境中，即使不显式设置 `SESSION_COOKIE_SECURE`，系统也默认按 `SESSION_COOKIE_SECURE=true` 启动；若显式设为 `false` 会直接拒绝启动。
- **本地开发 HTTP 模式**：仅在开启 `DEBUG=true` 或显式设置 `DEV_INSECURE_COOKIES=true` 时，才允许不设置 `SESSION_COOKIE_SECURE` 或将其设为 `false`（且不得同时配置 `SESSION_COOKIE_TRUSTED_URL`）。此时 Refresh Cookie 可通过本地 HTTP 传输，未携带 `Origin` 头的同源本地代理请求会被放行，但**跨站 `Sec-Fetch-Site` 或跨源 `Origin` 请求仍会被 `SessionCookieOriginGuard` 拦截**。该模式仅用于可信的本地开发环境，不应暴露到公网。
- **`SESSION_COOKIE_SECURE=true`（含生产默认）**：Refresh Cookie 仅通过 HTTPS 发送，同时强制要求浏览器请求携带合法的 `Origin`（缺少 `Origin` 时只接受单一合法 `Referer` 回退）。允许来源包括：请求自身的精确 Origin、`SESSION_COOKIE_TRUSTED_URL` 中配置的精确 HTTPS Origin，以及经站点解析确认的已认证主站/在线分站精确 `https://<Host>`（兼容反代终结 TLS 的动态分站场景）。

Secure 模式的 `RequestScheme` 校验不信任不受信任代理转发的 `X-Forwarded-Proto`。TLS 在反向代理终止时，应将面板的公开 HTTPS Origin 明确写入 `SESSION_COOKIE_TRUSTED_URL`（生产 `deploy/adty/docker-compose.yml` 通过 `:?` 强制要求填写；代码层在 `SESSION_COOKIE_SECURE=true` 时允许为空，但反代场景不配可能导致主站刷新触发 403）。

`SESSION_COOKIE_TRUSTED_URL` 现在具有明确的新语义：它是 refresh/logout Cookie 端点的可信 Origin 列表，不是 CORS 白名单。配置规则如下：

- 仅在 `SESSION_COOKIE_SECURE=true` 时配置；多个值用英文逗号分隔。
- 每项必须是精确的 HTTPS Origin，例如 `https://panel.example.com` 或 `https://panel.example.com:8443`。
- 不接受通配符、路径、查询参数、用户信息或域名后缀匹配。
- 不会修改 relay、`/api/usage/token` 或 `/api/log/token` 的 CORS 行为。浏览器使用 `sk-` key 直连 relay 的场景保持不变。

本地 HTTP 开发示例（OriginGuard 关闭，须同时开启 `DEBUG=true` 或 `DEV_INSECURE_COOKIES=true`）：

```env
SESSION_SECRET=<local-random-value>
SESSION_COOKIE_SECURE=false
DEV_INSECURE_COOKIES=true
# SESSION_COOKIE_TRUSTED_URL 不得设置
```

生产 HTTPS 示例（OriginGuard 开启）：

```env
SESSION_SECRET=<high-entropy-random-value>
SESSION_COOKIE_SECURE=true
SESSION_COOKIE_TRUSTED_URL=https://panel.example.com,https://admin.example.com
```

该开关只控制面板 Refresh Cookie 和 refresh/logout 的 OriginGuard，不会修改 relay、`/api/usage/token` 或 `/api/log/token` 的 CORS 行为。

## 可信代理与认证防爆破边界

Gin 默认会信任所有代理提供的客户端 IP 请求头。本项目改为兼顾公网直连安全与反代拓扑的显式配置：

- 未配置、空字符串、纯空白或 `TRUSTED_PROXIES=none`（大小写不敏感且必须单独使用）均启用严格直连模式：不信任任何代理，`ClientIP()` 只使用 TCP 直连地址，且忽略 `X-Forwarded-*` 头。
- `TRUSTED_PROXIES=private` 显式信任 `127.0.0.0/8`、`::1`、`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16` 和 `fc00::/7`，适用于同机 Nginx、Docker Compose 和受控内网反代。
- 其他非空值按英文逗号解析为精确代理 IP/CIDR。应填写反向代理自身的地址而不是客户端网段；非法 CIDR、空列表或将 `none` 与其他值混用都会阻止服务启动。

Gin 只在请求的直连来源属于可信代理时解析客户端 IP 请求头，并从转发链右侧向左寻找首个非可信地址。因此常见 Nginx `$proxy_add_x_forwarded_for` 链中的公网客户端地址会阻止更左侧的伪造前缀生效。使用 `private` 的残余风险是：能够从同一私网直接访问应用的其他机器或容器仍可伪造这些请求头；生产部署应优先配置精确代理地址（或在公网直连场景保持未设置/`none`）。

**零业务限流与认证防爆破解耦**：全站应用层与边缘节点已全面移除业务 API 频率与并发限制（`d4fc6658`，流量防刷统一交由 Cloudflare WAF/边缘安全承接）。账户安全防爆破独立保留以下防线：

- **登录失败锁定**（`common/login_lock.go`）：同一账号密码连续错误达到上限后触发锁定窗口，在 Redis 与内存模式下均采用滑动窗口语义，每次登录失败会刷新锁定 TTL，并与密码错误返回统一提示以防账号枚举；TOTP 验证不解除正常登录锁。
- **邮箱 OTP 与 2FA TOTP 单挑战错试上限**：对邮箱一次性验证码（注册、绑定、重置、二次验证）及 2FA TOTP 强制实施单次挑战错试次数上限（连续错试达上限即作废当前挑战或触发短期锁定），同时保留 TOTP 已用时间步防重放。
- **开放注册防护**：公网开放注册部署应启用 Turnstile 人机验证与邮箱验证；账户级 Session 上限和签发窗口继续控制数据库增长。

## PAT 调用契约

面板 PAT（个人访问令牌）通过 `Authorization: Bearer <pat>` 发送，也兼容单值 `Authorization: <pat>`；不接受 URL 参数。`New-Api-User` 不参与鉴权。

- 令牌格式为 `nap_` 加 43 位 base62 随机串（约 256 bit）。明文只在创建时返回一次，数据库只保存 SHA-256 摘要，该摘要同时作为审计记录中的 `token_ref`。
- 每个用户最多 20 个令牌，存放在 `user_access_tokens` 表。创建时必须选择 scope 和过期时间：界面表单默认 30 天，最短 1 小时。普通客户的 API 请求可用 `expires_at=0` 表示永不过期；管理员、Root 及独立站长（包括归档站长）的 PAT 必须设置有效期，最长 90 天。存量令牌升为高权限后也按原签发时间计算 90 天上限，不能重新起算。过期令牌立即失效，超过保留期后由 master 节点清理。
- scope 形如 `resource:action`。个人权限（资料、API 令牌、用量、钱包、账户安全）和部分后台权限由令牌目录定义；受内置无锁权限引擎（`service/authz`，持久化于 `authz_policies`）保护的后台权限直接复用管理员权限矩阵的 resource 与 action。只能授予自己当前拥有的权限，并且每个请求都会重新读取角色和权限：撤回某项管理员权限后，携带该 scope 的令牌立即失去对应能力。
- 每条面板路由都必须声明所需 scope。未声明的路由一律拒绝（403 `ACCESS_TOKEN_ROUTE_UNDECLARED`），scope 不足返回 403 `ACCESS_TOKEN_SCOPE_DENIED`，令牌过期返回 401 `ACCESS_TOKEN_EXPIRED`。
- PAT 不能创建、改名或撤销 PAT，也不能管理登录会话；这些接口只接受浏览器登录会话。
- **PAT 禁止通过 Step-Up 二次验证**：`/api/verify`、`/api/verify/methods`、`/api/verify/email-code` 及全站所有挂载 `middleware.RequireSecurityProof` 的高危写操作路由均在中间件入口统一拒绝 PAT（`session-only`），仅允许交互式浏览器实时会话完成二次验证并执行（覆盖安全边界配置 `option.security.update`、任务插件写入与绑定、账户安全变更、`admin.user.*` 管理变更、财务/分站/站长/员工高危写操作等）。
- 浏览器会话完成的安全变更（如修改密码、2FA 等）会递增 `auth_version` 吊销旧浏览器登录会话；其余无需 Step-Up 但显式标记 `session-only` 的端点同样拒绝 PAT。
- 用户被禁用期间，其令牌全部不可用，重新启用后恢复；注销或删除用户时，其令牌被删除。
- 最后使用时间和 IP 每个令牌每分钟最多更新一次；更新失败不影响请求。

## 临时鉴权流程与二次验证

邮箱绑定、2FA pending 等临时状态存放在 `auth_flows`。客户端只持有随机 `flow_token`，数据库仅保存 HMAC 摘要；流程具有用途、intent、用户和登录会话绑定，并且只能原子消费一次。

Telegram 通知绑定功能本期暂缓上线（`ADTY_TELEGRAM_ALLOW_NETWORK=0` 默认关闭外发与前端入口）。当显式启用后，一次性绑定挑战码存放于 Redis（单机无 Redis 时回退进程内存）而非独立 SQL 表；用户向通知机器人发送 `/start <code>` 经由 Telegram webhook 暂存认领信息后，再由本人调用确认接口完成绑定，凭据仅可原子消费一次。

敏感操作使用有效期 1 分钟的 `X-Security-Proof`（如 `option.security.update` 安全边界配置变更、任务插件写入与绑定、财务与分站高危写操作等；渠道密钥实行只写不回显策略，不提供密钥回读路由）。

管理员对其他用户执行的高风险操作同样要求 Proof，且 scope 的 context 绑定被操作用户与操作参数，签发给某个用户的 Proof 不能改用于另一个用户或另一种动作：

- `admin.user.delete`（`{"user_id"}`）：`DELETE /api/user/:id` 与 `POST /api/user/manage` 的 `delete`；
- `admin.user.manage`（`{"user_id","action"}`，action 为 `disable` / `enable` / `promote` / `demote`）：`POST /api/user/manage`；
- `admin.user.quota`（`{"user_id","mode","value","idempotency_key"}`）：`POST /api/user/manage`（`action` 为 `add_quota`）Root 手工额度调整；
- `admin.user.update`（`{"user_id"}`）：`PUT /api/user/` 更新用户资料、分组、新密码或 `admin_permissions` 时均强制要求；管理员专用重置密码（`POST /api/user/:id/reset-password`，支持指定新密码或生成随机密码）要求绑定 `{"user_id","action":"password_reset"}`；
- `admin.user.create`（`{"role"}`）：`POST /api/user/` 后台创建任意角色用户时均强制要求（仅浏览器登录会话，不支持 PAT）；
- `admin.user.2fa.disable`（`{"user_id"}`）：`DELETE /api/user/:id/2fa`；
- `admin.user.binding.clear`（`{"user_id","binding_type"}`，`binding_type ∈ {email}`）：`DELETE /api/user/:id/bindings/:binding_type`。

这些 `admin.user.*` scope 只对管理员及以上角色签发；产品前端的重要操作支持从账户已启用的验证方式（`password`、`email_code`、`2fa`）中任选其一完成二次验证（密码登录始终保持开启且禁止关闭；已移除 `VerificationMethodSession`、`passkey` 与 `root_exempt`）。**Root 启用 2FA 禁降级红线**：Root 账号一旦启用 TOTP 2FA，执行所有高危控制面操作与重新生成恢复码时**强制仅允许实时 `2fa`（TOTP）动态码，严禁回退密码、`email_code` 或备用恢复码**（普通登录仍接受有效 TOTP 或未用备用恢复码）；如 Root 丢失 2FA 设备或密码，仅允许通过服务器本地 Break-Glass CLI 应急重置。此外，所有需要二次验证（Step-Up）的路由及 `/api/verify*` 均强制 `session-only`，**一律拒绝 PAT**。

Proof 同时绑定用户、登录会话、用户鉴权版本、会话版本和 scope，不能跨用户、跨会话或跨用途复用，且严禁绑定 PAT。

## 升级注意事项

- 旧 `session` Cookie 不再使用；升级后现有面板登录会失效，用户需要重新登录。
- 数据库迁移会新增 `user_sessions`、`auth_flows` 和 `users.auth_version`，并为已有用户初始化鉴权版本。
- 数据库迁移会为 Session 签发计数和分批清理新增索引；已有 `user_sessions` 很大时应为首次启动预留维护窗口。
- `user_sessions.previous_refresh_hash` 会从定长 `char(64)` 迁移为 `varchar(64)`。应用会兼容读取历史定长字段留下的空格填充；迁移后的目标结构必须保持幂等，连续启动不应反复执行列类型变更。
- 仅 master 节点定时清理过期登录会话、超过配置保留期的 revoked 会话和已过保留期的 AuthFlow。
- 未配置或留空 `TRUSTED_PROXIES` 时默认采用严格直连模式（不信任任何代理，行为与 `none` 相同）；部署在回环/常见私网反向代理后需显式设为 `private`，生产推荐显式配置反代 IP/CIDR（如 `127.0.0.1/32,10.0.0.0/8`）。
- 全站应用层业务限流已全面移除（`d4fc6658`），不再依赖历史 Redis 固定窗口或用户级模型限流列表；登录失败锁定及邮箱 OTP / 2FA TOTP 单挑战错试上限在升级后独立生效。
- 自建客户端应按新的 AuthBundle、`flow_token` 和 Security Proof 契约升级；PAT 客户端可直接移除 `New-Api-User`，且不再支持使用 PAT 调用任何 Step-Up 路由。
- 旧版无作用域 PAT（`users.access_token`）及其过渡期逻辑已彻底退役移除；所有 PAT 均存放在 `user_access_tokens` 并强制校验细粒度 scope。
- 删除了 `/api/user/token*` 接口，改为 `/api/user/access_tokens`。
