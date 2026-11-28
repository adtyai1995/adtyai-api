package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const (
	// systemTaskRunnerIdleInterval is the fallback poll interval used to pick up
	// tasks created on other nodes and mark expired leases failed.
	systemTaskRunnerIdleInterval = 15 * time.Second
	systemTaskLockTTL            = 60 * time.Second
	logCleanupBatchSize          = 500

	// systemTaskSchedulerInterval throttles how often the scheduler/stale-lock
	// pass runs, independent of how often the runner wakes to claim tasks.
	systemTaskSchedulerInterval  = 15 * time.Second
	systemTaskStaleLockInterval  = 30 * time.Second
	systemTaskCancelPollInterval = 2 * time.Second
)

// SystemTaskHandler executes a claimed task of a specific type. Run owns the
// task lifecycle from claim to terminal state: it MUST call
// model.FinishSystemTask (succeeded/failed) before returning and MUST honor
// ctx cancellation, which the runner triggers if the per-type lock is lost.
type SystemTaskHandler interface {
	Type() string
	Run(ctx context.Context, task *model.SystemTask, runnerID string)
}

// ScheduledSystemTaskHandler is a SystemTaskHandler that the scheduler also
// creates periodically when enabled and the configured interval has elapsed
// since the last run.
type ScheduledSystemTaskHandler interface {
	SystemTaskHandler
	Enabled() bool
	Interval() time.Duration
	NewPayload() any
}

var (
	systemTaskHandlersMu sync.RWMutex
	systemTaskHandlers   = map[string]SystemTaskHandler{}
)

// RegisterSystemTaskHandler registers a handler keyed by its Type(). It must be
// called before StartSystemTaskRunner (or any time, since the runner snapshots
// the registry every pass). Re-registering a type replaces the previous handler.
func RegisterSystemTaskHandler(h SystemTaskHandler) {
	if h == nil {
		return
	}
	systemTaskHandlersMu.Lock()
	defer systemTaskHandlersMu.Unlock()
	systemTaskHandlers[h.Type()] = h
}

func registeredSystemTaskHandlers() []SystemTaskHandler {
	systemTaskHandlersMu.RLock()
	defer systemTaskHandlersMu.RUnlock()
	handlers := make([]SystemTaskHandler, 0, len(systemTaskHandlers))
	for _, h := range systemTaskHandlers {
		handlers = append(handlers, h)
	}
	return handlers
}

// logCleanupHandler wraps the existing on-demand log cleanup task as a
// registered (non-scheduled) handler. It is created via StartLogCleanupTask.
type logCleanupHandler struct{}

func (logCleanupHandler) Type() string { return model.SystemTaskTypeLogCleanup }

func (logCleanupHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	runLogCleanupTask(ctx, task, runnerID)
}

func init() {
	RegisterSystemTaskHandler(logCleanupHandler{})
}

type LogCleanupPayload struct {
	TargetTimestamp int64 `json:"target_timestamp"`
	BatchSize       int   `json:"batch_size"`
}

type LogCleanupState struct {
	Total     int64 `json:"total"`
	Processed int64 `json:"processed"`
	Progress  int   `json:"progress"`
	Remaining int64 `json:"remaining"`
}

type LogCleanupResult struct {
	DeletedCount int64 `json:"deleted_count"`
}

var (
	systemTaskRunnerOnce sync.Once
	// systemTaskWakeup signals the runner to check for runnable tasks
	// immediately instead of waiting for the idle poll. Buffered so a signal
	// raised while the runner is busy is not lost and is handled on the next loop.
	systemTaskWakeup = make(chan struct{}, 1)
)

// notifySystemTaskRunner wakes the runner without blocking. If a wakeup is
// already pending it is a no-op, which is fine since one pass drains all work.
func notifySystemTaskRunner() {
	select {
	case systemTaskWakeup <- struct{}{}:
	default:
	}
}

func StartSystemTaskRunner() {
	StartSystemTaskRunnerWithContext(adtyBackgroundContext())
}

func StartSystemTaskRunnerWithContext(parentCtx context.Context) {
	systemTaskRunnerOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		ctx := parentCtx
		if ctx == nil {
			ctx = adtyBackgroundContext()
		}
		runnerID := fmt.Sprintf("%s-%s", common.NodeName, common.GetRandomString(8))
		GoAdtySafe("system_task_runner", func() {
			logger.LogInfo(ctx, common.LogText("system task runner started: runner=%s idle_interval=%s", runnerID, systemTaskRunnerIdleInterval))

			ticker := time.NewTicker(systemTaskRunnerIdleInterval)
			defer ticker.Stop()

			var lastScheduler time.Time
			var lastStaleLockCleanup time.Time
			runPass := func() {
				if ctx.Err() != nil {
					return
				}
				// The scheduler/stale-lock pass is throttled independently of the
				// claim pass: wakeups (e.g. a manual log cleanup) should claim
				// immediately without re-running the scheduler every time.
				now := time.Now()
				if now.Sub(lastStaleLockCleanup) >= systemTaskStaleLockInterval {
					lastStaleLockCleanup = now
					if err := model.ExpireStaleSystemTaskLocks(common.GetTimestamp()); err != nil {
						logger.LogWarn(ctx, common.LogText("system task stale lock cleanup failed: %v", err))
					}
				}
				if now.Sub(lastScheduler) >= systemTaskSchedulerInterval {
					lastScheduler = now
					runSystemTaskScheduler()
				}
				runSystemTaskClaimPassWithContext(ctx, runnerID)
			}

			runPass()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				case <-systemTaskWakeup:
				}
				runPass()
			}
		})
	})
}

// LogCleanupRetention is the minimum age of a usage log that cleanup may remove.
// Launch operations clean logs older than 90 days; newer rows stay.
const LogCleanupRetention = 90 * 24 * time.Hour

// ErrLogCleanupRetention is returned when a cleanup target would delete logs
// inside the retention window, including a future timestamp.
var ErrLogCleanupRetention = common.NewMessage("Log cleanup must keep at least 90 days of logs")

func logCleanupLatestTarget(now time.Time) (int64, error) {
	floor, err := usageLogCleanupFloorStrict(now)
	if err != nil {
		return 0, err
	}
	return now.Add(-floor).Unix(), nil
}

func StartLogCleanupTask(targetTimestamp int64) (*model.SystemTask, error) {
	if targetTimestamp <= 0 {
		return nil, common.NewMessage("Target timestamp is required")
	}
	latestTarget, err := logCleanupLatestTarget(time.Now())
	if err != nil {
		return nil, err
	}
	if targetTimestamp > latestTarget {
		return nil, ErrLogCleanupRetention
	}

	activeTask, err := model.GetActiveSystemTask(model.SystemTaskTypeLogCleanup)
	if err != nil {
		return nil, err
	}
	if activeTask != nil {
		return activeTask, nil
	}

	payload := LogCleanupPayload{
		TargetTimestamp: targetTimestamp,
		BatchSize:       logCleanupBatchSize,
	}
	state := LogCleanupState{}
	task, err := model.CreateSystemTask(model.SystemTaskTypeLogCleanup, payload, state)
	if err != nil {
		activeTask, activeErr := model.GetActiveSystemTask(model.SystemTaskTypeLogCleanup)
		if activeErr == nil && activeTask != nil {
			return activeTask, nil
		}
		return nil, err
	}
	notifySystemTaskRunner()
	return task, nil
}

// EnqueueSystemTask creates an on-demand task of the given type. The returned
// bool is true only when a new pending row was created; false means an active
// task of the same type already exists and was returned.
func EnqueueSystemTask(taskType string, payload any) (*model.SystemTask, bool, error) {
	activeTask, err := model.GetActiveSystemTask(taskType)
	if err != nil {
		return nil, false, err
	}
	if activeTask != nil {
		return activeTask, false, nil
	}

	task, err := model.CreateSystemTask(taskType, payload, nil)
	if err != nil {
		activeTask, activeErr := model.GetActiveSystemTask(taskType)
		if activeErr == nil && activeTask != nil {
			return activeTask, false, nil
		}
		return nil, false, err
	}
	notifySystemTaskRunner()
	return task, true, nil
}

// runSystemTaskClaimPass tries to claim one pending task per registered type
// and dispatches each claimed task in its own goroutine so a long-running
// handler (e.g. channel test) never blocks another type (e.g. log cleanup).
func runSystemTaskClaimPass(runnerID string) {
	runSystemTaskClaimPassWithContext(adtyBackgroundContext(), runnerID)
}

func runSystemTaskClaimPassWithContext(parentCtx context.Context, runnerID string) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if parentCtx.Err() != nil {
		return
	}
	handlers := registeredSystemTaskHandlers()
	taskTypes := make([]string, 0, len(handlers))
	for _, handler := range handlers {
		taskTypes = append(taskTypes, handler.Type())
	}
	pendingTasks, err := model.FindEarliestPendingSystemTasks(taskTypes)
	if err != nil {
		logger.LogWarn(parentCtx, common.LogText("system task runner query failed: %v", err))
		return
	}
	for _, handler := range handlers {
		if parentCtx.Err() != nil {
			return
		}
		task := pendingTasks[handler.Type()]
		if task == nil {
			continue
		}
		claimedTask, claimed, err := model.ClaimSystemTask(task.ID, handler.Type(), runnerID, systemTaskLockUntil())
		if err != nil {
			logger.LogWarn(parentCtx, common.LogText("system task claim failed: %v", err))
			continue
		}
		if !claimed {
			continue
		}
		dispatchHandler := handler
		dispatchTask := claimedTask
		GoAdtySafe("system_task:"+dispatchHandler.Type(), func() {
			runWithLeaseHeartbeatContext(parentCtx, dispatchTask, runnerID, func(ctx context.Context) {
				dispatchHandler.Run(ctx, dispatchTask, runnerID)
			})
		})
	}
}

// runSystemTaskScheduler creates a new task row for each enabled scheduled
// handler whose interval has elapsed since its last run and that has no active
// row. The task active_key unique index deduplicates concurrent creation while
// the per-type lock guarantees only one runner executes the task.
func runSystemTaskScheduler() {
	now := common.GetTimestamp()
	handlers := registeredSystemTaskHandlers()
	scheduledHandlers := make([]ScheduledSystemTaskHandler, 0, len(handlers))
	taskTypes := make([]string, 0, len(handlers))
	for _, handler := range handlers {
		scheduled, ok := handler.(ScheduledSystemTaskHandler)
		if !ok || !scheduled.Enabled() {
			continue
		}
		scheduledHandlers = append(scheduledHandlers, scheduled)
		taskTypes = append(taskTypes, scheduled.Type())
	}
	latestTasks, err := model.GetLatestSystemTasks(taskTypes)
	if err != nil {
		logger.LogWarn(context.Background(), common.LogText("system task scheduler query failed: %v", err))
		return
	}
	for _, scheduled := range scheduledHandlers {
		latest := latestTasks[scheduled.Type()]
		if latest != nil {
			if latest.Status == model.SystemTaskStatusPending || latest.Status == model.SystemTaskStatusRunning {
				continue // an active row already exists
			}
			if now-latest.UpdatedAt < int64(scheduled.Interval().Seconds()) {
				continue // not due yet
			}
		}
		if _, err := model.CreateSystemTask(scheduled.Type(), scheduled.NewPayload(), nil); err != nil {
			activeTask, activeErr := model.GetActiveSystemTask(scheduled.Type())
			if activeErr == nil && activeTask != nil {
				continue
			}
			if activeErr != nil {
				logger.LogWarn(context.Background(), common.LogText("system task scheduler active lookup failed: type=%s err=%v", scheduled.Type(), activeErr))
			}
			logger.LogWarn(context.Background(), common.LogText("system task scheduler create failed: type=%s err=%v", scheduled.Type(), err))
			continue
		}
	}
}

// runWithLeaseHeartbeat renews the per-type lock on a background ticker while
// fn runs, and observes cancel_requested so running handlers receive ctx
// cancellation promptly while keeping their lease alive until they finish.
func runWithLeaseHeartbeat(task *model.SystemTask, runnerID string, fn func(ctx context.Context)) {
	runWithLeaseHeartbeatContext(context.Background(), task, runnerID, fn)
}

func runWithLeaseHeartbeatContext(parentCtx context.Context, task *model.SystemTask, runnerID string, fn func(ctx context.Context)) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	if task != nil && task.TaskID != "" {
		if cancelled, err := model.SystemTaskCancelRequested(task.TaskID); err == nil && cancelled {
			cancel()
		}
	}

	interval := systemTaskLockTTL / 3
	if interval <= 0 {
		interval = systemTaskLockTTL
	}
	cancelInterval := min(systemTaskCancelPollInterval, interval)
	if cancelInterval <= 0 {
		cancelInterval = interval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	cancelTicker := time.NewTicker(cancelInterval)
	defer cancelTicker.Stop()
	done := make(chan struct{})
	defer close(done)

	go func() {
		cancelCheckedDone := ctx.Err() != nil
		consecutiveRenewErrs := 0
		for {
			select {
			case <-done:
				return
			case <-parentCtx.Done():
				cancel()
				return
			case <-cancelTicker.C:
				if cancelCheckedDone || task == nil || task.TaskID == "" {
					continue
				}
				if cancelled, err := model.SystemTaskCancelRequested(task.TaskID); err == nil && cancelled {
					cancel()
					cancelCheckedDone = true
				}
			case <-ticker.C:
				if err := model.RenewSystemTaskLock(task.TaskID, runnerID, systemTaskLockUntil()); err != nil {
					if errors.Is(err, model.ErrSystemTaskLockLost) {
						cancel()
						return
					}
					consecutiveRenewErrs++
					if consecutiveRenewErrs >= 2 {
						cancel()
						return
					}
					continue
				}
				consecutiveRenewErrs = 0
				if !cancelCheckedDone && task != nil && task.TaskID != "" {
					if cancelled, err := model.SystemTaskCancelRequested(task.TaskID); err == nil && cancelled {
						cancel()
						cancelCheckedDone = true
					}
				}
			}
		}
	}()

	fn(ctx)

	// On graceful process shutdown, release the lease and requeue any still-running
	// task immediately so another master instance can resume without waiting for TTL.
	if parentCtx.Err() != nil && task != nil && task.TaskID != "" {
		if err := model.RequeueSystemTaskOnShutdown(task.TaskID, runnerID); err != nil {
			logger.LogWarn(context.Background(), common.LogText("system task %s shutdown requeue failed: %v", task.TaskID, err))
		}
	}
}

func runLogCleanupTask(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := LogCleanupPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	if payload.TargetTimestamp <= 0 {
		failSystemTask(task, runnerID, errors.New("target timestamp is required"))
		return
	}
	latestTarget, err := logCleanupLatestTarget(time.Now())
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	if payload.TargetTimestamp > latestTarget {
		failSystemTask(task, runnerID, ErrLogCleanupRetention)
		return
	}
	if payload.BatchSize <= 0 {
		payload.BatchSize = logCleanupBatchSize
	}

	state := LogCleanupState{}
	if err := task.DecodeState(&state); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}

	for {
		if stop, err := stopLogCleanupIfCancelled(ctx, task, runnerID, state); err != nil || stop {
			return
		}
		remaining, err := model.CountOldLog(ctx, payload.TargetTimestamp)
		if err != nil {
			handleLogCleanupQueryError(ctx, task, runnerID, state, err)
			return
		}
		syncLogCleanupStateFromRemaining(&state, remaining)
		if err := model.UpdateSystemTaskState(task.TaskID, runnerID, state); err != nil {
			logSystemTaskLockError(ctx, task, err)
			return
		}
		if state.Remaining == 0 {
			break
		}

		// Track whether this pass deleted anything so a fresh recount that still
		// reports remaining rows resumes immediately instead of waiting for the
		// lock to expire. If a whole pass deletes nothing while rows remain, the
		// rows cannot be removed and we fail instead of busy-looping.
		progressed := false
		var lastID int64
		lastStateWriteAt := time.Now()
		for state.Remaining > 0 {
			if ctx != nil && ctx.Err() != nil {
				if stop, err := stopLogCleanupIfCancelled(ctx, task, runnerID, state); err != nil || stop {
					return
				}
			}
			rowsAffected, nextID, err := model.DeleteOldLogBatchAfter(ctx, payload.TargetTimestamp, lastID, payload.BatchSize)
			if err != nil {
				handleLogCleanupQueryError(ctx, task, runnerID, state, err)
				return
			}
			if rowsAffected == 0 {
				break
			}
			lastID = nextID
			progressed = true

			state.Processed += rowsAffected
			if state.Total < state.Processed {
				state.Total = state.Processed
			}
			if state.Remaining > rowsAffected {
				state.Remaining -= rowsAffected
			} else {
				state.Remaining = 0
			}
			state.Progress = logCleanupProgress(state.Processed, state.Total)

			// Throttle system_tasks state writes to every ~2s to avoid 300k+ round trips
			// during large log cleanups while still honoring cancellation promptly via ctx.
			if state.Remaining == 0 || time.Since(lastStateWriteAt) >= 2*time.Second {
				lastStateWriteAt = time.Now()
				if err := model.UpdateSystemTaskState(task.TaskID, runnerID, state); err != nil {
					logSystemTaskLockError(ctx, task, err)
					return
				}
			}
		}

		if !progressed {
			failSystemTask(task, runnerID, errors.New("no log rows were deleted"))
			return
		}
	}

	state.Remaining = 0
	state.Progress = 100
	if state.Total < state.Processed {
		state.Total = state.Processed
	}
	if err := model.UpdateSystemTaskState(task.TaskID, runnerID, state); err != nil {
		logSystemTaskLockError(ctx, task, err)
		return
	}

	result := LogCleanupResult{DeletedCount: state.Processed}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, result, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func handleLogCleanupQueryError(ctx context.Context, task *model.SystemTask, runnerID string, state LogCleanupState, err error) {
	if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
		cancelled, checkErr := model.SystemTaskCancelRequested(task.TaskID)
		if checkErr != nil {
			logger.LogWarn(context.Background(), common.LogText("system task %s cancel check failed after context cancellation: %v", task.TaskID, checkErr))
			return
		}
		if cancelled {
			_ = finishCancelledLogCleanup(task, runnerID, state)
			return
		}
		logSystemTaskLockError(context.Background(), task, model.ErrSystemTaskLockLost)
		return
	}
	failSystemTask(task, runnerID, err)
}

func stopLogCleanupIfCancelled(ctx context.Context, task *model.SystemTask, runnerID string, state LogCleanupState) (bool, error) {
	if ctx != nil {
		select {
		case <-ctx.Done():
			cancelled, err := model.SystemTaskCancelRequested(task.TaskID)
			if err != nil {
				logger.LogWarn(context.Background(), common.LogText("system task %s cancel check failed: %v", task.TaskID, err))
				return true, err
			}
			if cancelled {
				return true, finishCancelledLogCleanup(task, runnerID, state)
			}
			logSystemTaskLockError(context.Background(), task, model.ErrSystemTaskLockLost)
			return true, nil
		default:
		}
	}
	cancelled, err := model.SystemTaskCancelRequested(task.TaskID)
	if err != nil {
		failSystemTask(task, runnerID, err)
		return true, err
	}
	if !cancelled {
		return false, nil
	}
	return true, finishCancelledLogCleanup(task, runnerID, state)
}

func finishCancelledLogCleanup(task *model.SystemTask, runnerID string, state LogCleanupState) error {
	result := LogCleanupResult{DeletedCount: state.Processed}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusCancelled, result, "cancelled"); err != nil {
		logSystemTaskLockError(context.Background(), task, err)
		return err
	}
	return nil
}

func syncLogCleanupStateFromRemaining(state *LogCleanupState, remaining int64) {
	if state.Total <= 0 {
		state.Total = remaining
		state.Processed = 0
	} else {
		processedFromRemaining := state.Total - remaining
		if processedFromRemaining > state.Processed {
			state.Processed = processedFromRemaining
		}
	}
	if state.Processed < 0 {
		state.Processed = 0
	}
	state.Remaining = remaining
	state.Progress = logCleanupProgress(state.Processed, state.Total)
}

func logCleanupProgress(processed int64, total int64) int {
	if total <= 0 {
		return 100
	}
	if processed <= 0 {
		return 0
	}
	if processed >= total {
		return 100
	}
	return int(processed * 100 / total)
}

func systemTaskLockUntil() int64 {
	return common.GetTimestamp() + int64(systemTaskLockTTL.Seconds())
}

// SystemTaskProgress is the state shape used by handlers that report percentage
// progress (channel test, model update). The frontend reads the progress field
// (0-100) to render a per-task progress indicator.
type SystemTaskProgress struct {
	Total     int `json:"total"`
	Processed int `json:"processed"`
	Progress  int `json:"progress"`
}

// NewSystemTaskProgressReporter returns a throttled progress callback bound to a
// running task. Handlers call it with (processed, total) as they iterate work;
// it persists a {processed,total,progress} state at most once every ~2s, always
// emitting the first update and the final 100%.
// Lock-loss errors are ignored: the lease heartbeat cancels the handler ctx on
// loss, so progress writes are best-effort and never abort the run themselves.
// The returned func is single-goroutine only (call it from the handler loop).
func NewSystemTaskProgressReporter(task *model.SystemTask, runnerID string) func(processed, total int) {
	const minWriteInterval = 2 * time.Second
	var (
		lastWriteAt  time.Time
		lastProgress = -1
	)
	return func(processed, total int) {
		progress := 100
		if total > 0 {
			progress = processed * 100 / total
		}
		if progress < 0 {
			progress = 0
		} else if progress > 100 {
			progress = 100
		}

		if progress < 100 {
			if progress == lastProgress {
				return
			}
			if !lastWriteAt.IsZero() && time.Since(lastWriteAt) < minWriteInterval {
				return
			}
		}
		lastProgress = progress
		lastWriteAt = time.Now()

		state := SystemTaskProgress{Total: total, Processed: processed, Progress: progress}
		_ = model.UpdateSystemTaskState(task.TaskID, runnerID, state)
	}
}

func failSystemTask(task *model.SystemTask, runnerID string, err error) {
	logger.LogWarn(context.Background(), common.LogText("system task %s failed: %v", task.TaskID, err))
	if finishErr := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusFailed, nil, err.Error()); finishErr != nil {
		logger.LogWarn(context.Background(), common.LogText("system task %s failed to save failure state: %v", task.TaskID, finishErr))
	}
}

func logSystemTaskLockError(ctx context.Context, task *model.SystemTask, err error) {
	if errors.Is(err, model.ErrSystemTaskLockLost) {
		logger.LogWarn(ctx, common.LogText("system task %s lock lost", task.TaskID))
		return
	}
	logger.LogWarn(ctx, common.LogText("system task %s update failed: %v", task.TaskID, err))
}
