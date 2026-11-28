package common

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const purposeKeyHKDFSalt = "adtyai-purpose-key-v1"

// DerivePurposeKey derives a domain-separated 32-byte key from CryptoSecret
// using HKDF-SHA256 so distinct subsystems never reuse the raw secret directly.
func DerivePurposeKey(purpose string) []byte {
	secret := []byte(CryptoSecret)
	if len(secret) == 0 {
		secret = []byte(SessionSecret)
	}
	key, err := hkdf.Key(sha256.New, secret, []byte(purposeKeyHKDFSalt), purpose, 32)
	if err != nil {
		h := hmac.New(sha256.New, secret)
		h.Write([]byte(purposeKeyHKDFSalt + ":"))
		h.Write([]byte(purpose))
		return h.Sum(nil)
	}
	return key
}

func GenerateHMACWithKey(key []byte, data string) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return hex.EncodeToString(h.Sum(nil))
}

func GenerateHMAC(data string) string {
	h := hmac.New(sha256.New, []byte(CryptoSecret))
	h.Write([]byte(data))
	return hex.EncodeToString(h.Sum(nil))
}

func Password2Hash(password string) (string, error) {
	passwordBytes := []byte(password)
	hashedPassword, err := bcrypt.GenerateFromPassword(passwordBytes, bcrypt.DefaultCost)
	return string(hashedPassword), err
}

func ValidatePasswordAndHash(password string, hash string) bool {
	if strings.HasPrefix(hash, "$argon2id$") {
		return validateArgon2AccountPassword(password, hash)
	}
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	return err == nil
}
