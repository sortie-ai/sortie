package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sortie-ai/sortie/internal/orchestrator"
)

const (
	certificateCheckInterval = time.Minute
	certificateWarnAhead     = 30 * 24 * time.Hour
)

var errNoCertificate = errors.New("no TLS certificate is loaded")

// Certificate is the TLS certificate and key of the HTTP server.
type Certificate struct {
	certFile string
	keyFile  string
	logger   *slog.Logger

	mu           sync.Mutex
	served       *servedPair // nil until a pair has loaded
	failingSince time.Time
	loadError    string
	loggedErrors []string // by the load failure in force
}

// servedPair holds a certificate that must never change, because handshakes
// keep it without the mutex.
type servedPair struct {
	certificate     tls.Certificate
	certPEM         []byte
	keyPEM          []byte
	warnFrom        time.Time
	isWarningLogged bool
	isEndLogged     bool
}

// KeepCertificate reads both files, and again every minute until ctx ends. It
// returns after the first read. Files that cannot be loaded are not an error of
// the call.
func KeepCertificate(ctx context.Context, certFile, keyFile string, logger *slog.Logger) *Certificate {
	if logger == nil {
		logger = slog.Default()
	}
	c := &Certificate{certFile: certFile, keyFile: keyFile, logger: logger}
	c.check()
	go c.keep(ctx)
	return c
}

// Get answers a TLS handshake. It returns an error while no pair is loaded.
func (c *Certificate) Get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.served == nil {
		return nil, errNoCertificate
	}
	return &c.served.certificate, nil
}

// Health reports the facts behind the attention item. It performs no I/O.
func (c *Certificate) Health() orchestrator.SnapshotCertificate {
	c.mu.Lock()
	defer c.mu.Unlock()
	health := orchestrator.SnapshotCertificate{
		LoadFailingSince: c.failingSince,
		LoadError:        c.loadError,
	}
	if c.served != nil {
		health.WarnFrom = c.served.warnFrom
		health.EndsAt = c.served.certificate.Leaf.NotAfter
	}
	return health
}

func (c *Certificate) keep(ctx context.Context) {
	ticker := time.NewTicker(certificateCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.check()
		}
	}
}

func (c *Certificate) check() {
	// A stalled mount must block neither a handshake nor a caller of Health.
	certPEM, keyPEM, err := c.readFiles()

	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case err != nil:
		c.failLocked(err)
	case c.served != nil && bytes.Equal(certPEM, c.served.certPEM) && bytes.Equal(keyPEM, c.served.keyPEM):
		c.endFailureLocked()
	default:
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			c.failLocked(err)
			break
		}
		c.serveLocked(pair, certPEM, keyPEM)
	}
	c.logEndLocked()
}

func (c *Certificate) readFiles() (certPEM, keyPEM []byte, err error) {
	certPEM, err = readSettingFile("server.tls.cert_file", c.certFile)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err = readSettingFile("server.tls.key_file", c.keyFile)
	return certPEM, keyPEM, err
}

// readSettingFile names setting and never path in its error, which reaches
// every reader of the runtime state.
func readSettingFile(setting, path string) ([]byte, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the operator names the file
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		err = pathErr.Err
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", setting, err)
	}
	return data, nil
}

func (c *Certificate) serveLocked(pair tls.Certificate, certPEM, keyPEM []byte) {
	leaf := pair.Leaf
	warnAhead := min(certificateWarnAhead, leaf.NotAfter.Sub(leaf.NotBefore)/5)
	c.served = &servedPair{
		certificate: pair,
		certPEM:     certPEM,
		keyPEM:      keyPEM,
		warnFrom:    leaf.NotAfter.Add(-warnAhead),
	}
	c.endFailureLocked()

	fingerprint := sha256.Sum256(leaf.Raw)
	c.logger.Info("TLS certificate loaded",
		serialAttr(leaf),
		slog.String("sha256_fingerprint", strings.ReplaceAll(fmt.Sprintf("% X", fingerprint), " ", ":")),
		notAfterAttr(leaf),
	)
}

func (c *Certificate) failLocked(err error) {
	if c.failingSince.IsZero() {
		c.failingSince = time.Now()
	}
	c.loadError = err.Error()
	if slices.Contains(c.loggedErrors, c.loadError) {
		return
	}
	c.loggedErrors = append(c.loggedErrors, c.loadError)
	c.logger.Error("failed to load the TLS certificate",
		slog.String("cert_file", c.certFile),
		slog.String("key_file", c.keyFile),
		slog.Bool("serving_previous", c.served != nil),
		slog.Any("error", err),
	)
}

func (c *Certificate) endFailureLocked() {
	c.failingSince = time.Time{}
	c.loadError = ""
	c.loggedErrors = nil
}

func (c *Certificate) logEndLocked() {
	served := c.served
	if served == nil {
		return
	}
	now := time.Now()
	leaf := served.certificate.Leaf
	hasEnded := !now.Before(leaf.NotAfter)
	switch {
	case hasEnded && !served.isEndLogged:
		served.isEndLogged = true
		c.logger.Warn("TLS certificate has expired", serialAttr(leaf), notAfterAttr(leaf))
	case !hasEnded && !served.isWarningLogged && !now.Before(served.warnFrom):
		served.isWarningLogged = true
		c.logger.Warn("TLS certificate expires soon", serialAttr(leaf), notAfterAttr(leaf))
	}
}

func serialAttr(leaf *x509.Certificate) slog.Attr {
	return slog.String("serial", fmt.Sprintf("%02X", leaf.SerialNumber.Bytes()))
}

func notAfterAttr(leaf *x509.Certificate) slog.Attr {
	return slog.String("not_after", leaf.NotAfter.UTC().Format(time.RFC3339))
}
