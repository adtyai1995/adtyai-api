# 部署：Docker Compose、Nginx 和 Cloudflare

单台服务器：Cloudflare 小云朵 → 本机 Nginx（443）→ `127.0.0.1:3000` 上的 adtyai-api 容器。正式运行和验收只使用 PostgreSQL 18，不使用 SQLite 或 MySQL。生产 compose、测试与备份恢复客户端统一使用 PostgreSQL 18。Redis 也在 compose 里，不对外开端口。已有数据目录升级主要版本时，必须另建目录迁移并核对账目，不能直接换镜像启动。文件都在 `deploy/adty/`：

| 文件 | 用途 |
| --- | --- |
| `docker-compose.yml` | adtyai-api、postgres、redis 三个服务，固定子网 172.30.0.0/24 |
| `.env.example` | 环境变量模板，复制成 `.env` 填密钥 |
| `nginx.conf` | Nginx 站点配置：隐藏版本头、TLS 会话缓存、`upstream adty_backend`（keepalive 64）、真实 IP 与主站/分站双 server 块（第 11 节），公共反代片段见 `nginx-proxy-common.inc` |
| `nginx-proxy-common.inc` | 主站与分站 server 块共用的 HTTP/2、安全响应头与反代片段（`proxy_read_timeout 1800s`），安装到 `/etc/nginx/nginx-proxy-common.inc` |
| `nginx-origin-client-{prepare,observe,enforce}.inc` | 源站客户端证书的准备、观察、强制策略，每次选一个安装到 `/etc/nginx/adty-origin-client-tls.conf` |
| `update-cloudflare-ips.sh` | 下载 Cloudflare 网段，经 `validate-public-cidrs.sh` 严格公网校验后更新 Nginx 并调 `ufw-cloudflare.sh` |
| `update-edge-ips.sh` | 读取 `/etc/adtyai/edge-ips.txt`，经 `validate-public-cidrs.sh` 校验后更新源站 Nginx 与 ufw |
| `ufw-cloudflare.sh` | 443 只放行 Cloudflare 网段与可选边缘节点 IP，保留 SSH |
| `validate-public-cidrs.sh` | 供上述三个脚本共用的 Python `ipaddress` 严格公网 CIDR 校验器（拒绝私网/回环/保留/非全局/`::/16` 与过宽掩码） |
| `edge/` | 边缘节点部署指引（配置与 `.env.example` 唯一真相源见 `adtyai-edge` 仓库）与宿主机 BBR 配置（`sysctl-bbr.conf`）（第 12 节） |
| `backup.sh` | 每天带 `flock` 防重入锁执行 `pg_dump` 与打包 data 目录，同步异地成功后按 `KEEP_DAYS` 清理本机旧备份 |
| `backup_dsn.py` | 供 `backup.sh` 调用的 PostgreSQL DSN 解析、安全传参和同库判重助手（含 `service`/`servicefile`/`hostaddr`/多主机兜底交由目标库判重） |
| `backup_keys.py` | 独立公钥加密密钥备份包和离线受控恢复助手 |

首次在生产服务器部署时请按以下章节顺序执行并逐项核验。

## 本次升级的先后顺序

- 存量渠道按[来源与成本升级手册](../../deploy/adty/channel-routing/README.md)先加列、补录、检查覆盖，再部署新路由。回退期间保留旧列。最终删列单独执行。
- 固定证书环境，先更新全部 API，逐台确认完整清单包含正确的 `certificate_environment`。再逐台升级 Edge。回源客户端验证先观察，全部链路验收后再强制。回退先恢复源站兼容策略，再降级 Edge，最后降级 API。

## 1. 准备服务器

- 系统用 Debian 12 或 Ubuntu 24.04。装 Docker Engine 和 Compose 插件（按 Docker 官方文档装 `docker-ce`、`docker-compose-plugin`），再装 Nginx **1.25.1 或以上**（模板使用 `http2 on;`；不能直接假定发行版默认仓库版本满足要求）、`ufw`、`curl`、`rsync`、`python3`、`libpq5`、`openssl` 与提供 `flock` 的 `util-linux`。`python3` / `libpq5` 供备份解析 PostgreSQL 连接串；OpenSSL 必须满足第 9 节的安全补丁和 CMS 能力要求。安装后核对 `nginx -v`、`docker compose version`、`openssl version` 和 `flock --version`，再加载模板。
- 云服务商的安全组只开 22 和 443。80 不用开：Cloudflare 那边打开「始终使用 HTTPS」，回源只走 443。
- 部署目录是 `/opt/adtyai`，把仓库里 `deploy/adty/` 下的文件都放进去，并预建数据与日志目录：

```bash
sudo mkdir -p /opt/adtyai/data /opt/adtyai/logs && cd /opt/adtyai
# 从仓库拷 docker-compose.yml .env.example nginx.conf nginx-proxy-common.inc nginx-origin-client-*.inc *.sh backup_dsn.py backup_keys.py 到这里
sudo chmod +x *.sh
sudo cp .env.example .env && sudo chmod 600 .env
```

- **容器运行安全基线（对齐 `63ee44f1`）**：`adtyai-api` 镜像不再强制使用非 root `10001:10001` 用户，也不在默认生产编排中开启 `read_only: true`；生产 `deploy/adty/docker-compose.yml` 保留 `cap_drop: [ALL]`、`security_opt: [no-new-privileges:true]`、`pids_limit: 512` 与可写 `tmpfs /tmp`（`noexec,nosuid,size=64m`），并挂载宿主机持久化可写卷 `./data:/data` 与 `./logs:/app/logs`。如未来按需手动启用 `read_only: true`，须同步配置 `DiskCachePath=/data/cache`（严禁回落 `/tmp`）并扩大 `tmpfs /tmp` 至 `256m`（`rw,noexec,nosuid,size=256m,mode=1777`）。

## 2. 填 .env

- 密码和密钥用 `openssl rand -hex 32` 生成。十六进制只有 0-9a-f，放进 `SQL_DSN`、`REDIS_CONN_STRING` 网址里不用转义。
- `SESSION_SECRET`、`CRYPTO_SECRET` 必须独立分开设置且设了就不要再改：换了会让所有登录会话、推广 cookie 签名、防刷指纹、任务产物签名与数据库加密凭证失效。`CRYPTO_SECRET` 必须显式配置（至少 32 字节，推荐 `openssl rand -hex 32`），不会静默回落为 `SESSION_SECRET`。
- `.env` 另存一份到密码管理器。备份脚本不备份 `.env`，恢复时要用它。
- 首次安装额外生成独立的 `ADTY_SETUP_TOKEN`（`openssl rand -hex 32`），由部署者填进安装向导；未配置或口令不符时不能创建首个 Root。安装完成后可清空，已有 Root 的半初始化恢复仍须原账号密码。
- Cloudflare Token 和 Turnstile widget secret 的数据库加密要求显式设置至少 32 字节的 `CRYPTO_SECRET`（建议上述随机 64 位十六进制），不能使用临时生成或会话默认值。所有节点及恢复环境必须使用同一个 key。历史明文首次载入自动加密；key 错误或密文损坏会停用本节点此域凭证并记录通用错误。恢复原 key 后重载配置，或由 Root 重新录入有效凭证；不得把密文当令牌填回界面。外部令牌泄露时先在 Cloudflare 撤销，再由 Root 保存替代值；不要直接修改 `CRYPTO_SECRET`，它还用于其他签名。旧明文备份仍须按敏感文件保管，不能因新版本加密就公开。
- `LOG_SQL_DSN` 可选，留空时日志使用主库；设置时必须是 PostgreSQL 18，且 API 容器和用于备份的 postgres 客户端容器均能访问它。备份按 API 容器实际的 `SQL_DSN` 和 `LOG_SQL_DSN` 导出，不假设连接是 compose 默认库。
- compose 里固定写好的：`SESSION_COOKIE_SECURE=true`（生产环境未设置时也默认开启，设为 `false` 必须同时带 `DEBUG=true` 或 `DEV_INSECURE_COOKIES=true`；本生产 compose 用 `:?` 强制要求设置 `SESSION_COOKIE_TRUSTED_URL` 以显式声明反代后的可信 HTTPS Origin）、`ERROR_LOG_ENABLED=true`（默认关，不开就不记错误日志）、`BATCH_UPDATE_ENABLED=true`、`TRUSTED_PROXIES=172.30.0.1`。
- `ADTY_FLUSH_TOKEN` 必填：`deploy/adty/docker-compose.yml`（`adtyai-api.environment.ADTY_FLUSH_TOKEN`）写成 `${ADTY_FLUSH_TOKEN:?set ADTY_FLUSH_TOKEN in .env}`，**不填 `docker compose up` 会直接报错退出**。它就是第 10 节升级时 `POST /api/adty/internal/flush-batch` 要带的 `X-Adty-Flush-Token`（`controller/adty_topup.go` 中的 `FlushAdtyBatchUpdates`），`backup.sh` 也从运行中的容器里读它，所以换值后要重启 API 容器。

下面这些变量代码里真的在读，只有标「必填」的不填起不来：

| 变量 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `ADTY_IMAGE` | 是 | — | 镜像标签，生产统一锁定不可变 `sha-<7位>`（第 3 节），严禁 `:latest` 或 `:main` |
| `POSTGRES_PASSWORD`、`REDIS_PASSWORD` | 是 | — | 数据库和 Redis 密码，PostgreSQL 的只在首次建库时生效 |
| `SESSION_SECRET`、`CRYPTO_SECRET` | 是 | — | 会话与加密密钥，分开设（见上面的密钥说明） |
| `SESSION_COOKIE_TRUSTED_URL` | 是 | — | 与 `SESSION_COOKIE_SECURE=true` 配套，写主站 https origin（默认 `https://www.adtyai.com`） |
| `ADTY_FLUSH_TOKEN` | 是 | — | 内部刷盘接口密钥，compose 用 `:?` 强制要求 |
| `ADTY_EDGE_TOKEN` | 否 | 空 | 可选：香港边缘节点拉取 `GET /api/adty/internal/edge/manifest` 的共享密钥 |
| `ADTY_EDGE_ALLOW_IPS` | 否 | 空 | 可选：允许访问边缘清单接口的边缘节点公网 IP/CIDR 白名单（逗号分隔，与 `ADTY_EDGE_TOKEN` 和 Nginx 构成双保险） |
| `ADTY_ALLOW_PG_NEWER` | 否 | `false` | 启动默认强校验 PostgreSQL 18 主版本（`180000 <= server_version_num < 190000`）；仅向未来 PostgreSQL 19+ 演进时显式设置 `ADTY_ALLOW_PG_NEWER=true` 逃生开关 |
| `ADTY_DOCS_DIR` | 否 | `/data/docs` | 可选：全站同域 `/docs/` 白标静态文档目录（优先读取宿主机 `./data/docs` 热覆盖，为空时自动回退使用随 `Dockerfile` 构建打入镜像的 `/app/docs` VitePress 产物；设 `off` 强制关闭） |
| `ADTY_CHAT_ORIGIN` | 否 | 空 | 可选：在线客服独立聊天域 HTTPS Origin（`service/adty_chat.go`，配置后允许主站及分站启用 SaleSmartly / Tawk.to 独立域 iframe，见 [live-chat.md](live-chat.md)） |
| `ADTY_HOME_SHARED_CACHE` | 否 | `false` | 可选：公开预渲染首页 HTML 是否允许边缘共享缓存（`router/adty_seo.go`） |
| `ADTY_OFFICIAL_STATUS_HOSTS` | 否 | 空 | 可选：渠道监控自定义上游官方状态源额外允许的域名白名单（逗号分隔，`setting/console_setting/monitor.go` 中的 `OfficialHosts`） |
| `LOG_SQL_DSN` | 否 | 空（用主库） | 独立日志库，必须是 PostgreSQL 18 |
| `ADTY_TELEGRAM_ALLOW_NETWORK` | 否 | `0` | Telegram 双 Bot **本期暂缓**；默认 `0` 禁用 Telegram 外部网络投递且不启动空转协程 |
| `NODE_NAME` | 否 | `adtyai-node-1` | 节点名，多节点时区分 |
| `NODE_TYPE` | 否 | `master` | 仅一个主节点执行迁移及主节点后台任务；其他 API 副本必须为 `slave` |
| `TZ` | 否 | `Asia/Shanghai` | 容器本地时区；全站业务日切统一锁定 `Asia/Shanghai`（北京时间）零点切日 |
| `MAX_REQUEST_BODY_MB` | 否 | 128 | 单请求体上限（`common/init.go` 中的 `InitEnv`），要和 Nginx 的 100m 一起考虑 |
| `ANONYMOUS_REQUEST_BODY_LIMIT_KB` | 否 | 512 | 匿名请求体上限（`common/init.go` 中的 `InitEnv`） |
| `TASK_PLUGIN_ENABLED` | 否 | true | 任务插件总开关（`common/init.go` 中的 `InitEnv`） |
| `TASK_PLUGIN_PROTOCOL_TIMEOUT_SECONDS` | 否 | 600 | 客户端等待插件任务的协议超时，超时回 504（`common/init.go` 中的 `InitEnv`） |
| `ADTY_TOPUP_MAINTENANCE_INTERVAL_SECONDS` | 否 | 60 | 主节点充值单维护间隔（`service/adty_topup_task.go` 中的 `StartAdtyTopUpMaintenance`） |

最后一个只在主节点生效。此编排只将 `environment` 显式列出的变量传入 API 容器；其他变量需要通过受控的 Compose override 配置，不能仅写进 `.env` 就认定生效。

多 API 副本共用同一主库、日志库、Redis 和密钥，且只允许一个 `NODE_TYPE=master`，其余必须设为 `slave`。各节点必须把同一持久上传卷挂载到 `/data/uploads`，不能各用互不相通的本地上传目录；使用多机编排时相应调整本模板的数据服务连接与卷挂载。重建后核对每个 API 容器的 `NODE_TYPE` 和 `NODE_NAME`，再恢复业务。

### 后台必须配置的 option 键

这些不是环境变量，是数据库 options 表里的键。有的没配会让对应功能一直不生效，有的有代码内默认值；上线前按下表逐项确认：

| 键 | 说明 |
| --- | --- |
| `adty_store.site_withdraw.rules` | 主站配置站长 USDT 提现与保证金清退的最低额、启用链及各链手续费。某条启用链的费额留空或填 0 即免费。新单按 1 USD 净额支付 1 USDT，已提交订单保留原实付金额。 |
| 业务日切时区 | 全站业务日切、日结单、保证金月周期与统计边界统一固定锁定为 `Asia/Shanghai`（北京时间，原可写 `adty.business_timezone` 入口已下线，`service/adty_site_settlement_sheet.go`） |
| `adty_site_referral.batch_register_threshold`、`batch_register_window_hours` | 批量注册风控的触发人数和统计窗口（小时），不配就不启用。注意键名里是 `batch_register_window_hours`（`service/adty_site_referral_policy.go`） |
| `adty_reseller_setting.max_custom_domains_per_site` | 每个站点最多绑几个自定义域名（不配时用代码内默认值 `2`，`setting/adty_setting/reseller.go` 中的 `DefaultResellerSetting`；原每小时创建限流 `custom_domain_creates_per_hour` 已随全站移除业务限流 `d4fc6658` 停用） |

## 3. 选镜像标签，从 GHCR 拉取

- 生产环境统一锁定不可变 `sha-<7位>` 标签，严禁使用 `:latest` 或 `:main`（CI 工作流已同步清理 `:latest` 发布）。`.github/workflows/adty-ghcr.yml` 每次推送 `main` 都会推一个 `ghcr.io/adtyai1995/adtyai-api:sha-<提交的前 7 位>`。在 GitHub 仓库的 Packages → adtyai-api 里能看到所有标签；也可以在 `main` 上跑 `git rev-parse --short=7 HEAD` 得到。确认这次提交的 Actions 已经跑完、镜像推上去了。
- 把 `.env` 里的 `ADTY_IMAGE=ghcr.io/adtyai1995/adtyai-api:sha-xxxxxxx` 换成真实标签，比如 `sha-1a2b3c4`。
- 包是公开的：直接拉，不用登录。
- 包是私有的：用 GitHub 账号建一个只有 `read:packages` 权限的 personal access token (classic)（GitHub 的容器仓库只认 classic 令牌），在服务器上登录一次：

```bash
echo '<令牌>' | sudo docker login ghcr.io -u <GitHub 用户名> --password-stdin
```

## 4. 启动和确认网关

```bash
cd /opt/adtyai
sudo docker compose pull
sudo docker compose up -d
sudo docker compose ps          # 三个服务都是 healthy
curl -s http://127.0.0.1:3000/api/ready | head -c 200
sudo docker network inspect adtyai_default --format '{{range .IPAM.Config}}{{.Subnet}} {{.Gateway}}{{end}}'
```

- 最后一条应该输出 `172.30.0.0/24 172.30.0.1`。Nginx 连 `127.0.0.1:3000` 时，容器看到的来源就是这个网关，所以 `TRUSTED_PROXIES` 只写它。
- 如果 172.30.0.0/24 和机器上已有的网络冲突（`up` 时报 `Pool overlaps`），在 `docker-compose.yml` 里把 `subnet`、`gateway` 和 `TRUSTED_PROXIES` 一起改成另一个网段。
- `sudo docker compose logs adtyai-api` 里不应该有 `TRUSTED_PROXIES is unset` 的警告。
- 第一次启动后系统处于未初始化状态，创建首个超级管理员须提供 `.env` 中的安装口令 `ADTY_SETUP_TOKEN`。建议仍在配 Nginx 之前完成：在自己电脑上 `ssh -L 3000:127.0.0.1:3000 <服务器>`，浏览器打开 `http://localhost:3000` 输入安装口令并建好超级管理员。其余后台设置等第 7 节验证通过后，用正式域名登录再按上线检查清单改（见 [launch-checklist.md](launch-checklist.md)）：`SESSION_COOKIE_SECURE=true` 时刷新和退出登录只认 `SESSION_COOKIE_TRUSTED_URL` 里的地址。

## 5. Nginx、Cloudflare 网段和防火墙

1. 源服务器证书：Cloudflare 面板 → SSL/TLS → 源服务器 → 创建证书，主机名填正式主站域名 `adtyai.com` 和 `*.adtyai.com`（覆盖 `www.adtyai.com` 与 `api.adtyai.com`）。证书存成 `/etc/ssl/cloudflare-origin.pem`，私钥存成 `/etc/ssl/cloudflare-origin.key`，私钥 `chmod 600`。证书和私钥不进仓库。
2. 第一次跑网段脚本。这时 Nginx 还是装好时的默认配置、正在运行；脚本生成 `/etc/nginx/cloudflare-ips.conf` 和 `/etc/adtyai/cloudflare-ips.txt`，reload Nginx，再配 ufw：

```bash
sudo /opt/adtyai/update-cloudflare-ips.sh
sudo ufw status verbose        # 22 放行；443 只有带 adtyai-cloudflare 备注的规则
```

   - SSH 不是 22 端口时先 `export SSH_PORT=<端口>` 再跑，否则启用 ufw 后会连不上。
   - 脚本提示「还有对所有地址开放 443 的规则」时，用 `sudo ufw status numbered` 找到 `Nginx Full`、`443` 这类 `Anywhere` 规则删掉。
   - Docker 发布的端口不经过 ufw。compose 里只有 `127.0.0.1:3000`，外面连不上；不要再给 postgres、redis 加 `ports`。
3. 安装源站 Nginx 站点配置（核对 `adtyai.conf` 中的 `server_name adtyai.com www.adtyai.com api.adtyai.com;` 与正式主站域名一致）：
   - `nginx.conf` 可选加载 `/etc/nginx/adty-edge-ips.conf`（`set_real_ip_from`），并通过 `geo` 按 `$realip_remote_addr` 加载 `/etc/nginx/adty-edge-geo.conf`。首次安装时预置空的 geo 文件，`default 0` 会拒绝清单访问。启用边缘节点后由 `sudo /opt/adtyai/update-edge-ips.sh` 维护这两份白名单文件。
   - `nginx.conf` 末尾默认包含分站通用 `server` 块并引用 `/etc/ssl/cloudflare-origin-sites.pem` / `.key`（见第 11 节）。如果首次部署已准备分站根域名证书，请先放到对应路径并设私钥权限 `chmod 600`；如果暂不启用分站，请先注释掉 `adtyai.conf` 中 `server_name ~.;` 的第二个 `server` 块，待第 11 节备齐分站证书后再取消注释并重载 Nginx。

```bash
sudo test -f /etc/nginx/adty-edge-geo.conf || sudo touch /etc/nginx/adty-edge-geo.conf
sudo test -f /etc/nginx/adty-origin-client-tls.conf || sudo install -m 0644 /opt/adtyai/nginx-origin-client-prepare.inc /etc/nginx/adty-origin-client-tls.conf
sudo cp /opt/adtyai/nginx-proxy-common.inc /etc/nginx/nginx-proxy-common.inc
sudo cp /opt/adtyai/nginx.conf /etc/nginx/conf.d/adtyai.conf
sudo nginx -t && sudo systemctl reload nginx
```

4. 先确认宿主机系统时区为 `Asia/Shanghai`，再将定时任务写进 `/etc/cron.d/adtyai`（`BACKUP_REMOTE` 见第 9 节）。下面的 03:30 按宿主机时区调度；容器的 `TZ` 不会改变宿主机 cron 的触发时间：

```
SHELL=/bin/bash
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
BACKUP_REMOTE=backup@backup-host:/srv/backup/adtyai/
BACKUP_KEYS_CERT=/root/adty-recovery.pem
BACKUP_KEYS_REMOTE=keybackup@separate-key-host:/srv/keybackup/adtyai/
# 每周一更新 Cloudflare 网段和防火墙
17 4 * * 1 root /opt/adtyai/update-cloudflare-ips.sh >>/var/log/adtyai-cloudflare.log 2>&1
# 每天备份
30 3 * * * root /opt/adtyai/backup.sh >>/var/log/adtyai-backup.log 2>&1
```

网段脚本的行为：从 https://www.cloudflare.com/ips-v4 和 https://www.cloudflare.com/ips-v6 下载（两个文件结尾都没有换行，脚本不会漏掉最后一行），通过共用脚本 `validate-public-cidrs.sh`（Python `ipaddress`）严格校验每行均为公网全局 IPv4（`>= /8`）或 IPv6（`>= /16`）网段（拒绝私网、回环、链路本地、保留段、`::/16` 等非全局地址），且数量不能太少；全部 CIDR 校验通过后才替换 include 文件并 `nginx -t`，不通过就换回旧文件。下载失败、校验不过、`nginx -t` 不过时都保留旧文件、不 reload、不改写 ufw、退出码非 0，日志里能看到原因。网段没变时不 reload Nginx，但照样刷新一遍 ufw。

`robots.txt` 和 `sitemap.xml` 都由应用生成，Nginx 不用配：`router/adty-router.go` 中的 `SetAdtyWebRoutes` 挂了 `GET /robots.txt` 和 `GET /sitemap.xml`，`router/adty_seo.go` 按主站/分站生成（主站和开了 SEO 的分站只屏蔽 `/api/`、`/v1/`、`/pay/`，没开 SEO 的分站整站不收录、robots 里也不给 sitemap；sitemap 只列首页的正式语言网址）。`deploy/adty/nginx.conf` 里没有任何 sitemap 配置。

## 6. Cloudflare 面板

- DNS：正式主站与 API 记录（`adtyai.com`、`www.adtyai.com`、`api.adtyai.com`）开小云朵（已代理）。
- SSL/TLS：模式选「完全（严格）」，源站用上面的源服务器证书；打开「始终使用 HTTPS」。

#### 源站客户端证书验证

主站和分站的 TLS 站点共同加载 `/etc/nginx/adty-origin-client-tls.conf`。新装或首次升级默认使用 `prepare`，安装步骤会保留已存在的模式。源站继续使用「完全（严格）」服务器证书，以及现有防火墙和边缘清单守卫。

启用前用 `nginx -V` 确认可用支持 `VerifyMode`、`VerifyCAFile` 和 `ClientCAFile` 的 OpenSSL（合成门禁使用 OpenSSL 3）。Nginx 的 `ssl_verify_client` 会在 TLS SNI 与 HTTP Host 不同时返回 421，影响 SaaS 和 Edge 的合法回源。观察及强制模式通过 OpenSSL 请求或要求客户端证书，并在转发前检查 `$ssl_client_verify`。 [Nginx HTTP SSL 模块](https://nginx.org/en/docs/http/ngx_http_ssl_module.html#ssl_conf_command) · [OpenSSL SSL_CONF_cmd](https://docs.openssl.org/3.0/man3/SSL_CONF_cmd/)

1. **准备（`prepare`）**。在 `/etc/nginx/adty-origin-client-ca.pem` 安装仅含已选回源客户端信任锚的 PEM 文件。使用 Global AOP 的 Zone 加入 Cloudflare 发布的 AOP CA。使用自有 zone-level 或 per-hostname AOP 的 Zone 加入其签发 CA。香港节点加入专用于直连客户端的 CA。Global AOP 证书由所有 Cloudflare 账户共用，只证明 Cloudflare 网络身份。需要本账户专有身份时，用自有 AOP 证书并在轮换完成后从信任包移除已退役的共享 CA。源服务器 Origin CA 用于校验服务器身份。正式与测试信任包、客户端证书及私钥分目录管理，逐节点签发，私钥由受控途径传递。 [Cloudflare AOP 层级](https://developers.cloudflare.com/ssl/origin-configuration/authenticated-origin-pull/) · [Global AOP CA 下载页](https://developers.cloudflare.com/ssl/origin-configuration/authenticated-origin-pull/set-up/global/)
2. **观察（`observe`）**。安装观察模式并检查后重载。Nginx 请求客户端证书，允许未出示证书的回源，拒绝已出示但验证失败的证书。在此模式下逐项配置 Cloudflare AOP 和各香港节点的 Nginx 与 Python 客户端凭据。Global、zone-level、per-hostname 设置独立，按实际启用层级验证证书。Cloudflare 公开文档列出 Global 与 zone-level AOP 均覆盖 SaaS Zone 的自定义主机名。部署时需查实普通 Zone、SaaS Zone 各自的账号能力、开关、证书、回源目标、SNI 和严格服务器证书校验。 [Global AOP](https://developers.cloudflare.com/ssl/origin-configuration/authenticated-origin-pull/set-up/global/) · [Zone-level AOP](https://developers.cloudflare.com/ssl/origin-configuration/authenticated-origin-pull/set-up/zone-level/)
3. **强制（`enforce`）**。用实际到达源站的新请求检查下表。源站访问日志中的 `origin_peer`、`origin_sni`、`origin_host`、`origin_client_verify` 用于核验，最后一项需要记录为 `SUCCESS`。确认所有在用路径通过，且观察期间合法请求无证书拒绝或遗漏后，再安装强制模式并检查后重载。在新连接上重验四条路径、有效客户端发来的错误令牌及 Cloudflare 转发清单请求的拒绝、缺证和无效证书的拒绝。检查旧 worker 已退出后记录切换结果。账号能力或任一在用链路尚未验证时，保持观察模式。

| 回源链路 | 观察和强制时的验收 |
| --- | --- |
| Cloudflare 普通回源 | 对普通代理域发起实际到源站的请求，核对正确的 Host、SNI 与 AOP 证书校验成功。 |
| Cloudflare SaaS 自定义主机名 | 对实际 SaaS 自定义主机名发同样的源站请求，核对保留客户 Host、SNI 对应的服务器证书及客户端验证成功。 |
| 香港 Edge 页面 | 从每个启用节点请求会回源的页面，核对站点 Host、已配置的 SNI 与节点客户端验证成功。关站域按原规则测试重定向。 |
| 香港 Edge Python 清单 | 从每个启用节点直连源站，核对清单返回 200 或 304、客户端验证成功及原有 IP、Token、拒 Cloudflare 转发守卫。 |

下面以安装观察模式为例。把对当前策略的备份留在同一环境的受控目录。强制模式应先完成上表再把 `mode` 改成 `enforce`。

```bash
mode=observe
sudo cp -p /etc/nginx/adty-origin-client-tls.conf /etc/nginx/adty-origin-client-tls.previous
sudo install -m 0644 "/opt/adtyai/nginx-origin-client-${mode}.inc" /etc/nginx/adty-origin-client-tls.next
sudo mv /etc/nginx/adty-origin-client-tls.next /etc/nginx/adty-origin-client-tls.conf
sudo nginx -t && sudo systemctl reload nginx
```

校验或重载失败时，将 `adty-origin-client-tls.previous` 复制回策略路径，重新执行 `nginx -t && systemctl reload nginx`。强制后发现合法链路中断时先恢复 `observe` 并复验。若现有证书在观察模式也被拒，恢复已知可用的同环境信任包及客户端材料，必要时显式退到 `prepare`。先恢复源站接受现有流量，再回退 Cloudflare 或 Edge 客户端配置。恢复后逐项核对四条链路，记录所回退的版本、模式及客户端校验覆盖范围。
- 缓存：不要给 `/api/*`、`/v1/*` 设「缓存所有内容」之类的缓存规则。Cloudflare 默认不缓存接口返回的 JSON，保持默认即可。
- 安全：不开 Bot Fight Mode，不开「Under Attack」模式。Claude Code、Codex 这类客户端过不了浏览器质询，请求会被拦。
- 网络：「伪 IPv4」保持关闭，否则 Cloudflare 会改写 `CF-Connecting-IP`；WebSockets 保持打开。

### 可选的主站默认首页 HTML 缓存

`ADTY_HOME_SHARED_CACHE` 默认为 `false`，主站首页返回 `no-cache`。启用后，已安装的主站可把完整的默认首页共享 60 秒，浏览器每次使用都须重验证。中英文使用各自的 URL 和内容 ETag。分站始终返回 `private, no-store`，已关闭的分站按原站点规则重定向。

1. 先在 Cloudflare 的 **Caching → Configuration → Purge Cache → Custom Purge → URL** 演练按 URL 清除正式主站的 `/` 和 `/zh-cn`。把清除操作纳入发布、回滚、主站域名、品牌、SEO 和自定义首页的变更流程。域名迁移时同时清除旧域名的两个 URL。缺少刷新权限或流程时保留默认设置。
2. 在生产 `.env` 设置 `ADTY_HOME_SHARED_CACHE=true`，运行 `docker compose up -d adtyai-api`。直接在服务器请求源站核对响应，例如 `curl -sS -D - -o /dev/null -H 'Host: www.adtyai.com' http://127.0.0.1:3000/`。主站正式地址必须与后台「服务器地址」一致。两份合格的 HTML 都应返回 `200`、`public, max-age=0, s-maxage=60, must-revalidate` 和 `ETag`。有 Cookie、Authorization、响应 Set-Cookie、查询串、路径别名、自定义内容或模板缺失时返回 `private, no-store`。
3. 在 **Caching → Cache Rules** 添加 `Eligible for cache` 规则（默认对应 `www.adtyai.com`，如有调整换成正式主站）。它在边缘读取已有缓存前匹配原始 URL 和请求头。确保其他规则或 Worker 不会为其余首页流量开启缓存。保留默认缓存键，区分协议、Host、语言路径。开启 Origin Cache Control，Edge TTL 选 **Use cache-control header if present, bypass cache if not**，Browser TTL 选 **Respect existing headers**。保留 `Set-Cookie`。在 **Status Code TTL** 将 `201–303`、`305–599` 设为 `no-store`（API 值 `-1`），200 和 304 由源站决定有效期。这样错误和跳转也不会被保存。[Cloudflare Cache Rules 设置](https://developers.cloudflare.com/cache/how-to/cache-rules/settings/)

   ```text
   (raw.http.request.full_uri in {"https://www.adtyai.com/" "https://www.adtyai.com/zh-cn"}
    and http.request.method in {"GET" "HEAD"}
    and not http.request.headers.truncated
    and not has_key(http.request.headers, "cookie")
    and not has_key(http.request.headers, "authorization"))
   ```

4. 清除两个 URL 后从同一机器对每个 URL 连续执行两次 `curl -sS -D - -o /dev/null https://www.adtyai.com/`（中文用 `/zh-cn`）。核对 `CF-Ray` 机房后缀相同，第二次匿名 **GET** 返回 `CF-Cache-Status: HIT`。接着在同一 URL 加 `-H 'Cookie: check=1'`、`-H 'Authorization: Bearer check'` 分别重试，检查 `BYPASS` 或 `DYNAMIC` 以及 `private, no-store`。另查 `/?check=1`、`/zh-cn/`、主站别名、在用分站、已关闭分站。浏览器首次打开以及登录后的访问应分别得到对应响应；不能把 `HEAD` 的结果当作 GET 命中证据。
5. 每次变更前暂停这条缓存规则并清除两个 URL。发布时先让新哈希资源在所有节点可取，并保留上一个版本的哈希资源，再切换 HTML。例如构建镜像时可通过 `--build-arg PUBLIC_CDN_URL=https://cdn.adtyai.com` 启用独立静态 CDN，并将同一次构建产出的 `web/dist/static/` 增量上传到静态目录或 `PUBLIC_CDN_URL`，保留旧文件，抽查新旧脚本均可下载。等所有节点载入新配置或版本后，分别核对英文 `/`、中文 `/zh-cn` 的品牌、标题和 canonical，清除两个 URL 后再恢复规则，并重做第 4 步。回滚缓存时停用规则并清除两个 URL，将环境变量改回 `false` 后重建 API 容器，复核响应头。

## 7. 验证真实 IP

两层信任：Nginx 只相信从 Cloudflare 网段来的 `CF-Connecting-IP`，再用覆盖的方式写 `X-Forwarded-For`；adtyai-api 只相信 compose 网关（Nginx）。

1. 在用户设置里打开「记录 IP」。
2. 手机关掉 Wi-Fi，用流量访问网站并登录，调一次接口。
3. `sudo tail /var/log/nginx/access.log` 和后台使用日志里记的应该是手机的 IP，不是 104.16.x.x、172.64.x.x 这类 Cloudflare 的地址，也不是 172.30.0.1。
4. 伪造测试：对主站 Origin 发 `curl -H 'X-Forwarded-For: 1.2.3.4' https://www.adtyai.com/api/status`，访问日志里记的是你自己的 IP，不是 1.2.3.4。
5. 绕过 Cloudflare 测试：在别的机器上 `curl -k --max-time 10 https://<源站 IP>/`，应该超时（被 ufw 拦）。

## 8. 524 超时

- 经过小云朵的请求，源站 125 秒内没有返回任何内容，Cloudflare 就回 524。这个时间只有企业版能改；源站 Nginx 的 `proxy_read_timeout 1800s`（对齐后端 `RELAY_RESPONSE_HEADER_TIMEOUT`）管不到 Cloudflare 这一层。
- 流式请求一直在输出，一般不受影响。推理模型等首字可能超过 125 秒：在后台「通用设置」打开 ping，间隔设 30 秒（上线检查清单）。
- 受影响的主要是非流式的长请求（长篇输出、图片生成）。接入文档里提示用户尽量用流式。如果这类请求多了，再单独开一个灰云（只做 DNS 解析）的 API 子域名，最好放在另一台机器上，不暴露主站 IP。
- 上传大小：Nginx 设了 `client_max_body_size 100m`；Cloudflare 免费版和专业版单个请求最大 100 MB。

## 9. 备份和恢复

备份前先准备独立的密钥恢复证书。用离线可信机器执行 `openssl req -x509 -newkey rsa:3072 -days 3650 -keyout recovery.key -out recovery.pem -subj '/CN=ADTY recovery'`，按提示设置私钥口令；只把公钥证书 `recovery.pem` 放到服务器。离线保管 `recovery.key`、口令和证书副本。**私钥不能与数据库或加密密钥包一起存放。**

定时备份配置 `BACKUP_KEYS_CERT=/root/adty-recovery.pem`、`BACKUP_KEYS_DIR=/var/backups/adtyai-keys` 和独立的 `BACKUP_KEYS_REMOTE`。密钥目录及异地位置须与数据库归档分开；例如数据库交备份账号A，密钥包交另一台机器的受控账号B。异地目标使用 SSH 的 `账号@主机:/绝对路径` 格式，不接受相对路径或 shell 表达式；脚本规范化主机大小写、尾点和路径后拒绝同一位置。SSH 别名、账号映射、符号链接、挂载及实际存储独立性仍须部署人员核验，不能仅凭字符串不同认定独立。脚本先从运行中的API读取 `SESSION_SECRET` 与 `CRYPTO_SECRET`，在内存中以 CMS AES-256-GCM 和 RSA-OAEP-SHA256 加密为 `adtyai-keys-<北京时间>.cms`。日志不含密钥；服务器只需公钥。缺少公钥、密钥包生成失败或任一异地同步失败，备份返回失败且不清理历史归档。部署脚本清单须包含同目录的 `backup_keys.py`。

在线备份和离线恢复两端均须使用已修复 [CVE-2026-34182](https://openssl-library.org/news/secadv/20260609.txt) 的 OpenSSL 构建：3.0.21+、3.4.6+、3.5.7+、3.6.3+、4.0.1+，或由发行版明确确认回补该修复的软件包；已停止维护的分支应升级至受维护版本。不能只以“OpenSSL 3”或解密命令返回成功作为认证依据。助手在解密前还会独立校验完整 DER 格式、AuthEnvelopedData、AES-256-GCM、12 字节 nonce 和完整 16 字节认证标签，拒绝短标签、替换算法、尾随数据和超过一 MiB 的输入。此格式校验不能替代两端的软件安全补丁。

恢复时，在可信离线Linux机器对同时间戳密钥包执行：

```bash
umask 077
python3 backup_keys.py restore --package adtyai-keys-<时间>.cms \
  --certificate recovery.pem --private-key recovery.key --output /secure/new-recovered-keys.json
```

加密私钥的口令由管理员在离线机器的受控编辑器中存入权限 `600` 的临时文件，再给恢复命令补 `--passphrase-file /secure/recovery-passphrase`；命令参数仅含文件路径，不含口令。输出为权限 `600` 的新JSON文件，拒绝覆盖已有文件；错误私钥或篡改包不生成明文输出。由授权管理员在密码管理器或受控编辑器中把 `keys.SESSION_SECRET`、`keys.CRYPTO_SECRET` 填回新机 `.env`，核对原值并按原配置恢复其他连接和凭据。禁止把JSON打印到终端、聊天或日志；完成后安全销毁临时口令和明文。恢复数据库后，验证一条已有加密配置可解密以及会话行为，再恢复业务。上线前须完成离线恢复演练并记录结果；代码中的合成演练不代表真实异地保管已落实。

`backup.sh` 启动时先通过 `flock`（默认锁文件 `/var/lock/adtyai-backup.lock`，可通过 `BACKUP_LOCK_FILE` 覆盖）防止并发重入，调用内部刷盘接口时带 `--connect-timeout 10 --max-time 60` 超时保护；随后从运行中的 API 读取数据库连接，用 PostgreSQL 的 `pg_dump --format=custom` 导出主库；配置了不同的 `LOG_SQL_DSN` 时，同一时间戳另存 `adtyai-logdb-<时间>.dump`。客户端主版本应能读取该库，升级主要版本时另建目录迁移，不能直接换镜像启动。日志连接为空、规范化后与主库同库，或经目标库 `pg_control_system()` 与 `current_database()` 确认指向同一物理数据库时，只导出一次；遇到 `service`、`servicefile`、`hostaddr` 或多主机 DSN 时，会自动跳过静态猜测并交由数据库实例权威判重。每份归档经 `pg_restore --list` 校验，再打包 `/opt/adtyai/data`（返佣收款码、打款凭证等上传文件）。全部成功才原子发布本次归档并同步到 `BACKUP_REMOTE`，**仅在异地 `rsync` 成功后才清理本机超过 `KEEP_DAYS`（默认 14 天）的三类旧归档**；任何导出、校验或异地同步失败都不清理本地历史备份，防止异地故障期间提前删空本机备份。

数据库密码经 libpq 分离，只通过 stdin 和容器内 `PGPASSWORD` 传递，避免进入命令参数或日志。宿主机必须有 `python3` 和 `libpq5`。应用 pgx 的 `search_path` 等服务器参数会转成 PostgreSQL `options`，已有 `options` 保留；仅忽略 pgx 的语句/描述缓存容量和查询执行模式，这些不适用于 `pg_dump`。`database` 别名和 `servicefile` 会转换为 libpq 的对应配置。客户端证书、service 文件使用已有只读挂载路径；脚本拒绝含 `sslpassword`、`krbspn` 或显式协议版本限制（`min_protocol_version`/`max_protocol_version`）的连接，不静默降低认证或协议要求。脚本不会保存 `.env`、数据库角色或 TLS 证书，这些须独立安全保管。

各库的在线转储分别是一致快照，不能据此认定跨库及上传文件处于同一业务时刻。需要精确恢复点时，先阻断新业务写入、支付回调和后台任务并排空在途请求，保持 API 存活供刷盘和读取配置；备份成功后再停止 API。多节点须逐节点排空及刷盘。日常在线备份仍应配合数据库持续归档和明确的恢复点目标。

- `BACKUP_REMOTE` 是另一台机器的 rsync 目标。服务器上 root 的 SSH 公钥要先加到那台机器的备份账号里。没设时本机备份照做，但退出码非 0，日志里会提示。
- 同步不带 `--delete`：本机的备份被删或被改坏时，那边的旧备份还在。那台机器自己定期清理旧文件。
- 可以用环境变量改：`BACKUP_DIR`、`KEEP_DAYS`、`DEPLOY_DIR`、`DATA_DIR`。

恢复（上线前演练一次，最好在另一台机器上）：

```bash
cd /opt/adtyai
sudo docker compose stop adtyai-api
sudo docker compose exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists --no-owner --exit-on-error' \
  </var/backups/adtyai/adtyai-db-<时间>.dump
# 配置了独立日志库时，必须在启动 API 前恢复同时间戳的日志归档，见下文。
sudo tar -xzf /var/backups/adtyai/adtyai-data-<时间>.tar.gz -C /opt/adtyai   # 解出 /opt/adtyai/data
```

上述主库命令用于 compose 默认主库。自定义主库或独立日志库须连接各自的新建空库，不能把两份 dump 恢复到同一个库，也不能把下面命令直接用于已有业务表的库。保留原库，另建空库恢复及核对，再在停写状态下切换连接。使用版本 18 的客户端，在 root 专属、权限 600 的 `/root/adty-restore.pg_service.conf` 配置 `[adty-main]` 和 `[adty-log]` 的目标 host、port、dbname、user、password、sslmode；该文件不进入仓库或日志。确认两个目标均为空后分别执行：

```bash
sudo env PGSERVICEFILE=/root/adty-restore.pg_service.conf \
  /usr/lib/postgresql/18/bin/pg_restore --dbname=service=adty-main --no-owner --exit-on-error \
  </var/backups/adtyai/adtyai-db-<时间>.dump
sudo env PGSERVICEFILE=/root/adty-restore.pg_service.conf \
  /usr/lib/postgresql/18/bin/pg_restore --dbname=service=adty-log --no-owner --exit-on-error \
  </var/backups/adtyai/adtyai-logdb-<时间>.dump
```

恢复完成后核对用户活余额（quota 加 quota_pending）、订单、账本、消费日志、审计事件及上传文件，确认 `/opt/adtyai/data` 与 `/opt/adtyai/logs` 目录及权限可由容器正常读写，再执行 `sudo docker compose start adtyai-api` 启动全部 API 节点。Redis 只保留兼容投影，恢复时应失效本应用相关缓存，不能清空共享 Redis。

在新机器上恢复时，先放好 `.env`（同样的 `SESSION_SECRET`、`CRYPTO_SECRET`、`POSTGRES_PASSWORD`），预建 `/opt/adtyai/data` 与 `/opt/adtyai/logs` 目录，`docker compose up -d postgres redis` 起好数据库，再按上面的步骤恢复。

## 10. 升级和回滚

生产编排为 API 设置了 `stop_grace_period: 150s`，覆盖默认 120 秒 HTTP 排空、15 秒后台停止及 5 秒审计收尾，并为最终刷盘留出余量。使用 `docker compose stop` 或重建容器时等待进程退出，不要用 `kill -9` 跳过收尾；若覆盖应用的 `SHUTDOWN_TIMEOUT_SECONDS`，须同时增加 Compose 的等待时间，并按下述流程在停机前确认刷盘成功。

多暂停原因升级也要求停止旧版本写进程并统一切换所有节点。新增可空 `settle_holds` JSONB 后，迁移将旧摘要归类，并补齐尚未复核收益和未结经营缺口；未知旧原因按人工原因保留。主节点在启动后台任务和 HTTP 前重检对账并保存升级完成标记，失败保持维护状态重试。新版本同步保存完整原因集合及一个兼容摘要，任一原因仍在就继续拦截正收益和资金出口；管理员界面按原因逐项复核解除，收益待核查只能走原收益复核流程，历史人工原因须 Root 填理由。解除一项不会自动清除其他项；已正式关站的尾账也遵守这些规则。不要让旧版本继续覆盖或清空摘要。

旧分组配置退役升级须先停止旧版本的配置写入。新主节点启动会保留 `TopupGroupRatio`、`GroupGroupRatio` 和 `group_ratio_setting.group_group_ratio` 的原始历史行，但不再加载、更新或在删组时回写。一次性迁移将两种名称及别名出现过的组 ID 固化到分组表：已有行（含软删除）保持原值；只供历史使用的缺失 ID 以软删除占位，防止以后重新分配。仍有现行引用的缺失组，必须在现行 `GroupRatio` 中有明确有效倍率才可建为活跃组，不能把旧倍率当作现行价格或默认补成 1。格式异常、过长 ID 或缺少现行倍率会使启动失败，事务整体回滚；保持维护状态，由 Root 对照历史配置及用户、密钥、渠道、站点引用核实后修正，再重试启动。完成标记与组行在同一事务提交，重复启动不重读旧配置。旧订单的倍率快照及按快照核款逻辑保留，不需要改写历史订单。

应用版本通过 `.env` 里的 sha 标签选择。涉及额度持久化差额和令牌缓存协议的首次升级，必须先完成下面的停写切换，再启动新标签：

1. 阻止新的模型请求和管理写入，将支付回调切到可重试的维护入口，暂停会写入金额的定时任务。等待所有节点的请求、流、异步结算和退款事务结束；不能只停止负载均衡转发后立即杀进程。
2. 在每个旧节点仍存活时，逐节点调用 `POST /api/adty/internal/flush-batch`，使用该部署的 `X-Adty-Flush-Token`，确认 HTTP 和 JSON 都成功；等在途工作清零后再次刷盘。旧版未提交的进程内差额不能由新程序自动找回。节点已经丢失而差额未确认落库时，先对账恢复，不能继续切换或宣称余额完整。
3. 维持停写并保留全部旧 API 节点存活，运行 `backup.sh` 备份数据库、单独配置的日志库以及上传目录；脚本仍需从 API 读取配置并执行刷盘。确认备份成功并记录旧标签和合成演练过的恢复步骤后，再停止全部旧应用节点，保留数据库和 Redis。所有节点必须一起切换；新旧金额或令牌缓存协议不支持滚动混跑。
4. 先以 `NODE_TYPE=master` 启动一个新节点完成前向迁移，分别检查主库和单独配置的日志库；slave 不执行这两类迁移。确认用户和令牌的 `quota_pending` 列为 bigint、非空、默认值为 0。迁移必须保留已提交的非零差额；启用 batch 的完整应用启动允许将差额按值精确一次折入原始额度，并保持活余额和令牌已用量一致，重复启动不能再次扣减。旧库额度列若来自 32 位结构，启动预检会拒绝，须先完成单独验证过的额度列迁移，不能跳过预检。迁移和刷盘出错时保持维护状态。
5. 所有节点统一到新标签后，检查用户活余额、令牌剩余/已用、账本和订单；确认没有待刷差额，再恢复定时任务、回调和业务写入。缓存失效只清理本应用的相关键，不能清空共享 Redis 实例。

**启用 SaleSmartly 的存量节点**请先按[在线客服升级步骤](live-chat.md#已有服务器如何升级)更新独立静态页，并在原 Compose 的 `services.adtyai-api.environment` 下增量合并 `ADTY_CHAT_ORIGIN: ${ADTY_CHAT_ORIGIN:-}`。保留服务器的其他设置。仅补环境映射可重建同版容器。从旧版升级时须切换镜像，先由新主节点在 PG18 安装分站品牌保护触发器 `adty_site_chat_brand_guard`。旧版不得处理品牌、客服或团队工单写入。逐节点核验版本及 `GET /api/adty/site` 的 `site_id` 和 `chat_origin`。触发器不能阻止旧 API 误读保留的 Tawk 标识；旧版会重新打开已关闭的客服时禁止回退。

以下是应用标签切换命令，不代替上述停写、排空、备份和账目核验：

```bash
cd /opt/adtyai
sudo ./backup.sh                                  # 升级前先备份
sudo sed -i 's|^ADTY_IMAGE=.*|ADTY_IMAGE=ghcr.io/adtyai1995/adtyai-api:sha-<新标签>|' .env
sudo docker compose pull adtyai-api
sudo docker compose up -d adtyai-api
sudo docker compose ps adtyai-api                 # 等到 healthy
```

- 回滚同样先停写、排空全部节点。新协议已经处理过业务时，不能直接启动不认识 `quota_pending` 的旧版本；先用新版本刷完差额并核对，再使用已在隔离环境验证过的兼容回滚方案。
- 新库已有写入后不能直接恢复升级前备份或切回旧数据卷，这会丢失新订单、余额和会话变更。数据库 17 → 18 使用独立新目录迁移，保留旧卷；应用迁移是前向迁移，不能仅凭“只加列”断言旧应用兼容。

### PostgreSQL 受控索引维护

新库启动时会随新表创建受管索引。旧表的受管索引缺失、定义不符或尚未有效就绪时，启动会中止，并提示受影响的表、索引及 `run maintain-indexes`。在维护窗口使用目标版本的二进制运行一次索引维护，完成后再启动新主节点。

本次渠道状态升级涉及 `idx_tasks_mj_unfinished`。旧索引筛选 `platform = 'midjourney'`，新定义按实际写入值 `platform = 'mj'` 筛选。已有旧定义的实例须在新版启动前执行下方维护命令。保留任务行及原平台值。回退前核对目标版本所需的索引定义，在隔离环境确认旧版可启动后再切换。

1. 核对 `SQL_DSN` 指向待升级主库。日志共用主库时留空 `LOG_SQL_DSN`，维护命令会一并处理主库内的日志索引。配置独立日志库时设置该变量，命令会先维护主库，再处理日志库。维护时两条连接都必须直连 PostgreSQL 18，不得经过 PgBouncer 等连接池代理（包括会话池和事务池）。维护会在同一数据库会话持有咨询锁，并在事务外执行并发建删索引；不要把命令包进外部事务。命令结束会关闭专用数据库连接，由 PostgreSQL 释放该会话的锁与设置。
2. 使用目标标签镜像及部署的数据库环境变量运行下列一次性命令。它只打开配置的数据库并维护受管索引，跳过 HTTP 服务、普通启动迁移和后台任务。该会话设置 `lock_timeout=5s` 和 `statement_timeout=30min`。两个限制分别用于等待锁和单条语句，线上耗时取决于实际数据和数据库负载。

   ```bash
   docker compose run --rm --no-deps adtyai-api maintain-indexes
   ```

3. 并发建索引失败或等待锁超时时，在新索引有效且就绪前会保留旧索引，业务行也会保留。命令会核验并尽力并发清除本次失败产生的无效候选；若同时报告清理失败，残留的无效唯一索引仍可能限制写入，须先按报出的候选名称核查处理。由运维核对对应的库、表和索引，排查占锁事务、唯一索引键重复值，以及 `adty_build_*` 候选的定义和有效状态。处理原因后重跑同一命令，已验证的候选可继续切换，匹配预期定义的无效候选可由命令清理重建。命令仅自动替换已登记的历史定义、预期定义的无效索引或有应用所有权标记的索引；遇到其他定义会保留并报错，由运维核对其实际定义、归属及业务依赖后再处置。两库都完成后，按正常流程启动并检查就绪状态。

## 11. 站长分站

分站有两种域名来源：平台子域名 `<子域名>.<分站根域名>`（默认根域名为 `adtyai-fz.top`），和站长自己的自定义域名。自定义域名本身又按用途分两种：`role=site` 承接页面、登录、充值和用量并拒绝模型调用（`/v1` 等返回 403），`role=base_url` 承接模型中转接口（`/v1`、`/v1beta`、`/mj`）及本站客户端页面与探活/元信息接口（不参与搜索引擎收录）；两类分站域名均禁止访问平台管理接口（返回 403），关站后 `role=base_url` 全部返回 403。两种都走同一台机器、同一个网关，网关按请求的 Host 查站点表识别是哪个站，Nginx 只要把 Host 原样传过去。

### Cloudflare 与分站 DNS

1. 平台默认分站根域名 `adtyai-fz.top` 托管于阿里云权威 DNS，配置泛解析 `*.adtyai-fz.top` CNAME 指向 `edge.adtyaicf.top`（开通后先补默认线路，激活后按用途补大陆线路，见第 12 节）。
2. 在 Cloudflare 的 `adtyaicf.top` Zone 上开启 Cloudflare for SaaS（SSL/TLS → 自定义主机名），建两条记录，都开小云朵：
   - 回源主机名 `origin.adtyaicf.top`，A 记录指向源站公网 IP。在「自定义主机名」页把它设为回源（fallback origin），状态要变成 active。
   - 默认 CNAME 接入目标 `edge.adtyaicf.top`，CNAME 到 `origin.adtyaicf.top`。平台分站域名与站长自定义域名默认线路均 CNAME 到它。
3. 后台「分站管理 → 设置」里核对/填好：Cloudflare API Token、Zone ID（对应 `adtyaicf.top`）、CNAME 目标（默认内置 `edge.adtyaicf.top`，开启「自定义域名」开关前必须具备以上三项），并按需配置 Account ID、回源主机名（默认内置 `origin.adtyaicf.top`）、阿里云 RAM AccessKey 与 Turnstile widget（id、site key、secret）。Token 要的权限：`adtyaicf.top` Zone 的 `SSL and Certificates Write`（启用大陆首页加速时补充 `Zone:DNS:Edit`），如需自动登记 Turnstile 再加账号的 `Turnstile Sites Write`。
4. Turnstile：第一个 widget 的域名列表里登记主站域名（`www.adtyai.com`、`api.adtyai.com`）和分站根域名（`adtyai-fz.top`，一个域名连带它的子域名一起授权，平台子域名不用逐个加）。自定义域名生效后，网关会自动登记进还有空位的 widget；免费版每个 widget 最多 10 个域名、每个账号最多 20 个 widget。

### 源服务器证书

主站域名和分站/回源域名各一张 Cloudflare Origin CA 证书：

- 主站：`adtyai.com`、`*.adtyai.com`，存成 `/etc/ssl/cloudflare-origin.pem` 和 `.key`（第 5 节）。
- 分站与回源：`adtyaicf.top`、`*.adtyaicf.top`、`adtyai-fz.top`、`*.adtyai-fz.top`，存成 `/etc/ssl/cloudflare-origin-sites.pem` 和 `.key`，私钥 `chmod 600`。

分站源服务器证书必须覆盖 Cloudflare 实际回源的 TLS SNI。按 SaaS 默认源站行为，Cloudflare 使用客户自定义主机名作为 Host 和 SNI。指定 Custom Origin 时默认使用其主机名作为 SNI，账号可用的覆盖规则也可能改变 SNI。若实测 SNI 为 `origin.adtyaicf.top`，上面的分站证书覆盖该 SNI。上线前核对实际配置及严格服务器证书校验。 [Cloudflare SaaS 回源 SNI](https://developers.cloudflare.com/cloudflare-for-platforms/cloudflare-for-saas/start/advanced-settings/custom-origin/#sni-rewrites)

### Nginx

`nginx.conf` 末尾的第二个 `server` 块接收主站以外的所有 Host，通过 `include /etc/nginx/nginx-proxy-common.inc;` 复用与主站完全一致的 HTTP/2、安全头、真实 IP、透传、超时、100m 请求体与 `CF-IPCountry` 转发规则。

- `server_name` 写成正则 `~.`，匹配任意 Host。nginx 里单写 `_` 只是一个匹配不到的名字，收不到请求。
- 代价：带任意 SNI 的握手都会拿到分站证书，不再被第一个 `server` 块的 `ssl_reject_handshake` 拒掉；不带 SNI（用 IP 直连）的照样拒。443 只对 Cloudflare 网段开放（第 5 节的 ufw 规则），所以可以接受。这个块必须在 ufw 规则生效之后再加载。
- `proxy_set_header Host $host` 不能改，网关靠它识别站点。
- 改完 `sudo nginx -t && sudo systemctl reload nginx`。

### 其他

- `SESSION_COOKIE_TRUSTED_URL` 不用加分站的地址：会话 cookie 本来就按 Host 写，同站请求放行。
- 分站 Logo 存在 `/data/uploads/site-assets`，在 `./data` 卷里，跟着 `backup.sh` 每天的 data 打包一起备份。
- 后台的服务器地址（ServerAddress）仍填主站地址：支付回调、支付跳转都走主站。
- **全站同域 `/docs/` 白标文档与分站外链覆盖**：
  - 源站 `adtyai-api` 已将 VitePress 白标文档源码直接纳入仓库 `docs-site/`（含精简白标运行时 `docs-site/docs/.vitepress/theme/brand.ts`、`docs-site/docs/.vitepress/theme/index.ts` 与配置 `docs-site/docs/.vitepress/config.mts`），并在 `Dockerfile` 中以 `base: '/docs/'` 自动构建至镜像内 `/app/docs`；主站与全部分站的 `/docs/` 无需单独文档域名或额外服务器，升级镜像即开箱可用。
  - 源站 `router/adty_docs.go` 按请求 `Host` 服务端缓存渲染白标文档并输出 `Vary: Host`：对分站严格拦截 `/docs/guides/partner*`、`/docs/zh-cn/guides/partner*` 与对应 `guides_partner*.js` 分包（返回 404），在服务端实时/缓存清洗并重写 HTML、页面 JS 分包与 `@localSearchIndex*.js` 搜索索引（移除合作文档并替换为分站品牌与域名，且响应为 `private` 缓存避免跨站污染）。页面加载时再同源请求 `/api/status` 同步实时支付方式、推广返佣规则、Logo 与 Favicon。
  - 源站托管（`router/adty_docs.go`、`service/adty_static_docs.go`）按「宿主机 `ADTY_DOCS_DIR`（默认 `/data/docs`，对应 `./data/docs`）优先热覆盖 → 为空自动回退镜像内置 `/app/docs`」解析；如需临时热更新文档无需重编镜像，可将构建产物直接放入 `./data/docs/`；若需关闭静态文档，将 `ADTY_DOCS_DIR` 设为 `off` 即可。
  - 站长可在「站点设置 → 品牌」（及后台分站详情）填写可选外部 `docs_url`（仅限 `https://`，且禁止指向平台域名）；填写后，该分站顶栏、首页与控制台的文档入口及直接访问 `/docs`、`/docs/` 均跳转至站长外链，留空则继续使用本站同域 `/docs/` 白标文档。

## 12. 中国大陆首页加速（自建香港边缘节点）

用于把各分站**首页/网站域名**的中国大陆访问流量路由到自建香港轻量 VPS（Nginx 反向代理 + 静态资源缓存），境外流量与全部 **API 域名**（`api-sN.adtyai-fz.top`、`api.adtyai.com` 及站长自定义 API 域名）仍保持走 Cloudflare。

### 路由与证书机制

- 阿里云解析分线路：`role=site` 平台网站域名处于 `pending` 时只写 `default -> edge.adtyaicf.top`（Cloudflare），并清理残留的托管 `internal` 记录。默认线路 HTTPS 探针通过且状态变为 `active` 后，下一轮同步才按配置写 `internal -> cn.adtyaicf.top`（大陆边缘加速目标）。`role=base_url` 平台 API 域名仅写 `default -> edge.adtyaicf.top`，不走边缘节点。
- 源站主节点进程内通过 ACME DNS-01（`*.acme.adtyaicf.top` 别名委托，复用 Cloudflare API Token）自动签发与续期泛域名证书（`*.adtyai-fz.top`）、可选主站网站域名证书（开启 `edge_main_site_enabled` 并填写 `edge_main_site_host` 如 `www.adtyai.com`，别名 `main.acme.adtyaicf.top`，支持可选 `edge_main_site_origin_sni` 覆盖回源 TLS SNI；裸域 `adtyai.com` 保留 Cloudflare 301 跳转至 `https://www.adtyai.com`，切勿配置 API 域名）及已配置 CNAME 委托的站长自定义网站域名证书；私钥用 `CRYPTO_SECRET` 加密存库（`adty_edge_certs`）。
- 香港节点 100% 无持久化状态（无 `certbot`、无本地证书持久卷），边缘节点配置模板、环境变量模板（`.env.example`）与同步程序统一由独立仓库 [`adtyai1995/adtyai-edge`](https://github.com/adtyai1995/adtyai-edge) 作为唯一真相源维护（`deploy/adty/edge/` 仅保留 `README.md` 与内核 BBR 参数 `sysctl-bbr.conf`）。生产环境统一锁定不可变标签 **`ghcr.io/adtyai1995/adtyai-edge:sha-<7位>`**（严禁 `:latest`）；容器启用 **`read_only: true`** 并执行**目录分离**：镜像内置只读资产（静态配置、入口包含文件、Origin CA PEM 等）存放于 **`/etc/nginx/adty-edge-ro`**，运行时配置同步目录独立挂载 **`tmpfs /run/adty-edge`**（严禁直接用 `tmpfs` 覆盖 `/etc/nginx/adty-edge`），**`/var/cache/nginx` 使用命名卷 `edge_cache`**（普通磁盘卷，可随时丢弃重建，严禁放 `tmpfs`），`/run` 与 `/tmp` 挂可写 `tmpfs`，并配合 `security_opt: [no-new-privileges:true]`、`cap_drop: [ALL]` 与最小权限 `cap_add: [NET_BIND_SERVICE, CHOWN, SETUID, SETGID]`。节点启动强校验 `ORIGIN_CONNECT_IP` 为合法公网 IP，每分钟拉取 `GET /api/adty/internal/edge/manifest`（带 `X-Adty-Edge-Token` 与 `ETag`/`If-None-Match`），写入运行时目录并生成 Nginx 配置，`nginx -t` 通过才热重载，失败自动回滚。

主站加速域名必须等于 `ServerAddress` 的规范化主机名，且不能占用分站或客服域名。换域时先把主站大陆线路切回 Cloudflare，确认生效后关闭主站加速，再修改网站地址、加速域名和验证委托。旧配置的冲突域名应从清单撤下，不会转给同名分站。

清单构建失败返回 `503 + success:false`，旧版可能返回 `200 + success:false`。纯错误体只在本地证书环境已确认且切换完成时保留原路由和证书等待重试。环境未知、切换未完成或上述错误体带有清单字段时撤除旧 TLS，修复后重新拉取完整清单。

### 步骤 A：Cloudflare 权限与初始 DNS

1. 复用后台已填的 Cloudflare API Token，在原 `SSL and Certificates: Edit` 基础上补充 `adtyaicf.top` Zone 的 **`Zone:DNS:Edit`** 权限。
2. 在阿里云解析的平台根域名 `adtyai-fz.top` 添加一次泛域名验证委托（**默认线路**）：
   - `_acme-challenge.adtyai-fz.top` `CNAME` `wild.acme.adtyaicf.top`
3. （可选，加速主站网站域名）在后台「中国大陆首页加速」勾选「启用主站网站域名加速」并填写 `edge_main_site_host`（默认 `www.adtyai.com`；若源站主站站点未使用 `origin.adtyaicf.top` 证书，可在「主站回源 SNI（可选）」填写 `www.adtyai.com`）。先在主站 DNS 默认线路添加 `_acme-challenge.www.adtyai.com` `CNAME` `main.acme.adtyaicf.top`，待状态卡片显示「证书已就绪」且通过步骤 D 正式证书和节点验收后，再将主站大陆线路 `www` `CNAME` 指向 `cn.adtyaicf.top`。裸域 `adtyai.com` 保留在 Cloudflare 代理下通过 Cloudflare Redirect Rules 做 301 跳转至 `https://www.adtyai.com`，同时保留 `api.adtyai.com` 的 Cloudflare 小云朵与 `MX` 邮箱，香港边缘节点保持纯无状态且不承接裸域转发。
4. 先核对后台「分站管理 → 域名设置 → 中国大陆首页加速」的大陆 CNAME 目标 `cn.adtyaicf.top`、ACME 验证别名后缀 `acme.adtyaicf.top`；服务端拒绝 `.invalid` / `.example` / `.test` / `.localhost` 等保留占位域。此时不要填写尚未上线的节点 IP 或把主站大陆线路切向香港。**保存节点 IP 会立即写入 DNS，并非仅登记配置**；须先完成步骤 B、C，再按步骤 D 接流量。步骤 A.3 的主站大陆 CNAME 也须等步骤 D 验收通过后再切换。

### 步骤 B：源站放行香港节点

1. 在源站 `/opt/adtyai/.env` 设置 `ADTY_EDGE_TOKEN`（`openssl rand -hex 32`）与 `ADTY_EDGE_ALLOW_IPS`（香港节点公网 IP/CIDR 白名单，英文逗号分隔），重建容器：`sudo docker compose up -d adtyai-api`。
2. 写入香港节点 IP 并运行 `update-edge-ips.sh`：

```bash
sudo mkdir -p /etc/adtyai
echo '<香港 VPS 公网 IPv4>' | sudo tee /etc/adtyai/edge-ips.txt >/dev/null
sudo /opt/adtyai/update-edge-ips.sh
```

`update-edge-ips.sh` 会生成 `/etc/nginx/adty-edge-ips.conf`（`set_real_ip_from`）与 `/etc/nginx/adty-edge-geo.conf`（基于 `$realip_remote_addr` 的直连 TCP 对端校验，用于 `/api/adty/internal/edge/manifest` 彻底拒绝经 Cloudflare 回源的请求），并调用 `ufw-cloudflare.sh` 用独立备注 `adtyai-edge` 放行 443，每周更新 Cloudflare 网段不会误删香港节点规则。

### 步骤 C：配置香港轻量 VPS（统一以 `adtyai-edge` 仓库为准）

1. 系统建议 Debian 12 / Ubuntu 24.04，安装 Docker Engine 与 Compose 插件，安全组与防火墙开放 22、80、443。
2. （可选）拷贝 `deploy/adty/edge/sysctl-bbr.conf` 到 `/etc/sysctl.d/99-adty-edge-bbr.conf` 并执行 `sudo sysctl --system` 开启 TCP BBR。
3. 按照独立仓库 [`adtyai1995/adtyai-edge`](https://github.com/adtyai1995/adtyai-edge) 的 `README.md` 直接拉取该仓库的 `compose.yaml` 与 `.env.example`（唯一真相源，内置 `read_only: true`、`/etc/nginx/adty-edge-ro` + `tmpfs /run/adty-edge` 目录分离与命名卷 `edge_cache:/var/cache/nginx`），填入 `ORIGIN_MANIFEST_URL`、`ORIGIN_CONNECT_IP` 与 `EDGE_TOKEN`，在 `.env` 中锁定不可变镜像标签 **`ghcr.io/adtyai1995/adtyai-edge:sha-<7位>`**，执行 `docker compose up -d` 并查看日志确认 `adty-edge-sync: updated`。

### 步骤 D：节点接入与正式／测试证书切换

1. 新节点先在源站白名单放行并启动容器，确认清单可达、配置通过 `nginx -t`；此时客户 DNS 仍保持 Cloudflare 路径。按独立 Edge 仓库的顺序，节点启动后再将其 IP 填入后台。
2. Let's Encrypt `staging` 只用于隔离联调，其证书不受普通浏览器信任。正式线路已经接流量时，不可直接勾选测试环境；先在维护窗口关闭加速或回切 Cloudflare，并确认 DNS 和客户访问已经走回 Cloudflare，再进行测试。测试过程不把客户 DNS 指向测试节点。
3. 联调后在源站选择 `production`。源站按 `(cert_name, environment)` 各自保留正式和测试材料；Edge 只使用清单标记的当前环境，切换会撤除旧环境 TLS，可能中断连接。等待目标正式证书 `ready`、清单环境为 `production`，再逐节点用指定 IP 与正确 SNI 验证实际 HTTPS 握手、证书链及源站探活。不能用测试证书 `ready`、旧缓存或另一环境的备份代替正式验收。
4. 全部检查通过后再保存一个或多个已就绪节点 IPv4（每行一个，保存自动同步大陆目标 DNS），按需启用每分钟探活及自动故障切换。主站或站长自定义网站域名的大陆 CNAME 也在证书及节点验收后切换；API 域名继续走 Cloudflare。
5. 目标材料或节点验证失败时保持 Cloudflare 路径。切回正式环境应在源站恢复 `production`，让 Edge 重新拉取并验证该环境有效材料，再恢复香港线路；不得手工恢复旧环境运行目录。跨环境失败后的拒绝握手或停机须先修复清单／配置原因并重启恢复，不能为临时可用而混用证书。

### 步骤 E：故障回切与回滚

- **一键回切 Cloudflare**：在后台「中国大陆首页加速 → 大陆解析与故障切换」点击「一键回切 Cloudflare」，系统会将 `cn.adtyaicf.top` 在 Cloudflare DNS 安全切换为指向回源主机名（优先 `fallback_origin` 即 `origin.adtyaicf.top`，缺省回退 `cname_target` 即 `edge.adtyaicf.top`）的橙云 `CNAME` 记录（`proxied=true`，TTL 自动；采用安全变更步骤防中间解析空白，且先调 Cloudflare 成功再写库防脑裂），使分站与主站非 SaaS 域名的大陆首页流量立即绕过故障香港节点直走 Cloudflare 回源。**若缺失合法的 `fallback_origin` 与 `cname_target` 回源目标，系统直接拒绝切换、保持现态并触发高优告警，绝不退化生成指向已宕机香港节点 IP 的橙云 A 记录**。恢复后再点击「切回香港边缘节点」，系统安全还原全部已配置香港节点 IP 的灰云直连 `A` 记录（TTL 60 秒）。
- **多节点负载分担、自动摘除与自动恢复**：在源站 `/etc/adtyai/edge-ips.txt` 每行写入一台香港 VPS 公网 IPv4 并执行 `update-edge-ips.sh`，在后台「边缘节点 IPv4 地址（每行一个）」填入对应 IP 列表即可自动维护多条灰云 A 记录轮询。同时开启「源站每分钟健康探活」与「自动摘除故障节点与全挂回切」后，单节点连续 3 次探活失败会自动从 DNS 摘除，全部节点均故障时自动将 `cn.adtyaicf.top` 回切为 Cloudflare 橙云 `CNAME` 兜底（且不会覆盖管理员的手动回切锁定状态）；故障节点连续 2 次探活成功后会自动恢复加回 DNS（全挂回切场景下同样需等待健康节点恢复后自动切回，且仍尊重管理员手动回切锁定）。
- **彻底下线边缘节点**：先切回 Cloudflare 或清空大陆加速目标并关闭「启用中国大陆首页加速」；再清空源站 `/etc/adtyai/edge-ips.txt` 并执行 `sudo /opt/adtyai/update-edge-ips.sh` 即可收回源站 443 白名单。

