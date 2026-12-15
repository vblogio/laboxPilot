package main

import (
	"os"
	"regexp"
	"testing"
)

// La version du code doit être la plus récente du tableau « Versions » du README.
func TestVersionREADME(t *testing.T) {
	b, err := os.ReadFile("../../README.md")
	if os.IsNotExist(err) {
		t.Skip("README absent (build Docker : seuls cmd et internal sont copiés)")
	}
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^## Versions\n(?:.*\n)*?\| \[?([0-9][^\]| ]*)`).FindSubmatch(b)
	if m == nil {
		t.Fatal("tableau « Versions » absent du README")
	}
	if string(m[1]) != version {
		t.Fatalf("main.version = %q, README : %q", version, m[1])
	}
}
