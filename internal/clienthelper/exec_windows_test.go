//go:build windows

package clienthelper

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Agents installed with npm are started through a .cmd file on Windows that
// hands its arguments on with %*, so that is what the test starts: with the
// kind of arguments Codex is given, an argument containing a space, and the
// environment the helper sets.
func TestExecAgentRunsACommandFile(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "record.txt")
	script := filepath.Join(dir, "agent.cmd")
	body := "@echo off\r\n" +
		"> \"%RECORD%\" echo %GATEWAY_VALUE%\r\n" +
		">> \"%RECORD%\" echo %*\r\n" +
		"exit /b 7\r\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	path, err := exec.LookPath(script)
	if err != nil {
		t.Fatalf("LookPath: %v", err)
	}
	env := append(os.Environ(), "RECORD="+record, "GATEWAY_VALUE=from-the-helper")
	args := []string{"-c", "model_providers.phlox-gw.base_url=http://127.0.0.1:8080/v1", "an argument"}
	code, err := execAgent(path, args, env)
	if err != nil {
		t.Fatalf("execAgent: %v", err)
	}
	if code != 7 {
		t.Errorf("exit code = %d; want the agent's status 7", code)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			got = append(got, line)
		}
	}
	want := []string{"from-the-helper", `-c model_providers.phlox-gw.base_url=http://127.0.0.1:8080/v1 "an argument"`}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the agent saw %q; want %q", got, want)
	}
}

func TestExecAgentReportsAProgramThatCannotStart(t *testing.T) {
	if _, err := execAgent(`C:\no\such\program.exe`, nil, nil); err == nil {
		t.Fatal("expected an error")
	}
}
