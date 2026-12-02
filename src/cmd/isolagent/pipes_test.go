package main

import (
	"bufio"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

// pipesChildEnv makes the test binary act as a supervisor for TestPassPipes.
const pipesChildEnv = "ISOLAGENT_TEST_PIPES_CHILD"

// pipesChild is the supervisor's side: it finds up's pipes, says so on the
// progress one, and once asked to stop, says that on the result one.
func pipesChild() int {
	sigs := make(chan os.Signal, 1)
	progress, result, ok := upPipes(sigs)
	if !ok {
		return 2
	}
	signal.Notify(sigs, syscall.SIGTERM)
	progress.WriteString("started\n")
	progress.Close()
	select {
	case s := <-sigs:
		result.WriteString("stopped by " + s.String() + "\n")
	case <-time.After(20 * time.Second):
		result.WriteString("never stopped\n")
	}
	result.Close()
	return 0
}

// up hands the supervisor its pipes, and can ask it to stop while it
// starts, on every OS (Windows has no fds 3 and 4, nor SIGTERM to send).
func TestPassPipes(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logR, logW, _ := os.Pipe()
	resR, resW, _ := os.Pipe()
	defer logR.Close()
	defer resR.Close()
	cmd := exec.Command(exe, "-test.run=^$")
	stop, cleanup, err := passPipes(cmd, logW, resW)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(cmd.Environ(), pipesChildEnv+"=1")
	err = cmd.Start()
	cleanup()
	logW.Close()
	resW.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()

	if line, err := bufio.NewReader(logR).ReadString('\n'); line != "started\n" {
		t.Fatalf("progress %q, %v", line, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(resR).ReadString('\n'); !strings.HasPrefix(line, "stopped by ") {
		t.Errorf("result %q", line)
	}
}

// Started any other way, the supervisor says it's up's own.
func TestUpPipesMissing(t *testing.T) {
	if _, _, ok := upPipes(make(chan os.Signal, 1)); ok {
		t.Error("found up's pipes in a test process")
	}
}
