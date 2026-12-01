package service

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"golang.org/x/crypto/acme"
)

func adtyEncodeECPrivateKeyPEM(key *ecdsa.PrivateKey) (string, error) {
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), nil
}

func adtyParseECPrivateKeyPEM(raw string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, errors.New("invalid EC private key PEM")
	}
	return x509.ParseECPrivateKey(block.Bytes)
}

func adtyACMEHTTPClient() *http.Client {
	if adtyEdgeACMEHTTPClient != nil {
		return adtyEdgeACMEHTTPClient
	}
	return NewVerifiedDirectNoRedirectHTTPClient(30 * time.Second)
}

var (
	adtyGetEdgeACMEAccount            = model.GetAdtyEdgeACMEAccount
	adtyInsertEdgeACMEAccountIfAbsent = model.InsertAdtyEdgeACMEAccountIfAbsent
)

func adtyLoadOrRegisterACMEAccount(ctx context.Context, env string) (*acme.Client, error) {
	staging := env == model.AdtyEdgeACMEEnvStaging
	dirURL := adtyEdgeACMEDirectoryURL(staging)

	existing, found, err := adtyGetEdgeACMEAccount(model.DB.WithContext(ctx), env)
	if err != nil {
		return nil, err
	}
	var row model.AdtyEdgeACMEAccount
	if found && existing != nil {
		row = *existing
	}

	var key *ecdsa.PrivateKey
	needSave := false
	if found && strings.TrimSpace(row.KeyEncrypted) != "" {
		plainPEM, decErr := model.OpenAdtyPurposeSecret(adtyEdgeACMEAccountPurpose(env), row.KeyEncrypted)
		if decErr != nil {
			return nil, fmt.Errorf("decrypt edge acme account key: %w", decErr)
		}
		key, err = adtyParseECPrivateKeyPEM(plainPEM)
		if err != nil {
			return nil, err
		}
	} else {
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		pemStr, encErr := adtyEncodeECPrivateKeyPEM(key)
		if encErr != nil {
			return nil, encErr
		}
		sealed, sealErr := model.SealAdtyPurposeSecret(adtyEdgeACMEAccountPurpose(env), pemStr)
		if sealErr != nil {
			return nil, sealErr
		}
		row = model.AdtyEdgeACMEAccount{
			Environment:  env,
			KeyEncrypted: sealed,
		}
		needSave = true
	}

	client := &acme.Client{
		Key:          key,
		DirectoryURL: dirURL,
		HTTPClient:   adtyACMEHTTPClient(),
	}

	configuredEmail := strings.TrimSpace(adty_setting.GetResellerSetting().EdgeACMEEmail)
	if strings.TrimSpace(row.AccountURI) == "" {
		regAcct := &acme.Account{}
		if configuredEmail != "" {
			regAcct.Contact = []string{"mailto:" + configuredEmail}
		}
		acct, regErr := client.Register(ctx, regAcct, acme.AcceptTOS)
		if errors.Is(regErr, acme.ErrAccountAlreadyExists) {
			acct, regErr = client.GetReg(ctx, "")
		}
		if regErr != nil {
			return nil, regErr
		}
		if acct != nil {
			row.AccountURI = strings.TrimSpace(acct.URI)
			if len(acct.Contact) > 0 {
				row.ContactEmail = strings.TrimPrefix(strings.TrimSpace(acct.Contact[0]), "mailto:")
			} else if configuredEmail != "" {
				row.ContactEmail = configuredEmail
			}
		}
		needSave = true
	} else if !strings.EqualFold(strings.TrimSpace(row.ContactEmail), configuredEmail) {
		contacts := []string{}
		if configuredEmail != "" {
			contacts = []string{"mailto:" + configuredEmail}
		}
		if _, updErr := client.UpdateReg(ctx, &acme.Account{
			URI:     strings.TrimSpace(row.AccountURI),
			Contact: contacts,
		}); updErr != nil {
			common.SysError(common.LogText("edge acme account contact update failed env=%s: %s", env, updErr.Error()))
		} else {
			row.ContactEmail = configuredEmail
			_ = model.UpdateAdtyEdgeACMEAccountContact(model.DB.WithContext(ctx), env, configuredEmail)
		}
	}

	if needSave {
		// S04-P2-05: Insert only if absent so concurrent registration never overwrites
		// an existing account private key; on conflict re-read the winning account row.
		if !found {
			inserted, createErr := adtyInsertEdgeACMEAccountIfAbsent(model.DB.WithContext(ctx), row)
			if createErr != nil {
				return nil, createErr
			}
			if !inserted {
				winning, winFound, winErr := adtyGetEdgeACMEAccount(model.DB.WithContext(ctx), env)
				if winErr != nil {
					return nil, winErr
				}
				if !winFound || winning == nil {
					return nil, fmt.Errorf("edge acme account for %s not found after insert conflict", env)
				}
				plainPEM, decErr := model.OpenAdtyPurposeSecret(adtyEdgeACMEAccountPurpose(env), winning.KeyEncrypted)
				if decErr != nil {
					return nil, fmt.Errorf("decrypt edge acme account key: %w", decErr)
				}
				winKey, parseErr := adtyParseECPrivateKeyPEM(plainPEM)
				if parseErr != nil {
					return nil, parseErr
				}
				return &acme.Client{
					Key:          winKey,
					DirectoryURL: dirURL,
					HTTPClient:   adtyACMEHTTPClient(),
				}, nil
			}
		} else {
			if err := model.UpdateAdtyEdgeACMEAccountURIIfEmpty(model.DB.WithContext(ctx), env, row.AccountURI); err != nil {
				return nil, err
			}
			if row.ContactEmail != "" {
				_ = model.UpdateAdtyEdgeACMEAccountContact(model.DB.WithContext(ctx), env, row.ContactEmail)
			}
		}
	}
	return client, nil
}

type adtyEdgeIssuedCert struct {
	CertPEM      string
	KeyEncrypted string
	NotBefore    int64
	NotAfter     int64
	Environment  string
}

func adtyIssueEdgeCert(ctx context.Context, cfg *adty_setting.ResellerSetting, cert *model.AdtyEdgeCert, env string) (*adtyEdgeIssuedCert, error) {
	if cert == nil || strings.TrimSpace(cert.CertName) == "" || strings.TrimSpace(cert.AliasFQDN) == "" {
		return nil, common.NewMessage("Edge certificate configuration is incomplete")
	}
	zoneID := strings.TrimSpace(cfg.CloudflareZoneId)
	if _, err := AdtyCloudflare.verifyHostInZone(ctx, zoneID, cert.AliasFQDN, false); err != nil {
		return nil, err
	}
	challengeHost := adtyEdgeChallengeHost(cert.CertName)
	matched, actual, err := adtyEdgeCheckCNAME(ctx, challengeHost, cert.AliasFQDN)
	if err != nil {
		common.SysError(common.LogText("edge cert cname check failed for %s: %s", challengeHost, err.Error()))
		return nil, fmt.Errorf("DNS CNAME check failed for %s", challengeHost)
	}
	if !matched {
		if actual != "" {
			return nil, fmt.Errorf("%w: %s currently points to %s instead of %s", errAdtyEdgeWaitingDNS, challengeHost, actual, cert.AliasFQDN)
		}
		return nil, fmt.Errorf("%w: add CNAME %s -> %s", errAdtyEdgeWaitingDNS, challengeHost, cert.AliasFQDN)
	}

	client, err := adtyLoadOrRegisterACMEAccount(ctx, env)
	if err != nil {
		return nil, err
	}

	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(cert.CertName))
	if err != nil {
		return nil, err
	}

	var createdRecordIDs []string
	defer func() {
		if len(createdRecordIDs) == 0 {
			return
		}
		cleanCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, recID := range createdRecordIDs {
			if delErr := AdtyCloudflare.deleteDNSRecord(cleanCtx, zoneID, recID); delErr != nil {
				common.SysError(common.LogText("edge acme txt cleanup failed for %s: %s", cert.CertName, delErr.Error()))
			}
		}
	}()

	for _, authzURL := range order.AuthzURLs {
		authz, err := client.GetAuthorization(ctx, authzURL)
		if err != nil {
			return nil, err
		}
		if authz.Status == acme.StatusValid {
			continue
		}
		var dnsChal *acme.Challenge
		for _, ch := range authz.Challenges {
			if ch.Type == "dns-01" {
				dnsChal = ch
				break
			}
		}
		if dnsChal == nil {
			return nil, errors.New("ACME authorization does not offer dns-01 challenge")
		}
		txtVal, err := client.DNS01ChallengeRecord(dnsChal.Token)
		if err != nil {
			return nil, err
		}
		recID, err := AdtyCloudflare.createTXTRecord(ctx, zoneID, cert.AliasFQDN, txtVal)
		if err != nil {
			return nil, err
		}
		createdRecordIDs = append(createdRecordIDs, recID)

		adtyWaitEdgeTXTPropagation(ctx, cert.AliasFQDN, txtVal)

		if _, err := client.Accept(ctx, dnsChal); err != nil {
			return nil, err
		}
		if _, err := client.WaitAuthorization(ctx, authz.URI); err != nil {
			return nil, err
		}
	}

	order, err = client.WaitOrder(ctx, order.URI)
	if err != nil {
		return nil, err
	}

	certKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		DNSNames: []string{cert.CertName},
	}, certKey)
	if err != nil {
		return nil, err
	}

	derChain, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, csrDER, true)
	if err != nil {
		return nil, err
	}
	if len(derChain) == 0 {
		return nil, errors.New("ACME server returned empty certificate chain")
	}
	leaf, err := x509.ParseCertificate(derChain[0])
	if err != nil {
		common.SysError(common.LogText("edge cert parse failed for %s: %s", cert.CertName, err.Error()))
		return nil, errors.New("Failed to parse issued edge certificate")
	}
	verifyHost := cert.CertName
	if strings.HasPrefix(verifyHost, "*.") {
		verifyHost = "probe." + strings.TrimPrefix(verifyHost, "*.")
	}
	if err := leaf.VerifyHostname(verifyHost); err != nil {
		common.SysError(common.LogText("edge cert hostname mismatch for %s: %s", cert.CertName, err.Error()))
		return nil, fmt.Errorf("Issued edge certificate does not match %s", cert.CertName)
	}

	var chainBuf bytes.Buffer
	for _, der := range derChain {
		if err := pem.Encode(&chainBuf, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return nil, err
		}
	}
	keyPEM, err := adtyEncodeECPrivateKeyPEM(certKey)
	if err != nil {
		return nil, err
	}
	sealedKey, err := model.SealAdtyPurposeSecret(adtyEdgeCertKeyPurpose(cert.CertName), keyPEM)
	if err != nil {
		return nil, err
	}
	return &adtyEdgeIssuedCert{
		CertPEM:      chainBuf.String(),
		KeyEncrypted: sealedKey,
		NotBefore:    leaf.NotBefore.Unix(),
		NotAfter:     leaf.NotAfter.Unix(),
		Environment:  env,
	}, nil
}
