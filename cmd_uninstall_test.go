package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupInstall lays down a fake strata footprint (binary, machine.toml,
// state.json, and an rc file with the installer's PATH line) under a temp
// home, and points the env overrides at them. Returns the paths.
func setupInstall(t *testing.T) (home, bin, machine, state, rc string) {
	t.Helper()
	tmp := t.TempDir()
	home = filepath.Join(tmp, "home")
	bin = filepath.Join(home, ".local", "bin", "strata")
	machine = filepath.Join(home, ".config", "strata", "machine.toml")
	state = filepath.Join(home, ".local", "state", "strata", "state.json")
	rc = filepath.Join(home, ".zshrc")

	for _, f := range []string{bin, machine, state} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Mirror exactly what install.sh appends.
	rcBody := "export EDITOR=vim\n\n# added by strata install.sh\nexport PATH=\"$HOME/.local/bin:$PATH\"\n"
	if err := os.WriteFile(rc, []byte(rcBody), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("STRATA_HOME", home)
	t.Setenv("STRATA_BIN", bin)
	t.Setenv("STRATA_CONFIG", machine)
	t.Setenv("STRATA_STATE", state)
	return
}

func TestUninstallDryRunRemovesNothing(t *testing.T) {
	_, bin, machine, state, rc := setupInstall(t)

	out, err := run(t, "uninstall", "--dry-run")
	if err != nil {
		t.Fatalf("dry-run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "dry run") {
		t.Fatalf("expected dry-run notice, got:\n%s", out)
	}
	for _, f := range []string{bin, machine, state, rc} {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("dry-run deleted %s: %v", f, err)
		}
	}
}

func TestUninstallYesRemovesEverything(t *testing.T) {
	home, bin, machine, state, rc := setupInstall(t)

	out, err := run(t, "uninstall", "--yes")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}

	for _, f := range []string{bin, machine, state} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("expected %s gone, stat err = %v", f, err)
		}
	}
	// Empty strata dirs should be cleaned up too.
	for _, d := range []string{
		filepath.Join(home, ".config", "strata"),
		filepath.Join(home, ".local", "state", "strata"),
	} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Fatalf("expected empty dir %s removed, stat err = %v", d, err)
		}
	}

	// rc file: keep the user's line, drop the installer's marker + export.
	got, err := os.ReadFile(rc)
	if err != nil {
		t.Fatalf("rc read: %v", err)
	}
	body := string(got)
	if !strings.Contains(body, "export EDITOR=vim") {
		t.Fatalf("uninstall clobbered the user's rc content:\n%s", body)
	}
	if strings.Contains(body, rcMarker) || strings.Contains(body, ".local/bin") {
		t.Fatalf("installer PATH line not fully removed:\n%s", body)
	}
}

// install.sh writes the PATH line to a login profile (~/.zprofile for zsh)
// rather than an rc file strata usually manages; uninstall must find it
// there too, and leave the user's own lines alone.
func TestUninstallCleansPathLineFromZprofile(t *testing.T) {
	home, _, _, _, _ := setupInstall(t)
	zprofile := filepath.Join(home, ".zprofile")
	writeFile(t, zprofile, "export LANG=en_US.UTF-8\n\n# added by strata install.sh\nexport PATH=\"$HOME/.local/bin:$PATH\"\n")

	if out, err := run(t, "uninstall", "--yes"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	body := readFile(t, zprofile)
	if strings.Contains(body, rcMarker) || strings.Contains(body, ".local/bin") {
		t.Errorf("installer PATH line left in .zprofile:\n%s", body)
	}
	if !strings.Contains(body, "export LANG") {
		t.Errorf("uninstall clobbered the user's .zprofile content:\n%s", body)
	}
}

// The state lock lives next to state.json. Leaving it behind is litter, and
// it also keeps the otherwise-empty state dir from being cleaned up.
func TestUninstallRemovesStateLock(t *testing.T) {
	home, _, _, state, _ := setupInstall(t)
	writeFile(t, state+".lock", "")

	if out, err := run(t, "uninstall", "--yes"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if exists(state + ".lock") {
		t.Error("state.json.lock left behind")
	}
	if exists(filepath.Join(home, ".local", "state", "strata")) {
		t.Error("state dir left behind")
	}
}

func TestUninstallNothingToRemove(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STRATA_HOME", home)
	t.Setenv("STRATA_BIN", filepath.Join(home, "nope"))
	t.Setenv("STRATA_CONFIG", filepath.Join(home, "nope.toml"))
	t.Setenv("STRATA_STATE", filepath.Join(home, "nope.json"))

	out, err := run(t, "uninstall", "--yes")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if !strings.Contains(out, "nothing to remove") {
		t.Fatalf("expected 'nothing to remove', got:\n%s", out)
	}
}

func TestUninstallDeclineAborts(t *testing.T) {
	_, bin, _, _, _ := setupInstall(t)

	root := newRootCmd()
	var buf strings.Builder
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetIn(strings.NewReader("n\n"))
	root.SetArgs([]string{"uninstall"})
	if err := root.Execute(); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, buf.String())
	}
	if !strings.Contains(buf.String(), "aborted") {
		t.Fatalf("expected abort, got:\n%s", buf.String())
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("decline should keep the binary: %v", err)
	}
}

// A Homebrew cask links <prefix>/bin/strata to a binary in its Caskroom.
// Homebrew owns both, so uninstall leaves them (deleting the link would make
// brew think strata is still installed) and points at brew instead.
func TestUninstallLeavesHomebrewBinary(t *testing.T) {
	_, bin, machine, state, _ := setupInstall(t)
	prefix := filepath.Join(t.TempDir(), "usr", "local")
	real := filepath.Join(prefix, "Caskroom", "strata", "2026.10.1", "strata")
	link := filepath.Join(prefix, "bin", "strata")
	for _, d := range []string{filepath.Dir(real), filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(bin, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("can't create symlinks here: %v", err)
	}
	t.Setenv("STRATA_BIN", link)

	out, err := run(t, "uninstall", "--yes")
	if err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	for _, f := range []string{link, real} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("Homebrew-owned %s was removed: %v", f, err)
		}
	}
	for _, f := range []string{machine, state} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("expected %s gone, stat err = %v", f, err)
		}
	}
	if !strings.Contains(out, "brew uninstall strata") {
		t.Errorf("expected a pointer to 'brew uninstall strata', got:\n%s", out)
	}
}

// A profile that's a symlink (stow, a hand-made link) keeps being a link:
// uninstall edits the file it points to.
func TestUninstallKeepsSymlinkedProfile(t *testing.T) {
	home, _, _, _, _ := setupInstall(t)
	real := filepath.Join(home, "dotfiles", "zprofile")
	writeFile(t, real, "export LANG=en_US.UTF-8\n\n# added by strata install.sh\nexport PATH=\"$HOME/.local/bin:$PATH\"\n")
	link := filepath.Join(home, ".zprofile")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("can't create symlinks here: %v", err)
	}
	if out, err := run(t, "uninstall", "--yes"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("~/.zprofile isn't a symlink anymore (err %v)", err)
	}
	if body := readFile(t, real); strings.Contains(body, rcMarker) || !strings.Contains(body, "export LANG") {
		t.Errorf("linked profile not cleaned properly:\n%s", body)
	}
}
