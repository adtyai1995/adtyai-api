package controller

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Setup struct {
	Status       bool   `json:"status"`
	RootInit     bool   `json:"root_init"`
	DatabaseType string `json:"database_type"`
}

type SetupRequest struct {
	Username           string `json:"username"`
	Password           string `json:"password"`
	ConfirmPassword    string `json:"confirmPassword"`
	SelfUseModeEnabled bool   `json:"SelfUseModeEnabled"`
	DemoSiteEnabled    bool   `json:"DemoSiteEnabled"`
	SetupToken         string `json:"setup_token"`
}

var (
	setupCompletionMu    sync.Mutex
	setupStateMu         sync.RWMutex
	setupCompletedAtomic atomic.Bool
	setupCompletedDB     atomic.Pointer[gorm.DB]
)

func getSetupCompletedFlag() bool {
	setupStateMu.RLock()
	val := constant.Setup
	setupStateMu.RUnlock()
	return val
}

func setSetupCompletedFlag(completed bool, db *gorm.DB) {
	setupStateMu.Lock()
	constant.Setup = completed
	setupStateMu.Unlock()
	setupCompletedAtomic.Store(completed)
	if completed && db != nil {
		setupCompletedDB.Store(db)
	} else {
		setupCompletedDB.Store(nil)
	}
}

// isSetupCompleted returns the current initialization state safely without racing on
// constant.Setup. Once initialization has been confirmed for the active DB handle,
// it uses the in-memory atomic fast path.
func isSetupCompleted() bool {
	db := model.DB
	if db != nil && setupCompletedAtomic.Load() && setupCompletedDB.Load() == db {
		return true
	}
	return getSetupCompletedFlag()
}

func getExistingRootUser() (*model.User, error) {
	if model.DB == nil {
		return nil, nil
	}
	var root model.User
	err := model.DB.Where("role = ?", common.RoleRootUser).Order("id").First(&root).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &root, nil
}

func getPersistedSetupOptions() (selfUse bool, demoSite bool, serverAddress string, ok bool) {
	if model.DB == nil {
		return false, false, "", false
	}
	var opts []model.Option
	if err := model.DB.Where(map[string]any{"key": []string{"SelfUseModeEnabled", "DemoSiteEnabled", "ServerAddress"}}).Find(&opts).Error; err != nil {
		return false, false, "", false
	}
	var hasSelfUse, hasDemo bool
	for _, opt := range opts {
		switch opt.Key {
		case "SelfUseModeEnabled":
			hasSelfUse = true
			selfUse = opt.Value == "true"
		case "DemoSiteEnabled":
			hasDemo = true
			demoSite = opt.Value == "true"
		case "ServerAddress":
			serverAddress = strings.TrimSpace(opt.Value)
		}
	}
	return selfUse, demoSite, serverAddress, hasSelfUse && hasDemo
}

func applySetupMemoryOptions(selfUse, demoSite bool, serverAddress string) {
	operation_setting.SetSelfUseModeEnabled(selfUse)
	operation_setting.SetDemoSiteEnabled(demoSite)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap != nil {
		common.OptionMap["SelfUseModeEnabled"] = boolToString(selfUse)
		common.OptionMap["DemoSiteEnabled"] = boolToString(demoSite)
		if serverAddress != "" {
			common.OptionMap["ServerAddress"] = serverAddress
		}
	}
	if serverAddress != "" {
		system_setting.ServerAddress = serverAddress
	}
	common.OptionMapRWMutex.Unlock()
}

// syncSetupStateFromDB reconciles in-memory setup state with persisted DB state.
// Setup is only considered complete in DB when a live Root user exists, both
// operation mode options have been persisted, and the setup completion row exists.
func syncSetupStateFromDB() bool {
	db := model.DB
	if db == nil {
		return getSetupCompletedFlag()
	}
	if setupCompletedAtomic.Load() && setupCompletedDB.Load() == db && getSetupCompletedFlag() {
		return true
	}
	rootExists := model.RootUserExists()
	setupRow := model.GetSetup()
	selfUse, demoSite, serverAddress, optionsOK := getPersistedSetupOptions()
	if rootExists && setupRow != nil && optionsOK {
		applySetupMemoryOptions(selfUse, demoSite, serverAddress)
		setSetupCompletedFlag(true, db)
		return true
	}
	if rootExists || setupRow != nil {
		// Half-initialized DB state: never leave in-memory Setup=true blocking recovery.
		setSetupCompletedFlag(false, nil)
		return false
	}
	return getSetupCompletedFlag()
}

func GetSetup(c *gin.Context) {
	completed := syncSetupStateFromDB()
	setup := Setup{
		Status: completed,
	}
	if completed {
		c.JSON(200, gin.H{
			"success": true,
			"data":    setup,
		})
		return
	}
	setup.RootInit = model.RootUserExists()
	setup.DatabaseType = string(common.MainDatabaseType())
	c.JSON(200, gin.H{
		"success": true,
		"data":    setup,
	})
}

func PostSetup(c *gin.Context) {
	// The in-memory flag is per process. Another instance, or a restart that
	// already completed all setup records, must not accept another anonymous write.
	if syncSetupStateFromDB() {
		common.ApiErrorT(c, "The system is already initialized")
		return
	}

	var req SetupRequest
	err := c.ShouldBindJSON(&req)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	req.Username = strings.TrimSpace(req.Username)

	existingRoot, err := getExistingRootUser()
	if err != nil {
		common.SysError(common.LogText("setup check root user failed: %v", err))
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}

	if existingRoot != nil {
		// Root was already committed in an earlier attempt whose trailing option
		// or setup-row write failed (or by a concurrent winner). Only a retry
		// presenting the established Root credentials may finish the tail;
		// enforce brute-force lockout on the Root account and never reset its password.
		if common.LoginLockedUser(existingRoot.Id) || common.LoginLocked(existingRoot.Username) {
			common.ApiErrorT(c, "The system is already initialized")
			return
		}
		// Checking the lock and counting a failure are separate steps: take an
		// in-flight slot before the comparison, as the login does, so a burst of
		// concurrent retries cannot each get a guess past the failure limit.
		attempt, attemptOK := common.BeginLoginAttempt(existingRoot.Username, existingRoot.SiteId, existingRoot.Id)
		if !attemptOK {
			common.ApiErrorT(c, "The system is already initialized")
			return
		}
		defer attempt.Done()
		if req.Username == "" || req.Username != existingRoot.Username ||
			req.Password == "" || req.Password != req.ConfirmPassword ||
			!common.ValidatePasswordAndHash(req.Password, existingRoot.Password) {
			_ = common.RecordLoginFailureUser(existingRoot.Id)
			_ = common.RecordLoginFailure(existingRoot.Username)
			common.ApiErrorT(c, "The system is already initialized")
			return
		}
		common.ClearLoginFailuresUser(existingRoot.Id)
		common.ClearLoginFailures(existingRoot.Username)
	} else {
		// Only the deployer may claim the first Root. Persisted completion
		// makes this installation token unusable after setup succeeds.
		expected := os.Getenv("ADTY_SETUP_TOKEN")
		want, supplied := sha256.Sum256([]byte(expected)), sha256.Sum256([]byte(req.SetupToken))
		if len(expected) < 32 || len(req.SetupToken) > 1024 || subtle.ConstantTimeCompare(want[:], supplied[:]) != 1 {
			common.ApiErrorT(c, "The installation token is missing or invalid. Ask the server administrator.")
			return
		}
		if req.Username == "" || !model.ValidateUsernameNoControl(req.Username) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		// Same username rule as registration: at most 20 characters, and no @.
		if len(req.Username) > 20 {
			common.ApiErrorT(c, "Username must be {{max}} characters or fewer", map[string]any{"max": 20})
			return
		}
		if err := common.Validate.StructPartial(&model.User{Username: req.Username}, "Username"); err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		// Validate password
		if req.Password != req.ConfirmPassword {
			common.ApiErrorT(c, "Passwords do not match")
			return
		}

		if err := common.ValidateNewAccountPassword(req.Password); err != nil {
			common.ApiError(c, err)
			return
		}

		// Create root user
		hashedPassword, err := common.HashAccountPassword(req.Password)
		if err != nil {
			common.SysError(common.LogText("setup hash password failed: %v", err))
			common.ApiErrorT(c, "Database error, please contact the administrator")
			return
		}
		rootUser := model.User{
			Username:    req.Username,
			Password:    hashedPassword,
			Role:        common.RoleRootUser,
			Status:      common.UserStatusEnabled,
			DisplayName: "Root User",
			Quota:       100000000,
		}
		err = model.CreateRootUserIfAbsent(&rootUser)
		if err != nil {
			common.SysError(common.LogText("setup create root user failed: %v", err))
			common.ApiErrorT(c, "Database error, please contact the administrator")
			return
		}
		currentRoot, err := getExistingRootUser()
		if err != nil || currentRoot == nil {
			if err != nil {
				common.SysError(common.LogText("setup verify root user failed: %v", err))
			}
			common.ApiErrorT(c, "Database error, please contact the administrator")
			return
		}
		if currentRoot.Username != req.Username || !common.ValidatePasswordAndHash(req.Password, currentRoot.Password) {
			syncSetupStateFromDB()
			common.ApiErrorT(c, "The system is already initialized")
			return
		}
	}

	setupCompletionMu.Lock()
	defer setupCompletionMu.Unlock()

	if syncSetupStateFromDB() {
		common.ApiErrorT(c, "The system is already initialized")
		return
	}

	prevSelfUse := operation_setting.GetSelfUseModeEnabled()
	prevDemoSite := operation_setting.GetDemoSiteEnabled()
	common.OptionMapRWMutex.RLock()
	prevSelfOpt, hadSelfOpt := common.OptionMap["SelfUseModeEnabled"]
	prevDemoOpt, hadDemoOpt := common.OptionMap["DemoSiteEnabled"]
	common.OptionMapRWMutex.RUnlock()

	restoreMemory := func() {
		operation_setting.SetSelfUseModeEnabled(prevSelfUse)
		operation_setting.SetDemoSiteEnabled(prevDemoSite)
		common.OptionMapRWMutex.Lock()
		if common.OptionMap != nil {
			if hadSelfOpt {
				common.OptionMap["SelfUseModeEnabled"] = prevSelfOpt
			} else {
				delete(common.OptionMap, "SelfUseModeEnabled")
			}
			if hadDemoOpt {
				common.OptionMap["DemoSiteEnabled"] = prevDemoOpt
			} else {
				delete(common.OptionMap, "DemoSiteEnabled")
			}
		}
		common.OptionMapRWMutex.Unlock()
		setSetupCompletedFlag(false, nil)
	}

	initialServerAddress := service.AdtyResolveInitialServerAddress(c.Request.Host)
	persistedServerAddress := ""

	// Atomically persist setup options and setup marker under a PostgreSQL
	// transaction advisory lock so concurrent replicas cannot race or half-init.
	errAlreadyInitialized := errors.New("system already initialized")
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('adty:system:setup'))").Error; err != nil {
				return err
			}
		}
		_, setupErr := model.GetSetupTxWithErr(tx)
		if setupErr == nil {
			optionsOK, optErr := model.SetupModeOptionsPersistedTx(tx)
			if optErr != nil {
				return optErr
			}
			if optionsOK {
				return errAlreadyInitialized
			}
		} else if !errors.Is(setupErr, gorm.ErrRecordNotFound) {
			return setupErr
		}
		setupOptions := map[string]string{
			"SelfUseModeEnabled": boolToString(req.SelfUseModeEnabled),
			"DemoSiteEnabled":    boolToString(req.DemoSiteEnabled),
		}
		persistedServerAddress = ""
		if initialServerAddress != "" {
			var existingServerOpt model.Option
			serverOptErr := tx.Where(map[string]any{"key": "ServerAddress"}).First(&existingServerOpt).Error
			if serverOptErr != nil && !errors.Is(serverOptErr, gorm.ErrRecordNotFound) {
				return serverOptErr
			}
			if errors.Is(serverOptErr, gorm.ErrRecordNotFound) || service.AdtyIsDefaultServerAddressValue(existingServerOpt.Value) {
				if err := service.ValidateAdtyChatDomainSeparation(initialServerAddress); err != nil {
					return err
				}
				setupOptions["ServerAddress"] = initialServerAddress
				persistedServerAddress = initialServerAddress
			}
		}
		if err := model.SaveOptionsTx(tx, setupOptions); err != nil {
			return err
		}
		setup := model.Setup{
			ID:            1,
			Version:       common.Version,
			InitializedAt: time.Now().Unix(),
		}
		return model.SaveSetupTx(tx, &setup)
	})
	if err != nil {
		restoreMemory()
		if errors.Is(err, service.ErrAdtyChatUnavailable) {
			common.ApiError(c, err)
			return
		}
		if errors.Is(err, errAlreadyInitialized) {
			syncSetupStateFromDB()
			common.ApiErrorT(c, "The system is already initialized")
			return
		}
		common.SysError(common.LogText("setup atomic commit failed: %v", err))
		common.ApiErrorT(c, "Database error, please contact the administrator")
		return
	}

	// Only mark in-memory setup complete after root, options, and setup row are all persisted.
	applySetupMemoryOptions(req.SelfUseModeEnabled, req.DemoSiteEnabled, persistedServerAddress)
	if persistedServerAddress != "" {
		common.OptionMapRWMutex.RLock()
		optionMapReady := common.OptionMap != nil
		common.OptionMapRWMutex.RUnlock()
		if optionMapReady {
			if applyErr := model.ApplyOptionValues(map[string]string{"ServerAddress": persistedServerAddress}); applyErr != nil {
				common.SysError(common.LogText("apply initial ServerAddress option failed: %v", applyErr))
			}
		} else {
			common.OptionMapRWMutex.Lock()
			system_setting.ServerAddress = persistedServerAddress
			common.OptionMapRWMutex.Unlock()
		}
	}
	model.PublishOptionsReload()
	setSetupCompletedFlag(true, model.DB)

	common.ApiSuccessT(c, "System initialized successfully", nil)
}

func boolToString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
