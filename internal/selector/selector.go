// Package selector parses and matches label selectors the way the hcloud CLI
// writes them: comma-separated requirements, all of which must hold.
//
//	app=myapp      label app has value myapp
//	app!=myapp     label app is missing or has another value
//	app              label app is present
//	!app             label app is missing
package selector

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type op int

const (
	opEq op = iota
	opNe
	opExists
	opMissing
)

type req struct {
	key, value string
	op         op
}

// Selector is a parsed label selector. The zero value matches everything.
type Selector struct {
	reqs []req
	text string
}

var token = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._/-]*[A-Za-z0-9])?$`)

// Parse reads a selector such as "app=myapp,env=staging". An empty string
// matches everything.
func Parse(s string) (Selector, error) {
	sel := Selector{text: strings.TrimSpace(s)}
	if sel.text == "" {
		return sel, nil
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		var r req
		switch {
		case strings.Contains(part, "!="):
			k, v, _ := strings.Cut(part, "!=")
			r = req{key: strings.TrimSpace(k), value: strings.TrimSpace(v), op: opNe}
		case strings.Contains(part, "="):
			k, v, _ := strings.Cut(part, "=")
			r = req{key: strings.TrimSpace(k), value: strings.TrimSpace(v), op: opEq}
		case strings.HasPrefix(part, "!"):
			r = req{key: strings.TrimSpace(part[1:]), op: opMissing}
		default:
			r = req{key: part, op: opExists}
		}
		if !token.MatchString(r.key) || (r.op == opEq || r.op == opNe) && !token.MatchString(r.value) {
			return Selector{}, fmt.Errorf("invalid label selector %q: use key=value, key!=value, key or !key, comma-separated (e.g. app=myapp,env=staging)", s)
		}
		sel.reqs = append(sel.reqs, r)
	}
	return sel, nil
}

// Empty reports whether the selector matches everything.
func (s Selector) Empty() bool { return len(s.reqs) == 0 }

// String returns the selector as given.
func (s Selector) String() string { return s.text }

// Matches reports whether labels satisfy every requirement.
func (s Selector) Matches(labels map[string]string) bool {
	for _, r := range s.reqs {
		v, ok := labels[r.key]
		switch r.op {
		case opEq:
			if !ok || v != r.value {
				return false
			}
		case opNe:
			if ok && v == r.value {
				return false
			}
		case opExists:
			if !ok {
				return false
			}
		case opMissing:
			if ok {
				return false
			}
		}
	}
	return true
}

// MatchesEver reports whether a server that carried the label values in seen
// (key → every value it had at some point) satisfied each requirement at some
// point. History uses it, so app=myapp also finds the servers that were
// relabelled myapp-retired before a rotation deleted them.
func (s Selector) MatchesEver(seen map[string][]string) bool {
	for _, r := range s.reqs {
		vals, ok := seen[r.key]
		switch r.op {
		case opEq:
			if !slices.Contains(vals, r.value) {
				return false
			}
		case opNe:
			if ok && !slices.ContainsFunc(vals, func(v string) bool { return v != r.value }) {
				return false
			}
		case opExists:
			if !ok {
				return false
			}
		case opMissing:
			if ok {
				return false
			}
		}
	}
	return true
}
