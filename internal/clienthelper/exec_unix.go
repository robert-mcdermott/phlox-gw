//go:build !windows

package clienthelper

import "syscall"

// execAgent replaces the helper with the agent, so the agent owns the
// terminal, receives signals directly, and its exit code is the command's.
// It returns only when the agent could not be started.
func execAgent(path string, args []string, env []string) (int, error) {
	return 1, syscall.Exec(path, append([]string{path}, args...), env)
}
