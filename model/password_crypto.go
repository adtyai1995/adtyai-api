package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	activeLoginEncryptionKeySlot = "active"
	// loginEncryptionKeyPurpose binds the sealed key material to this one use,
	// so a ciphertext copied from any other adty secret cannot be opened here.
	loginEncryptionKeyPurpose = "login-encryption-key"
	adtyStoreLoginEncKeyOpt   = AdtyStoreOptionPrefix + "login_encryption_key." + activeLoginEncryptionKeySlot
)

// LoginEncryptionKey represents internal sealed key material used by the browser
// login protocol, stored under an internal options key (never exposed via /api/option/).
type LoginEncryptionKey struct {
	ID            uint   `json:"-"`
	Slot          string `json:"-"`
	PrivateKeyPEM string `json:"-"`
}

func sealLoginEncryptionKeyPEM(privateKeyPEM string) (string, error) {
	sealed, err := SealAdtyPurposeSecret(loginEncryptionKeyPurpose, privateKeyPEM)
	if err != nil {
		return "", fmt.Errorf("password encryption key needs CRYPTO_SECRET of at least 32 bytes to be stored sealed: %w", err)
	}
	return sealed, nil
}

func openLoginEncryptionKeyPEMRaw(raw string) (string, error) {
	if strings.HasPrefix(raw, adtySecretPrefix) {
		privateKeyPEM, err := OpenAdtyPurposeSecret(loginEncryptionKeyPurpose, raw)
		if err != nil {
			return "", fmt.Errorf("decrypt password encryption key: %w", err)
		}
		return privateKeyPEM, nil
	}
	if strings.HasPrefix(raw, "adty:secret:") {
		return "", errors.New("password encryption key is sealed in an unsupported secret format")
	}
	sealed, err := sealLoginEncryptionKeyPEM(raw)
	if err != nil {
		return "", err
	}
	if err := WriteOptionStoreRaw(DB, adtyStoreLoginEncKeyOpt, sealed); err != nil {
		return "", fmt.Errorf("encrypt password encryption key at rest: %w", err)
	}
	return raw, nil
}

// InitPasswordEncryption loads the shared login-encryption key from the internal
// options store. Concurrent replicas converge through the unique option key.
func InitPasswordEncryption() error {
	raw, found, err := ReadOptionStoreRaw(DB, adtyStoreLoginEncKeyOpt, false)
	if err != nil {
		return fmt.Errorf("read password encryption key: %w", err)
	}
	if found && strings.TrimSpace(raw) != "" {
		privateKeyPEM, err := openLoginEncryptionKeyPEMRaw(raw)
		if err != nil {
			return err
		}
		if err := common.LoadPasswordEncryptionPrivateKey(privateKeyPEM); err != nil {
			return fmt.Errorf("load persisted password encryption key: %w", err)
		}
		return nil
	}

	privateKeyPEM, err := common.GeneratePasswordEncryptionPrivateKey()
	if err != nil {
		return err
	}
	sealed, err := sealLoginEncryptionKeyPEM(privateKeyPEM)
	if err != nil {
		return err
	}
	if _, err := InsertOptionStoreRawIfAbsent(DB, adtyStoreLoginEncKeyOpt, sealed); err != nil {
		return fmt.Errorf("persist password encryption key: %w", err)
	}

	raw, found, err = ReadOptionStoreRaw(DB, adtyStoreLoginEncKeyOpt, false)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return fmt.Errorf("reload password encryption key: %w", err)
	}
	privateKeyPEM, err = openLoginEncryptionKeyPEMRaw(raw)
	if err != nil {
		return err
	}
	if err := common.LoadPasswordEncryptionPrivateKey(privateKeyPEM); err != nil {
		return fmt.Errorf("load persisted password encryption key: %w", err)
	}
	return nil
}
