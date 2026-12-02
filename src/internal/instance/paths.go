package instance

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// Host folders appear in the guest at a path of their own, so that paths the
// agent finds in configs and docs mean the same on both sides. On macOS and
// Linux that's the host path itself. A Windows path can't be a Linux one, so
// there C:\Users\me\project appears as /c/Users/me/project, as in Git Bash
// and MSYS2: the drive letter, lowercased, becomes the first folder.

// guestPath is where the host folder host (absolute, clean) appears in the
// guest. Short names (ADMINI~1) are expanded first: a folder has one guest
// path, the one git and other programs on the host write.
func guestPath(host string) (string, error) {
	if runtime.GOOS == "windows" {
		return windowsGuestPath(longPath(host))
	}
	return host, nil
}

// hostPath is the host folder that appears at the guest path guest, if one
// does by guestPath's rule: /work, for one, isn't any host folder's own path
// on Windows.
func hostPath(guest string) (string, bool) {
	if runtime.GOOS == "windows" {
		return windowsHostPath(guest)
	}
	return guest, true
}

// windowsGuestPath maps C:\a\b (or C:/a/b) to /c/a/b. Network paths
// (\\server\share) have no drive letter to map and aren't supported.
func windowsGuestPath(host string) (string, error) {
	if len(host) < 2 || host[1] != ':' || !isLetter(host[0]) {
		if strings.HasPrefix(host, `\\`) || strings.HasPrefix(host, "//") {
			return "", fmt.Errorf("%s: network paths can't be shared, only folders on a drive", host)
		}
		return "", fmt.Errorf("%s: not an absolute path with a drive letter", host)
	}
	rest := strings.ReplaceAll(host[2:], `\`, "/")
	if rest != "" && rest[0] != '/' {
		return "", fmt.Errorf("%s: not an absolute path with a drive letter", host)
	}
	parts := []string{"", strings.ToLower(host[:1])}
	for _, p := range strings.Split(rest, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "/"), nil
}

// windowsHostPath is windowsGuestPath's inverse: /c/a/b is C:\a\b.
func windowsHostPath(guest string) (string, bool) {
	if len(guest) < 2 || guest[0] != '/' || !isLetter(guest[1]) || (len(guest) > 2 && guest[2] != '/') {
		return "", false
	}
	return strings.ToUpper(guest[1:2]) + `:\` + strings.ReplaceAll(strings.TrimPrefix(guest[2:], "/"), "/", `\`), true
}

func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

// withinGuest says whether the guest path a is b or inside it.
func withinGuest(a, b string) bool {
	return a == b || strings.HasPrefix(a, strings.TrimSuffix(b, "/")+"/")
}

// withinHost says whether the host path a is b or inside it, with the host's
// separators and, on Windows, case-insensitively, as its file system is.
func withinHost(a, b string) bool {
	rel, err := filepath.Rel(b, a)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
