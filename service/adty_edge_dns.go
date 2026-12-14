package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

const (
	adtyEdgeControlRedisLockKey = "adty:edge:control:lock"
	adtyEdgeControlRedisLockTTL = 35 * time.Second
	adtyEdgeControlUnlockLua    = `if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("DEL", KEYS[1]) else return 0 end`
)

// adtyEdgeControlSem is a context-aware single-flight mutex serializing mainland edge
// DNS switches, failover toggles, and probe state reconciliation within one process.
// Global lock order: model.ResellerWriteMu -> adtyEdgeControlSem.
var adtyEdgeControlSem = make(chan struct{}, 1)

type adtyEdgeControlEpochState struct {
	Epoch uint64 `json:"epoch"`
}

func adtyLoadEdgeControlEpoch(ctx context.Context) uint64 {
	memEpoch := adtyEdgeControlEpoch.Load()
	if model.DB == nil {
		return memEpoch
	}
	if ctx == nil {
		ctx = context.Background()
	}
	row, found, err := model.ReadAdtyEdgeStateRow(model.DB.WithContext(ctx), model.AdtyEdgeStateKeyControlEpoch)
	if err != nil || !found || row == nil || strings.TrimSpace(row.Value) == "" {
		return memEpoch
	}
	var st adtyEdgeControlEpochState
	if err := common.Unmarshal([]byte(row.Value), &st); err != nil {
		return memEpoch
	}
	return max(memEpoch, st.Epoch)
}

// adtyBumpEdgeControlEpochLocked increments the persisted control epoch in a short
// row-locked transaction so all replicas observe manual failover / DNS sync transitions.
// Caller must hold the edge control lock.
func adtyBumpEdgeControlEpochLocked(now time.Time) {
	nextLocal := adtyEdgeControlEpoch.Add(1)
	if model.DB == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var persisted uint64
	err := model.DB.WithContext(saveCtx).Transaction(func(tx *gorm.DB) error {
		row, found, err := model.LockAdtyEdgeStateRow(tx, model.AdtyEdgeStateKeyControlEpoch)
		if err != nil {
			return err
		}
		var st adtyEdgeControlEpochState
		if found && strings.TrimSpace(row.Value) != "" {
			_ = common.Unmarshal([]byte(row.Value), &st)
		}
		next := max(st.Epoch+1, nextLocal)
		encoded, err := common.Marshal(adtyEdgeControlEpochState{Epoch: next})
		if err != nil {
			return err
		}
		if err := model.WriteAdtyEdgeStateRow(tx, model.AdtyEdgeState{
			StateKey:  model.AdtyEdgeStateKeyControlEpoch,
			Value:     string(encoded),
			UpdatedAt: now.Unix(),
		}); err != nil {
			return err
		}
		persisted = next
		return nil
	})
	if err == nil {
		for {
			cur := adtyEdgeControlEpoch.Load()
			if persisted <= cur || adtyEdgeControlEpoch.CompareAndSwap(cur, persisted) {
				break
			}
		}
	} else {
		common.SysError(common.LogText("adty edge bump control epoch failed: %s", err.Error()))
	}
}

// adtyWithEdgeControlLock serializes mainland edge DNS switches, failover toggles,
// and probe state reconciliation without ever holding a PostgreSQL connection or
// session advisory lock across external Cloudflare HTTP calls (B2-P1-04).
// In-process concurrency uses a context-aware single-flight semaphore; cross-replica
// coordination uses a short-lease Redis lock when Redis is enabled, plus short
// row-locked DB transactions when mutating persisted control epoch / state rows.
func adtyWithEdgeControlLock(ctx context.Context, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case adtyEdgeControlSem <- struct{}{}:
		defer func() { <-adtyEdgeControlSem }()
	case <-ctx.Done():
		return ctx.Err()
	}

	if common.RedisEnabled && common.RDB != nil {
		token := common.GetUUID()
		acquired := false
		deadline := time.NewTimer(15 * time.Second)
		defer deadline.Stop()
		for !acquired {
			ok, err := common.RDB.SetNX(ctx, adtyEdgeControlRedisLockKey, token, adtyEdgeControlRedisLockTTL).Result()
			if err != nil {
				// Degrade gracefully to local lock + DB row locks if Redis is transiently unreachable.
				common.SysError(common.LogText("adty edge redis control lock error (falling back to DB row locks): %s", err.Error()))
				break
			}
			if ok {
				acquired = true
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-deadline.C:
				return context.DeadlineExceeded
			case <-time.After(100 * time.Millisecond):
			}
		}
		if acquired {
			defer func() {
				unlockCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				_, _ = common.RDB.Eval(unlockCtx, adtyEdgeControlUnlockLua, []string{adtyEdgeControlRedisLockKey}, token).Result()
			}()
		}
	}
	return fn()
}

// adtyReadPersistedEdgeFailoverToCF reads the authoritative edge_failover_to_cf
// option directly from DB when available so another replica's manual failover
// cannot be overwritten before in-memory OptionMap refresh completes.
func adtyReadPersistedEdgeFailoverToCF(ctx context.Context, fallback bool) bool {
	if model.DB == nil {
		return fallback
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := adty_setting.ResellerSettingModule + ".edge_failover_to_cf"
	var opt model.Option
	res := model.DB.WithContext(ctx).Select("value").Where("key = ?", key).Limit(1).Find(&opt)
	if res.Error != nil || res.RowsAffected == 0 {
		return fallback
	}
	parsed, err := strconv.ParseBool(strings.TrimSpace(opt.Value))
	if err != nil {
		return fallback
	}
	return parsed
}

// AdtyEdgeDNSSyncState records the latest Cloudflare DNS synchronization
// for the mainland edge hostname (e.g. cn.adtyaicf.top).
type AdtyEdgeDNSSyncState struct {
	SyncedAt    int64    `json:"synced_at"`
	Target      string   `json:"target"`
	RecordType  string   `json:"record_type,omitempty"`
	CNAMETarget string   `json:"cname_target,omitempty"`
	IP          string   `json:"ip"`
	IPs         []string `json:"ips,omitempty"`
	Proxied     bool     `json:"proxied"`
	AutoMode    bool     `json:"auto_mode,omitempty"`
	TTL         int      `json:"ttl"`
	RecordID    string   `json:"record_id"`
	RecordIDs   []string `json:"record_ids,omitempty"`
	LastError   string   `json:"last_error"`
}

func adtyEdgeCloudflareFailoverTarget(cfg *adty_setting.ResellerSetting) string {
	if cfg == nil {
		return ""
	}
	if fallback := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.FallbackOrigin)), "."); fallback != "" && !adty_setting.IsReservedOrPlaceholderDomain(fallback) {
		return fallback
	}
	cname := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.CnameTarget)), ".")
	if cname != "" && !adty_setting.IsReservedOrPlaceholderDomain(cname) {
		return cname
	}
	return ""
}

// GetAdtyEdgeDNSSyncState returns the latest recorded DNS sync state, or nil if never synced.
func GetAdtyEdgeDNSSyncState() (*AdtyEdgeDNSSyncState, error) {
	var state AdtyEdgeDNSSyncState
	ok, err := LoadAdtyEdgeState(model.AdtyEdgeStateKeyDNSSync, &state)
	if err != nil || !ok {
		return nil, err
	}
	if len(state.IPs) == 0 && strings.TrimSpace(state.IP) != "" {
		state.IPs = []string{strings.TrimSpace(state.IP)}
	}
	if len(state.RecordIDs) == 0 && strings.TrimSpace(state.RecordID) != "" {
		state.RecordIDs = []string{strings.TrimSpace(state.RecordID)}
	}
	return &state, nil
}

func adtyEdgeCloudflareDNSConfigured(cfg *adty_setting.ResellerSetting) bool {
	return cfg != nil &&
		strings.TrimSpace(cfg.CloudflareApiToken) != "" &&
		strings.TrimSpace(cfg.CloudflareZoneId) != ""
}

func validateAdtyEdgeMainlandDNSTarget(cfg *adty_setting.ResellerSetting, proxied bool) (string, []string, error) {
	if !adtyEdgeCloudflareDNSConfigured(cfg) {
		return "", nil, common.NewMessage("Configure Cloudflare credentials before syncing mainland edge DNS")
	}
	target := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.DomainMainlandTarget)), ".")
	if target == "" || adty_setting.IsReservedOrPlaceholderDomain(target) {
		return "", nil, common.NewMessage("Configure the mainland CNAME target before syncing edge DNS")
	}
	cnameTarget := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.CnameTarget)), ".")
	fallbackOrigin := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.FallbackOrigin)), ".")
	if target == cnameTarget || target == fallbackOrigin {
		return "", nil, common.NewMessage("Mainland CNAME target cannot be the same as the Cloudflare CNAME target or fallback origin")
	}
	ips := cfg.EffectiveEdgeNodeIPs()
	for _, ip := range ips {
		if !adty_setting.ValidPublicEdgeIPv4(ip) {
			return "", nil, common.NewMessage("Edge node IP {{ip}} must be a valid public IPv4 address", map[string]any{"ip": ip})
		}
	}
	if proxied {
		if adtyEdgeCloudflareFailoverTarget(cfg) == "" {
			return "", nil, common.NewMessage("Configure fallback origin or Cloudflare CNAME target before enabling Cloudflare failover")
		}
		return target, ips, nil
	}
	if len(ips) == 0 {
		return "", nil, common.NewMessage("Configure at least one valid public IPv4 edge node address")
	}
	return target, ips, nil
}

func adtyBuildLiveEdgeDNSState(target string, live []AdtyCloudflareDNSRecord, autoMode bool) (AdtyEdgeDNSSyncState, bool) {
	var cnames []AdtyCloudflareDNSRecord
	var aRecs []AdtyCloudflareDNSRecord
	for _, rec := range live {
		recName := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rec.Name)), ".")
		if recName != "" && recName != target {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(rec.Type)) {
		case "CNAME":
			cnames = append(cnames, rec)
		case "A":
			aRecs = append(aRecs, rec)
		}
	}
	if len(cnames) > 0 {
		primary := cnames[0]
		ids := make([]string, 0, len(cnames))
		for _, rec := range cnames {
			if rec.Id != "" {
				ids = append(ids, rec.Id)
			}
		}
		return AdtyEdgeDNSSyncState{
			Target:      target,
			RecordType:  "CNAME",
			CNAMETarget: strings.TrimSuffix(strings.ToLower(strings.TrimSpace(primary.Content)), "."),
			Proxied:     primary.Proxied,
			AutoMode:    autoMode,
			TTL:         primary.TTL,
			RecordID:    primary.Id,
			RecordIDs:   ids,
		}, true
	}
	if len(aRecs) > 0 {
		ips := make([]string, 0, len(aRecs))
		ids := make([]string, 0, len(aRecs))
		for _, rec := range aRecs {
			if ip := strings.TrimSpace(rec.Content); ip != "" {
				ips = append(ips, ip)
			}
			if rec.Id != "" {
				ids = append(ids, rec.Id)
			}
		}
		firstIP := ""
		if len(ips) > 0 {
			firstIP = ips[0]
		}
		return AdtyEdgeDNSSyncState{
			Target:     target,
			RecordType: "A",
			IP:         firstIP,
			IPs:        ips,
			Proxied:    aRecs[0].Proxied,
			AutoMode:   autoMode,
			TTL:        aRecs[0].TTL,
			RecordID:   aRecs[0].Id,
			RecordIDs:  ids,
		}, true
	}
	return AdtyEdgeDNSSyncState{
		Target:   target,
		AutoMode: autoMode,
	}, false
}

// syncAdtyEdgeMainlandDNSWithIPs reconciles the mainland target DNS record(s) in Cloudflare DNS
// and records the resulting sync state. When proxied=true (Cloudflare failover), it switches the
// mainland hostname to a proxied CNAME pointing at fallback_origin (or cname_target) so non-SaaS
// hostnames such as the main site never route back to dead HK edge IPs; when both targets are
// missing it refuses with a configuration error instead of degrading to a proxied A record.
// Caller must hold the edge control lock.
func syncAdtyEdgeMainlandDNSWithIPs(ctx context.Context, cfg *adty_setting.ResellerSetting, ips []string, proxied bool, autoMode bool) (*AdtyEdgeDNSSyncState, error) {
	target, configuredIPs, err := validateAdtyEdgeMainlandDNSTarget(cfg, proxied)
	if err != nil {
		return nil, err
	}
	targetIPs := adty_setting.NormalizeEdgeNodeIPs(ips)
	if len(targetIPs) == 0 {
		targetIPs = configuredIPs
	}
	for _, ip := range targetIPs {
		if !adty_setting.ValidPublicEdgeIPv4(ip) {
			return nil, common.NewMessage("Edge node IP {{ip}} must be a valid public IPv4 address", map[string]any{"ip": ip})
		}
	}
	now := time.Now()
	prev, _ := GetAdtyEdgeDNSSyncState()

	recordErrorState := func(err error, fallbackState AdtyEdgeDNSSyncState) (*AdtyEdgeDNSSyncState, error) {
		userErr := err
		var msg *common.Message
		if !errors.As(err, &msg) {
			userErr = adtyCloudflareUserError(err)
		}
		errState := fallbackState
		// Re-query live Cloudflare records so failed partial mutations never stamp stale deleted
		// prev record IDs/targets into operational state.
		readCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		liveRecs, liveErr := AdtyCloudflare.listDNSRecords(readCtx, cfg.CloudflareZoneId, "", target)
		cancel()
		if liveErr == nil {
			liveState, hasRecords := adtyBuildLiveEdgeDNSState(target, liveRecs, autoMode)
			errState = liveState
			if prev != nil && hasRecords {
				errState.SyncedAt = prev.SyncedAt
			}
		} else {
			errState = AdtyEdgeDNSSyncState{
				Target:   target,
				AutoMode: autoMode,
			}
			if prev != nil {
				errState.SyncedAt = prev.SyncedAt
			}
		}
		errState.LastError = userErr.Error()
		_ = SaveAdtyEdgeState(model.AdtyEdgeStateKeyDNSSync, errState, now)
		return nil, userErr
	}

	if proxied {
		failoverCNAME := adtyEdgeCloudflareFailoverTarget(cfg)
		if failoverCNAME == "" {
			return nil, common.NewMessage("Configure fallback origin or Cloudflare CNAME target before enabling Cloudflare failover")
		}
		rec, err := AdtyCloudflare.upsertCNAMERecord(ctx, cfg.CloudflareZoneId, target, failoverCNAME, true)
		if err != nil {
			return recordErrorState(err, AdtyEdgeDNSSyncState{
				Target:      target,
				RecordType:  "CNAME",
				CNAMETarget: failoverCNAME,
				Proxied:     true,
				AutoMode:    autoMode,
			})
		}
		cnameContent := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(rec.Content)), ".")
		if cnameContent == "" {
			cnameContent = failoverCNAME
		}
		ttl := rec.TTL
		if ttl <= 0 {
			ttl = 1
		}
		var recordIDs []string
		if rec.Id != "" {
			recordIDs = []string{rec.Id}
		}
		state := AdtyEdgeDNSSyncState{
			SyncedAt:    now.Unix(),
			Target:      target,
			RecordType:  "CNAME",
			CNAMETarget: cnameContent,
			Proxied:     rec.Proxied,
			AutoMode:    autoMode,
			TTL:         ttl,
			RecordID:    rec.Id,
			RecordIDs:   recordIDs,
			LastError:   "",
		}
		if err := SaveAdtyEdgeState(model.AdtyEdgeStateKeyDNSSync, state, now); err != nil {
			return &state, err
		}
		return &state, nil
	}
	if len(targetIPs) == 0 {
		return nil, common.NewMessage("Configure at least one valid public IPv4 edge node address")
	}

	recs, err := AdtyCloudflare.upsertARecords(ctx, cfg.CloudflareZoneId, target, targetIPs, false)
	if err != nil {
		return recordErrorState(err, AdtyEdgeDNSSyncState{
			Target:     target,
			RecordType: "A",
			IP:         targetIPs[0],
			IPs:        targetIPs,
			Proxied:    proxied,
			AutoMode:   autoMode,
		})
	}

	syncedIPs := make([]string, 0, len(recs))
	recordIDs := make([]string, 0, len(recs))
	firstIP := targetIPs[0]
	firstID := ""
	ttl := 60
	if proxied {
		ttl = 1
	}
	for i, rec := range recs {
		ip := strings.TrimSpace(rec.Content)
		if ip == "" && i < len(targetIPs) {
			ip = targetIPs[i]
		}
		syncedIPs = append(syncedIPs, ip)
		if rec.Id != "" {
			recordIDs = append(recordIDs, rec.Id)
		}
		if i == 0 {
			firstIP = ip
			firstID = rec.Id
			if rec.TTL > 0 {
				ttl = rec.TTL
			}
		}
	}
	actualProxied := proxied
	if len(recs) > 0 {
		actualProxied = recs[0].Proxied
	}
	state := AdtyEdgeDNSSyncState{
		SyncedAt:   now.Unix(),
		Target:     target,
		RecordType: "A",
		IP:         firstIP,
		IPs:        syncedIPs,
		Proxied:    actualProxied,
		AutoMode:   autoMode,
		TTL:        ttl,
		RecordID:   firstID,
		RecordIDs:  recordIDs,
		LastError:  "",
	}
	if err := SaveAdtyEdgeState(model.AdtyEdgeStateKeyDNSSync, state, now); err != nil {
		return &state, err
	}
	return &state, nil
}

// adtyLoadPersistedEdgeFailoverToCF reads the authoritative edge_failover_to_cf option from the
// database. Unlike adtyReadPersistedEdgeFailoverToCF it never guesses: a read or parse failure is
// returned, so a caller that is about to rewrite DNS stops instead of deciding from a stale local
// snapshot. A missing row is the default (direct edge).
func adtyLoadPersistedEdgeFailoverToCF(ctx context.Context) (bool, error) {
	if model.DB == nil {
		return false, errors.New("database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := adty_setting.ResellerSettingModule + ".edge_failover_to_cf"
	var opt model.Option
	res := model.DB.WithContext(ctx).Select("value").Where("key = ?", key).Limit(1).Find(&opt)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	return strconv.ParseBool(strings.TrimSpace(opt.Value))
}

// SyncAdtyEdgeMainlandDNS synchronizes the configured mainland target A record(s)
// in Cloudflare DNS according to the current edge_node_ips and the persisted edge_failover_to_cf setting.
// The switch is read from the database inside the control lock, never from this replica's in-memory
// snapshot, which may not have received another replica's manual failover yet.
// Manual sync resets any auto-ejection flags and restores all configured nodes unless manual
// Cloudflare failover is enabled.
func SyncAdtyEdgeMainlandDNS(ctx context.Context) (*AdtyEdgeDNSSyncState, error) {
	var state *AdtyEdgeDNSSyncState
	err := adtyWithEdgeControlLock(ctx, func() error {
		cfg := resellerSetting()
		failoverToCF, err := adtyLoadPersistedEdgeFailoverToCF(ctx)
		if err != nil {
			return err
		}
		_, ips, err := validateAdtyEdgeMainlandDNSTarget(cfg, failoverToCF)
		if err != nil {
			return err
		}
		now := time.Now()
		synced, syncErr := syncAdtyEdgeMainlandDNSWithIPs(ctx, cfg, ips, failoverToCF, false)
		state = synced
		if syncErr != nil {
			if synced != nil {
				adtyBumpEdgeControlEpochLocked(now)
			}
			return syncErr
		}
		resetAdtyEdgeAutoFailoverStateLocked(ips, failoverToCF, now)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return state, nil
}

// SetAdtyEdgeFailover switches the mainland target between direct HK edge (grey cloud, TTL 60)
// and Cloudflare failover proxy (orange cloud, auto TTL), updating Cloudflare DNS first so the
// stored switch always reflects the live DNS state.
func SetAdtyEdgeFailover(ctx context.Context, failoverToCF bool) (*AdtyEdgeDNSSyncState, error) {
	// Enforce global lock order: model.ResellerWriteMu -> adtyEdgeProbeMu (and PG advisory lock).
	// UpdateAdtyResellerSettings holds ResellerWriteMu while calling SyncAdtyEdgeMainlandDNS
	// (which acquires adtyEdgeProbeMu), so acquiring ResellerWriteMu first prevents AB-BA
	// deadlocks and serializes manual failover against concurrent settings writes.
	model.ResellerWriteMu.Lock()
	defer model.ResellerWriteMu.Unlock()

	var state *AdtyEdgeDNSSyncState
	err := adtyWithEdgeControlLock(ctx, func() error {
		cfg := resellerSetting()
		_, ips, err := validateAdtyEdgeMainlandDNSTarget(cfg, failoverToCF)
		if err != nil {
			return err
		}
		now := time.Now()
		synced, syncErr := syncAdtyEdgeMainlandDNSWithIPs(ctx, cfg, ips, failoverToCF, false)
		state = synced
		if syncErr != nil {
			if synced != nil {
				adtyBumpEdgeControlEpochLocked(now)
			}
			return syncErr
		}
		key := adty_setting.ResellerSettingModule + ".edge_failover_to_cf"
		options := map[string]string{key: strconv.FormatBool(failoverToCF)}

		// Persist the failover option using a detached timeout context so a completed
		// Cloudflare DNS switch is not split from DB state if the HTTP caller timed out.
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer saveCancel()
		if err := model.DB.WithContext(saveCtx).Transaction(func(tx *gorm.DB) error {
			if err := model.LockResellerOptionsTx(tx); err != nil {
				return err
			}
			return model.SaveOptionsTx(tx, options)
		}); err != nil {
			adtyBumpEdgeControlEpochLocked(now)
			return err
		}
		if err := model.ApplyOptionValues(options); err != nil {
			adtyBumpEdgeControlEpochLocked(now)
			return err
		}
		InvalidateAdtySiteCache()
		resetAdtyEdgeAutoFailoverStateLocked(ips, failoverToCF, now)
		return nil
	})
	if err != nil {
		return state, err
	}
	return state, nil
}
