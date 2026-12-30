package main

import (
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/logging"
)

func resolveWorkflowPath(args []string) (string, error) {
	if len(args) > 1 {
		return "", fmt.Errorf("too many arguments")
	}
	raw := "./WORKFLOW.md"
	if len(args) == 1 {
		raw = args[0]
	}
	return filepath.Abs(raw)
}

// trackerConfigMap converts typed [config.TrackerConfig] fields into
// the raw map expected by [registry.TrackerConstructor]. Adapter
// packages extract their required fields from this map.
func trackerConfigMap(tc config.TrackerConfig) map[string]any {
	return map[string]any{
		"kind":              tc.Kind,
		"endpoint":          tc.Endpoint,
		"api_key":           tc.APIKey,
		"project":           tc.Project,
		"active_states":     tc.ActiveStates,
		"terminal_states":   tc.TerminalStates,
		"query_filter":      tc.QueryFilter,
		"issue_types":       tc.IssueTypes,
		"handoff_state":     tc.HandoffState,
		"handoff_evidence":  string(tc.HandoffEvidence.Effective()),
		"no_change_state":   tc.NoChangeState,
		"in_progress_state": tc.InProgressState,
		"api_version":       tc.APIVersion,
		"comments": map[string]any{
			"on_dispatch":   tc.Comments.OnDispatch,
			"on_completion": tc.Comments.OnCompletion,
			"on_failure":    tc.Comments.OnFailure,
		},
	}
}

// mergeTrackerCredentials copies api_key, project, and endpoint from
// the tracker config into dst when the corresponding key is absent.
// Called only when the CI provider kind matches the tracker kind so
// that shared-platform credentials flow to the CI adapter without
// operator duplication.
func mergeTrackerCredentials(dst map[string]any, tc config.TrackerConfig) {
	if _, ok := dst["api_key"]; !ok && tc.APIKey != "" {
		dst["api_key"] = tc.APIKey
	}
	if _, ok := dst["project"]; !ok && tc.Project != "" {
		dst["project"] = tc.Project
	}
	if _, ok := dst["endpoint"]; !ok && tc.Endpoint != "" {
		dst["endpoint"] = tc.Endpoint
	}
}

// resolveDBPath returns the effective database file path. An absolute
// cfgPath is used as-is. A relative cfgPath is joined with workflowDir
// so database location is deterministic regardless of the process CWD.
// An empty cfgPath falls back to .sortie.db inside workflowDir.
func resolveDBPath(cfgPath, workflowDir string) string {
	if cfgPath == "" {
		return filepath.Join(workflowDir, ".sortie.db")
	}
	if filepath.IsAbs(cfgPath) {
		return cfgPath
	}
	return filepath.Join(workflowDir, cfgPath)
}

// resolveServerPort determines the effective HTTP server port from the
// CLI flag and the server extension section. Returns the port,
// whether the server should be started, and an error if an explicitly
// configured port is invalid. When no port is configured, the default
// port is returned with the server enabled. Port 0 disables the
// server.
func resolveServerPort(portFlag int, portFlagSet bool, serverSection map[string]any) (int, bool, error) {
	if portFlagSet {
		if portFlag < 0 || portFlag > 65535 {
			return 0, false, fmt.Errorf("invalid --port value %d: must be between 0 and 65535", portFlag)
		}
		return portFlag, portFlag != 0, nil
	}

	if serverSection == nil {
		return defaultServerPort, true, nil
	}

	portVal, exists := serverSection["port"]
	if !exists {
		return defaultServerPort, true, nil
	}

	var port int
	switch v := portVal.(type) {
	case int:
		port = v
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
			return 0, false, fmt.Errorf("invalid server.port value %v: must be an integer", v)
		}
		parsed, ok := config.IntFromNumber(v)
		if !ok {
			return 0, false, fmt.Errorf("invalid server.port value: must be between 0 and 65535")
		}
		port = parsed
	case int64, uint64:
		parsed, ok := config.IntFromNumber(v)
		if !ok {
			return 0, false, fmt.Errorf("invalid server.port value: must be between 0 and 65535")
		}
		port = parsed
	default:
		return 0, false, fmt.Errorf("invalid server.port value: unsupported type %T, must be an integer", portVal)
	}

	if port < 0 || port > 65535 {
		return 0, false, fmt.Errorf("invalid server.port value %d: must be between 0 and 65535", port)
	}
	return port, port != 0, nil
}

// resolveServerHost determines the effective HTTP server bind address
// from the CLI flag and the server extension section. Returns an
// error if the resolved value is not a parseable IP address. When no
// host is configured, the loopback address is returned.
func resolveServerHost(hostFlag string, hostFlagSet bool, serverSection map[string]any) (string, error) {
	if hostFlagSet {
		if net.ParseIP(hostFlag) == nil {
			return "", fmt.Errorf("invalid --host value %q: not a valid IP address", hostFlag)
		}
		return hostFlag, nil
	}

	if serverSection == nil {
		return defaultServerHost, nil
	}

	hostVal, exists := serverSection["host"]
	if !exists {
		return defaultServerHost, nil
	}

	hostStr, ok := hostVal.(string)
	if !ok {
		return "", fmt.Errorf("invalid server.host value: unsupported type %T, must be a string", hostVal)
	}

	if net.ParseIP(hostStr) == nil {
		return "", fmt.Errorf("invalid server.host value %q: not a valid IP address", hostStr)
	}
	return hostStr, nil
}

func listenerURL(host string, port int) string {
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port))
}

// resolveServerAuth reads the authentication keys of the server extension
// section, where a null value reads as absent. A wrong value returns a
// *[config.ConfigError] on its key.
func resolveServerAuth(section map[string]any) (auth.Settings, error) {
	var settings auth.Settings

	if section["data_dir"] != nil {
		return auth.Settings{}, &config.ConfigError{Field: "server.data_dir", Message: "belongs to the process-level configuration and is not accepted in a workflow file"}
	}

	if raw := section["trust_network"]; raw != nil {
		trust, ok := raw.(bool)
		if !ok {
			return auth.Settings{}, &config.ConfigError{Field: "server.trust_network", Message: fmt.Sprintf("expected boolean, got %T", raw)}
		}
		settings.TrustNetwork = trust
	}

	if raw := section["allowed_hosts"]; raw != nil {
		entries, ok := raw.([]any)
		if !ok {
			return auth.Settings{}, &config.ConfigError{Field: "server.allowed_hosts", Message: fmt.Sprintf("expected list, got %T", raw)}
		}
		// An empty list counts as set.
		settings.AllowedHostsSet = true
		for i, entry := range entries {
			host, isString := entry.(string)
			name, parsed := auth.ParseHost(host)
			if !isString || strings.Contains(host, ":") || !parsed {
				return auth.Settings{}, &config.ConfigError{
					Field:   fmt.Sprintf("server.allowed_hosts[%d]", i),
					Message: "expected a host name without scheme, port, or path",
				}
			}
			settings.Hosts = appendHostName(settings.Hosts, name)
		}
	}

	if raw := section["public_url"]; raw != nil {
		origin, name, ok := parsePublicURL(raw)
		if !ok {
			return auth.Settings{}, &config.ConfigError{Field: "server.public_url", Message: "expected an absolute http or https URL with a host"}
		}
		settings.PublicURL = origin
		settings.Hosts = appendHostName(settings.Hosts, name)
	}

	return settings, nil
}

// parsePublicURL returns the origin of an absolute http or https URL and its
// host name, which is empty when the host is an address. The path is dropped,
// because the dashboard sits at /ui/ of the origin.
func parsePublicURL(raw any) (origin, name string, ok bool) {
	text, ok := raw.(string)
	if !ok {
		return "", "", false
	}
	parsed, err := url.Parse(text)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", "", false
	}
	name, ok = auth.ParseHost(parsed.Host)
	return parsed.Scheme + "://" + parsed.Host, name, ok
}

// appendHostName appends name unless it is empty, which stands for an address,
// or localhost, both of which are served without being listed.
func appendHostName(hosts []string, name string) []string {
	if name == "" || name == "localhost" {
		return hosts
	}
	return append(hosts, name)
}

// hasServerPortExtension reports whether the server extension section
// contains a port key. The check is presence-based: even server.port
// matching the default counts as explicit configuration.
func hasServerPortExtension(serverSection map[string]any) bool {
	if serverSection == nil {
		return false
	}
	_, exists := serverSection["port"]
	return exists
}

// resolveLogLevel determines the effective log level from the CLI flag
// and the logging extension section. Precedence: CLI flag >
// logging.level extension > default (info).
func resolveLogLevel(flagValue string, flagSet bool, loggingSection map[string]any) (slog.Level, error) {
	if flagSet {
		return logging.ParseLevel(flagValue)
	}

	if loggingSection == nil {
		return slog.LevelInfo, nil
	}

	rawLevel, ok := loggingSection["level"]
	if !ok || rawLevel == nil {
		return slog.LevelInfo, nil
	}

	levelStr, ok := rawLevel.(string)
	if !ok {
		return 0, fmt.Errorf("invalid logging.level: expected string, got %T", rawLevel)
	}

	return logging.ParseLevel(levelStr)
}

// resolveLogFormat determines the effective log output format from the
// CLI flag and the logging extension section. Precedence: CLI flag >
// logging.format extension > default (text). All map and type
// accesses use the comma-ok idiom to avoid panics on unexpected
// extension shapes.
func resolveLogFormat(flagValue string, flagSet bool, loggingSection map[string]any) (logging.Format, error) {
	if flagSet {
		return logging.ParseFormat(flagValue)
	}

	if loggingSection == nil {
		return logging.FormatText, nil
	}

	formatRaw, ok := loggingSection["format"]
	if !ok {
		return logging.FormatText, nil
	}

	formatStr, ok := formatRaw.(string)
	if !ok {
		return "", fmt.Errorf("invalid logging.format: expected string, got %T", formatRaw)
	}

	return logging.ParseFormat(formatStr)
}
