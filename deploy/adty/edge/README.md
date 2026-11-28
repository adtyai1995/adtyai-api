# 中国大陆首页加速（香港边缘节点）

本目录不再重复维护边缘节点的 Nginx 模板、同步脚本与 systemd 单元，避免与独立边缘仓库产生配置漂移。

**唯一真相源与容器镜像**：

- 代码仓库：[adtyai1995/adtyai-edge](https://github.com/adtyai1995/adtyai-edge)
- 公开镜像：`ghcr.io/adtyai1995/adtyai-edge`（生产部署请固定不可变 `sha-<7位>` 或明确版本号标签，勿使用 `:latest`）

## 本目录保留文件

| 文件 | 用途 |
| --- | --- |
| `sysctl-bbr.conf` | 香港边缘宿主机内核 TCP BBR 与队列优化参数（拷贝至 `/etc/sysctl.d/99-adty-edge-bbr.conf` 后执行 `sudo sysctl --system`） |
| `edge.env.example` | 边缘节点环境变量参考模板（与 `adtyai-edge` 仓库 `.env.example` 保持一致） |

## 源站侧配套步骤

1. 在源站 `/opt/adtyai/.env` 配置 `ADTY_EDGE_TOKEN` 与 `ADTY_EDGE_ALLOW_IPS`（香港边缘节点公网 IP/CIDR 白名单）并重启 `adtyai-api`。
2. 在源站将香港节点公网 IPv4 写入 `/etc/adtyai/edge-ips.txt` 并执行 `sudo /opt/adtyai/update-edge-ips.sh`，刷新源站 Nginx `set_real_ip_from`、`/api/adty/internal/edge/manifest` 访问白名单及 UFW `adtyai-edge` 规则。
3. 在香港边缘 VPS 按 [`adtyai-edge` README](https://github.com/adtyai1995/adtyai-edge) 使用 Docker Compose 部署并启动。
4. 完整架构、DNS 分线路配置与故障回切流程见 `docs/adty/deploy.md` 第 12 节。
