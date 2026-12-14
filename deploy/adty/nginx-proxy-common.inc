# ADTY AI 源站 Nginx 公共反代与安全头片段，放到 /etc/nginx/nginx-proxy-common.inc（由 /etc/nginx/conf.d/adtyai.conf 引入）。
# 请勿以 .conf 结尾放到 /etc/nginx/conf.d/ 下，避免被 http 块自动加载。
# http2 on 指令需要 Nginx 1.25.1 及以上版本。
http2 on;
access_log /var/log/nginx/access.log adty_safe;
ssl_protocols TLSv1.2 TLSv1.3;
include /etc/nginx/adty-origin-client-tls.conf;

# 默认 1m，长上下文和图片请求会被拒（413）。Cloudflare 免费版和专业版单个请求上限 100 MB。
client_max_body_size 100m;
add_header X-Content-Type-Options nosniff always;
add_header X-Frame-Options DENY always;
add_header Referrer-Policy $adty_referrer_policy always;
add_header Strict-Transport-Security "max-age=31536000" always;
add_header Content-Security-Policy "frame-ancestors 'none'" always;

location = /api/adty/internal/edge/manifest {
    # 仅放行真实 TCP 对端命中 /etc/nginx/adty-edge-geo.conf 的直连香港边缘节点，彻底拒绝经 Cloudflare 回源的请求。
    if ($adty_edge_direct_peer = 0) {
        return 403;
    }
    proxy_pass http://adty_backend;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $realip_remote_addr;
    proxy_set_header X-Forwarded-For $realip_remote_addr;
    proxy_set_header X-Forwarded-Proto https;
}

location ^~ /api/adty/internal/ {
    return 404;
}

location / {
    proxy_pass http://adty_backend;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    # $remote_addr 已经被 real_ip 换成访客的真实 IP
    proxy_set_header X-Real-IP $remote_addr;
    # 覆盖而不是追加，客户端伪造的 X-Forwarded-For 传不进去
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_set_header X-Forwarded-Proto https;
    # 访客所在国家（Cloudflare 填，Nginx 默认也会透传）
    proxy_set_header CF-IPCountry $http_cf_ipcountry;
    # WebSocket 升级与普通请求 keepalive 复用（见 nginx.conf 的 $connection_upgrade 映射）
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    # 流式输出不攒包；读写超时对齐后端 RELAY_RESPONSE_HEADER_TIMEOUT 默认值 1800s
    proxy_buffering off;
    proxy_read_timeout 1800s;
    proxy_send_timeout 1800s;
}
