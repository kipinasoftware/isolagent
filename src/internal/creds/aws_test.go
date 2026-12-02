package creds

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseAccounts(t *testing.T) {
	got, err := ParseAccounts([]string{"111111111111:prod", "222222222222"})
	if err != nil || len(got) != 2 || got[0] != (AWSAccount{"111111111111", "prod"}) || got[1] != (AWSAccount{"222222222222", ""}) {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, bad := range []string{"1234:prod", "11111111111a", "111111111111:bad alias"} {
		if _, err := ParseAccounts([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// fakeAWS answers assume-role for any account with numbered keys that last
// an hour from the fake clock's now.
func fakeAWS(c *clock, calls *[]string) Runner {
	return func(name string, args ...string) (string, error) {
		cmd := name + " " + strings.Join(args, " ")
		*calls = append(*calls, cmd)
		if strings.Contains(cmd, "999999999999") {
			return "", errors.New("aws: exit status 255: Error when retrieving token from sso: Token has expired and refresh failed")
		}
		return fmt.Sprintf(`{"Credentials":{"AccessKeyId":"ASIA%d","SecretAccessKey":"secret","SessionToken":"token","Expiration":"%s"}}`,
			len(*calls), c.now().Add(time.Hour).Format(time.RFC3339)), nil
	}
}

func getAWS(t *testing.T, m *Metadata, profile string, header bool) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://127.0.0.1:8181/aws/"+profile, nil)
	if header {
		req.Header.Set("X-Isolagent-Creds", "1")
	}
	status, _, body := m.answer(req)
	return status, body
}

func TestAWSCredentials(t *testing.T) {
	c := &clock{t: time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)}
	var calls []string
	accts, _ := ParseAccounts([]string{"111111111111:prod", "222222222222:dev", "999999999999:broken"})
	m := &Metadata{AWS: &AWS{Accounts: accts, RoleName: "sandbox-readonly-role", Profile: "my-sso", Run: fakeAWS(c, &calls), Now: c.now}}

	status, body := getAWS(t, m, "prod", true)
	var cp struct {
		Version                                    int
		AccessKeyId, SecretAccessKey, SessionToken string
		Expiration                                 string
	}
	if status != 200 || json.Unmarshal([]byte(body), &cp) != nil || cp.Version != 1 || cp.AccessKeyId != "ASIA1" || cp.Expiration != "2026-10-11T13:00:00Z" {
		t.Fatalf("prod: %d %s", status, body)
	}
	if want := "aws sts assume-role --role-arn arn:aws:iam::111111111111:role/sandbox-readonly-role --role-session-name isolagent --profile my-sso --output json"; calls[0] != want {
		t.Errorf("ran %q", calls[0])
	}
	// By id instead of alias: the same account, cached.
	if _, body := getAWS(t, m, "111111111111", true); !strings.Contains(body, "ASIA1") || len(calls) != 1 {
		t.Errorf("by id: %s after %d calls", body, len(calls))
	}
	// 56 minutes in: within 5 minutes of expiry, so a fresh assume-role.
	c.advance(56 * time.Minute)
	if _, body := getAWS(t, m, "prod", true); !strings.Contains(body, "ASIA2") {
		t.Errorf("near expiry: %s", body)
	}
	if _, body := getAWS(t, m, "dev", true); !strings.Contains(body, "ASIA3") || !strings.Contains(calls[2], "222222222222") {
		t.Errorf("dev: %s, ran %q", body, calls[2])
	}

	if status, _ := getAWS(t, m, "prod", false); status != 403 {
		t.Errorf("without the header: %d", status)
	}
	if status, body := getAWS(t, m, "staging", true); status != 404 || !strings.Contains(body, "staging") {
		t.Errorf("unknown profile: %d %s", status, body)
	}
	if status, body := getAWS(t, m, "broken", true); status != 500 || !strings.Contains(body, "Token has expired") {
		t.Errorf("failing assume-role: %d %s, want the Mac's error passed on", status, body)
	}
}

func TestAWSWithoutGoogle(t *testing.T) {
	m := &Metadata{AWS: &AWS{}} // AWS configured, Vertex not
	req, _ := http.NewRequest("GET", "http://127.0.0.1:8181/computeMetadata/v1/project/project-id", nil)
	req.Header.Set("Metadata-Flavor", "Google")
	if status, _, _ := m.answer(req); status != 404 {
		t.Errorf("Google endpoints without Vertex: %d, want 404", status)
	}
}

func TestAWSConfig(t *testing.T) {
	accts, _ := ParseAccounts([]string{"111111111111:prod", "222222222222"})
	got := AWSConfig(accts, "eu-west-1")
	for _, want := range []string{
		"[default]\nregion = eu-west-1\ncredential_process = " + AWSHelperPath + " 111111111111\n",
		"[profile 111111111111]\n", "[profile prod]\n", AWSHelperPath + " prod\n", "[profile 222222222222]\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("config lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "aws_secret_access_key") {
		t.Error("the config holds a secret")
	}
}

// TestAWSHelper runs the guest's credential_process helper against a fake
// endpoint: credentials pass through on 200; otherwise the Mac's reason
// reaches stderr and the exit status is non-zero, which is how the SDKs
// report a failing credential_process.
func TestAWSHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the helper is a shell script for the Linux guest")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(awsHeader) != "1" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/aws/prod" {
			fmt.Fprint(w, `{"Version":1,"AccessKeyId":"ASIA1","SecretAccessKey":"s","SessionToken":"t","Expiration":"2026-10-11T13:00:00Z"}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		if r.URL.Path == "/aws/multiline" { // aws CLI errors can span lines
			fmt.Fprint(w, "isolagent: assume r in 999999999999: exit status 255:\nAn error occurred (ExpiredToken)\nToken has expired")
			return
		}
		fmt.Fprint(w, "isolagent: assume r in 999999999999: Token has expired and refresh failed")
	}))
	defer srv.Close()
	script := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(script, []byte(AWSHelper(strings.TrimPrefix(srv.URL, "http://"))), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, string, int) {
		cmd := exec.Command("/bin/sh", append([]string{script}, args...)...)
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return out.String(), errOut.String(), code
	}
	out, errOut, code := run("prod")
	var cp struct{ AccessKeyId string }
	if code != 0 || json.Unmarshal([]byte(out), &cp) != nil || cp.AccessKeyId != "ASIA1" || errOut != "" {
		t.Errorf("prod: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if out, errOut, code := run("broken"); code == 0 || out != "" || !strings.Contains(errOut, "profile broken") || !strings.Contains(errOut, "Token has expired") {
		t.Errorf("broken: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	// Every line of the Mac's reason reaches stderr, not just the first.
	if _, errOut, code := run("multiline"); code == 0 || !strings.Contains(errOut, "ExpiredToken") || !strings.Contains(errOut, "Token has expired") {
		t.Errorf("multi-line error: exit %d, stderr %q", code, errOut)
	}
	if _, _, code := run(); code != 2 {
		t.Errorf("no profile: exit %d", code)
	}
}

func TestAWSCheck(t *testing.T) {
	c := &clock{t: time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)}
	var calls []string
	ok, _ := ParseAccounts([]string{"111111111111:prod", "999999999999:broken"})
	a := &AWS{Accounts: ok, RoleName: "r", Profile: "my-sso", Run: fakeAWS(c, &calls), Now: c.now}
	if err := a.Check(); err != nil || len(calls) != 1 || !strings.Contains(calls[0], "111111111111") {
		t.Errorf("check: %v after %q", err, calls)
	}
	// Warm: the first request for the default account is served from the cache.
	if _, body := getAWS(t, &Metadata{AWS: a}, "prod", true); !strings.Contains(body, "ASIA1") || len(calls) != 1 {
		t.Errorf("after check: %s, %d calls", body, len(calls))
	}
	broken := &AWS{Accounts: ok[1:], RoleName: "r", Profile: "my-sso", Run: fakeAWS(c, &calls), Now: c.now}
	if err := broken.Check(); err == nil || !strings.Contains(err.Error(), "Token has expired") || !strings.Contains(err.Error(), "aws sso login --profile my-sso") {
		t.Errorf("expired login: %v", err)
	}
	if err := (&AWS{}).Check(); err != nil {
		t.Errorf("no accounts: %v", err)
	}
}
