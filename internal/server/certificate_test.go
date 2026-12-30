package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func newKeyPair(t *testing.T, serial int64) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(serial), DNSNames: []string{foreignHost}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalECPrivateKey: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func TestKeepCertificate(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		certFile, keyFile := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		certificate := KeepCertificate(ctx, certFile, keyFile, slog.New(slog.DiscardHandler))
		assertServed := func(step string, want int64, isFailing bool) {
			t.Helper()
			var got int64
			if pair, err := certificate.Get(nil); err == nil {
				got = pair.Leaf.SerialNumber.Int64()
			}
			health := certificate.Health()
			if got != want || (health.LoadError != "") != isFailing || health.LoadFailingSince.IsZero() == isFailing || strings.Contains(health.LoadError, dir) {
				t.Errorf("%s: serial = %d, Health() = %+v, want serial %d, failing %t, no path", step, got, health, want, isFailing)
			}
		}
		writeAndWait := func(certPEM, keyPEM []byte) {
			t.Helper()
			for path, data := range map[string][]byte{certFile: certPEM, keyFile: keyPEM} {
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
			}
			time.Sleep(time.Minute)
			synctest.Wait()
		}
		assertServed("missing files", 0, true)

		firstCert, firstKey := newKeyPair(t, 1)
		writeAndWait(firstCert, firstKey)
		assertServed("files appear", 1, false)

		renewedCert, renewedKey := newKeyPair(t, 2)
		writeAndWait(renewedCert, renewedKey)
		assertServed("renewed pair", 2, false)

		unmatchedCert, _ := newKeyPair(t, 3)
		writeAndWait(unmatchedCert, renewedKey)
		assertServed("wrong key", 2, true)

		writeAndWait(renewedCert, renewedKey)
		assertServed("good pair restored", 2, false)
	})
}
