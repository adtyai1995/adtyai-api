package service

import (
	"context"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type AdtyModelProbeRequest struct {
	ExpectedVersion string `json:"expected_version"`
	GroupID         string `json:"group_id"`
	Model           string `json:"model"`
	All             bool   `json:"all"`
	OperatorID      int    `json:"-"`
	IdempotencyKey  string `json:"-"`
	runID           string
}

type probeConfirmation struct {
	RunID     string                    `json:"run_id,omitempty"`
	Started   int64                     `json:"started,omitempty"`
	Retryable bool                      `json:"retryable,omitempty"`
	Request   AdtyModelProbeRequest     `json:"request"`
	Summary   *AdtyModelProbeRunSummary `json:"summary"`
}

// A confirmation holds the original scope even when preflight sends nothing.
// The run journal is committed alongside each reservation and publication.
// If the final write fails we can replay the actual batch after a restart.
func (r AdtyModelProbeRequest) confirmation(ctx context.Context, finished *AdtyModelProbeRunSummary) (*AdtyModelProbeRunSummary, error) {
	store := model.AdtyStoreOptionPrefix + "model_probe_confirmations." + strconv.Itoa(r.OperatorID)
	key, runID := r.IdempotencyKey, r.runID
	r.OperatorID, r.IdempotencyKey, r.runID = 0, "", ""
	var replay *AdtyModelProbeRunSummary
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		receipts := make(map[string]probeConfirmation)
		if _, err := model.ReadOptionStoreJSONForUpdate(tx, store, &receipts); err != nil {
			return err
		}
		if receipts == nil {
			return model.ErrMonitorConflict
		}
		prior, found := receipts[key]
		if found && prior.Request != r {
			return model.ErrMonitorConflict
		}
		if finished == nil {
			if prior.Summary != nil {
				replay = prior.Summary
				return nil
			}
			if found && !prior.Retryable {
				if prior.RunID == "" {
					return ErrAdtyModelProbeAlreadyRunning
				}
				var journal model.AdtyProbeJournal
				foundRun, err := model.ReadOptionStoreJSON(tx, model.ProbeJournalKey(prior.RunID), &journal)
				if err != nil {
					return err
				}
				if !journal.Finished && time.Now().Unix()-prior.Started <= int64(adtyModelProbeScheduledRunTimeout/time.Second) {
					return ErrAdtyModelProbeAlreadyRunning
				}
				if !foundRun {
					return model.ErrMonitorConflict
				}
				recovered := summarizeProbeResults(journal.Results, journal.CheckedAt)
				if recovered.Probed > 0 || recovered.Partial {
					replay = &recovered
					return nil
				}
				if err := model.DeleteOptionStoreKey(tx, model.ProbeJournalKey(prior.RunID)); err != nil {
					return err
				}
			}
			started := time.Now().Unix()
			receipts[key] = probeConfirmation{Request: r, Started: started, RunID: runID}
			// Create the journal with the claim. A crash during preflight leaves an
			// empty, recoverable journal rather than an ambiguous missing record.
			if err := model.WriteOptionStoreJSON(tx, model.ProbeJournalKey(runID), model.AdtyProbeJournal{CheckedAt: started}); err != nil {
				return err
			}
		} else {
			if !found || prior.RunID != runID {
				return model.ErrMonitorConflict
			}
			if finished.Probed == 0 && !finished.Partial {
				prior.Retryable = true
			} else {
				prior.Summary = finished
			}
			prior.RunID = ""
			receipts[key] = prior
			if err := model.DeleteOptionStoreKey(tx, model.ProbeJournalKey(runID)); err != nil {
				return err
			}
			// A stale request cannot evict the current revision's receipts.
			if prior.Summary != nil {
				for id, receipt := range receipts {
					if receipt.Request.ExpectedVersion != r.ExpectedVersion && receipt.Summary != nil && receipt.Summary.CheckedAt < finished.CheckedAt-adtyModelProbeRetentionSeconds {
						delete(receipts, id)
					}
				}
			}
		}
		return model.WriteOptionStoreJSON(tx, store, receipts)
	})
	return replay, err
}

// A fresh manual confirmation may override the interval, but starts a new
// scheduler cooldown even if the browser disconnects before the reply arrives.
func RunAdtyModelProbesOnce(ctx context.Context, request AdtyModelProbeRequest) (AdtyModelProbeRunSummary, error) {
	if !adtyModelProbeRunning.CompareAndSwap(false, true) {
		return AdtyModelProbeRunSummary{}, ErrAdtyModelProbeAlreadyRunning
	}
	defer adtyModelProbeRunning.Store(false)
	release, ok := acquireAdtyModelProbeDistributedLock()
	if !ok {
		return AdtyModelProbeRunSummary{}, ErrAdtyModelProbeAlreadyRunning
	}
	defer release()
	if request.IdempotencyKey == "" {
		return runAdtyModelProbes(ctx, &request)
	}
	request.runID = common.GetUUID()
	prior, err := request.confirmation(ctx, nil)
	if err != nil {
		return AdtyModelProbeRunSummary{}, err
	}
	if prior != nil {
		return *prior, nil
	}
	summary, runErr := runAdtyModelProbes(ctx, &request)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := request.confirmation(finishCtx, &summary); err != nil {
		// Keep the completed journal readable even if the aggregate receipt
		// cannot be updated. The original claim still fences the key.
		journal := model.AdtyProbeJournal{Results: summary.Results, CheckedAt: summary.CheckedAt, Finished: true}
		if writeErr := model.WriteOptionStoreJSON(model.DB.WithContext(finishCtx), model.ProbeJournalKey(request.runID), journal); writeErr != nil {
			common.SysError(common.LogText("manual model probe failed: %s", writeErr.Error()))
		}
		common.SysError(common.LogText("manual model probe failed: %s", err.Error()))
	}
	return summary, runErr
}
