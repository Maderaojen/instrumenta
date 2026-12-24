package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A link at the install path belongs to whatever put it there; install.sh
// must stop before building and leave it alone.
func TestInstallLeavesAnotherInstallersLink(t *testing.T) {
	bin := t.TempDir()
	link := filepath.Join(bin, "instrumenta")
	const target = "../opt/instrumenta/current/instrumenta"
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "../../install.sh", "--no-deps")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "INSTRUMENTA_BINDIR="+bin)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Errorf("install.sh succeeded; want it to refuse\n%s", out)
	}
	if !strings.Contains(string(out), "is a link to "+target) {
		t.Errorf("the message does not say what is there:\n%s", out)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("link = %q, %v; want it unchanged", got, err)
	}
}
