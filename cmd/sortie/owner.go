package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sortie-ai/sortie/internal/hostaccess"
	"github.com/sortie-ai/sortie/internal/logging"
	"github.com/sortie-ai/sortie/internal/workspace"
)

// storeLockWait outlasts the time a start needs from taking the store lock to
// listening on the host socket.
var storeLockWait = 5 * time.Second

// A variable, so that a test can make the lock fail.
var ownStore = hostaccess.Own

const setupTokenEnv = "SORTIE_SETUP_TOKEN" //nolint:gosec // G101: the name of a variable, not a credential

func coordinatorHolder(br bootResult) hostaccess.Holder {
	host, _ := os.Hostname() // the name only helps a person find the process
	return hostaccess.Holder{
		TrackerKind:  br.cfg.Tracker.Kind,
		Project:      br.cfg.Tracker.Project,
		WorkflowPath: br.path,
		PID:          os.Getpid(),
		Host:         host,
	}
}

type refusal struct {
	opening string
	details []string
	closing []string
}

func (r refusal) text() string {
	lines := []string{r.opening}
	for _, detail := range r.details {
		lines = append(lines, "  "+detail)
	}
	return strings.Join(append(lines, r.closing...), "\n")
}

func (r refusal) sentences() string {
	return strings.Join(append([]string{r.opening}, r.closing...), " ")
}

func reportRefusedStart(ctx context.Context, stderr io.Writer, br bootResult, databaseFile string, err error) {
	said, attrs := startRefusal(br, databaseFile, err)
	if br.effectiveFormat == logging.FormatJSON {
		br.logger.LogAttrs(ctx, slog.LevelError, said.sentences(), attrs...) //nolint:sloglint // the sentences are the record, and they differ by what holds the store
		return
	}
	fmt.Fprintln(stderr, said.text()) //nolint:errcheck // stderr write failure is unrecoverable
}

func startRefusal(br bootResult, databaseFile string, err error) (refusal, []slog.Attr) {
	var held *hostaccess.HeldError
	if !errors.As(err, &held) {
		lockFile := hostaccess.LockPath(databaseFile)
		cause := rootCause(err)
		return refusal{
			opening: fmt.Sprintf("Sortie did not start, because it could not lock %s: %s.", lockFile, cause),
			closing: []string{"Sortie needs a real directory there that its account can write to, on a disk that supports file locks."},
		}, []slog.Attr{slog.String("lock_file", lockFile), slog.Any("error", cause)}
	}
	if held.Holder == nil {
		return refusal{
			opening: "Another Sortie is using this database, so this one did not start. It is probably a sortie admin command.",
			details: []string{"Database: " + databaseFile},
			closing: []string{"Start this one again when the other has finished or has been stopped."},
		}, []slog.Attr{slog.String("db_path", databaseFile)}
	}
	return takenStoreRefusal(br, databaseFile, *held.Holder)
}

func takenStoreRefusal(br bootResult, databaseFile string, running hostaccess.Holder) (refusal, []slog.Attr) {
	own := coordinatorHolder(br)
	oneWorkflow := sameFile(own.WorkflowPath, running.WorkflowPath)
	alreadyRunning := sameProject(own, running, oneWorkflow)

	opening := "Another project is using this database, so this one did not start."
	condition := "Give this project its own database:"
	if alreadyRunning {
		opening = "This project is already running, so this second Sortie did not start."
		condition = "If this one is meant for other issues of the project, give it its own database:"
		if oneWorkflow {
			condition = "If this one selects other issues of the project than the running one, give it its own database:"
		}
	}

	servesPort := br.serverPort != 0
	consequences := "The new database starts empty, and earlier runs stay in the old one."
	if servesPort && !br.serverAuth.TrustNetwork {
		consequences += " Its dashboard and API have to be set up once, and Sortie says how when it starts. Programs that call the API without a credential are refused."
	}

	closing := []string{condition + " " + databaseAdvice(br, databaseFile, oneWorkflow), consequences}
	if servesPort {
		closing = append(closing, fmt.Sprintf("If both run on one machine, also give this one another port with --port. It is set to %d now.", br.serverPort))
	}
	// One workflow file under another project means that somebody changed the
	// project in the file of the running Sortie.
	if alreadyRunning || oneWorkflow {
		closing = append(closing, "To replace the running one, stop it, and start this one when it has ended. That can take about two minutes.")
	}

	said := refusal{
		opening: opening,
		details: []string{
			"Database: " + databaseFile,
			"Used by:  " + describeHolder(running),
			"This one: " + projectName(own) + ", " + own.WorkflowPath,
		},
		closing: closing,
	}
	return said, []slog.Attr{
		slog.String("db_path", databaseFile),
		slog.String("holder_project", projectName(running)),
		slog.String("holder_workflow_path", running.WorkflowPath),
		slog.Int("holder_pid", running.PID),
		slog.String("holder_host", running.Host),
		slog.String("project", projectName(own)),
		slog.String("workflow_path", own.WorkflowPath),
	}
}

func databaseAdvice(br bootResult, databaseFile string, oneWorkflow bool) string {
	example := exampleDatabase(br.path, databaseFile)
	switch {
	// A change to the workflow file, or to an env file that both read, would
	// move the running Sortie too at its next start.
	case oneWorkflow:
		return "set the environment variable SORTIE_DB_PATH for this one alone, for example to " + example + ", and start it again."
	case br.cfg.SetFromEnvironment("db_path"):
		return "SORTIE_DB_PATH sets the path and overrides db_path, so start this one with SORTIE_DB_PATH set to another file, for example " + example + "."
	}
	setting := example
	if sameFile(filepath.Dir(br.path), filepath.Dir(databaseFile)) {
		setting = filepath.Base(example)
	}
	return fmt.Sprintf("set db_path in the settings at the top of %s, for example db_path: %s, and start it again.", filepath.Base(br.path), setting)
}

func exampleDatabase(workflowPath, databaseFile string) string {
	base := filepath.Base(workflowPath)
	// The prefix rules out every name that SanitizeKey refuses.
	name, _ := workspace.SanitizeKey(".sortie-" + strings.TrimSuffix(base, filepath.Ext(base)))
	example := filepath.Join(filepath.Dir(databaseFile), name+".db")
	if sameFile(example, databaseFile) {
		return filepath.Join(filepath.Dir(databaseFile), name+"-2.db")
	}
	return example
}

func sameFile(a, b string) bool {
	if a == b {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func sameProject(own, running hostaccess.Holder, oneWorkflow bool) bool {
	if own.Project == "" && running.Project == "" {
		return oneWorkflow
	}
	return own.TrackerKind == running.TrackerKind && strings.EqualFold(own.Project, running.Project)
}

func projectName(h hostaccess.Holder) string {
	return strings.TrimSpace(h.TrackerKind + " " + h.Project)
}

func describeHolder(h hostaccess.Holder) string {
	return fmt.Sprintf("%s, %s, process %d on %s", projectName(h), h.WorkflowPath, h.PID, h.Host)
}

func commandRefusal(databaseFile string, setupLink bool, err error) string {
	var held *hostaccess.HeldError
	if !errors.As(err, &held) {
		return fmt.Sprintf("sortie admin: could not lock %s: %s, so nothing changed. Run it as the account that runs Sortie. Both need a real directory there, on a disk that supports file locks.",
			hostaccess.LockPath(databaseFile), rootCause(err))
	}

	said := refusal{
		opening: "sortie admin: another Sortie is using this database and does not answer commands, so nothing changed.",
		details: []string{"Database: " + databaseFile},
		closing: []string{"If it is just starting or stopping, try again. If not, stop it, run this command, and start it again."},
	}
	if held.Holder == nil {
		return said.text()
	}
	said.details = append(said.details, "Used by:  "+describeHolder(*held.Holder))
	setupFile := hostaccess.DirFor(databaseFile).SetupFilePath()
	if _, statErr := os.Lstat(setupFile); setupLink && statErr == nil {
		said.closing = []string{"You do not need this command, because the setup token is in " + setupFile +
			". Open /ui/setup# at the address of that Sortie, and put the token after the #. Its log gives the whole address as setup_page, unless the log level is warn or error."}
	}
	return said.text()
}

func rootCause(err error) error {
	for {
		inner := errors.Unwrap(err)
		if inner == nil {
			return err
		}
		err = inner
	}
}
