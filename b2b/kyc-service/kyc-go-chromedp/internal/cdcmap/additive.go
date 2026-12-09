package cdcmap

import (
	"encoding/json"
	"reflect"
)

// AdditiveOnly reports whether after only adds to before: fields, conditions,
// action names, next pages, previous addresses, or an address where none was
// recorded, and changes or removes nothing. The map is never deleted from
// (owner, 2026-10-30), so a reviewed map change that is additive on a page with
// no CDC reading recorded can be released on the readings of its other pages
// (cmd/cdcmap-release -changed). Anything else needs a reading.
func AdditiveOnly(before, after Page) bool {
	if before.ID != after.ID || before.DynamicURL != after.DynamicURL || before.DynamicActions != after.DynamicActions || !reflect.DeepEqual(before.Prerequisites, after.Prerequisites) {
		return false
	}
	if before.Path != after.Path && before.Path != "" && !containsString(after.PreviousPaths, before.Path) {
		return false
	}
	same := func(a, b any) bool {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return string(x) == string(y)
	}
	for key, f := range before.Fields {
		g, ok := after.Fields[key]
		if !ok || !same(f, g) {
			return false
		}
	}
	for key, a := range before.Actions {
		b, ok := after.Actions[key]
		if !ok || a.Request != b.Request || a.Success != b.Success || a.Redirect != b.Redirect || !subset(a.Alternatives, b.Alternatives) {
			return false
		}
	}
	for _, c := range before.Conditions {
		found := false
		for _, d := range after.Conditions {
			found = found || same(c, d)
		}
		if !found {
			return false
		}
	}
	return subset(before.Next, after.Next) && subset(before.PreviousPaths, after.PreviousPaths)
}

func subset(a, b []string) bool {
	for _, v := range a {
		if !containsString(b, v) {
			return false
		}
	}
	return true
}
