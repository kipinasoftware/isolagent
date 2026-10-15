package image

import (
	"os/exec"
	"strings"
	"testing"
)

// The Makefile picks the guest kernel, Alpine rootfs and agentd architecture
// by OS. make -n -B prints the commands without running them (or downloading
// anything).
func TestMakefilePlatformChoice(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	tests := []struct {
		uname, target string
		want, notWant []string
	}{
		{"Linux", "assets/vmlinux", []string{"kata-static-4.2.0-amd64.tar.zst"}, []string{"-arm64."}},
		{"Darwin", "assets/vmlinux", []string{"kata-static-4.2.0-arm64.tar.zst"}, []string{"-amd64."}},
		{"Linux", "assets/alpine-minirootfs-3.24.2-x86_64.tar.gz", []string{"releases/x86_64/alpine-minirootfs-3.24.2-x86_64.tar.gz"}, []string{"aarch64"}},
		{"Darwin", "assets/alpine-minirootfs-3.24.2-aarch64.tar.gz", []string{"releases/aarch64/alpine-minirootfs-3.24.2-aarch64.tar.gz"}, []string{"x86_64"}},
		{"Linux", "assets/apk/tar-1.35-r5.apk", []string{"main/x86_64/tar-1.35-r5.apk"}, []string{"aarch64"}},
		{"Darwin", "assets/apk/tar-1.35-r5.apk", []string{"main/aarch64/tar-1.35-r5.apk"}, []string{"x86_64"}},
		{"Linux", "agentd", []string{"GOARCH=amd64"}, []string{"GOARCH=arm64"}},
		{"Darwin", "agentd", []string{"GOARCH=arm64"}, []string{"GOARCH=amd64"}},
		// On Linux, isolagent is built but not signed, and the Mac-only vmbench isn't built.
		{"Linux", "all", []string{"GOARCH=amd64", "cmd/isolagent"}, []string{"codesign", "cmd/vmbench"}},
		{"Darwin", "all", []string{"codesign", "cmd/isolagent", "cmd/vmbench"}, nil},
		// vmexec runs on both; only the Mac signs it.
		{"Linux", "vmexec", []string{"cmd/vmexec"}, []string{"codesign"}},
		{"Darwin", "vmexec", []string{"cmd/vmexec", "codesign"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.uname+"/"+tt.target, func(t *testing.T) {
			out, err := exec.Command("make", "-n", "-B", "-C", "../../..", "UNAME_S="+tt.uname, tt.target).CombinedOutput()
			if err != nil {
				t.Fatalf("make -n %s: %v\n%s", tt.target, err, out)
			}
			for _, w := range tt.want {
				if !strings.Contains(string(out), w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(string(out), w) {
					t.Errorf("output has %q:\n%s", w, out)
				}
			}
		})
	}
}
