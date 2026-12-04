//go:build !windows

package clienthelper

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// execAgent replaces the process that calls it, so the test runs it in a
// copy of the test program and looks at what that copy became.
func TestExecAgentBecomesTheAgent(t *testing.T) {
	if os.Getenv("CLIENTHELPER_EXEC_CHILD") == "1" {
		_, err := execAgent("/bin/sh", []string{"-c", `echo "got:$GATEWAY_VALUE:$1"; exit 7`, "sh", "an argument"},
			[]string{"GATEWAY_VALUE=from the helper"})
		t.Fatalf("execAgent returned: %v", err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestExecAgentBecomesTheAgent$")
	cmd.Env = append(os.Environ(), "CLIENTHELPER_EXEC_CHILD=1", "GATEWAY_VALUE=from the parent")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("exit = %v; want the agent's status 7\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "got:from the helper:an argument" {
		t.Fatalf("output = %q", got)
	}
}

func TestExecAgentReportsAProgramThatCannotStart(t *testing.T) {
	if _, err := execAgent("/no/such/program", nil, nil); err == nil {
		t.Fatal("expected an error")
	}
}
