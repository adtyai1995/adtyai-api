package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// adtyLikeOperator returns PostgreSQL case-insensitive ILIKE or SQLite LIKE (for tests).
func adtyLikeOperator() string {
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return "ILIKE"
	}
	return "LIKE"
}

// adtyContainsLikePattern builds an escaped %keyword% pattern for ESCAPE '!'.
func adtyContainsLikePattern(raw string) string {
	return "%" + escapeAdtySQLLikeRaw(raw) + "%"
}

// adtyRowExists checks existence with SELECT 1 ... LIMIT 1 instead of Limit(1).Count()
// (which ignores LIMIT in SQL COUNT aggregates) (S03-P2-03).
func adtyRowExists(tx *gorm.DB) (bool, error) {
	if tx == nil {
		return false, nil
	}
	var marker int
	err := tx.Select("1").Limit(1).Take(&marker).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// batchDeleteByPK deletes at most limit matching rows ordered by pkCol.
func batchDeleteByPK(ctx context.Context, db *gorm.DB, modelDst any, tableName, pkCol, whereSQL string, whereArgs []any, limit int) (int64, error) {
	deleted, _, err := batchDeleteByPKAfter(ctx, db, modelDst, tableName, pkCol, whereSQL, whereArgs, 0, limit)
	return deleted, err
}

// batchDeleteByPKAfter deletes at most limit matching rows with pkCol > lastID
// ordered by pkCol ASC, returning the deleted row count and the highest scanned
// primary key so callers advance a cursor instead of rescanning protected rows
// from id = 1 on every batch (eliminates O(N^2) scans on PostgreSQL 18).
func batchDeleteByPKAfter(ctx context.Context, db *gorm.DB, modelDst any, tableName, pkCol, whereSQL string, whereArgs []any, lastID int64, limit int) (int64, int64, error) {
	if limit <= 0 {
		limit = 500
	}
	if ctx != nil && ctx.Err() != nil {
		return 0, lastID, ctx.Err()
	}
	if db == nil {
		return 0, lastID, errors.New("database unavailable")
	}
	q := db
	if ctx != nil {
		q = q.WithContext(ctx)
	}
	sel := q.Session(&gorm.Session{NewDB: true})
	if tableName != "" {
		sel = sel.Table(tableName)
	} else {
		sel = sel.Model(modelDst)
	}
	if whereSQL != "" {
		sel = sel.Where(whereSQL, whereArgs...)
	}
	if lastID > 0 {
		sel = sel.Where(pkCol+" > ?", lastID)
	}
	var ids []int64
	if err := sel.Order(pkCol+" ASC").Limit(limit).Pluck(pkCol, &ids).Error; err != nil {
		return 0, lastID, err
	}
	if len(ids) == 0 {
		return 0, lastID, nil
	}
	nextID := ids[len(ids)-1]
	del := q.Session(&gorm.Session{NewDB: true})
	if tableName != "" {
		del = del.Table(tableName)
	}
	res := del.Where(pkCol+" IN ?", ids).Delete(modelDst)
	return res.RowsAffected, nextID, res.Error
}

// buildTaskQuery applies common SyncTaskQueryParams filters shared by list and count queries (S03-P3-04).
func buildTaskQuery(base *gorm.DB, userID int, queryParams SyncTaskQueryParams) *gorm.DB {
	query := base.Model(&Task{})
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	} else {
		if queryParams.ChannelID != "" {
			query = query.Where("channel_id = ?", queryParams.ChannelID)
		}
		if queryParams.UserID != "" {
			query = query.Where("user_id = ?", queryParams.UserID)
		}
		if len(queryParams.UserIDs) != 0 {
			query = query.Where("user_id in (?)", queryParams.UserIDs)
		}
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	} else {
		query = query.Where("platform <> ?", constant.TaskPlatformMidjourney)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	return query
}

// buildMidjourneyQuery applies common TaskQueryParams filters shared by list and count queries (S03-P3-04).
// Midjourney tasks are persisted in the unified tasks table with platform='midjourney'.
func buildMidjourneyQuery(base *gorm.DB, userID int, queryParams TaskQueryParams) *gorm.DB {
	query := base.Model(&Task{}).Where("platform = ?", constant.TaskPlatformMidjourney)
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	} else if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.MjID != "" {
		query = query.Where("task_id = ?", queryParams.MjID)
	}
	if queryParams.StartTimestamp != "" {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != "" {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	return query
}
