//go:build windows

package clienthelper

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
)

// execAgent runs the agent and waits for it, because Windows cannot replace
// a running process. Ctrl+C reaches the agent through the shared console; the
// helper ignores it so that it is still there to pass on the exit code.
func execAgent(path string, args []string, env []string) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	signal.Ignore(os.Interrupt)
	defer signal.Reset(os.Interrupt)
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}
