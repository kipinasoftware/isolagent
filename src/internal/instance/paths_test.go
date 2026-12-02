package instance

import (
	"runtime"
	"strings"
	"testing"
)

func TestWindowsGuestPath(t *testing.T) {
	tests := []struct{ host, guest, err string }{
		{`C:\Users\me\project`, "/c/Users/me/project", ""},
		{`c:\Users\me`, "/c/Users/me", ""},
		{`D:/src/repo`, "/d/src/repo", ""}, // forward slashes, as Go programs often hold them
		{`C:\a\\b\`, "/c/a/b", ""},
		{`C:\`, "/c", ""},
		{`C:`, "/c", ""},
		{`C:\Users\me\My Project`, "/c/Users/me/My Project", ""},
		{`\\server\share\x`, "", "network paths"},
		{`//server/share`, "", "network paths"},
		{`C:relative`, "", "not an absolute path"},
		{`\Users\me`, "", "not an absolute path"},
		{`/c/Users`, "", "not an absolute path"},
		{``, "", "not an absolute path"},
	}
	for _, tt := range tests {
		got, err := windowsGuestPath(tt.host)
		if got != tt.guest || (err == nil) != (tt.err == "") || (err != nil && !strings.Contains(err.Error(), tt.err)) {
			t.Errorf("windowsGuestPath(%q) = %q, %v; want %q, error %q", tt.host, got, err, tt.guest, tt.err)
		}
		if tt.guest == "" {
			continue
		}
		back, ok := windowsHostPath(got)
		if again, _ := windowsGuestPath(back); !ok || again != got {
			t.Errorf("windowsHostPath(%q) = %q, %v: doesn't map back", got, back, ok)
		}
	}
}

func TestWindowsHostPath(t *testing.T) {
	tests := []struct {
		guest, host string
		ok          bool
	}{
		{"/c/Users/me", `C:\Users\me`, true},
		{"/d", `D:\`, true},
		{"/work", "", false}, // not any host folder's own path
		{"/home/claude/.claude-data", "", false},
		{"/", "", false},
		{"c/Users", "", false},
	}
	for _, tt := range tests {
		got, ok := windowsHostPath(tt.guest)
		if got != tt.host || ok != tt.ok {
			t.Errorf("windowsHostPath(%q) = %q, %v; want %q, %v", tt.guest, got, ok, tt.host, tt.ok)
		}
	}
}

func TestWithinHost(t *testing.T) {
	sep := `/`
	if runtime.GOOS == "windows" {
		sep = `\`
	}
	j := func(parts ...string) string { return sep + strings.Join(parts, sep) }
	if runtime.GOOS == "windows" {
		j = func(parts ...string) string { return `C:\` + strings.Join(parts, `\`) }
	}
	tests := []struct {
		a, b string
		want bool
	}{
		{j("a", "b"), j("a"), true},
		{j("a"), j("a"), true},
		{j("ab"), j("a"), false},
		{j("a"), j("a", "b"), false},
		{j("a", "..", "b"), j("a"), false},
	}
	for _, tt := range tests {
		if got := withinHost(tt.a, tt.b); got != tt.want {
			t.Errorf("withinHost(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
	if runtime.GOOS == "windows" && !withinHost(`c:\users\ME\x`, `C:\Users\me`) {
		t.Error("withinHost on Windows should ignore case, as NTFS does")
	}
}
