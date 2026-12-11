package image

import (
	"runtime"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// Our VMs run Linux on the host's own CPU architecture: Virtualization.framework
// and KVM virtualize, they don't emulate. This matches the Makefile's choice of
// kernel, Alpine files and agentd.
var platform = guestPlatform(runtime.GOOS, appleSilicon())

// guestPlatform is linux/arm64 on Apple Silicon and linux/amd64 otherwise: on an
// Intel Mac, and on Linux, whose backend (KVM and Cloud Hypervisor) is x86_64 only.
func guestPlatform(goos string, appleSilicon bool) v1.Platform {
	if goos == "darwin" && appleSilicon {
		return v1.Platform{OS: "linux", Architecture: "arm64"}
	}
	return v1.Platform{OS: "linux", Architecture: "amd64"}
}
