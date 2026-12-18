package creds

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRegistry(t *testing.T) {
	r := Registry{Path: filepath.Join(t.TempDir(), "projects.json")}

	got, err := r.List()
	if err != nil || len(got) != 0 {
		t.Fatalf("List on missing file = %v, %v; want empty, nil", got, err)
	}

	for _, p := range []string{"b", "a", "a"} {
		if err := r.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = r.List()
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("List = %v, want [a b]", got)
	}

	if err := r.Remove("a"); err != nil {
		t.Fatal(err)
	}
	got, _ = r.List()
	if !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("List = %v, want [b]", got)
	}

	fi, err := os.Stat(r.Path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
	}
}
