package vm

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// The Hyper-V socket descriptor names the user running isolagent, so it
// needn't be elevated, and parses as SDDL.
func TestHvsocketSD(t *testing.T) {
	sd, err := hvsocketSD()
	if err != nil {
		t.Fatal(err)
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(sd, "(A;;FA;;;"+u.User.Sid.String()+")") || !strings.HasPrefix(sd, "D:P(A;;FA;;;SY)(A;;FA;;;BA)") {
		t.Errorf("descriptor %s", sd)
	}
	if _, err := windows.SecurityDescriptorFromString(sd); err != nil {
		t.Errorf("%s doesn't parse: %v", sd, err)
	}
}
