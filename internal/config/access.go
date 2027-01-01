package config

import (
	"fmt"
	"os"
	"strconv"

	"github.com/sortie-ai/sortie/internal/maputil"
)

// checkAccessVariables reports a setting that references a variable which a
// secret of the access block names. A start removes such a variable from the
// environment, so the next reload would expand the setting to an empty text.
func checkAccessVariables(raw map[string]any) *ConfigError {
	names := make(map[string]bool)
	collectSecretVariables(raw["access"], names)
	if len(names) == 0 {
		return nil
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

func collectSecretVariables(v any, names map[string]bool) {
	switch typed := v.(type) {
	case map[string]any:
		for key, child := range typed {
			if text, ok := child.(string); ok && key == "secret" {
				os.Expand(text, func(name string) string {
					names[name] = true
					return ""
				})
				continue
			}
			collectSecretVariables(child, names)
		}
	case []any:
		for _, child := range typed {
			collectSecretVariables(child, names)
		}
	}
}

func findVariableReference(path string, v any, names map[string]bool) *ConfigError {
	switch typed := v.(type) {
	case string:
		var found string
		os.Expand(typed, func(name string) string {
			if found == "" && names[name] {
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
