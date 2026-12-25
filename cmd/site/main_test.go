package main

import (
	"strings"
	"testing"
)

func TestGenerateInitialPassword(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		pw, err := generateInitialPassword()
		if err != nil {
			t.Fatal(err)
		}
		if len(pw) != 16 {
			t.Fatalf("length = %d, want 16", len(pw))
		}
		for _, c := range pw {
			if !strings.ContainsRune(initialPasswordAlphabet, c) {
				t.Fatalf("unexpected char %q in %q", c, pw)
			}
		}
		if seen[pw] {
			t.Fatalf("duplicate generated password %q", pw)
		}
		seen[pw] = true
	}
}
