package image

import (
	"os/exec"
	"strings"
	"testing"
)

// Images are pulled for the architecture the Makefile builds agentd (and picks
// the kernel and Alpine files) for on this host: if the two disagreed, an image
// would build and then fail to boot. make -n with no overrides detects this
// host the Makefile's own way.
func TestPlatformMatchesMakefile(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	if platform.OS != "linux" {
		t.Fatalf("platform = %s, want a linux one", platform)
	}
	out, err := exec.Command("make", "-n", "-B", "-C", "../../..", "agentd").CombinedOutput()
	if err != nil {
		t.Fatalf("make -n agentd: %v\n%s", err, out)
	}
	if want := "GOARCH=" + platform.Architecture + " "; !strings.Contains(string(out), want) {
		t.Errorf("images are pulled for %s, but the Makefile builds agentd otherwise:\n%s", platform, out)
	}
}

// The Makefile picks the guest kernel, Alpine rootfs and agentd architecture
// by OS and, on a Mac, CPU; signing and vmbench by OS. make -n -B prints the commands without
// running them (or downloading anything).
func TestMakefilePlatformChoice(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	tests := []struct {
		uname, machine, target string
		want, notWant          []string
	}{
		{"Linux", "x86_64", "assets/vmlinux", []string{"kata-static-4.2.0-amd64.tar.zst", "vmlinux-"}, []string{"-arm64.", "vmlinuz-"}},
		{"Darwin", "arm64", "assets/vmlinux", []string{"kata-static-4.2.0-arm64.tar.zst"}, []string{"-amd64."}},
		{"Linux", "x86_64", "assets/alpine-minirootfs-3.24.2-x86_64.tar.gz", []string{"releases/x86_64/alpine-minirootfs-3.24.2-x86_64.tar.gz"}, []string{"aarch64"}},
		{"Darwin", "arm64", "assets/alpine-minirootfs-3.24.2-aarch64.tar.gz", []string{"releases/aarch64/alpine-minirootfs-3.24.2-aarch64.tar.gz"}, []string{"x86_64"}},
		{"Linux", "x86_64", "assets/apk/tar-1.35-r5.apk", []string{"main/x86_64/tar-1.35-r5.apk"}, []string{"aarch64"}},
		{"Darwin", "arm64", "assets/apk/tar-1.35-r5.apk", []string{"main/aarch64/tar-1.35-r5.apk"}, []string{"x86_64"}},
		{"Linux", "x86_64", "agentd", []string{"GOARCH=amd64"}, []string{"GOARCH=arm64"}},
		{"Darwin", "arm64", "agentd", []string{"GOARCH=arm64"}, []string{"GOARCH=amd64"}},
		// On Linux, isolagent is built but not signed, and the Mac-only vmbench isn't built.
		{"Linux", "x86_64", "all", []string{"GOARCH=amd64", "cmd/isolagent"}, []string{"codesign", "cmd/vmbench"}},
		{"Darwin", "arm64", "all", []string{"codesign", "cmd/isolagent", "cmd/vmbench"}, nil},
		// vmexec runs on both; only the Mac signs it.
		{"Linux", "x86_64", "vmexec", []string{"cmd/vmexec"}, []string{"codesign"}},
		{"Darwin", "arm64", "vmexec", []string{"cmd/vmexec", "codesign"}, nil},
		// Linux ignores UNAME_M: x86_64 is the only Linux backend.
		{"Linux", "aarch64", "agentd", []string{"GOARCH=amd64"}, []string{"GOARCH=arm64"}},
		// An Intel Mac: amd64 guest assets, still signed for Virtualization.framework.
		{"Darwin", "x86_64", "assets/vmlinux", []string{"kata-static-4.2.0-amd64.tar.zst", "vmlinuz-"}, []string{"-arm64.", "vmlinux-"}},
		{"Darwin", "x86_64", "assets/alpine-minirootfs-3.24.2-x86_64.tar.gz", []string{"releases/x86_64/alpine-minirootfs-3.24.2-x86_64.tar.gz"}, []string{"aarch64"}},
		{"Darwin", "x86_64", "assets/apk/tar-1.35-r5.apk", []string{"main/x86_64/tar-1.35-r5.apk"}, []string{"aarch64"}},
		{"Darwin", "x86_64", "all", []string{"GOARCH=amd64", "codesign", "cmd/isolagent", "cmd/vmbench"}, []string{"GOARCH=arm64"}},
	}
	for _, tt := range tests {
		t.Run(tt.uname+"/"+tt.machine+"/"+tt.target, func(t *testing.T) {
			out, err := exec.Command("make", "-n", "-B", "-C", "../../..", "UNAME_S="+tt.uname, "UNAME_M="+tt.machine, tt.target).CombinedOutput()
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
