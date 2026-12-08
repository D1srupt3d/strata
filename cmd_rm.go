package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"strata/internal/engine"
	"strata/internal/fsutil"
	"strata/internal/state"
)

// recordApplied saves rel's hash as last applied, under the state lock and
// on a fresh copy of the state, so another strata's updates aren't dropped.
func recordApplied(statePath, rel, hash string) error {
	unlock, err := state.Lock(statePath)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := state.Load(statePath)
	if err != nil {
		return err
	}
	st.Files[rel] = hash
	return st.Save(statePath)
}

func newRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <file>",
		Short: "Delete a file from its winning layer, then apply",
		Long: `Deletes the file from the layer that currently wins on this machine,
then runs apply.

If no other layer provides the file, apply removes it from $HOME too
(status 'removed') - refusing first if you'd edited it locally, same as
any overwrite. If an earlier layer still provides the file, that layer
wins again and the $HOME copy is rewritten to it instead.

If apply would refuse right now (a drifted or conflicting file anywhere),
rm refuses before deleting anything, so it never stops half done.`,
		Example: `  strata rm .tmux.conf        stop managing it AND remove it from $HOME
  strata rm .gitconfig        drop the work override; base wins again`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeManaged,
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := loadContext()
			if err != nil {
				return err
			}
			rel, err := relFromArg(args[0], app.Paths.Home)
			if err != nil {
				return err
			}
			items, err := app.plan()
			if err != nil {
				return err
			}
			var target engine.Item
			var blocked []engine.Item
			for _, it := range items {
				if it.Rel == rel {
					target = it
				}
				if it.Blocked(app.State, nil) { // other removed files are kept, so they never block rm
					blocked = append(blocked, it)
				}
			}
			source := target.Source
			if source == "" {
				return fmt.Errorf("%s is not managed by any layer on this machine", rel)
			}
			// rm is delete-then-apply. If that apply is going to refuse, the
			// delete must not happen either: rm would stop half done, with the
			// source gone from the repo and $HOME untouched.
			if len(blocked) > 0 {
				return fmt.Errorf("not removing %s: the apply that follows would refuse these local changes:%s\nresolve them first ('strata add <file>' keeps yours, 'strata apply --force' takes the repo's), then run strata rm again",
					rel, engine.BlockedList(blocked))
			}
			// A clean target with a stale or missing state.json hash (an
			// identical file never applied, or both sides changed outside
			// strata) would read as edited-since-the-last-apply once its
			// source is gone, and the apply below would refuse after the
			// delete. Its $HOME copy is the repo's, so record it first, as
			// apply does for clean files.
			if target.Status == engine.Clean || target.Status == engine.Chmod {
				if err := recordApplied(app.Paths.State, rel, fsutil.Hash(target.Desired)); err != nil {
					return err
				}
			}
			if err := os.Remove(source); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted %s\n", source)
			// Delete this file from $HOME, and only this one: other removed
			// files may just be on another branch.
			return runApply(app, cmd.OutOrStdout(), applyOpts{prune: func(r string) bool { return r == rel }})
		},
	}
}
