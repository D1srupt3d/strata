// Package engine computes what apply would do (Plan) and does it (Apply).
package engine

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"strata/internal/config"
	"strata/internal/fsutil"
	"strata/internal/layers"
	"strata/internal/perms"
	"strata/internal/state"
	"strata/internal/subst"
)

type FileStatus int

const (
	Clean FileStatus = iota
	Create
	Update    // repo changed, home untouched since last apply
	Drifted   // home edited, repo unchanged
	Conflict  // both changed
	Unmanaged // existing file strata never wrote, and it differs
	Removed   // strata wrote it before, but no layer provides it anymore
	Chmod     // content matches, but the file mode doesn't
)

func (s FileStatus) String() string {
	return [...]string{"clean", "create", "update", "drifted", "conflict", "unmanaged", "removed", "chmod"}[s]
}

type Item struct {
	Rel     string
	Source  string // winning layer file (absolute)
	Desired []byte
	Mode    os.FileMode
	Current []byte // nil if the file doesn't exist in home
	Status  FileStatus
	Symlink bool // the $HOME path is a symlink: replacing it needs --force
	// Modified times, for diff headers only; zero when that side is missing.
	// Never used for status: a git pull stamps the repo copy with the pull
	// time, so only the hashes say which side really changed.
	SourceModTime  time.Time
	CurrentModTime time.Time
}

func inList(s string, list []string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// CheckLayers rejects layer names that match no folder in the repo: role
// layers from machine.toml (see layers.CheckRoles) and dots.toml's
// [layer_vars.<layer>] sections (see layers.CheckVarSections). Plan runs it
// first; so does the TUI, before it walks any layer.
func CheckLayers(cfg config.Config) error {
	if err := layers.CheckRoles(cfg.RepoDir, cfg.RoleLayers); err != nil {
		return fmt.Errorf("machine.toml layers: %w (fix the name, or create the folder)", err)
	}
	if err := layers.CheckVarSections(cfg.RepoDir, cfg.VarSections); err != nil {
		return fmt.Errorf("dots.toml: %w", err)
	}
	return nil
}

// Plan builds the desired file set and classifies every managed path.
// goos/osRelease are parameters so tests can simulate any platform.
func Plan(cfg config.Config, homeDir string, st state.State, goos, osRelease string) ([]Item, error) {
	if err := CheckLayers(cfg); err != nil {
		return nil, err
	}
	order := layers.Order(cfg.RoleLayers, goos, osRelease)
	sources, err := layers.Resolve(cfg.RepoDir, order, cfg.Ignore)
	if err != nil {
		return nil, err
	}
	rels := make([]string, 0, len(sources))
	for rel := range sources {
		rels = append(rels, rel)
	}
	sort.Strings(rels)

	items := make([]Item, 0, len(rels))
	for _, rel := range rels {
		src := sources[rel]
		desired, err := os.ReadFile(src)
		if err != nil {
			return nil, err
		}
		if inList(rel, cfg.Substitute) {
			if desired, err = subst.Apply(desired, cfg.Vars); err != nil {
				return nil, fmt.Errorf("%s: %w", rel, err)
			}
		}
		srcInfo, err := os.Stat(src)
		if err != nil {
			return nil, err
		}
		mode, explicit, err := perms.ModeFor(rel, srcInfo.Mode(), cfg.Permissions)
		if err != nil {
			return nil, err
		}

		it := Item{Rel: rel, Source: src, Desired: desired, Mode: mode, SourceModTime: srcInfo.ModTime()}
		homePath := filepath.Join(homeDir, filepath.FromSlash(rel))
		if fi, lerr := os.Lstat(homePath); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			it.Symlink = true
		}
		current, err := os.ReadFile(homePath)
		last, tracked := st.Files[rel]
		switch {
		case os.IsNotExist(err):
			it.Status = Create
		case err != nil:
			return nil, err
		default:
			it.Current = current
			if it.CurrentModTime, err = modTime(homePath); err != nil {
				return nil, err
			}
			if !explicit && goos != "windows" {
				fi, err := os.Stat(homePath)
				if err != nil {
					return nil, err
				}
				it.Mode = keepMode(fi.Mode().Perm(), mode)
			}
			switch {
			case bytes.Equal(current, desired):
				it.Status = Clean
				fix, err := modeNeedsFix(homePath, mode, explicit, goos)
				if err != nil {
					return nil, err
				}
				if fix {
					it.Status = Chmod
				}
			case !tracked:
				it.Status = Unmanaged
			case fsutil.Hash(current) == last:
				it.Status = Update
			case fsutil.Hash(desired) == last:
				it.Status = Drifted
			default:
				it.Status = Conflict
			}
		}
		items = append(items, it)
	}

	// Files strata previously wrote that no longer exist in any layer.
	var gone []string
	for rel := range st.Files {
		if _, ok := sources[rel]; ok {
			continue
		}
		// state.json is plain JSON on disk. A path in it that climbs out of
		// $HOME (hand-edited, corrupted) is never strata's to delete.
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return nil, fmt.Errorf("the state file lists %q, which is outside your home folder - refusing to touch it (remove that entry from state.json)", rel)
		}
		// Ignoring is not removing. A path strata used to write and now
		// ignores drops out of the plan entirely, so the $HOME copy survives
		// untouched; classifying it Removed would make one new ignore line
		// delete live config on the next apply.
		ignored, err := layers.Ignored(rel, cfg.Ignore)
		if err != nil {
			return nil, err
		}
		if !ignored {
			gone = append(gone, rel)
		}
	}
	sort.Strings(gone)
	for _, rel := range gone {
		it := Item{Rel: rel, Status: Removed}
		homePath := filepath.Join(homeDir, filepath.FromSlash(rel))
		current, err := os.ReadFile(homePath)
		switch {
		case err == nil && sameFileAs(homePath, homeDir, items):
			// Managed under another name (a case-only rename on a
			// case-insensitive $HOME): to this name it's already gone, so
			// apply drops the entry and never deletes the file.
		case err == nil:
			it.Current = current
			if it.CurrentModTime, err = modTime(homePath); err != nil {
				return nil, err
			}
		case !os.IsNotExist(err):
			return nil, err
		}
		items = append(items, it)
	}
	return items, nil
}

// keepMode is the mode to write over an existing $HOME file when no
// [permissions] rule decides it: the file's own mode, never loosened, plus
// the exec bits want has, for each class that can already read the file.
// 644 and 755 are only defaults for new files.
func keepMode(have, want os.FileMode) os.FileMode {
	return have | (have&0o444)>>2&want&0o111
}

// sameFileAs reports whether path is, on disk, the same file as a $HOME
// path one of items manages.
func sameFileAs(path, homeDir string, items []Item) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	for _, it := range items {
		if it.Status == Removed || it.Current == nil {
			continue
		}
		other, err := os.Stat(filepath.Join(homeDir, filepath.FromSlash(it.Rel)))
		if err == nil && os.SameFile(fi, other) {
			return true
		}
	}
	return false
}

func modTime(path string) (time.Time, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}, err
	}
	return fi.ModTime(), nil
}

// DiffHeaders returns the "home/<rel>" and "repo/<rel>" diff header lines,
// each with its side's modified time, and on the home line the status in
// words: drifted and update name the side with the newer edit, from the
// hashes; a conflict leaves it to the times.
func DiffHeaders(it Item) (from, to string) {
	stamp := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return "  " + t.Local().Format("2006-01-02 15:04")
	}
	why := it.Status.String()
	switch it.Status {
	case Drifted:
		why += ": $HOME has the newer edit"
	case Update:
		why += ": the repo has the newer edit"
	case Conflict:
		why += ": both changed, the times show which is more recent"
	}
	return "home/" + it.Rel + stamp(it.CurrentModTime) + "  (" + why + ")",
		"repo/" + it.Rel + stamp(it.SourceModTime)
}

// Prune selects the removed files apply may delete from $HOME. nil selects
// none, and that's the default: strata can't tell a file deleted from the
// repo on purpose from one that's only missing because the repo is on
// another git branch, and a delete is the one thing apply can't undo.
type Prune func(rel string) bool

// PruneAll is apply --prune: every removed file may be deleted.
func PruneAll(string) bool { return true }

// Selects reports whether p lets apply delete rel; nil selects nothing.
func (p Prune) Selects(rel string) bool { return p != nil && p(rel) }

type ApplyResult struct {
	Written  []string // rels actually written
	Chmodded []string // rels whose mode was fixed without rewriting content
	Deleted  []string // rels deleted from $HOME (file left every layer)
	Kept     []string // removed rels left in $HOME because prune didn't select them
	Blocked  []Item   // changes refused (drift/conflict/unmanaged/edited-removal)
}

// Changed reports whether apply touched $HOME at all. It can be true even
// when Apply returns an error: a write that fails partway leaves the earlier
// ones in place, and the caller must still record them.
func (r ApplyResult) Changed() bool {
	return len(r.Written)+len(r.Chmodded)+len(r.Deleted) > 0
}

// Blocked reports whether apply refuses this item without --force: the
// $HOME copy holds content strata didn't write (drifted, conflict,
// unmanaged); applying would replace a symlink the user set up (writing
// renames a regular file over the link); or prune selected a removed file
// that was hand-edited after the last apply, so deleting it would destroy
// those edits. A removed file prune doesn't select is kept, so it never
// blocks.
func (it Item) Blocked(st state.State, prune Prune) bool {
	switch it.Status {
	case Drifted, Conflict, Unmanaged:
		return true
	case Create, Update, Chmod: // Create: a dangling link reads as no file
		return it.Symlink
	case Removed:
		return prune.Selects(it.Rel) && it.Current != nil && fsutil.Hash(it.Current) != st.Files[it.Rel]
	}
	return false
}

// BlockedList formats blocked items one per line, as apply's refusal lists
// them, for any command that must refuse for the same reasons.
func BlockedList(blocked []Item) string {
	var b strings.Builder
	for _, it := range blocked {
		fmt.Fprintf(&b, "\n  %-9s %s", it.Status, it.Rel)
		if it.Symlink {
			b.WriteString(" (a symlink - strata won't replace it; --force swaps in a regular file)")
		}
		if it.Status == Removed { // 'strata add' would undo the delete
			b.WriteString(" (edited since the last apply - leave out --prune to keep it, add --force to delete it)")
		}
	}
	return b.String()
}

// Apply writes Create/Update items, fixes Chmod items' modes, and deletes
// the Removed ones prune selects. The rest are kept, state entry and all, so
// they still read as removed next time - and as clean again if the file
// comes back, say on a switch back to the branch that has it. If any item is
// Blocked and force is false, it changes NOTHING and returns an error;
// resolve with 'strata add <file>' (keep home) or --force (keep repo).
func Apply(items []Item, homeDir string, st *state.State, force bool, prune Prune) (ApplyResult, error) {
	var res ApplyResult
	for _, it := range items {
		if it.Blocked(*st, prune) {
			res.Blocked = append(res.Blocked, it)
		}
	}
	if len(res.Blocked) > 0 && !force {
		return res, fmt.Errorf("refusing to overwrite local changes:%s\nkeep your version with 'strata add <file>', or overwrite with 'strata apply --force'", BlockedList(res.Blocked))
	}
	for _, it := range items {
		if it.Status == Removed {
			if it.Current != nil && !prune.Selects(it.Rel) {
				res.Kept = append(res.Kept, it.Rel)
				continue
			}
			if it.Current != nil {
				if err := os.Remove(filepath.Join(homeDir, filepath.FromSlash(it.Rel))); err != nil && !os.IsNotExist(err) {
					return res, fmt.Errorf("removing %s: %w", it.Rel, err)
				}
				res.Deleted = append(res.Deleted, it.Rel)
			}
			delete(st.Files, it.Rel) // stale entries clean up even if already gone
			continue
		}
		write := it.Status == Create || it.Status == Update ||
			(force && (it.Status == Drifted || it.Status == Conflict || it.Status == Unmanaged)) ||
			(force && it.Symlink && it.Status == Chmod) // chmod would follow the link; replace it instead
		if write {
			dest := filepath.Join(homeDir, filepath.FromSlash(it.Rel))
			if err := fsutil.WriteFileAtomic(dest, it.Desired, it.Mode); err != nil {
				return res, fmt.Errorf("writing %s: %w", it.Rel, err)
			}
			res.Written = append(res.Written, it.Rel)
		}
		if it.Status == Chmod && !write {
			dest := filepath.Join(homeDir, filepath.FromSlash(it.Rel))
			if err := os.Chmod(dest, it.Mode); err != nil {
				return res, fmt.Errorf("chmod %s: %w", it.Rel, err)
			}
			res.Chmodded = append(res.Chmodded, it.Rel)
		}
		if write || it.Status == Clean || it.Status == Chmod {
			st.Files[it.Rel] = fsutil.Hash(it.Desired) // adopt Clean files into state
		}
	}
	return res, nil
}

// modeNeedsFix reports whether a file whose content already matches still
// needs a chmod. Only an explicit [permissions] rule, or an exec bit the
// repo has and $HOME lacks, counts: the 0644 default is for new files and is
// never grounds to loosen a mode the user tightened by hand. Windows has no
// POSIX modes to compare (Perm() reports 0666/0444), so it never needs one.
func modeNeedsFix(path string, want os.FileMode, explicit bool, goos string) (bool, error) {
	if goos == "windows" {
		return false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	have := info.Mode().Perm()
	if explicit {
		return have != want, nil
	}
	return want&0o111 != 0 && have&0o111 == 0, nil
}

// RunHooks runs the hook for each rel, in sorted order, with dir ($HOME) as
// the working directory so relative paths in a hook are stable. Every hook
// runs even if an earlier one fails. done lists the rels needing no further
// attention - succeeded, or no hook configured anymore - so the caller can
// keep only the failures queued for retry. Hook commands come from the
// user's own dots.toml and are deliberately run through the shell, like git
// hooks (see README "Security note").
func RunHooks(hooks map[string]string, rels []string, dir string, out io.Writer) (done []string, err error) {
	sorted := append([]string(nil), rels...)
	sort.Strings(sorted)
	var failures []error
	for _, rel := range sorted {
		cmdStr, ok := hooks[rel]
		if !ok {
			done = append(done, rel)
			continue
		}
		fmt.Fprintf(out, "hook [%s]: %s\n", rel, cmdStr)
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/C", cmdStr)
		} else {
			cmd = exec.Command("sh", "-c", cmdStr)
		}
		cmd.Dir = dir
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Run(); err != nil {
			failures = append(failures, fmt.Errorf("hook for %s failed: %w", rel, err))
			continue
		}
		done = append(done, rel)
	}
	return done, errors.Join(failures...)
}
