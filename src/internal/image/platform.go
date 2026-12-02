package image

import (
	"runtime"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// Our VMs run Linux, and the host OS decides the architecture: arm64 on macOS
// (Virtualization.framework), amd64 on Linux (Cloud Hypervisor) and Windows
// (Hyper-V).
var platform = guestPlatform(runtime.GOOS)

func guestPlatform(goos string) v1.Platform {
	if goos == "darwin" {
		return v1.Platform{OS: "linux", Architecture: "arm64"}
	}
	return v1.Platform{OS: "linux", Architecture: "amd64"}
}
