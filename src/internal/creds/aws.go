package creds

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// refreshBefore is how long before expiry cached AWS credentials are replaced.
const refreshBefore = 5 * time.Minute

// AWSAccount is one account the sandbox may use, by id and optional alias.
type AWSAccount struct{ ID, Alias string }

var (
	accountID = regexp.MustCompile(`^[0-9]{12}$`)
	aliasName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
)

// ParseAccounts reads "id:alias" or "id" entries, the [aws] accounts setting.
func ParseAccounts(entries []string) ([]AWSAccount, error) {
	var out []AWSAccount
	for _, e := range entries {
		id, alias, _ := strings.Cut(e, ":")
		if !accountID.MatchString(id) {
			return nil, fmt.Errorf("aws account %q: the id must be 12 digits", e)
		}
		if alias != "" && !aliasName.MatchString(alias) {
			return nil, fmt.Errorf("aws account %q: bad alias", e)
		}
		out = append(out, AWSAccount{ID: id, Alias: alias})
	}
	return out, nil
}

// AWS hands out temporary credentials for the sandbox's AWS profiles: it
// assumes RoleName in the account a profile names, with the Mac's Profile, on
// demand, and caches the result until shortly before it expires. The keys do
// reach the VM (SigV4 signs with the secret, so nothing can add them on the
// way), but only short-lived ones, and no file holds them.
type AWS struct {
	Accounts []AWSAccount
	RoleName string
	Profile  string
	Run      Runner
	Now      func() time.Time // nil means time.Now

	mu    sync.Mutex
	cache map[string]awsCreds // by account id
}

type awsCreds struct {
	AccessKeyID     string    `json:"AccessKeyId"`
	SecretAccessKey string    `json:"SecretAccessKey"`
	SessionToken    string    `json:"SessionToken"`
	Expiration      time.Time `json:"Expiration"`
}

func (a *AWS) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// account finds the account a profile names, by id or alias.
func (a *AWS) account(profile string) (AWSAccount, bool) {
	for _, acct := range a.Accounts {
		if profile == acct.ID || (acct.Alias != "" && profile == acct.Alias) {
			return acct, true
		}
	}
	return AWSAccount{}, false
}

// credentials returns current credentials for the account a profile names.
func (a *AWS) credentials(acct AWSAccount) (awsCreds, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.cache[acct.ID]; ok && a.now().Before(c.Expiration.Add(-refreshBefore)) {
		return c, nil
	}
	out, err := a.Run("aws", "sts", "assume-role",
		"--role-arn", fmt.Sprintf("arn:aws:iam::%s:role/%s", acct.ID, a.RoleName),
		"--role-session-name", "isolagent",
		"--profile", a.Profile,
		"--output", "json")
	if err != nil {
		return awsCreds{}, fmt.Errorf("assume %s in %s: %w", a.RoleName, acct.ID, err)
	}
	var resp struct{ Credentials awsCreds }
	if err := json.Unmarshal([]byte(out), &resp); err != nil || resp.Credentials.AccessKeyID == "" {
		return awsCreds{}, fmt.Errorf("assume %s in %s: unexpected output from aws", a.RoleName, acct.ID)
	}
	if a.cache == nil {
		a.cache = map[string]awsCreds{}
	}
	a.cache[acct.ID] = resp.Credentials
	return resp.Credentials, nil
}

// answer serves /aws/<profile> in the credential_process format.
func (a *AWS) answer(req *http.Request, profile string) (status int, contentType, body string) {
	if req.Header.Get(awsHeader) != "1" {
		return http.StatusForbidden, "text/plain", "missing " + awsHeader + ": 1 header"
	}
	acct, ok := a.account(profile)
	if !ok {
		return http.StatusNotFound, "text/plain", fmt.Sprintf("no AWS profile %q", profile)
	}
	c, err := a.credentials(acct)
	if err != nil {
		return http.StatusInternalServerError, "text/plain", "isolagent: " + err.Error()
	}
	b, _ := json.Marshal(map[string]any{
		"Version": 1, "AccessKeyId": c.AccessKeyID, "SecretAccessKey": c.SecretAccessKey,
		"SessionToken": c.SessionToken, "Expiration": c.Expiration.UTC().Format(time.RFC3339),
	})
	return http.StatusOK, "application/json", string(b)
}

// awsHeader must be on /aws requests, so a program tricked into fetching a
// URL can't read credentials; the helper sends it.
const awsHeader = "X-Isolagent-Creds"

// AWSHelperPath is where the guest's credential_process helper goes: root's,
// so the agent can't change what its AWS tools run.
const AWSHelperPath = "/usr/local/bin/isolagent-aws-credentials"

// awsHelperScript is the credential_process helper. A plain curl -f would
// turn the Mac's reason (say, an expired SSO login) into "exit status 22";
// this prints it on stderr, which the AWS SDKs show. %s is the endpoint.
const awsHelperScript = `#!/bin/sh
# Written by isolagent: credential_process for the sandbox's AWS profiles.
# Asks the Mac for temporary credentials; the keys are never stored here.
[ $# -eq 1 ] || { echo "usage: $0 <profile>" >&2; exit 2; }
out=$(curl -sS -w '\n%%{http_code}' -H "` + awsHeader + `: 1" "http://%s/aws/$1") || exit 1
code=${out##*
}
body=${out%%
*}
[ "$code" = 200 ] || { echo "AWS credentials for profile $1: ${body:-HTTP $code}" >&2; exit 1; }
printf '%%s\n' "$body"
`

// AWSHelper is the helper script for the endpoint at addr (proto.CredsAddr in the guest).
func AWSHelper(addr string) string {
	return fmt.Sprintf(awsHelperScript, addr)
}

// AWSConfig is the guest's ~/.aws/config: a profile per account id and
// alias, the first account also as the default, each getting credentials
// from the endpoint when a tool needs them.
func AWSConfig(accounts []AWSAccount, region string) string {
	var b strings.Builder
	b.WriteString("# Written by isolagent. Credentials come from the Mac on demand; nothing is stored here.\n")
	section := func(name, profile string) {
		fmt.Fprintf(&b, "\n[%s]\nregion = %s\ncredential_process = %s %s\n", name, region, AWSHelperPath, profile)
	}
	for i, acct := range accounts {
		if i == 0 {
			section("default", acct.ID)
		}
		section("profile "+acct.ID, acct.ID)
		if acct.Alias != "" {
			section("profile "+acct.Alias, acct.Alias)
		}
	}
	return b.String()
}

// Check assumes the role in the first (default) account now, so a Mac whose
// SSO login has expired is reported when the sandbox starts rather than at
// the agent's first AWS call. The error says what to run; the sandbox's
// profiles work as soon as it's done, with no restart, since every request
// asks the Mac again.
func (a *AWS) Check() error {
	if len(a.Accounts) == 0 {
		return nil
	}
	if _, err := a.credentials(a.Accounts[0]); err != nil {
		return fmt.Errorf("aws: %w\n  run: aws sso login --profile %s (the sandbox's profiles work once it succeeds)", err, a.Profile)
	}
	return nil
}
