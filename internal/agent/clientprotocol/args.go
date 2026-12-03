package clientprotocol

import (
	"strconv"

	"github.com/sortie-ai/sortie/internal/typeutil"
)

const argsKey = "args"

// argsSetting reads the args list of the settings block. An absent or null key
// yields nil, and an empty list yields an empty, non-nil slice. It returns the
// first fault in element order, and a fault names the key and an index, never
// a value.
func argsSetting(settings map[string]any) ([]string, *settingFault) {
	raw, present := settings[argsKey]
	if !present || raw == nil {
		return nil, nil
	}

	list, ok := raw.([]any)
	if !ok {
		return nil, newTypeFault("agent-client-protocol.args.wrong_type",
			&typeutil.TypeFault{Key: argsKey, Want: "list", Got: typeutil.DescribeYAMLType(raw)})
	}

	args := make([]string, 0, len(list))
	for i, element := range list {
		key := argsKey + "[" + strconv.Itoa(i) + "]"
		arg, ok := element.(string)
		if !ok {
			return nil, newTypeFault("agent-client-protocol.args.wrong_type",
				&typeutil.TypeFault{Key: key, Want: "string", Got: typeutil.DescribeYAMLType(element)})
		}
		if arg == "" {
			return nil, &settingFault{
				check:   "agent-client-protocol.args.empty_element",
				message: key + ": must not be empty",
			}
		}
		args = append(args, arg)
	}
	return args, nil
}
