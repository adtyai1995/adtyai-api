package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	codexOAuthClientID        = "app_EMoamEEZ73f0CkXaXp7hrann"
	defaultCodexOAuthTokenURL = "https://auth.openai.com/oauth/token"
	codexJWTClaimPath         = "https://api.openai.com/auth"
	defaultHTTPTimeout        = 20 * time.Second
)

var (
	codexOAuthTokenURL   = defaultCodexOAuthTokenURL
	codexOAuthTokenURLMu sync.Mutex
)

// SetCodexOAuthTokenURLForTest 把刷新令牌的地址换成测试服务。返回的函数恢复原地址。
func SetCodexOAuthTokenURLForTest(tokenURL string) func() {
	codexOAuthTokenURLMu.Lock()
	previous := codexOAuthTokenURL
	codexOAuthTokenURL = tokenURL
	codexOAuthTokenURLMu.Unlock()
	return func() {
		codexOAuthTokenURLMu.Lock()
		codexOAuthTokenURL = previous
		codexOAuthTokenURLMu.Unlock()
	}
}

func currentCodexOAuthTokenURL() string {
	codexOAuthTokenURLMu.Lock()
	defer codexOAuthTokenURLMu.Unlock()
	return codexOAuthTokenURL
}

type CodexOAuthTokenResult struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}

func RefreshCodexOAuthToken(ctx context.Context, refreshToken string) (*CodexOAuthTokenResult, error) {
	return RefreshCodexOAuthTokenWithProxy(ctx, refreshToken, "")
}

func RefreshCodexOAuthTokenWithProxy(ctx context.Context, refreshToken string, proxyURL string) (*CodexOAuthTokenResult, error) {
	client, cleanup, err := getCodexOAuthHTTPClient(proxyURL)
	if err != nil {
		return nil, err
	}
	if cleanup != nil {
		defer cleanup()
	}
	return refreshCodexOAuthToken(ctx, client, currentCodexOAuthTokenURL(), codexOAuthClientID, refreshToken)
}

func refreshCodexOAuthToken(
	ctx context.Context,
	client *http.Client,
	tokenURL string,
	clientID string,
	refreshToken string,
) (*CodexOAuthTokenResult, error) {
	rt := strings.TrimSpace(refreshToken)
	if rt == "" {
		return nil, errors.New("empty refresh_token")
	}

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", rt)
	form.Set("client_id", clientID)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, common.SanitizeOutboundError(err, rt)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("codex oauth refresh failed: status=%d", resp.StatusCode)
	}

	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}

	if err := common.DecodeJson(io.LimitReader(resp.Body, 1<<20), &payload); err != nil {
		return nil, err
	}

	if strings.TrimSpace(payload.AccessToken) == "" || strings.TrimSpace(payload.RefreshToken) == "" || payload.ExpiresIn <= 0 {
		return nil, errors.New("codex oauth refresh response missing fields")
	}

	return &CodexOAuthTokenResult{
		AccessToken:  strings.TrimSpace(payload.AccessToken),
		RefreshToken: strings.TrimSpace(payload.RefreshToken),
		ExpiresAt:    time.Now().Add(time.Duration(payload.ExpiresIn) * time.Second),
	}, nil
}

func getCodexOAuthHTTPClient(proxyURL string) (*http.Client, func(), error) {
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL == "" {
		return NewVerifiedDirectNoRedirectHTTPClient(defaultHTTPTimeout), nil, nil
	}
	baseClient, err := GetHttpClientWithProxy(proxyURL)
	if err != nil {
		return nil, nil, err
	}
	if baseClient == nil {
		return NewVerifiedDirectNoRedirectHTTPClient(defaultHTTPTimeout), nil, nil
	}
	verifiedTransport, err := cloneAdtyVerifiedPaymentTransport(baseClient.Transport)
	if err != nil {
		return nil, nil, err
	}
	clientCopy := *baseClient
	clientCopy.Transport = verifiedTransport
	clientCopy.Timeout = defaultHTTPTimeout
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &clientCopy, verifiedTransport.CloseIdleConnections, nil
}

func ExtractCodexAccountIDFromJWT(token string) (string, bool) {
	claims, ok := decodeJWTClaims(token)
	if !ok {
		return "", false
	}
	raw, ok := claims[codexJWTClaimPath]
	if !ok {
		return "", false
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return "", false
	}
	v, ok := obj["chatgpt_account_id"]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	return s, true
}

func ExtractEmailFromJWT(token string) (string, bool) {
	claims, ok := decodeJWTClaims(token)
	if !ok {
		return "", false
	}
	v, ok := claims["email"]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	return s, true
}

func decodeJWTClaims(token string) (map[string]any, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, false
	}
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	var claims map[string]any
	if err := common.Unmarshal(payloadRaw, &claims); err != nil {
		return nil, false
	}
	return claims, true
}
