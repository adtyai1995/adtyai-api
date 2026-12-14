package model

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	sqlitedriver "github.com/glebarez/go-sqlite"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGormLogUsesShanghaiTime(t *testing.T) {
	previousLocal := time.Local
	time.Local = time.FixedZone("test-server", -5*3600)
	t.Cleanup(func() { time.Local = previousLocal })
	var output bytes.Buffer
	newGormLogger(&output).Warn(context.Background(), "china-sql-marker")
	assert.Contains(t, output.String(), time.Now().In(time.FixedZone("Asia/Shanghai", 8*3600)).Format("2006/01/02 15:"))
}

func init() {
	registerDBErrorSanitizer(func(err error) (error, bool) {
		var sqliteErr *sqlitedriver.Error
		if errors.As(err, &sqliteErr) && sqliteErr != nil {
			return fmt.Errorf("sqlite error code %d", sqliteErr.Code()), true
		}
		return nil, false
	})
}

func TestSanitizeDBErrorMasksPGAndTestSQLiteValues(t *testing.T) {
	pgErr := &pgconn.PgError{
		Code:    "23505",
		Message: "duplicate key value violates unique constraint (secret_email=alice@example.com)",
	}
	sanitizedPG := sanitizeDBError(pgErr)
	require.Error(t, sanitizedPG)
	assert.Equal(t, "postgres error SQLSTATE 23505", sanitizedPG.Error())
	assert.NotContains(t, sanitizedPG.Error(), "alice@example.com")

	pgbouncerErr := &pgconn.PgError{Code: "08P01", Message: "bind message supplies 0 parameters"}
	sanitizedPGB := sanitizeDBError(pgbouncerErr)
	require.Error(t, sanitizedPGB)
	assert.Contains(t, sanitizedPGB.Error(), "PgBouncer")

	plainErr := errors.New("connection refused")
	assert.Equal(t, plainErr, sanitizeDBError(plainErr))
}
