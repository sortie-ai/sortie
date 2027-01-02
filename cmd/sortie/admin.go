package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/hostaccess"
	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/server"
	"github.com/sortie-ai/sortie/internal/storage"
	"github.com/sortie-ai/sortie/internal/storage/sqlite"
)

// A variable, so that a test can shorten it.
var adminSlowNotice = 2 * time.Second

type adminCommand struct {
	takesName       bool
	takesTokenID    bool
	takesRole       bool
	takesTokenFlags bool
	takesBaseURL    bool
	storeless       bool // reads no workflow file and reaches no database
	run             func(context.Context, *adminCall) error
}

var adminCommands = map[string]adminCommand{
	"setup-link":    {takesBaseURL: true, run: adminSetupLink},
	"auth on":       {run: adminAuthOn},
	"auth off":      {run: adminAuthOff},
	"user list":     {run: adminUserList},
	"user create":   {takesName: true, takesRole: true, run: forKind(userAccounts, adminAccountCreate)},
	"user set-role": {takesName: true, takesRole: true, run: forKind(userAccounts, adminAccountSetRole)},
	"user disable":  {takesName: true, run: forKind(userAccounts, adminAccountDisable)},
	"user invite":   {takesName: true, run: adminUserInvite},
	"user reset":    {takesName: true, run: adminUserReset},

	"service-account list":     {run: adminServiceAccountList},
	"service-account create":   {takesName: true, takesRole: true, run: forKind(serviceAccounts, adminAccountCreate)},
	"service-account set-role": {takesName: true, takesRole: true, run: forKind(serviceAccounts, adminAccountSetRole)},
	"service-account disable":  {takesName: true, run: forKind(serviceAccounts, adminAccountDisable)},

	"token list":   {takesName: true, run: forKind(serviceAccounts, adminTokenList)},
	"token create": {takesName: true, takesTokenFlags: true, run: forKind(serviceAccounts, adminTokenCreate)},
	"token revoke": {takesName: true, takesTokenID: true, run: forKind(serviceAccounts, adminTokenRevoke)},

	"token generate": {storeless: true, run: adminTokenGenerate},

	"personal-token list":   {takesName: true, run: forKind(userAccounts, adminTokenList)},
	"personal-token create": {takesName: true, takesTokenFlags: true, run: forKind(userAccounts, adminTokenCreate)},
	"personal-token revoke": {takesName: true, takesTokenID: true, run: forKind(userAccounts, adminTokenRevoke)},
}

type adminCall struct {
	command      string
	name         string
	tokenID      string
	role         string
	tokenName    string
	tokenRole    *string // nil when the flag is not given
	expiresAt    *string // nil when the flag is not given
	envFile      *string // nil when the flag is not given
	baseURL      string
	workflowPath string
	stdout       io.Writer
	stderr       io.Writer

	api       *adminAPI
	database  string
	setupFile string
	// assumedAddress reports that a setup link takes its address from the
	// workflow file, which the flags of the next start may override.
	assumedAddress bool
}

type adminRefusal string

func (r adminRefusal) Error() string { return string(r) }

func refusef(format string, args ...any) error {
	return adminRefusal("sortie admin: " + fmt.Sprintf(format, args...))
}

func runAdmin(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if containsHelpFlag(args) {
		printAdminHelp(stdout)
		return 0
	}
	call := &adminCall{stdout: stdout, stderr: stderr}
	command, rest, ok := call.lookUpCommand(args)
	if !ok {
		printAdminHelp(stderr)
		return 1
	}

	err := call.execute(ctx, command, rest)
	var refusal adminRefusal
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		printAdminHelp(stdout)
		return 0
	// An interrupt before any request ends the command without a word.
	case errors.Is(err, context.Canceled):
	case errors.As(err, &refusal):
		fmt.Fprintln(stderr, refusal) //nolint:errcheck // stderr write failure is unrecoverable
	default:
		fmt.Fprintf(stderr, "sortie admin: %s\n", err) //nolint:errcheck // stderr write failure is unrecoverable
	}
	return 1
}

func (c *adminCall) lookUpCommand(args []string) (command adminCommand, rest []string, ok bool) {
	for words := 1; words <= min(2, len(args)); words++ {
		name := strings.Join(args[:words], " ")
		if command, ok = adminCommands[name]; ok {
			c.command = name
			return command, args[words:], true
		}
	}
	return adminCommand{}, nil, false
}

func (c *adminCall) execute(ctx context.Context, command adminCommand, args []string) error {
	if err := c.parse(command, args); err != nil {
		return err
	}
	if command.storeless {
		return command.run(ctx, c)
	}
	_, cfg, dbPath, err := loadStoreConfig(c.workflowPath)
	if err != nil {
		return err
	}
	if err := c.checkEnvFile(cfg.Advisories()); err != nil {
		return err
	}
	serverSection := cfg.ExtensionSection("server")
	settings, err := resolveServerAuth(serverSection)
	if err != nil {
		return err
	}
	// A wrong value fails the command also when a running Sortie answers it.
	if _, err := resolveServerTLS(serverSection); err != nil {
		return err
	}
	disconnect, err := c.connect(ctx, dbPath, settings, serverSection)
	if err != nil {
		return err
	}
	defer disconnect()
	c.noteDatabase()

	return command.run(ctx, c)
}

// checkEnvFile refuses a missing file that the flag names, because going on
// could change accounts in another database. A missing file that only the
// environment names draws a warning, because a start goes on without it too.
func (c *adminCall) checkEnvFile(advisories []config.Advisory) error {
	missing := slices.IndexFunc(advisories, func(a config.Advisory) bool { return a.Check == "env_file.missing" })
	// An empty value, as from an unset variable, would select the default
	// database in silence.
	if c.envFile != nil && (*c.envFile == "" || missing >= 0) {
		return refusef("env file %q does not exist, so nothing changed. Correct --env-file, or leave it out.", *c.envFile)
	}
	if missing >= 0 {
		c.note("warning: SORTIE_ENV_FILE: %s", advisories[missing].Text)
	}
	return nil
}

// noteDatabase names the database on every command, so that an answer from the
// wrong one does not pass for an answer from the right one.
func (c *adminCall) noteDatabase() {
	state := "no Sortie is running on it"
	if c.api.remote {
		state = "a running Sortie uses it"
	}
	c.note("Database: %s (%s)", c.database, state)
}

func (c *adminCall) parse(command adminCommand, args []string) error {
	flags := flag.NewFlagSet("sortie admin "+c.command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Func("env-file", "Path to .env file for config overrides", func(value string) error {
		c.envFile = &value
		return nil
	})
	var baseURL string
	if command.takesRole {
		flags.StringVar(&c.role, "role", "", "viewer, operator, or admin")
	}
	if command.takesTokenFlags {
		// An empty value is sent as given, so that a script with an unset
		// variable does not issue a token without its limit.
		flags.StringVar(&c.tokenName, "name", "", "Name of the token")
		flags.Func("role", "viewer, operator, or admin", func(value string) error {
			c.tokenRole = &value
			return nil
		})
		flags.Func("expires-at", "Time the token stops working", func(value string) error {
			c.expiresAt = &value
			return nil
		})
	}
	if command.takesBaseURL {
		flags.StringVar(&baseURL, "base-url", "", "Address people use to reach Sortie")
	}
	if err := flags.Parse(args); err != nil {
		return err
	}

	positional := flags.Args()
	if command.storeless {
		// The argument is not repeated, because it may be a token.
		if len(positional) > 0 {
			return refusef("%s takes no argument.", c.command)
		}
		return nil
	}
	if command.takesName {
		if len(positional) == 0 {
			return refusef("%s needs a NAME.", c.command)
		}
		c.name, positional = positional[0], positional[1:]
	}
	if command.takesTokenID {
		if len(positional) == 0 || positional[0] == "" {
			return refusef("%s needs a TOKEN-ID.", c.command)
		}
		c.tokenID, positional = positional[0], positional[1:]
		// The ID travels in the request path, which a proxy may keep.
		if auth.HasTokenPrefix(c.tokenID) {
			family, _, _ := strings.Cut(c.command, " ")
			return refusef("%s takes the ID of a token, not the token itself, so nothing changed. Run sortie admin %s list NAME to find the ID.", c.command, family)
		}
	}
	path, err := resolveWorkflowPath(positional)
	if err != nil {
		return err
	}
	c.workflowPath = path

	if baseURL != "" {
		origin, _, ok := parsePublicURL(baseURL)
		if !ok {
			return refusef("--base-url: expected an absolute http or https URL with a host.")
		}
		c.baseURL = origin
	}
	if c.envFile != nil && *c.envFile != "" {
		config.SetDotEnvPath(*c.envFile)
	}
	return nil
}

func (c *adminCall) connect(ctx context.Context, dbPath string, settings auth.Settings, serverSection map[string]any) (disconnect func(), err error) {
	file, err := sqlite.ResolveFile(dbPath, false)
	if err != nil {
		return nil, refusef("%s", databaseRefusal(dbPath, ", so nothing changed", err))
	}
	c.database = file

	dir := hostaccess.DirFor(file)
	c.setupFile = dir.SetupFilePath()
	probe, err := dir.Dial(ctx)
	switch {
	case err == nil:
		return c.useSocket(dir, probe), nil
	case errors.Is(err, errors.ErrUnsupported):
	case errors.Is(err, hostaccess.ErrNoSocket):
		if c.command == "auth off" {
			return nil, refusef("turning authentication off needs Sortie running, and nothing answers on the host socket for the database at %s, so nothing changed. Start Sortie and run this command again. If it already runs, its log says when the host socket is unavailable.", file)
		}
	default:
		return nil, socketRefusal(ctx, err)
	}

	logger := logging.Setup(c.stderr, slog.LevelError, logging.FormatText)
	ownership, err := ownStore(ctx, file, nil, storeLockWait, logger)
	if _, held := errors.AsType[*hostaccess.HeldError](err); held {
		// The holder may have been a Sortie that had not opened its socket yet.
		probe, dialErr := dir.Dial(ctx)
		switch {
		case dialErr == nil:
			return c.useSocket(dir, probe), nil
		case !errors.Is(dialErr, hostaccess.ErrNoSocket) && !errors.Is(dialErr, errors.ErrUnsupported):
			return nil, socketRefusal(ctx, dialErr)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, adminRefusal(commandRefusal(file, c.command == "setup-link", err))
	}

	closeStore, err := c.useStore(ctx, file, settings, serverSection, logger)
	if err != nil {
		ownership.Release()
		return nil, err
	}
	return func() {
		closeStore()
		ownership.Release()
	}, nil
}

func socketRefusal(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, fs.ErrPermission):
		return refusef("no permission to reach the running Sortie, so nothing changed: %s. Run this command as the account that runs Sortie, or as root.", err)
	default:
		return refusef("cannot tell whether Sortie is running, so nothing changed: %s", err)
	}
}

// useStore needs a process that owns the database file.
func (c *adminCall) useStore(ctx context.Context, file string, settings auth.Settings, serverSection map[string]any, logger *slog.Logger) (closeStore func(), err error) {
	port, listens, err := resolveServerPort(0, false, serverSection)
	if err != nil {
		return nil, err
	}
	host, err := resolveServerHost("", false, serverSection)
	if err != nil {
		return nil, err
	}
	tlsFiles, err := resolveServerTLS(serverSection)
	if err != nil {
		return nil, err
	}
	// ListenerURL stays empty, because nothing listens in this process and a set
	// value reads as proof that a port will serve the token.
	accountSettings := auth.AccountSettings{
		PublicURL: settings.PublicURL,
		SetupFile: hostaccess.DirFor(file),
		Logger:    logger,
	}

	if err := checkSchema(ctx, file); err != nil {
		return nil, err
	}
	store, err := sqlite.Open(ctx, file)
	if err != nil {
		return nil, refusef("could not open the database at %s, so nothing changed: %s", file, err)
	}
	closeStore = func() {
		_ = store.Close() //nolint:errcheck // every change is committed before this
	}

	chain := auth.NewChain(store, store, settings, logger)
	accounts := auth.NewAccounts(chain, store, store, accountSettings)
	c.api = &adminAPI{client: &http.Client{Transport: handlerTransport{server.HostHandler(chain, accounts, logger)}}}
	if listens && c.baseURL == "" && settings.PublicURL == "" {
		c.baseURL = listenerURL(host, port, tlsFiles.certFile != "")
		c.assumedAddress = true
	}
	return closeStore, nil
}

// checkSchema reads through a handle of its own, because opening the database
// for writing can change the file before anything is known about it.
func checkSchema(ctx context.Context, file string) error {
	store, err := sqlite.OpenReadOnly(ctx, file)
	if err != nil {
		denied, cause := sqlite.CheckReadable(file, err)
		if cause == nil {
			denied, cause = file, err
		}
		return refusef("%s", databaseRefusal(denied, ", so nothing changed", cause))
	}
	defer store.Close() //nolint:errcheck // nothing is written through it

	err = store.CheckSchema(ctx)
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, sqlite.ErrNewerSchema):
		return refusef("the database at %s was last used by a newer release of Sortie, so nothing changed. Run this command with that release.", file)
	default:
		return refusef("the database at %s is not ready for this release of Sortie, so nothing changed. Start this release of Sortie once, then run this command again.", file)
	}
}

type adminAPI struct {
	client *http.Client
	remote bool
}

func (c *adminCall) useSocket(dir hostaccess.Dir, probe net.Conn) (disconnect func()) {
	unused := make(chan net.Conn, 1)
	unused <- probe
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case conn := <-unused:
			return conn, nil
		default:
			return dir.Dial(ctx)
		}
	}}
	c.api = &adminAPI{client: &http.Client{Transport: transport}, remote: true}

	return func() {
		transport.CloseIdleConnections()
		select {
		case conn := <-unused:
			_ = conn.Close() //nolint:errcheck // nothing was sent on it
		default:
		}
	}
}

type handlerTransport struct{ handler http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	served := r.Clone(r.Context())
	if served.Body == nil {
		served.Body = http.NoBody
	}
	defer served.Body.Close() //nolint:errcheck // the body is held in memory

	answer := &handlerAnswer{header: make(http.Header), status: http.StatusOK}
	t.handler.ServeHTTP(answer, served)
	return &http.Response{
		StatusCode: answer.status,
		Header:     answer.header,
		Body:       io.NopCloser(&answer.body),
		Request:    r,
	}, nil
}

type handlerAnswer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *handlerAnswer) Header() http.Header         { return a.header }
func (a *handlerAnswer) WriteHeader(status int)      { a.status = status }
func (a *handlerAnswer) Write(p []byte) (int, error) { return a.body.Write(p) }

func (c *adminCall) send(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		encoded, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	// Every rule on the Host of a request admits localhost.
	request, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	if in != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	response, err := c.await(request)
	if err != nil {
		return c.unanswered(ctx, method, err)
	}
	defer response.Body.Close() //nolint:errcheck // the body is read in full below
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return c.unanswered(ctx, method, err)
	}

	if response.StatusCode >= http.StatusMultipleChoices {
		var envelope struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(answer, &envelope) != nil || envelope.Error.Message == "" {
			return refusef("Sortie answered with status %d.", response.StatusCode)
		}
		return refusef("%s", envelope.Error.Message)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("read the answer of Sortie: %w", err)
	}
	return nil
}

// await has no time limit, because a start can run hooks and call the tracker
// for minutes before it answers on its socket.
func (c *adminCall) await(request *http.Request) (*http.Response, error) {
	if !c.api.remote {
		return c.api.client.Do(request)
	}

	type outcome struct {
		response *http.Response
		err      error
	}
	answered := make(chan outcome, 1)
	go func() {
		response, err := c.api.client.Do(request) //nolint:bodyclose // the receiver closes it
		answered <- outcome{response, err}
	}()
	notice := time.After(adminSlowNotice)
	for {
		select {
		case got := <-answered:
			return got.response, got.err
		case <-notice:
			c.note("sortie admin: Sortie has not answered yet, as during a start. Still waiting; press Ctrl-C to stop.")
		}
	}
}

func (c *adminCall) unanswered(ctx context.Context, method string, cause error) error {
	if sent, ok := errors.AsType[*url.Error](cause); ok {
		cause = sent.Err
	}
	reason := "the connection to Sortie broke before it answered: " + cause.Error()
	if ctx.Err() != nil {
		reason = "interrupted before Sortie answered"
	}
	if method == http.MethodGet {
		return refusef("%s. Nothing changed.", reason)
	}
	if family, ok := strings.CutSuffix(c.command, " create"); ok {
		if strings.HasSuffix(family, "token") {
			return refusef("%s. The token may have been issued or may still be issued, and repeating the command issues another one. Run sortie admin %s list NAME first, and revoke a token that you did not receive.", reason, family)
		}
		return refusef("%s. The account may have been created or may still be created, and repeating the command is safe. If the repeat says that the name is taken, this try may have worked. Check with sortie admin %s list.", reason, family)
	}
	return refusef("%s. The change may have happened or may still happen, and repeating the command is safe.", reason)
}

// print fails for a script that captures the output, so that lost output does
// not pass for success.
func (c *adminCall) print(format string, args ...any) error {
	if _, err := fmt.Fprintf(c.stdout, format+"\n", args...); err != nil {
		return refusef("the command succeeded, but its output could not be written: %s.", err)
	}
	return nil
}

func (c *adminCall) note(format string, args ...any) {
	fmt.Fprintf(c.stderr, format+"\n", args...) //nolint:errcheck // stderr write failure is unrecoverable
}

func adminTokenGenerate(_ context.Context, c *adminCall) error {
	if err := c.print("%s", auth.GenerateServiceAccountToken()); err != nil {
		return err
	}
	c.note("Sortie stored nothing. To use the token, declare it under access in the workflow file.")
	return nil
}

type adminLink struct {
	Link      string     `json:"link"`
	ExpiresAt *time.Time `json:"expires_at"` // nil on a setup link without a time limit
}

// The link stands alone on standard output, so that a script can capture it.
func (c *adminCall) printLink(link string, lifetime ...string) error {
	if err := c.print("%s", link); err != nil {
		return err
	}
	for _, sentence := range lifetime {
		c.note("%s", sentence)
	}
	c.note("It works once, and only while Sortie serves its HTTP port.")
	if strings.HasPrefix(link, "/") {
		c.note("This is a path alone. Put the address people use to reach Sortie in front of it, or set server.public_url.")
	}
	return nil
}

func worksUntil(expiresAt time.Time) string {
	return "The link works until " + expiresAt.Format(time.RFC3339) + "."
}

func adminSetupLink(ctx context.Context, c *adminCall) error {
	chosen := os.Getenv(setupTokenEnv)
	request := struct {
		Token   string `json:"token,omitempty"`
		BaseURL string `json:"base_url,omitempty"`
	}{Token: chosen, BaseURL: c.baseURL}
	var issued adminLink
	if err := c.send(ctx, http.MethodPost, "/host/setup-link", request, &issued); err != nil {
		return err
	}

	_, token, _ := strings.Cut(issued.Link, "#")
	var lifetime []string
	switch {
	case issued.ExpiresAt != nil:
		lifetime = append(lifetime, worksUntil(*issued.ExpiresAt))
	case !c.api.remote:
		lifetime = append(lifetime, "The link works after Sortie starts with the same "+setupTokenEnv+".")
	default:
		lifetime = append(lifetime, "The link works until Sortie starts again. After that, take the token from "+c.setupFile+
			", where the next start with an HTTP port writes it, and put it after the # instead.")
		if token == chosen {
			lifetime = append(lifetime, "A start that reads the same "+setupTokenEnv+" keeps this link.")
		}
	}
	if err := c.printLink(issued.Link, lifetime...); err != nil {
		return err
	}

	c.note("It replaces the setup link before it.")
	if chosen != "" && token != chosen {
		c.note("warning: %s was used before, so this link carries another token.", setupTokenEnv)
	}
	if c.assumedAddress {
		c.note("The address in the link comes from the workflow file. If Sortie starts with another host or port, pass --base-url.")
	}
	return nil
}

func adminAuthOn(ctx context.Context, c *adminCall) error {
	if err := c.send(ctx, http.MethodPost, "/host/authentication/on", nil, nil); err != nil {
		return err
	}
	return c.print("Authentication is on.")
}

func adminAuthOff(ctx context.Context, c *adminCall) error {
	if err := c.send(ctx, http.MethodPost, "/host/authentication/off", nil, nil); err != nil {
		return err
	}
	if err := c.print("Authentication is off."); err != nil {
		return err
	}
	c.note("Callers without a credential are now served only if the database is older than authentication, or with server.trust_network: true.")
	return nil
}

type adminKind struct {
	noun      string
	path      string
	tokenPath string
}

var (
	// The token routes of a user under /api/v1/ serve the signed-in user alone.
	userAccounts    = adminKind{noun: "user", path: "/api/v1/users", tokenPath: "/host/users"}
	serviceAccounts = adminKind{noun: "service account", path: "/api/v1/service-accounts", tokenPath: "/api/v1/service-accounts"} //nolint:gosec // G101 false positive: a request path
)

func (k adminKind) pathOf(accountID, action string) string {
	return k.path + "/" + url.PathEscape(accountID) + "/" + action
}

func (k adminKind) tokensOf(accountID string) string {
	return k.tokenPath + "/" + url.PathEscape(accountID) + "/tokens"
}

func forKind(kind adminKind, run func(context.Context, *adminCall, adminKind) error) func(context.Context, *adminCall) error {
	return func(ctx context.Context, c *adminCall) error { return run(ctx, c, kind) }
}

type adminAccount struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       *string    `json:"role"`
	Disabled   bool       `json:"disabled"`
	Joined     *bool      `json:"joined"`       // nil for a service account
	LastUsedAt *time.Time `json:"last_used_at"` // nil for a user and until the first use
}

func (a adminAccount) state() string {
	switch {
	case a.Disabled:
		return "disabled"
	case a.Joined != nil && !*a.Joined:
		return "invited"
	default:
		return "enabled"
	}
}

func orNone(role *string) string {
	if role == nil {
		return "none"
	}
	return *role
}

func orNever(at *time.Time) string {
	return orAbsent(at, "never")
}

func orAbsent(at *time.Time, absent string) string {
	if at == nil {
		return absent
	}
	return at.UTC().Format(time.RFC3339)
}

func (c *adminCall) accounts(ctx context.Context, kind adminKind) ([]adminAccount, error) {
	var listed struct {
		Users           []adminAccount `json:"users"`
		ServiceAccounts []adminAccount `json:"service_accounts"`
	}
	if err := c.send(ctx, http.MethodGet, kind.path, nil, &listed); err != nil {
		return nil, err
	}
	return slices.Concat(listed.Users, listed.ServiceAccounts), nil
}

func (c *adminCall) namedAccount(ctx context.Context, kind adminKind) (adminAccount, error) {
	accounts, err := c.accounts(ctx, kind)
	if err != nil {
		return adminAccount{}, err
	}
	if wanted, err := storage.PrincipalNameKey(c.name); err == nil {
		for _, account := range accounts {
			if key, err := storage.PrincipalNameKey(account.Name); err == nil && key == wanted {
				return account, nil
			}
		}
	}
	return adminAccount{}, refusef("no %s is named %q, so nothing changed.", kind.noun, c.name)
}

func (c *adminCall) sendForAccount(ctx context.Context, kind adminKind, action string, in, out any) (adminAccount, error) {
	account, err := c.namedAccount(ctx, kind)
	if err != nil {
		return adminAccount{}, err
	}
	return account, c.send(ctx, http.MethodPost, kind.pathOf(account.ID, action), in, out)
}

func adminUserList(ctx context.Context, c *adminCall) error {
	users, err := c.accounts(ctx, userAccounts)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tROLE\tSTATE") //nolint:errcheck // stdout write failure is unrecoverable
	for _, user := range users {
		fmt.Fprintf(table, "%s\t%s\t%s\n", user.Name, orNone(user.Role), user.state()) //nolint:errcheck // stdout write failure is unrecoverable
	}
	return table.Flush()
}

// The ID is listed because a log record names a service account by it.
func adminServiceAccountList(ctx context.Context, c *adminCall) error {
	accounts, err := c.accounts(ctx, serviceAccounts)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tROLE\tSTATE\tLAST USED\tID") //nolint:errcheck // stdout write failure is unrecoverable
	for _, account := range accounts {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", account.Name, orNone(account.Role), account.state(), orNever(account.LastUsedAt), account.ID) //nolint:errcheck // stdout write failure is unrecoverable
	}
	return table.Flush()
}

type adminRoleRequest struct {
	Role string `json:"role"`
}

func adminAccountCreate(ctx context.Context, c *adminCall, kind adminKind) error {
	request := struct {
		Name string `json:"name"`
		Role string `json:"role"`
	}{Name: c.name, Role: c.role}
	var created adminAccount
	if err := c.send(ctx, http.MethodPost, kind.path, request, &created); err != nil {
		return err
	}
	return c.print("%s has the role %s.", created.Name, c.role)
}

func adminAccountSetRole(ctx context.Context, c *adminCall, kind adminKind) error {
	account, err := c.sendForAccount(ctx, kind, "role", adminRoleRequest{Role: c.role}, nil)
	if err != nil {
		return err
	}
	return c.print("%s has the role %s.", account.Name, c.role)
}

func adminAccountDisable(ctx context.Context, c *adminCall, kind adminKind) error {
	account, err := c.sendForAccount(ctx, kind, "disable", nil, nil)
	if err != nil {
		return err
	}
	return c.print("%s is disabled.", account.Name)
}

type adminToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       *string    `json:"role"`
	CreatedAt  *time.Time `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

func (t adminToken) state(now time.Time) string {
	switch {
	case t.RevokedAt != nil:
		return "revoked"
	case t.ExpiresAt != nil && !now.Before(*t.ExpiresAt):
		return "expired"
	default:
		return "active"
	}
}

func adminTokenList(ctx context.Context, c *adminCall, kind adminKind) error {
	account, err := c.namedAccount(ctx, kind)
	if err != nil {
		return err
	}
	var listed struct {
		Tokens []adminToken `json:"tokens"`
	}
	if err := c.send(ctx, http.MethodGet, kind.tokensOf(account.ID), nil, &listed); err != nil {
		return err
	}
	now := time.Now()
	table := tabwriter.NewWriter(c.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "ID\tNAME\tROLE CAP\tSTATE\tEXPIRES\tLAST USED\tCREATED") //nolint:errcheck // stdout write failure is unrecoverable
	for _, token := range listed.Tokens {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", token.ID, token.Name, orNone(token.Role), token.state(now), orNever(token.ExpiresAt), orNever(token.LastUsedAt), orAbsent(token.CreatedAt, "unknown")) //nolint:errcheck // stdout write failure is unrecoverable
	}
	return table.Flush()
}

// The token stands alone on standard output, so that a script can capture it.
func adminTokenCreate(ctx context.Context, c *adminCall, kind adminKind) error {
	request := struct {
		Name      string  `json:"name"`
		Role      *string `json:"role,omitempty"`
		ExpiresAt *string `json:"expires_at,omitempty"`
	}{Name: c.tokenName, Role: c.tokenRole, ExpiresAt: c.expiresAt}
	var issued struct {
		adminToken
		Token string `json:"token"`
	}
	account, err := c.namedAccount(ctx, kind)
	if err != nil {
		return err
	}
	if err := c.send(ctx, http.MethodPost, kind.tokensOf(account.ID), request, &issued); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(c.stdout, issued.Token); err != nil {
		return refusef("the token was issued, but it could not be written: %s. Its ID is %s. Revoke it, then issue another one.", err, issued.ID)
	}
	c.note("The token has the ID %s.", issued.ID)
	c.note("Sortie does not show it again.")
	if issued.ExpiresAt != nil {
		c.note("The token works until %s.", issued.ExpiresAt.UTC().Format(time.RFC3339))
	}
	return nil
}

func adminTokenRevoke(ctx context.Context, c *adminCall, kind adminKind) error {
	account, err := c.namedAccount(ctx, kind)
	if err != nil {
		return err
	}
	path := kind.tokensOf(account.ID) + "/" + url.PathEscape(c.tokenID) + "/revoke"
	if err := c.send(ctx, http.MethodPost, path, nil, nil); err != nil {
		return err
	}
	return c.print("The token %s is revoked.", c.tokenID)
}

func adminUserInvite(ctx context.Context, c *adminCall) error {
	return c.issueUserLink(ctx, "invite")
}

func adminUserReset(ctx context.Context, c *adminCall) error {
	return c.issueUserLink(ctx, "reset")
}

func (c *adminCall) issueUserLink(ctx context.Context, action string) error {
	var issued adminLink
	if _, err := c.sendForAccount(ctx, userAccounts, action, nil, &issued); err != nil {
		return err
	}
	return c.printLink(issued.Link, worksUntil(*issued.ExpiresAt))
}
