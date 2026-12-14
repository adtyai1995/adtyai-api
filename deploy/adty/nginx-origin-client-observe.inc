# Request a client certificate. Requests without one can still proceed.
# Verify in OpenSSL so an origin SNI different from the HTTP Host does not trigger Nginx HTTP 421.
ssl_verify_client off;
ssl_verify_depth 3;
ssl_conf_command VerifyCAFile /etc/nginx/adty-origin-client-ca.pem;
ssl_conf_command ClientCAFile /etc/nginx/adty-origin-client-ca.pem;
ssl_conf_command VerifyMode Request;
ssl_session_cache off;
# Nginx's OpenSSL callback records errors and lets the request reach this guard.
if ($ssl_client_verify !~ "^(?:SUCCESS|NONE)$") {
    return 403;
}
