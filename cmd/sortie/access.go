package main

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/sortie-ai/sortie/internal/auth"
	"github.com/sortie-ai/sortie/internal/config"
	"github.com/sortie-ai/sortie/internal/storage"
)

var secretReference = regexp.MustCompile(`^\$(?:([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_]*)\})$`)

// resolveAccess reads the access extension section, where a null value reads as
// absent, and returns nil when there is none. A wrong shape returns a
// *[config.ConfigError] on its key, which never repeats a value because a
// literal secret may stand there. It reads no secret, and it leaves a relative
// secret file relative.
func resolveAccess(cfg config.ServiceConfig) (*auth.Declaration, error) {
	raw, _ := cfg.ExtensionValue("access")
	if raw == nil {
		return nil, nil
	}
	section, err := accessMap(raw, "access", "revision", "allow_empty", "service_accounts")
	if err != nil {
		return nil, err
	}

	revision, err := config.CoerceInt(section["revision"])
	if err != nil || revision < 0 {
		return nil, accessFault("access.revision", "expected an integer of 0 or more")
	}
	allowEmpty, isBool := section["allow_empty"].(bool)
	if !isBool && section["allow_empty"] != nil {
		return nil, accessFault("access.allow_empty", "expected boolean, got %T", section["allow_empty"])
	}
	entries, isList := section["service_accounts"].([]any)
	if !isList {
		return nil, accessFault("access.service_accounts", "expected a list of service accounts")
	}
	if len(entries) == 0 && !allowEmpty {
		return nil, accessFault("access.service_accounts", "expected at least one service account, or access.allow_empty: true to declare none")
	}

	declaration := &auth.Declaration{Revision: int64(revision)}
	names := make(map[string]bool)
	for i, entry := range entries {
		account, err := resolveDeclaredAccount(entry, fmt.Sprintf("access.service_accounts[%d]", i), names)
		if err != nil {
			return nil, err
		}
		declaration.Accounts = append(declaration.Accounts, account)
	}
	return declaration, nil
}

func resolveDeclaredAccount(raw any, path string, names map[string]bool) (auth.DeclaredAccount, error) {
	var none auth.DeclaredAccount
	entry, err := accessMap(raw, path, "name", "bindings", "tokens")
	if err != nil {
		return none, err
	}
	name, err := accessName(entry["name"], path+".name", names)
	if err != nil {
		return none, err
	}

	bindings, _ := entry["bindings"].([]any)
	if len(bindings) != 1 {
		return none, accessFault(path+".bindings", "expected a list of exactly one binding")
	}
	bindingPath := path + ".bindings[0]"
	binding, err := accessMap(bindings[0], bindingPath, "role", "scope")
	if err != nil {
		return none, err
	}
	role, err := accessRole(binding["role"], bindingPath+".role")
	if err != nil {
		return none, err
	}
	if scope := binding["scope"]; scope != nil && scope != storage.RootScopeID {
		return none, accessFault(bindingPath+".scope", "expected %s", storage.RootScopeID)
	}

	tokens, _ := entry["tokens"].([]any)
	if len(tokens) == 0 {
		return none, accessFault(path+".tokens", "expected a list of at least one token")
	}
	account := auth.DeclaredAccount{Name: name, Role: role}
	tokenNames := make(map[string]bool)
	for i, entry := range tokens {
		token, err := resolveDeclaredToken(entry, fmt.Sprintf("%s.tokens[%d]", path, i), tokenNames)
		if err != nil {
			return none, err
		}
		account.Tokens = append(account.Tokens, token)
	}
	return account, nil
}

func resolveDeclaredToken(raw any, path string, names map[string]bool) (auth.DeclaredToken, error) {
	var none auth.DeclaredToken
	entry, err := accessMap(raw, path, "name", "secret", "secret_file", "role")
	if err != nil {
		return none, err
	}
	name, err := accessName(entry["name"], path+".name", names)
	if err != nil {
		return none, err
	}
	token := auth.DeclaredToken{Name: name}
	if value := entry["role"]; value != nil {
		if token.RoleCap, err = accessRole(value, path+".role"); err != nil {
			return none, err
		}
	}

	secret, secretFile := entry["secret"], entry["secret_file"]
	if (secret == nil) == (secretFile == nil) {
		return none, accessFault(path, "expected exactly one of secret and secret_file")
	}
	if secret != nil {
		text, _ := secret.(string)
		match := secretReference.FindStringSubmatch(text)
		if match == nil {
			return none, accessFault(path+".secret", "expected a variable reference written as $NAME or ${NAME}")
		}
		token.Variable = cmp.Or(match[1], match[2])
		if strings.EqualFold(token.Variable, setupTokenEnv) {
			return none, accessFault(path+".secret", "names $%s, which holds the setup token; use another variable", setupTokenEnv)
		}
		return token, nil
	}
	file, _ := secretFile.(string)
	// A variable named in a path would leave the environment of agents with
	// the other variables of the declaration, HOME included.
	if file == "" || strings.Contains(file, "$") {
		return none, accessFault(path+".secret_file", "expected a file path without $")
	}
	if token.File, err = config.ExpandPath(file, false); err != nil {
		return none, accessFault(path+".secret_file", "%s", err)
	}
	return token, nil
}

// accessMap reads raw as a map that holds no key outside known.
func accessMap(raw any, path string, known ...string) (map[string]any, error) {
	section, ok := raw.(map[string]any)
	if !ok {
		return nil, accessFault(path, "expected map, got %T", raw)
	}
	for _, key := range slices.Sorted(maps.Keys(section)) {
		if !slices.Contains(known, key) {
			return nil, accessFault(path+"."+key, "unknown key, expected one of %s", strings.Join(known, ", "))
		}
	}
	return section, nil
}

// accessName reads a name and adds it to taken, which holds the names of the
// other entries of the same list.
func accessName(raw any, path string, taken map[string]bool) (string, error) {
	name, _ := raw.(string)
	key, err := storage.PrincipalNameKey(name)
	if err != nil {
		return "", accessFault(path, "expected 1 to 254 ASCII letters, digits, or ._@+- that start with a letter or a digit, and not a reserved name")
	}
	if taken[key] {
		return "", accessFault(path, "expected a name that no earlier entry of the list has, in any letter case")
	}
	taken[key] = true
	return name, nil
}

func accessRole(raw any, path string) (auth.Role, error) {
	name, _ := raw.(string)
	role, ok := auth.ParseRole(name)
	if !ok {
		return 0, accessFault(path, "expected viewer, operator, or admin")
	}
	return role, nil
}

func accessFault(field, format string, args ...any) error {
	return &config.ConfigError{Field: field, Message: fmt.Sprintf(format, args...)}
}
