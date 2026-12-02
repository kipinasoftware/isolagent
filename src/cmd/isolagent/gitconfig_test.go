package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/instance"
)

func TestPlan9GitConfig(t *testing.T) {
	host := func(autocrlf string) func(string, ...string) (string, error) {
		return func(name string, args ...string) (string, error) {
			if name+" "+strings.Join(args, " ") != "git config --get core.autocrlf" || autocrlf == "" {
				return "", errors.New("exit status 1") // unset, or no git
			}
			return autocrlf, nil
		}
	}
	safe := instance.GitSetting{Key: "safe.directory", Value: "*"}
	if got := plan9GitConfig(host("true")); !slices.Equal(got, []instance.GitSetting{safe, {Key: "core.autocrlf", Value: "true"}}) {
		t.Errorf("Git for Windows' default: %v", got)
	}
	if got := plan9GitConfig(host("")); !slices.Equal(got, []instance.GitSetting{safe}) {
		t.Errorf("unset: %v", got)
	}
}
