package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditCommand(t *testing.T) {
	dir := t.TempDir()
	// A fake editor that records its arguments and the file's text.
	ed := filepath.Join(dir, "ed")
	log := filepath.Join(dir, "log")
	os.WriteFile(ed, []byte("#!/bin/sh\necho \"$@\" >"+log+"\ncat \"$2\" >>"+log+"\nexit 3\n"), 0o755)

	file, err := writeTemp("one\ntwo $HOME 'q'\n")
	if err != nil {
		t.Fatal(err)
	}
	argv := editCommand(ed+" -w", file)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "EDITOR=false", "VISUAL=")
	err = cmd.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
		t.Errorf("exit: %v, want the editor's status 3", err)
	}
	got, _ := os.ReadFile(log)
	if want := "-w " + file + "\none\ntwo $HOME 'q'\n"; string(got) != want {
		t.Errorf("editor saw %q, want %q", got, want)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("temp file left behind: %v", err)
	}

	// With no editor from TRex, the pane's own $EDITOR is used.
	file, _ = writeTemp("x")
	argv = editCommand("", file)
	cmd = exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "EDITOR="+ed+" -x", "VISUAL=")
	cmd.Run()
	if got, _ := os.ReadFile(log); !strings.HasPrefix(string(got), "-x "+file) {
		t.Errorf("fallback editor saw %q", got)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("temp file left behind: %v", err)
	}
}
