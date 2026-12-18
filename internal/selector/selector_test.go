package selector

import "testing"

func TestParseAndMatch(t *testing.T) {
	cases := []struct {
		sel    string
		labels map[string]string
		want   bool
	}{
		{"app=myapp", map[string]string{"app": "myapp", "env": "staging"}, true},
		{"app=myapp", map[string]string{"app": "myapp-pending"}, false},
		{"app=myapp,env=staging", map[string]string{"app": "myapp", "env": "staging"}, true},
		{"app=myapp,env=staging", map[string]string{"app": "myapp", "env": "production"}, false},
		{"app!=myapp-retired", map[string]string{"app": "myapp"}, true},
		{"app!=myapp-retired", map[string]string{"app": "myapp-retired"}, false},
		{"app!=x", map[string]string{}, true},
		{"app", map[string]string{"app": ""}, true},
		{"app", map[string]string{}, false},
		{"!app", map[string]string{}, true},
		{"!app", map[string]string{"app": "x"}, false},
		{" app = myapp ", map[string]string{"app": "myapp"}, true},
		{"", map[string]string{"app": "x"}, true},
	}
	for _, c := range cases {
		s, err := Parse(c.sel)
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.sel, err)
		}
		if got := s.Matches(c.labels); got != c.want {
			t.Errorf("%q matches %v = %v, want %v", c.sel, c.labels, got, c.want)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, bad := range []string{"=x", "app=", "a b=c", "app==x", "!"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) accepted", bad)
		}
	}
}

func TestMatchesEver(t *testing.T) {
	seen := map[string][]string{"app": {"myapp-pending", "myapp", "myapp-retired"}, "env": {"staging"}}
	for sel, want := range map[string]bool{
		"app=myapp":             true,
		"app=myapp,env=staging": true,
		"env=production":          false,
		"app":                     true,
		"!app":                    false,
		"!team":                   true,
		"env!=staging":            false,
		"app!=myapp":            true, // it also carried other values
	} {
		s, _ := Parse(sel)
		if got := s.MatchesEver(seen); got != want {
			t.Errorf("%q MatchesEver = %v, want %v", sel, got, want)
		}
	}
}
