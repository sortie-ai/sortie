package render

import (
	"slices"

	"github.com/sortie-ai/sortie/internal/domain"
)

func syntheticView(role Role, event domain.EventType, caseName string, profile Profile) map[string]any {
	return syntheticViewShowing(role, event, caseName, caseName, profile)
}

// syntheticViewShowing takes the names from valuesCase while the case value
// reads shownCase, so one plain-string template can be rendered under each
// case.
func syntheticViewShowing(role Role, event domain.EventType, valuesCase, shownCase string, profile Profile) map[string]any {
	values, _ := offered(role, event, valuesCase)
	view := make(map[string]any, len(values))
	for _, v := range values {
		view[v.name] = sample(v, profile)
	}
	view["event"] = string(event)
	if _, hasCase := view["case"]; hasCase {
		view["case"] = shownCaseValue(event, valuesCase, shownCase, profile)
	}
	return view
}

func shownCaseValue(event domain.EventType, valuesCase, shownCase string, profile Profile) string {
	switch {
	case profile == ProfileUnknown && valuesCase == "":
		return unknownValue
	case shownCase != "":
		return shownCase
	default:
		return Cases(event)[0]
	}
}

func sample(v contractValue, profile Profile) any {
	bare := profile == ProfileBare
	switch v.kind {
	case kindString:
		switch {
		case bare && v.mayBeEmpty:
			return ""
		case profile == ProfileUnknown && v.closed != nil:
			return unknownValue
		}
		return v.example
	case kindInt:
		if bare {
			return 0
		}
		return v.example
	case kindFloat:
		if bare {
			return 0.0
		}
		return v.example
	case kindBool:
		return !bare
	case kindList:
		return sampleList(v, profile)
	default:
		return sampleObject(v.members, profile)
	}
}

func sampleList(v contractValue, profile Profile) any {
	if v.element == kindString {
		if profile == ProfileBare {
			return []string{}
		}
		names, _ := v.example.([]string)
		return slices.Clone(names)
	}
	items := []map[string]any{}
	if profile != ProfileBare {
		items = append(items, sampleObject(v.members, profile), sampleObject(v.members, profile))
	}
	return items
}

func sampleObject(members []contractValue, profile Profile) map[string]any {
	object := make(map[string]any, len(members))
	for _, m := range members {
		object[m.name] = sample(m, profile)
	}
	return object
}
