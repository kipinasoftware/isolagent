package main

import (
	"github.com/kipinasoftware/isolagent/internal/creds"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

// plan9GitConfig is the guest's git config where shares are Plan 9 ones
// (Windows), so that git in the guest takes a repository as git on the
// host does:
//   - safe.directory=*: a file made on the host has no Linux owner there,
//     and shows as root's; git would refuse every shared repository as
//     another user's. The sandbox has one user, whose repositories they all
//     are.
//   - core.autocrlf as the host has it: Git for Windows checks text files
//     out with CRLF (core.autocrlf=true, its default), which git in the
//     guest would otherwise show as changed, whole, and commit as is.
//
// run asks the host's git, outside any repository (creds.Run works in /).
func plan9GitConfig(run creds.Runner) []instance.GitSetting {
	s := []instance.GitSetting{{Key: "safe.directory", Value: "*"}}
	if v, err := run("git", "config", "--get", "core.autocrlf"); err == nil && v != "" {
		s = append(s, instance.GitSetting{Key: "core.autocrlf", Value: v})
	}
	return s
}
