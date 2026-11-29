package middleware

import (
	"bytes"
	"context"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// auditResponseWriter 包装 gin.ResponseWriter，捕获响应状态码并将响应体复制一份到
// 有限大小的缓冲区，用于判断业务是否成功（解析响应 JSON 的 success 字段）。
// 缓冲区有上限，避免大响应（如密钥导出）占用过多内存；超出上限则不再缓存，
// 此时仅依据 HTTP 状态码判断成败。
type auditResponseWriter struct {
	gin.ResponseWriter
	body    *bytes.Buffer
	maxSize int
}

func (w *auditResponseWriter) Write(b []byte) (int, error) {
	if w.body.Len() < w.maxSize {
		remain := w.maxSize - w.body.Len()
		if remain >= len(b) {
			w.body.Write(b)
		} else {
			w.body.Write(b[:remain])
		}
	}
	return w.ResponseWriter.Write(b)
}

func (w *auditResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// auditRouteActions 将「METHOD + 路由模板」映射为语言无关的操作标识 action。
// 这些是未被 handler 手动埋点的写操作，由中间件兜底记录；前端依据 action 用 i18n 本地化展示。
// 未命中的写操作回退为 action="generic"，前端展示 "METHOD route"。
var auditRouteActions = map[string]string{
	"POST /api/adty/admin/topup/:trade_no/query": "adty.topup.query",

	// 系统设置（root）
	"POST /api/option/rest_model_ratio":         "option.reset_ratio",
	"DELETE /api/option/channel_affinity_cache": "option.clear_affinity_cache",

	// 性能/缓存（root）
	"DELETE /api/performance/disk_cache": "performance.clear_disk_cache",
	"POST /api/performance/gc":           "performance.gc",
	"DELETE /api/performance/logs":       "performance.clear_logs",

	// 预填组
	"POST /api/prefill_group/":      "prefill_group.create",
	"PUT /api/prefill_group/":       "prefill_group.update",
	"DELETE /api/prefill_group/:id": "prefill_group.delete",

	// 供应商
	"POST /api/vendors/":      "vendor.create",
	"PUT /api/vendors/":       "vendor.update",
	"DELETE /api/vendors/:id": "vendor.delete",

	// 模型元数据
	"POST /api/models/":              "model.create",
	"PUT /api/models/":               "model.update",
	"DELETE /api/models/:id":         "model.delete",
	"POST /api/models/sync_upstream": "model.sync_upstream",

	// 日志
	"POST /api/system-task/log-cleanup": "log.cleanup_start",
}

const adminAuditActiveContextKey = "admin_audit_active"

// beginAdminAudit 在管理/root 写操作进入 handler 前包装 ResponseWriter，
// 以便事后解析响应判断业务是否成功。仅对写方法（POST/PUT/PATCH/DELETE）生效；
// 只读请求或外层鉴权已开启审计包装时返回 nil，调用方据此跳过事后兜底记录。
//
// 该函数由 authHelper 在鉴权通过、c.Next() 之前调用：因为任何管理/root 接口都
// 必然经过 AdminAuth/RootAuth，将审计兜底内聚到鉴权链路即可保证「新增接口自动留痕」，
// 无需在路由上再单独挂一层审计中间件（避免漏挂）。
func beginAdminAudit(c *gin.Context) *auditResponseWriter {
	method := c.Request.Method
	if method != "POST" && method != "PUT" && method != "PATCH" && method != "DELETE" {
		return nil
	}
	if c.GetBool(adminAuditActiveContextKey) {
		return nil
	}
	c.Set(adminAuditActiveContextKey, true)
	writer := &auditResponseWriter{
		ResponseWriter: c.Writer,
		body:           bytes.NewBuffer(nil),
		maxSize:        64 * 1024,
	}
	c.Writer = writer
	return writer
}

// finishAdminAudit 在 c.Next() 之后对管理/高危写操作做兜底审计记录。
// 若 handler 内已手动埋点（设置 ContextKeyAuditLogged），则跳过，避免重复。
func finishAdminAudit(c *gin.Context, writer *auditResponseWriter) {
	if writer == nil {
		return
	}
	method := c.Request.Method

	// handler 已手动记录更精细的审计日志，跳过兜底。
	if common.GetContextKeyBool(c, constant.ContextKeyAuditLogged) {
		return
	}

	operatorId := c.GetInt("id")
	operatorName := c.GetString("username")
	operatorRole := c.GetInt("role")
	ip := c.ClientIP()
	status := writer.Status()
	success := auditResponseSuccess(status, writer.body.Bytes())

	route := c.FullPath()
	action := auditRouteActions[method+" "+route]
	if action == "" {
		action = "generic"
	}

	routeParams := map[string]string{}
	for _, p := range c.Params {
		routeParams[p.Key] = p.Value
	}

	// op.params 为语言无关参数，供前端 i18n 渲染；generic 时携带 method/route。
	opParams := map[string]any{}
	if action == "generic" {
		opParams["method"] = method
		opParams["route"] = route
	} else if action == "adty.topup.query" && routeParams["trade_no"] != "" {
		opParams["trade_no"] = routeParams["trade_no"]
	}

	// content 为英文兜底文本（供导出等非本地化消费者使用）。
	content := method + " " + route

	adminInfo := &model.AuditAdminInfo{
		AdminID:       operatorId,
		AdminUsername: operatorName,
		AdminRole:     operatorRole,
		AuthMethod:    auditAuthMethod(c),
	}
	auditInfo := &model.AuditRequestInfo{
		Method:  method,
		Route:   route,
		Path:    route,
		Status:  status,
		Success: success,
		Params:  routeParams,
	}

	model.RecordOperationAuditLog(operatorId, operatorRole, content, ip, action, opParams, adminInfo, auditInfo, c)
}

func auditAuthMethod(c *gin.Context) string {
	if c.GetBool("use_access_token") {
		return "access_token"
	}
	return "session"
}

// auditResponseSuccess 依据 HTTP 状态码与响应体推断操作是否成功。
// 优先解析响应 JSON 中的 success 字段；无法解析时退回到状态码判断。
func auditResponseSuccess(status int, body []byte) bool {
	if status >= 400 {
		return false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var resp struct {
			Success *bool `json:"success"`
		}
		if err := common.Unmarshal(trimmed, &resp); err == nil && resp.Success != nil {
			return *resp.Success
		}
	}
	return status < 400
}

const (
	accessTokenAuditContextKey = "access_token_request_audit"
	asyncAuditQueueSize        = 2048
	asyncAuditWorkerCount      = 2
)

type asyncAuditJob struct {
	chain  string
	userID int
	action string
	route  string
	entry  model.AuditLog
}

var (
	asyncAuditMu           sync.Mutex
	asyncAuditQueue        chan asyncAuditJob
	asyncAuditClosed       bool
	asyncAuditWG           sync.WaitGroup
	asyncAuditWorkerCtx    context.Context
	asyncAuditWorkerCancel context.CancelFunc

	asyncAuditEnqueued      atomic.Uint64
	asyncAuditDropped       atomic.Uint64
	asyncAuditFailed        atomic.Uint64
	asyncAuditPanics        atomic.Uint64
	asyncAuditLastDropLogNs atomic.Int64
)

// AsyncAuditQueueStats exposes counters for the async PAT read-audit worker pool.
type AsyncAuditQueueStats struct {
	Enqueued uint64
	Dropped  uint64
	Failed   uint64
	Panics   uint64
}

// GetAsyncAuditQueueStats returns current counters for observability and tests.
func GetAsyncAuditQueueStats() AsyncAuditQueueStats {
	return AsyncAuditQueueStats{
		Enqueued: asyncAuditEnqueued.Load(),
		Dropped:  asyncAuditDropped.Load(),
		Failed:   asyncAuditFailed.Load(),
		Panics:   asyncAuditPanics.Load(),
	}
}

func processAsyncAuditJob(workerCtx context.Context, job asyncAuditJob) {
	defer func() {
		if r := recover(); r != nil {
			asyncAuditPanics.Add(1)
			common.SysError(common.LogText(
				"official audit worker panic recovered: chain=%s user_id=%d action=%s route=%s panic=%v\n%s",
				job.chain, job.userID, job.action, job.route, r, string(debug.Stack())))
		}
	}()
	if workerCtx != nil && workerCtx.Err() != nil {
		return
	}
	if model.DB == nil {
		return
	}
	baseCtx := workerCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	err := model.AppendAuditIntentTx(model.DB.WithContext(baseCtx), job.entry)
	if err == nil {
		ctx, cancel := context.WithTimeout(baseCtx, 2*time.Second)
		err = model.DeliverAuditIntent(ctx, job.entry.EventId)
		cancel()
	}
	if err != nil {
		asyncAuditFailed.Add(1)
		common.SysError(common.LogText(
			"official audit write failed: chain=%s user_id=%d action=%s route=%s",
			job.chain, job.userID, job.action, job.route))
	}
}

func ensureAsyncAuditWorkersLocked() {
	if asyncAuditQueue != nil || asyncAuditClosed {
		return
	}
	asyncAuditQueue = make(chan asyncAuditJob, asyncAuditQueueSize)
	asyncAuditWorkerCtx, asyncAuditWorkerCancel = context.WithCancel(context.Background())
	workerCtx := asyncAuditWorkerCtx
	for range asyncAuditWorkerCount {
		asyncAuditWG.Add(1)
		go func(q <-chan asyncAuditJob, wCtx context.Context) {
			defer asyncAuditWG.Done()
			for job := range q {
				if wCtx.Err() != nil {
					return
				}
				processAsyncAuditJob(wCtx, job)
			}
		}(asyncAuditQueue, workerCtx)
	}
}

// ShutdownAsyncAudit drains queued read-only PAT audit writes during shutdown.
// If ctx expires before the queue finishes draining, in-flight writes are
// canceled via the worker context and ShutdownAsyncAudit waits for all workers
// to exit so CloseDB() cannot race with active audit workers.
func ShutdownAsyncAudit(ctx context.Context) {
	asyncAuditMu.Lock()
	if asyncAuditClosed {
		asyncAuditMu.Unlock()
		return
	}
	asyncAuditClosed = true
	q := asyncAuditQueue
	cancelWorkers := asyncAuditWorkerCancel
	asyncAuditQueue = nil
	asyncAuditWorkerCancel = nil
	asyncAuditWorkerCtx = nil
	asyncAuditMu.Unlock()
	if q == nil {
		if cancelWorkers != nil {
			cancelWorkers()
		}
		return
	}
	close(q)
	done := make(chan struct{})
	go func() {
		asyncAuditWG.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
		if cancelWorkers != nil {
			cancelWorkers()
		}
		return
	}
	select {
	case <-done:
		if cancelWorkers != nil {
			cancelWorkers()
		}
	case <-ctx.Done():
		if cancelWorkers != nil {
			cancelWorkers()
		}
		// Wait briefly for canceled workers to unwind cleanly before returning to CloseDB().
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			common.SysError(common.LogText("official audit shutdown timed out waiting for canceled workers"))
		}
	}
}

func enqueueAsyncAudit(c *gin.Context, chain string, userID int, action string, rec model.OfficialAuditWrite) bool {
	entry, err := model.PrepareOfficialAuditLog(c, rec)
	if err != nil {
		asyncAuditFailed.Add(1)
		common.SysError(common.LogText(
			"official audit write failed: chain=%s user_id=%d action=%s route=%s",
			chain, userID, action, requestRouteLabel(c)))
		return true
	}
	job := asyncAuditJob{
		chain:  chain,
		userID: userID,
		action: action,
		route:  requestRouteLabel(c),
		entry:  entry,
	}
	asyncAuditMu.Lock()
	if asyncAuditClosed {
		asyncAuditMu.Unlock()
		return false
	}
	ensureAsyncAuditWorkersLocked()
	q := asyncAuditQueue
	select {
	case q <- job:
		asyncAuditMu.Unlock()
		asyncAuditEnqueued.Add(1)
		return true
	default:
		asyncAuditMu.Unlock()
		dropped := asyncAuditDropped.Add(1)
		nowNs := time.Now().UnixNano()
		lastNs := asyncAuditLastDropLogNs.Load()
		if dropped == 1 || nowNs-lastNs >= int64(5*time.Second) {
			if asyncAuditLastDropLogNs.CompareAndSwap(lastNs, nowNs) {
				common.SysError(common.LogText(
					"official audit queue full, dropping read audit: dropped=%d chain=%s user_id=%d action=%s route=%s",
					dropped, chain, userID, action, job.route))
			}
		}
		return true
	}
}

func isReadOnlyAuditMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

type accessTokenRequestAudit struct {
	entry    model.AuditLog
	writer   *auditResponseWriter
	readOnly bool
	finished bool
}

// AccessTokenAudit captures PAT request audits after c.Next() using the Gin
// context fields populated by UserAuth() (access_token_id / access_token_scopes),
// avoiding duplicate token parsing on every API request while still auditing
// public reads or early rejections (such as rate limiting) carrying a PAT prefix.
func AccessTokenAudit() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if _, exists := c.Get(accessTokenAuditContextKey); exists {
			finishAccessTokenAudit(c)
			return
		}
		if tokenID := c.GetInt("access_token_id"); tokenID > 0 || c.GetBool("use_access_token") {
			user := &model.UserBase{
				Id:       c.GetInt("id"),
				Username: c.GetString("username"),
				Role:     c.GetInt("role"),
			}
			if user.Id > 0 {
				beginAccessTokenAudit(c, user, c.GetString("access_token_ref"))
				if tokenID > 0 {
					setAccessTokenAuditParam(c, "access_token_id", tokenID)
				}
				if scopes := c.GetStringSlice("access_token_scopes"); len(scopes) > 0 {
					setAccessTokenAuditParam(c, "access_token_scopes", scopes)
				}
				finishAccessTokenAudit(c)
			}
			return
		}
		// Only inspect raw Authorization header for unauthenticated/early-aborted
		// paths when the credential carries the PAT prefix; browser JWTs skip parsing.
		raw, present := authorizationToken(c.GetHeader("Authorization"))
		if !present || !strings.HasPrefix(raw, model.AccessTokenPrefix) {
			return
		}
		if lookup := lookupAccessToken(c, raw); lookup.user != nil {
			beginAccessTokenAudit(c, lookup.user, lookup.ref)
			finishAccessTokenAudit(c)
		}
	}
}

func beginAccessTokenAudit(c *gin.Context, user *model.UserBase, tokenRef string) {
	if _, exists := c.Get(accessTokenAuditContextKey); exists {
		return
	}
	readOnly := c.Request != nil && isReadOnlyAuditMethod(c.Request.Method)
	var writer *auditResponseWriter
	if !readOnly {
		writer = &auditResponseWriter{ResponseWriter: c.Writer, body: bytes.NewBuffer(nil), maxSize: 64 * 1024}
		c.Writer = writer
	}
	c.Set(accessTokenAuditContextKey, &accessTokenRequestAudit{
		entry:    model.AuditLog{UserId: user.Id, Username: user.Username, ActorRole: user.Role, Category: model.AuditCategoryAccessToken, AuthMethod: "access_token", TokenRef: tokenRef, CreatedAt: common.GetTimestamp(), EventId: common.NewRequestId()},
		writer:   writer,
		readOnly: readOnly,
	})
}

// setAccessTokenAuditParam adds non-secret context, such as why a token was
// rejected, to the current request's access audit entry.
func setAccessTokenAuditParam(c *gin.Context, key string, value any) {
	stored, _ := c.Get(accessTokenAuditContextKey)
	audit, ok := stored.(*accessTokenRequestAudit)
	if !ok {
		return
	}
	if audit.entry.Other.Op == nil {
		audit.entry.Other.Op = &model.AuditOperation{Params: model.AuditFields{}}
	}
	audit.entry.Other.Op.Params[key] = value
}

func finishAccessTokenAudit(c *gin.Context) {
	value, exists := c.Get(accessTokenAuditContextKey)
	if !exists {
		return
	}
	audit, ok := value.(*accessTokenRequestAudit)
	if !ok || audit.finished {
		return
	}
	audit.finished = true
	if audit.writer != nil {
		audit.entry.Status = audit.writer.Status()
		audit.entry.Success = auditResponseSuccess(audit.entry.Status, audit.writer.body.Bytes())
	} else {
		audit.entry.Status = c.Writer.Status()
		audit.entry.Success = audit.entry.Status < 400
	}
	if audit.entry.Action == "" {
		audit.entry.Action = "access_token.request"
	}
	params := map[string]any{}
	if audit.entry.Other.Op != nil {
		for key, value := range audit.entry.Other.Op.Params {
			params[key] = value
		}
	}
	if audit.entry.TokenRef != "" {
		params["token_ref"] = audit.entry.TokenRef
	}
	siteID := model.InferOfficialAuditSiteID(c, params)
	objectType, objectID := model.InferOfficialAuditObject(audit.entry.Action, params, audit.entry.TokenRef, strconv.Itoa(audit.entry.UserId), audit.entry.Action)
	rec := model.OfficialAuditWrite{
		UserId: audit.entry.UserId, Username: audit.entry.Username, ActorRole: audit.entry.ActorRole,
		SiteID: model.OfficialAuditSiteIDPointer(siteID), ObjectType: objectType, ObjectID: objectID,
		Action: audit.entry.Action, Category: audit.entry.Category, Content: audit.entry.Content,
		Result: model.OfficialAuditResult(audit.entry.Success), Success: audit.entry.Success,
		Status: audit.entry.Status, TokenRef: audit.entry.TokenRef, AuthMethod: audit.entry.AuthMethod,
		EventId: audit.entry.EventId, CreatedAt: audit.entry.CreatedAt, Other: audit.entry.Other,
	}
	// Read-only PAT requests use a bounded async queue (in production/non-SQLite
	// mode) so hot-path GETs do not pay synchronous DB write latency; writes and
	// offline SQLite unit tests persist synchronously to keep deterministic assertions.
	if audit.readOnly && model.DB != nil && model.DB.Dialector != nil && model.DB.Dialector.Name() != "sqlite" {
		if enqueueAsyncAudit(c, "access token request", audit.entry.UserId, audit.entry.Action, rec) {
			return
		}
	}
	writeAuditOrLogFailure(c, "access token request", audit.entry.UserId, audit.entry.Action, rec)
}

// TokenOperationAudit runs after UserAuth and before endpoint rate limits.
// Handlers add only allowlisted metadata; neither bodies nor raw errors are persisted.
func TokenOperationAudit() gin.HandlerFunc {
	return func(c *gin.Context) {
		var action, content string
		switch c.Request.Method + " " + c.FullPath() {
		case "POST /api/token/", "POST /api/adty/site/self-use/keys":
			action, content = "token.create", "API token creation"
		case "PUT /api/token/":
			action, content = "token.update", "API token configuration update"
			if c.Query("status_only") != "" {
				action, content = "token.status_update", "API token status update"
			}
		case "DELETE /api/token/:id":
			action, content = "token.delete", "API token deletion"
		case "POST /api/token/batch":
			action, content = "token.delete_batch", "API token batch deletion"
		case "POST /api/token/:id/key":
			action, content = "token.key_view", "API token key access"
		case "POST /api/token/batch/keys":
			action, content = "token.key_view_batch", "API token batch key access"
		default:
			c.Next()
			return
		}

		params := model.AuditFields{}
		if id, err := strconv.Atoi(c.Param("id")); err == nil && id > 0 {
			params["id"] = id
		}
		common.SetContextKey(c, constant.ContextKeyTokenAuditParams, params)
		entry := model.AuditLog{
			UserId: c.GetInt("id"), Username: c.GetString("username"), ActorRole: c.GetInt("role"),
			Category: model.AuditCategorySecurity, Action: action, Content: content,
			Other: model.AuditOther{Op: &model.AuditOperation{Action: action, Params: params}},
		}
		writer := &auditResponseWriter{ResponseWriter: c.Writer, body: bytes.NewBuffer(nil), maxSize: 64 * 1024}
		c.Writer = writer
		c.Next()
		if common.GetContextKeyBool(c, constant.ContextKeyAuditLogged) && common.GetContextKeyBool(c, constant.ContextKeyTokenAuditSucceeded) {
			return
		}
		entry.Status = writer.Status()
		entry.Success = auditResponseSuccess(entry.Status, writer.body.Bytes())
		if writer.body.Len() == writer.maxSize {
			// JSON may be truncated before its success field. A completed handler
			// supplies the result without retaining an unbounded response body.
			entry.Success = entry.Status < 400 && common.GetContextKeyBool(c, constant.ContextKeyTokenAuditSucceeded)
		}
		paramMap := map[string]any{}
		for key, value := range params {
			paramMap[key] = value
		}
		siteID := model.InferOfficialAuditSiteID(c, paramMap)
		objectType, objectID := model.InferOfficialAuditObject(action, paramMap, strconv.Itoa(entry.UserId), action)
		before, after := model.InferOfficialAuditBeforeAfter(paramMap)
		writeAuditOrLogFailure(c, "token route", entry.UserId, action, model.OfficialAuditWrite{
			UserId: entry.UserId, Username: entry.Username, ActorRole: entry.ActorRole,
			SiteID: model.OfficialAuditSiteIDPointer(siteID), ObjectType: objectType, ObjectID: objectID,
			Action: action, Category: entry.Category, Content: content, Before: before, After: after,
			Reason: model.InferOfficialAuditReason(paramMap), ApprovalRef: model.InferOfficialAuditApprovalRef(paramMap),
			Result: model.OfficialAuditResult(entry.Success), Success: entry.Success, Status: entry.Status,
			Other: entry.Other,
		})
	}
}

// writeAuditOrLogFailure 写一条后台审计，并**不让写失败影响业务请求**。
//
// 审计是旁路：它挂了不该把用户的操作打回去，那是可用性倒退。但静默吞掉错误
// 等于「安全事故没留痕、日志里也看不出来」，所以失败必须落一条 SysError，
// 带上够定位的信息：哪条链路、哪个用户、哪个 action、以及底层错误。
//
// 两处调用点（a.audit 的后台写路由、P.audit 的个人访问令牌请求）以前都是
// `_ = model.WriteOfficialAuditLog(...)`，全仓 13 个调用点里只有这两处吞错。
func writeAuditOrLogFailure(c *gin.Context, chain string, userID int, action string, rec model.OfficialAuditWrite) {
	entry, err := model.PrepareOfficialAuditLog(c, rec)
	if err == nil {
		err = model.AppendAuditIntentTx(model.DB, entry)
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err = model.DeliverAuditIntent(ctx, entry.EventId)
		cancel()
	}
	if err != nil {
		common.SysError(common.LogText(
			"official audit write failed: chain=%s user_id=%d action=%s route=%s",
			chain, userID, action, requestRouteLabel(c)))
	}
}

// requestRouteLabel 给出可定位的路由，而不是整条 URL（后者可能带查询串里的敏感值）。
func requestRouteLabel(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if full := c.FullPath(); full != "" {
		return c.Request.Method + " " + full
	}
	if c.Request != nil && c.Request.URL != nil {
		return c.Request.Method + " " + c.Request.URL.Path
	}
	return ""
}
