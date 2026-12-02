package creds

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestCredText(t *testing.T) {
	utf16le := func(s string) []byte {
		var b []byte
		for _, u := range utf16.Encode([]rune(s)) {
			b = append(b, byte(u), byte(u>>8))
		}
		return b
	}
	for _, tt := range []struct {
		name string
		blob []byte
		want string
	}{
		{"cmdkey's UTF-16", utf16le("lin_api_KEY123"), "lin_api_KEY123"},
		{"UTF-16 beyond ASCII", utf16le("pässwörd€"), "pässwörd€"},
		{"UTF-8 bytes, even length", []byte("sk-ant-1"), "sk-ant-1"},
		{"UTF-8 bytes, odd length", []byte("sk-ant-12"), "sk-ant-12"},
		{"a trailing line break", utf16le("tok\r\n"), "tok"},
		{"empty", nil, ""},
	} {
		if got := credText(tt.blob); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// On Windows the keys come from the Credential Manager, through the same
// Runner as the other stores.
func TestCollectOnWindows(t *testing.T) {
	run := fakeRun(map[string]string{
		"git config --global user.name":  "Erkka",
		"git config --global user.email": "erkka@example.com",
		winCred + " linear-api-key":      "lin_key",
		winCred + " anthropic-api-key":   "sk-ant-key",
	})
	r := collect(run, noEnv, "windows", Sources{})
	for _, want := range []string{"LINEAR_API_KEY=lin_key", "ANTHROPIC_API_KEY=sk-ant-key"} {
		if !slices.Contains(r.Env, want) {
			t.Errorf("env %q: want %s", r.Env, want)
		}
	}
	r = collect(fakeRun(nil), noEnv, "windows", Sources{})
	if !slices.ContainsFunc(r.Notes, func(n string) bool {
		return strings.Contains(n, "no Linear key (Credential Manager generic credential linear-api-key, or $LINEAR_API_KEY)")
	}) {
		t.Errorf("notes %q", r.Notes)
	}
}
