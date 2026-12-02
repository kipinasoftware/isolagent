package creds

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The real Credential Manager: a credential stored with cmdkey, as the
// README says, is read back through Run.
func TestRunReadsWindowsCredential(t *testing.T) {
	target := fmt.Sprintf("isolagent-test-%d", os.Getpid())
	if out, err := exec.Command("cmdkey", "/generic:"+target, "/user:isolagent", "/pass:tok_123-abc").CombinedOutput(); err != nil {
		t.Skipf("cmdkey: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("cmdkey", "/delete:"+target).Run() })

	if v, err := Run(winCred, target); err != nil || v != "tok_123-abc" {
		t.Errorf("Run = %q, %v", v, err)
	}
	if _, err := Run(winCred, target+"-missing"); err == nil || !strings.Contains(err.Error(), "no generic credential") {
		t.Errorf("missing credential: %v", err)
	}
}
