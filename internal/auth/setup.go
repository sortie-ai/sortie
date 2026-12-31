package auth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/storage"
)

const setupPagePath = "/ui/setup"

// An exchange has no back-off, so a chosen token needs room for 128 random
// bits, and only characters that stand unescaped in a URL fragment.
const (
	minSetupTokenLength   = 32
	maxSetupTokenLength   = 256
	setupTokenPunctuation = "-._+/="
)

// Errors of [Accounts.StartSetup] and [Accounts.SetupLink].
var (
	ErrSetupTokenForm = errors.New("SORTIE_SETUP_TOKEN needs 32 to 256 characters from A-Z, a-z, 0-9, and -._+/=")
	ErrNoLinkAddress  = errors.New("no address serves a setup link")
)

// SetupByCommand reports whether sortie admin reaches this process.
func (a *Accounts) SetupByCommand() bool {
	return a.settings.HostSocket
}

// StartSetup replaces the setup token with chosen, or with a random one when
// chosen is empty, writes it to the setup file, and returns its link. The link
// is empty when the store takes no setup token at a start. Call it only with a
// TCP listener. It returns ErrSetupTokenForm or a store error.
func (a *Accounts) StartSetup(ctx context.Context, chosen string) (link string, err error) {
	state, err := a.reads.GetAuthState(ctx)
	if err != nil {
		return "", fmt.Errorf("start setup: %w", err)
	}
	if state.HasAdministrator {
		return "", nil
	}
	if state.LegacyTrust {
		if chosen != "" {
			a.warnChosenTokenUnused(ctx)
		}
		return "", nil
	}
	if chosen != "" && !isSetupToken(chosen) {
		return "", ErrSetupTokenForm
	}

	token, err := a.storeSetupToken(ctx, chosen, time.Time{}, storage.Attribution{})
	if err != nil {
		return "", fmt.Errorf("start setup: %w", err)
	}
	page := cmp.Or(a.settings.PublicURL, a.settings.ListenerURL) + setupPagePath
	a.writeSetupFile(ctx, token, page)
	return page + "#" + token, nil
}

// SetupLink replaces the setup token in the name of by and returns its link on
// baseURL, or else on the public URL or the listener. It returns
// ErrSetupComplete, ErrNoLinkAddress, ErrSetupTokenForm, or a store error.
func (a *Accounts) SetupLink(ctx context.Context, by Principal, chosen, baseURL string) (Link, error) {
	state, err := a.reads.GetAuthState(ctx)
	if err != nil {
		return Link{}, fmt.Errorf("issue setup link: %w", err)
	}
	// Ahead of the address, because an address would not help here.
	if state.HasAdministrator {
		return Link{}, ErrSetupComplete
	}
	base := cmp.Or(baseURL, a.settings.PublicURL, a.settings.ListenerURL)
	if base == "" {
		return Link{}, ErrNoLinkAddress
	}
	if chosen != "" && !isSetupToken(chosen) {
		return Link{}, ErrSetupTokenForm
	}

	// No start replaces the token of a store with legacy trust, so it needs a
	// time limit of its own.
	var expiresAt time.Time
	if state.LegacyTrust {
		expiresAt = a.now().Add(linkLifetime).UTC()
	}
	token, err := a.storeSetupToken(ctx, chosen, expiresAt, attributionOf(by))
	if err != nil {
		return Link{}, fmt.Errorf("issue setup link: %w", err)
	}
	a.removeSetupFile(ctx)
	return Link{URL: base + setupPagePath + "#" + token, ExpiresAt: expiresAt}, nil
}

// SetMode turns authentication on or off in the name of by. The mode that is
// stored already is a success. It returns ErrSetupRequired,
// ErrDeclaredAdministrator, or a store error.
func (a *Accounts) SetMode(ctx context.Context, by Principal, mode string) error {
	// A write that reports an error may still have committed.
	if mode != storage.AuthModeOff {
		a.chain.forgetStartState()
	}
	if err := a.writes.SetAuthMode(ctx, mode, a.now(), attributionOf(by)); err != nil {
		return fmt.Errorf("switch mode: %w", err)
	}
	return nil
}

func (a *Accounts) storeSetupToken(ctx context.Context, chosen string, expiresAt time.Time, by storage.Attribution) (string, error) {
	replace := func(token string) error {
		stored := storage.SingleUseToken{
			Hash:      sha256.Sum256([]byte(token)),
			Purpose:   storage.PurposeSetup,
			ExpiresAt: expiresAt,
		}
		return a.writes.ReplaceSingleUseToken(ctx, stored, a.now(), by)
	}

	if chosen != "" {
		err := replace(chosen)
		if !errors.Is(err, storage.ErrTokenSpent) {
			return chosen, err
		}
	}
	// Without a time limit the next start that serves a port replaces a random
	// token, so without a port nobody could ever use it.
	if expiresAt.IsZero() && a.settings.ListenerURL == "" {
		return "", ErrNoLinkAddress
	}
	token := rand.Text()
	if err := replace(token); err != nil {
		return "", err
	}
	if chosen != "" {
		a.settings.Logger.WarnContext(ctx, "SORTIE_SETUP_TOKEN was used before; generated another setup token")
	}
	return token, nil
}

func isSetupToken(token string) bool {
	if len(token) < minSetupTokenLength || len(token) > maxSetupTokenLength {
		return false
	}
	return strings.IndexFunc(token, func(c rune) bool {
		isLetterOrDigit := 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
		return !isLetterOrDigit && !strings.ContainsRune(setupTokenPunctuation, c)
	}) < 0
}

// A record names sortie admin only when the host socket listens, because the
// command cannot reach a running Sortie without one.
func (a *Accounts) warnChosenTokenUnused(ctx context.Context) {
	if a.settings.HostSocket {
		a.settings.Logger.WarnContext(ctx, "SORTIE_SETUP_TOKEN has no effect here, because the store predates authentication; run sortie admin setup-link")
		return
	}
	a.settings.Logger.WarnContext(ctx, "SORTIE_SETUP_TOKEN has no effect here, because the store predates authentication")
}

// writeSetupFile only logs a failure, because Sortie serves without the file.
func (a *Accounts) writeSetupFile(ctx context.Context, token, setupPage string) {
	file := a.settings.SetupFile
	if file == nil {
		return
	}
	path := slog.String("setup_file", file.SetupFilePath())

	if err := file.WriteSetupFile(token); err != nil {
		if a.settings.HostSocket {
			a.settings.Logger.WarnContext(ctx, "failed to write the setup file; run sortie admin setup-link, or start Sortie with SORTIE_SETUP_TOKEN",
				path, slog.Any("error", err))
			return
		}
		a.settings.Logger.WarnContext(ctx, "failed to write the setup file; start Sortie with SORTIE_SETUP_TOKEN",
			path, slog.Any("error", err))
		return
	}

	page := slog.String("setup_page", setupPage)
	if a.settings.HostSocket {
		a.settings.Logger.InfoContext(ctx, "no administrator exists; put the token from the setup file after the # of the setup page, or run sortie admin setup-link",
			path, page)
		return
	}
	a.settings.Logger.InfoContext(ctx, "no administrator exists; put the token from the setup file after the # of the setup page",
		path, page)
}

func (a *Accounts) removeSetupFile(ctx context.Context) {
	file := a.settings.SetupFile
	if file == nil {
		return
	}
	if err := file.RemoveSetupFile(); err != nil {
		a.settings.Logger.WarnContext(ctx, "failed to remove the setup file",
			slog.String("setup_file", file.SetupFilePath()),
			slog.Any("error", err))
	}
}
