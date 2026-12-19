package controller

import (
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// parseAdtyPagination parses common ADTY page/page_size query parameters
// supporting both p/page and page_size/ps/size aliases, clamped to [1, maxPageSize].
func parseAdtyPagination(c *gin.Context, defaultPageSize, maxPageSize int) (page, pageSize, offset int) {
	page = 1
	if raw := strings.TrimSpace(c.Query("p")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			page = parsed
		}
	} else if raw := strings.TrimSpace(c.Query("page")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			page = parsed
		}
	}
	if defaultPageSize <= 0 {
		defaultPageSize = 20
	}
	if maxPageSize <= 0 {
		maxPageSize = 100
	}
	pageSize = defaultPageSize
	for _, key := range []string{"page_size", "ps", "size"} {
		if raw := strings.TrimSpace(c.Query(key)); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				pageSize = parsed
			}
			break
		}
	}
	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}
	if page-1 > math.MaxInt/pageSize {
		offset = math.MaxInt
	} else {
		offset = (page - 1) * pageSize
	}
	return page, pageSize, offset
}

// adtyPageQuery wraps common.GetPageQuery and accepts ?page= when ?p= is omitted.
func adtyPageQuery(c *gin.Context) *common.PageInfo {
	page := common.GetPageQuery(c)
	if strings.TrimSpace(c.Query("p")) == "" {
		if raw := strings.TrimSpace(c.Query("page")); raw != "" {
			if p, err := strconv.Atoi(raw); err == nil && p >= 1 {
				page.Page = p
			}
		}
	}
	return page
}

func adtyPage(c *gin.Context) (*common.PageInfo, int, int) {
	pageInfo := common.GetPageQuery(c)
	return pageInfo, pageInfo.GetStartIdx(), pageInfo.GetPageSize()
}

// parseAdtyPositiveIDParam parses a positive integer route parameter and writes
// a standard invalid-parameter response on failure.
func parseAdtyPositiveIDParam(c *gin.Context, param string) (int, bool) {
	id, err := strconv.Atoi(c.Param(param))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false
	}
	return id, true
}

// parseAdtyPositiveInt64Param parses a positive int64 route parameter and
// writes a standard invalid-parameter response on failure.
func parseAdtyPositiveInt64Param(c *gin.Context, param string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(param), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false
	}
	return id, true
}

func adtyPathId(c *gin.Context) (int, bool) {
	return parseAdtyPositiveIDParam(c, "id")
}

func siteIdParam(c *gin.Context) (int, bool) {
	return parseAdtyPositiveIDParam(c, "id")
}

func adtyInt64Param(c *gin.Context, name string) (int64, bool) {
	return parseAdtyPositiveInt64Param(c, name)
}

// loadAdtyUserDisplayMap deduplicates positive user IDs and loads their display
// usernames in a single batch query.
func loadAdtyUserDisplayMap(ids ...int) map[int]string {
	if len(ids) == 0 {
		return map[int]string{}
	}
	seen := make(map[int]struct{}, len(ids))
	filtered := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		filtered = append(filtered, id)
	}
	if len(filtered) == 0 {
		return map[int]string{}
	}
	return model.LookupUsernamesByIDs(model.DB, filtered)
}

// readAdtyUploadedImage enforces request body and byte-size limits on a
// multipart image upload and optionally verifies the sniffed MIME type.
// When tooLargeErr is nil, a standard 5 MB limit message is returned.
func readAdtyUploadedImage(c *gin.Context, field string, maxBytes int64, tooLargeErr error, allowedContentTypes ...string) ([]byte, string, bool) {
	writeTooLarge := func() {
		if tooLargeErr != nil {
			common.ApiError(c, tooLargeErr)
			return
		}
		common.ApiErrorT(c, "The image must be at most 5 MB")
	}
	header, err := c.FormFile(field)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeTooLarge()
			return nil, "", false
		}
		common.ApiErrorT(c, "Choose an image to upload")
		return nil, "", false
	}
	if header.Size > maxBytes {
		writeTooLarge()
		return nil, "", false
	}
	file, err := header.Open()
	if err != nil {
		common.ApiError(c, err)
		return nil, "", false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeTooLarge()
			return nil, "", false
		}
		common.ApiError(c, err)
		return nil, "", false
	}
	if int64(len(data)) > maxBytes {
		writeTooLarge()
		return nil, "", false
	}
	contentType := http.DetectContentType(data)
	if len(allowedContentTypes) > 0 && !slices.Contains(allowedContentTypes, contentType) {
		common.ApiErrorT(c, "Only PNG, JPEG or WebP images are accepted")
		return nil, "", false
	}
	return data, contentType, true
}

// writeAdtyConflictOrError maps idempotency conflicts and any caller-provided
// conflict errors to HTTP 409 Conflict, delegating all other errors to common.ApiError.
func writeAdtyConflictOrError(c *gin.Context, err error, conflictTargets ...error) {
	for _, target := range conflictTargets {
		if target != nil && errors.Is(err, target) {
			common.ApiErrorStatus(c, http.StatusConflict, err)
			return
		}
	}
	if errors.Is(err, model.ErrAdtyIdempotencyConflict) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("This request was already used for another operation"))
		return
	}
	common.ApiError(c, err)
}

// writeAdtyPageSuccess populates pagination metadata and writes a standard success response.
func writeAdtyPageSuccess(c *gin.Context, page *common.PageInfo, items any, total int64) {
	page.SetTotal(int(total))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}

// recordAdtyPreparedEvent remembers a non-empty service-prepared audit event ID
// and marks the current request as durably audited.
func recordAdtyPreparedEvent(c *gin.Context, eventID string) {
	if eventID != "" {
		rememberPreparedAuditEvent(c, eventID)
		markAuditLogged(c)
	}
}

// recordAdtyPreparedAudit records a service-prepared audit event or suppresses
// duplicate audit logging on idempotent replays.
func recordAdtyPreparedAudit(c *gin.Context, eventID string, replayed bool) {
	if replayed {
		markIdempotentReplayNoAudit(c)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
}
