package egress

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func pool(ca *CA) *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.cert)
	return p
}

func TestCA(t *testing.T) {
	dir := t.TempDir()
	ca, err := LoadOrCreateCA(dir, []string{"github.com", "mcp.linear.app"})
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no mode bits: the key is private by its folder's ACL, the
	// user's own %AppData%.
	if fi, _ := os.Stat(filepath.Join(dir, "ca-key.pem")); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %v, want 0600", fi.Mode().Perm())
	}
	again, err := LoadOrCreateCA(dir, []string{"mcp.linear.app", "github.com"}) // same set, any order
	if err != nil || again.cert.SerialNumber.Cmp(ca.cert.SerialNumber) != 0 {
		t.Errorf("same domains made a new CA (%v)", err)
	}
	changed, err := LoadOrCreateCA(dir, []string{"github.com"})
	if err != nil || changed.cert.SerialNumber.Cmp(ca.cert.SerialNumber) == 0 {
		t.Errorf("changed domains kept the old CA (%v)", err)
	}

	for _, host := range []string{"api.github.com", "github.com", "mcp.linear.app"} {
		leaf, err := ca.Leaf(host)
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		if _, err := leaf.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: pool(ca)}); err != nil {
			t.Errorf("%s leaf doesn't verify: %v", host, err)
		}
	}
	if l1, _ := ca.Leaf("api.github.com"); l1 != mustLeaf(t, ca, "api.github.com") {
		t.Error("the leaf wasn't cached")
	}
	if _, err := ca.Leaf("pypi.org"); err == nil {
		t.Error("made a leaf for a domain outside the constraints")
	}
}

func mustLeaf(t *testing.T, ca *CA, host string) any {
	l, err := ca.Leaf(host)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// Even a certificate forged with the CA's own key for another site fails
// verification: that's what the name constraint buys.
func TestCANameConstraintHolds(t *testing.T) {
	ca, err := LoadOrCreateCA(t.TempDir(), []string{"github.com"})
	if err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "pypi.org"}, DNSNames: []string{"pypi.org"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	forged, _ := x509.ParseCertificate(der)
	if _, err := forged.Verify(x509.VerifyOptions{DNSName: "pypi.org", Roots: pool(ca)}); err == nil {
		t.Error("a forged pypi.org certificate verified against the constrained CA")
	}
}
