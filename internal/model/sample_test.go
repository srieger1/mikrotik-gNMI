package model

import (
	"os"
	"regexp"
	"testing"
)

var samplePath = regexp.MustCompile(`(?m)^\s+- (/\S+)$`)

func TestGnmicSamplePathsAreRegistered(t *testing.T) {
	src, err := os.ReadFile("../../examples/gnmic/gnmic.yaml")
	if err != nil {
		t.Fatal(err)
	}
	paths := samplePath.FindAllStringSubmatch(string(src), -1)
	if len(paths) == 0 {
		t.Fatal("no paths found in the sample config")
	}
	m := New()
	for _, p := range paths {
		want := parsePath(p[1])
		found := false
		for _, l := range m.leaves {
			if len(l.elems) >= len(want) && sameNames(l.elems[:len(want)], want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s matches no registered leaf", p[1])
		}
	}
}

func sameNames(a, b []elem) bool {
	for i := range a {
		if a[i].name != b[i].name {
			return false
		}
	}
	return true
}
