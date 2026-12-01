package jsplugin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Calcium-Ion/moejs"
	"github.com/QuantumNous/new-api/common"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	maxUtilInputBytes           = 4 << 20
	maxVolcSignURLBytes         = 64 << 10
	maxVolcSignHeaders          = 64
	maxVolcSignHeaderNameBytes  = 256
	maxVolcSignHeaderValueBytes = 8 * 1024
	maxConsoleLogBytes          = 8 * 1024
)

type volcSignRequest struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	Body      string            `json:"body"`
	AccessKey string            `json:"accessKey"`
	SecretKey string            `json:"secretKey"`
	Region    string            `json:"region"`
	Service   string            `json:"service"`
	Timestamp int64             `json:"timestamp"`
}

// injectGlobals installs utils and console. currentCall returns the hook call
// running on runtime, or nil outside one; utils.fetch reads its fetcher and
// budget there, so no request data lives in the runtime's globals.
func injectGlobals(runtime *moejs.Runtime, identity func() string, now func() time.Time, logOutput func(string), currentCall func() *runtimeCall) error {
	utils := map[string]any{
		"fetch": runtime.Function("fetch", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			call := currentCall()
			if call == nil {
				return moejs.Undefined(), fmt.Errorf("utils.fetch is not available outside hooks")
			}
			return call.fetch(r, moejs.Arg(args, 0))
		}),
		"hasCapability": runtime.Function("hasCapability", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			name, err := stringValue(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.Bool(HasCapability(name)), nil
		}),
		"json": map[string]any{
			"clone": runtime.Function("clone", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
				if moejs.Arg(args, 0).IsUndefined() {
					return moejs.Undefined(), r.TypeError("json.clone requires a JSON value")
				}
				cloneCtx := context.Background()
				if call := currentCall(); call != nil && call.ctx != nil {
					cloneCtx = call.ctx
				}
				budget := &jsonStateBudget{ctx: cloneCtx, bytes: MaxJSONToolBytes, nodes: maxJSONToolNodes, realm: r}
				value, err := newJSONStateNode(moejs.Arg(args, 0), 0, budget)
				if err != nil {
					var exception *moejs.Exception
					var interrupted *moejs.InterruptedError
					if errors.As(err, &exception) || errors.As(err, &interrupted) {
						return moejs.Undefined(), err
					}
					return moejs.Undefined(), r.TypeError("json.clone: %s", err)
				}
				return value.jsValue(r)
			}),
		},
		"protocol": protocolHelpers(runtime),
		"unixNow": runtime.Function("unixNow", 0, func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
			return moejs.Int(now().Unix()), nil
		}),
		"jwtSignHS256": runtime.Function("jwtSignHS256", 2, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			var claims map[string]any
			if argument := moejs.Arg(args, 0); !argument.IsNullish() {
				exported, err := boundedRealmToGo(r, argument, jwtClaimsDecodeOptions)
				if err != nil {
					var exception *moejs.Exception
					var interrupted *moejs.InterruptedError
					if errors.As(err, &exception) || errors.As(err, &interrupted) {
						return moejs.Undefined(), err
					}
					return moejs.Undefined(), r.TypeError("jwtSignHS256 claims invalid: %s", err)
				}
				var ok bool
				if claims, ok = exported.(map[string]any); !ok {
					return moejs.Undefined(), r.TypeError("jwtSignHS256 claims must be an object")
				}
				encodedClaims, err := common.Marshal(claims)
				if err != nil {
					return moejs.Undefined(), err
				}
				if len(encodedClaims) > maxUtilInputBytes {
					return moejs.Undefined(), r.TypeError("jwtSignHS256 claims exceed %d bytes", maxUtilInputBytes)
				}
			}
			secret, err := stringValue(r, moejs.Arg(args, 1))
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(secret) > maxUtilInputBytes {
				return moejs.Undefined(), r.TypeError("jwtSignHS256 secret exceeds %d bytes", maxUtilInputBytes)
			}
			token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims(claims)).SignedString([]byte(secret))
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(token), nil
		}),
		"hmacSHA256": runtime.Function("hmacSHA256", 2, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			message, err := stringValue(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(message) > maxUtilInputBytes {
				return moejs.Undefined(), r.TypeError("hmacSHA256 message exceeds %d bytes", maxUtilInputBytes)
			}
			secret, err := stringValue(r, moejs.Arg(args, 1))
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(secret) > maxUtilInputBytes {
				return moejs.Undefined(), r.TypeError("hmacSHA256 secret exceeds %d bytes", maxUtilInputBytes)
			}
			mac := hmac.New(sha256.New, []byte(secret))
			_, _ = mac.Write([]byte(message))
			return moejs.String(hex.EncodeToString(mac.Sum(nil))), nil
		}),
		"base64": runtime.Function("base64", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			value, err := stringValue(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(value) > maxUtilInputBytes {
				return moejs.Undefined(), r.TypeError("base64 input exceeds %d bytes", maxUtilInputBytes)
			}
			return moejs.String(base64.StdEncoding.EncodeToString([]byte(value))), nil
		}),
		"base64URL": runtime.Function("base64URL", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			value, err := stringValue(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(value) > maxUtilInputBytes {
				return moejs.Undefined(), r.TypeError("base64URL input exceeds %d bytes", maxUtilInputBytes)
			}
			return moejs.String(base64.RawURLEncoding.EncodeToString([]byte(value))), nil
		}),
		"base64URLDecode": runtime.Function("base64URLDecode", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			value, err := stringValue(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(value) > maxUtilInputBytes {
				return moejs.Undefined(), r.TypeError("base64URLDecode input exceeds %d bytes", maxUtilInputBytes)
			}
			decoded, err := base64.RawURLEncoding.DecodeString(value)
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(string(decoded)), nil
		}),
		"uuid": runtime.Function("uuid", 0, func(*moejs.Realm, moejs.Value, []moejs.Value) (moejs.Value, error) {
			return moejs.String(uuid.NewString()), nil
		}),
		"volcSignV4": runtime.Function("volcSignV4", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			// Fields are read by their Go names, as plugins have always
			// passed them.
			var request volcSignRequest
			argument := moejs.Arg(args, 0)
			if !argument.IsNullish() && !argument.IsObject() {
				return moejs.Undefined(), r.TypeError("volcSignV4 request must be an object")
			}
			if argument.IsObject() {
				object := argument.AsObject()
				getPropWithFallback := func(camel, pascal string) (moejs.Value, error) {
					value, err := object.GetProp(r, r.KeyFromGoString(camel))
					if err != nil {
						return moejs.Undefined(), err
					}
					if !value.IsNullish() {
						return value, nil
					}
					return object.GetProp(r, r.KeyFromGoString(pascal))
				}
				fields := []struct {
					camel  string
					pascal string
					target *string
					limit  int
				}{
					{"method", "Method", &request.Method, maxVolcSignHeaderNameBytes},
					{"url", "URL", &request.URL, maxVolcSignURLBytes},
					{"body", "Body", &request.Body, maxUtilInputBytes},
					{"accessKey", "AccessKey", &request.AccessKey, maxVolcSignHeaderValueBytes},
					{"secretKey", "SecretKey", &request.SecretKey, maxVolcSignHeaderValueBytes},
					{"region", "Region", &request.Region, maxVolcSignHeaderNameBytes},
					{"service", "Service", &request.Service, maxVolcSignHeaderNameBytes},
				}
				for _, field := range fields {
					value, err := getPropWithFallback(field.camel, field.pascal)
					if err != nil {
						return moejs.Undefined(), err
					}
					if *field.target, err = stringValue(r, value); err != nil {
						return moejs.Undefined(), err
					}
					if len(*field.target) > field.limit {
						return moejs.Undefined(), r.TypeError("volcSignV4 %s exceeds %d bytes", field.camel, field.limit)
					}
				}
				headers, err := getPropWithFallback("headers", "Headers")
				if err != nil {
					return moejs.Undefined(), err
				}
				if headers.IsObject() {
					keys, err := r.EnumerableOwnKeys(headers.AsObject())
					if err != nil {
						return moejs.Undefined(), err
					}
					if len(keys) > maxVolcSignHeaders {
						return moejs.Undefined(), r.TypeError("volcSignV4 allows at most %d headers", maxVolcSignHeaders)
					}
					request.Headers = make(map[string]string, len(keys))
					for _, key := range keys {
						headerName := key.GoString()
						if len(headerName) > maxVolcSignHeaderNameBytes {
							return moejs.Undefined(), r.TypeError("volcSignV4 header name exceeds %d bytes", maxVolcSignHeaderNameBytes)
						}
						value, err := headers.AsObject().GetProp(r, key)
						if err != nil {
							return moejs.Undefined(), err
						}
						headerValue, err := stringValue(r, value)
						if err != nil {
							return moejs.Undefined(), err
						}
						if len(headerValue) > maxVolcSignHeaderValueBytes {
							return moejs.Undefined(), r.TypeError("volcSignV4 header value exceeds %d bytes", maxVolcSignHeaderValueBytes)
						}
						request.Headers[headerName] = headerValue
					}
				}
				timestamp, err := getPropWithFallback("timestamp", "Timestamp")
				if err != nil {
					return moejs.Undefined(), err
				}
				if !timestamp.IsNullish() {
					seconds, err := r.ToNumber(timestamp)
					if err != nil {
						return moejs.Undefined(), err
					}
					if !math.IsNaN(seconds) && !math.IsInf(seconds, 0) {
						request.Timestamp = int64(seconds)
					}
				}
			}
			signed, err := signVolcV4(request, now)
			if err != nil {
				return moejs.Undefined(), err
			}
			return r.FromGo(signed)
		}),
	}
	if err := runtime.SetGlobal("utils", utils); err != nil {
		return err
	}
	return runtime.SetGlobal("console", map[string]any{
		"log": runtime.Function("log", 0, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			if logOutput == nil {
				return moejs.Undefined(), nil
			}
			prefix := identity()
			var b strings.Builder
			b.WriteString(prefix)
			truncated := false
			for _, argument := range args {
				if b.Len() >= maxConsoleLogBytes {
					truncated = true
					break
				}
				var part string
				if argument.IsSymbol() {
					part = argument.String()
				} else {
					text, err := r.ToString(argument)
					if err != nil {
						return moejs.Undefined(), err
					}
					part = text.GoString()
				}
				remaining := maxConsoleLogBytes - b.Len()
				if remaining <= 1 {
					truncated = true
					break
				}
				b.WriteByte(' ')
				remaining--
				if len(part) > remaining {
					b.WriteString(truncateUTF8Bytes(part, remaining))
					truncated = true
					break
				}
				b.WriteString(part)
			}
			message := b.String()
			if truncated {
				const ellipsis = "..."
				if len(message)+len(ellipsis) > maxConsoleLogBytes {
					message = truncateUTF8Bytes(message, max(maxConsoleLogBytes-len(ellipsis), 0))
				}
				message += ellipsis
			}
			logOutput(message)
			return moejs.Undefined(), nil
		}),
	})
}

func truncateUTF8Bytes(s string, limit int) string {
	if limit <= 0 || s == "" {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// stringValue reads a host function's string parameter: undefined and null
// read as "", other values as JavaScript's String(value).
func stringValue(r *moejs.Realm, value moejs.Value) (string, error) {
	if value.IsNullish() {
		return "", nil
	}
	if value.IsString() {
		return value.AsString().GoString(), nil
	}
	text, err := r.ToString(value)
	if err != nil {
		return "", err
	}
	return text.GoString(), nil
}

func signVolcV4(request volcSignRequest, now func() time.Time) (map[string]string, error) {
	parsedURL, err := url.Parse(request.URL)
	if err != nil || parsedURL.Host == "" {
		return nil, fmt.Errorf("invalid Volcengine signing URL")
	}
	region := request.Region
	if region == "" {
		region = "cn-north-1"
	}
	service := request.Service
	if service == "" {
		service = "cv"
	}
	timestamp := now().UTC()
	if request.Timestamp != 0 {
		timestamp = time.Unix(request.Timestamp, 0).UTC()
	}
	xDate := timestamp.Format("20060102T150405Z")
	shortDate := timestamp.Format("20060102")
	bodyHash := sha256.Sum256([]byte(request.Body))
	requestPath := parsedURL.EscapedPath()
	if requestPath == "" {
		requestPath = "/"
	}

	headers := make(map[string]string, len(request.Headers)+3)
	for name, value := range request.Headers {
		headers[strings.ToLower(name)] = strings.TrimSpace(value)
	}
	headers["host"] = parsedURL.Host
	headers["x-date"] = xDate
	headers["x-content-sha256"] = hex.EncodeToString(bodyHash[:])
	keys := make([]string, 0, len(headers))
	for name := range headers {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	var canonicalHeaders strings.Builder
	for _, name := range keys {
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(headers[name])
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(keys, ";")
	canonicalRequest := strings.Join([]string{
		strings.ToUpper(request.Method), requestPath, parsedURL.Query().Encode(),
		canonicalHeaders.String(), signedHeaders, hex.EncodeToString(bodyHash[:]),
	}, "\n")
	canonicalHash := sha256.Sum256([]byte(canonicalRequest))
	scope := fmt.Sprintf("%s/%s/%s/request", shortDate, region, service)
	stringToSign := fmt.Sprintf("HMAC-SHA256\n%s\n%s\n%s", xDate, scope, hex.EncodeToString(canonicalHash[:]))
	sign := func(key []byte, value string) []byte {
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write([]byte(value))
		return mac.Sum(nil)
	}
	signingKey := sign(sign(sign([]byte(request.SecretKey), shortDate), region), service)
	signingKey = sign(signingKey, "request")
	signature := hex.EncodeToString(sign(signingKey, stringToSign))
	return map[string]string{
		"Authorization":    fmt.Sprintf("HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", request.AccessKey, scope, signedHeaders, signature),
		"X-Date":           xDate,
		"X-Content-Sha256": hex.EncodeToString(bodyHash[:]),
	}, nil
}
