//go:build !windows

package creds

import "errors"

func readWinCred(string) (string, error) {
	return "", errors.New("the Windows Credential Manager is only on Windows")
}
