package config

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/sortie-ai/sortie/internal/maputil"
)

// checkAccessVariables reports a variable that a secret of the access block
// shares with a setting. A start removes such a variable from the environment,
// so the next reload would lose the setting. It must run before the environment
// overrides, whose errors quote the value they read. Names compare without
// regard to letter case, because Windows does not tell them apart.
func checkAccessVariables(raw map[string]any) *ConfigError {
	names := make(map[string]string)
	collectSecretVariables("access", raw["access"], names)
	if len(names) == 0 {
		return nil
	}
	for _, name := range maputil.SortedKeys(names) {
		if suppliesSetting(name) {
			return &ConfigError{
				Field:   names[name],
				Message: fmt.Sprintf("names $%s, which Sortie reads as a setting; use another variable", name),
			}
		}
	}
	for _, key := range maputil.SortedKeys(raw) {
		switch key {
		// The shell expands the scripts of these blocks when it runs them.
		case "access", "hooks", "self_review", "reactions":
			continue
		}
		if err := findVariableReference(key, raw[key], names); err != nil {
			return err
		}
	}
	return nil
}

func suppliesSetting(name string) bool {
	return name == "SORTIE_ENV_FILE" ||
		slices.ContainsFunc(envOverrides, func(ov envOverride) bool { return ov.EnvVar == name })
}

// collectSecretVariables adds each variable that a secret under v names, with
// the key path of that secret, to names. Each name is in upper case.
func collectSecretVariables(path string, v any, names map[string]string) {
	switch typed := v.(type) {
	case map[string]any:
		for key, child := range typed {
			if text, ok := child.(string); ok && key == "secret" {
				os.Expand(text, func(name string) string {
					names[strings.ToUpper(name)] = path + ".secret"
					return ""
				})
				continue
			}
			collectSecretVariables(path+"."+key, child, names)
		}
	case []any:
		for i, child := range typed {
			collectSecretVariables(path+"["+strconv.Itoa(i)+"]", child, names)
		}
	}
}

func findVariableReference(path string, v any, names map[string]string) *ConfigError {
	switch typed := v.(type) {
	case string:
		var found string
		os.Expand(typed, func(name string) string {
			if found == "" && names[strings.ToUpper(name)] != "" {
				found = name
			}
			return ""
		})
		if found != "" {
			return &ConfigError{
				Field:   path,
				Message: fmt.Sprintf("references $%s, which access names as a token secret; use another variable", found),
			}
		}
	case map[string]any:
		for _, key := range maputil.SortedKeys(typed) {
			if err := findVariableReference(path+"."+key, typed[key], names); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range typed {
			if err := findVariableReference(path+"["+strconv.Itoa(i)+"]", child, names); err != nil {
				return err
			}
		}
	}
	return nil
}
