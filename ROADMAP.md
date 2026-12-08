# roadmap

Versions are CalVer, `YYYY.M.PATCH` (un-padded month - GoReleaser enforces
semver and rejects `2026.08.0`), so 2026.8.0 is "shipped August 2026" and
2026.8.1 is "shipped again that same month". No promises on dates. This is a
personal tool that I use every day, which means things get built when they
annoy me enough.

Some context: I moved here from another dotfiles manager - great, mature software that
just never fit how I think. I wanted real filenames instead of `dot_zshrc`,
layers instead of templates for what was usually a one-line difference
between my work and home machines, and a command set small enough to hold in
my head. Strata is the tool shaped like my brain: one repo that looks like my
home directory, layers that stack (base, then OS, then work/home role), and
it never overwrites something I edited by hand. Everything on this roadmap
gets judged against that: does it keep the daily workflow at three commands,
or is it creeping back toward the complexity I moved away from?

## done - 2026.07.0

The whole core, honestly:

- layer engine with whole-file-wins resolution (base → os → distro → role)
- three-way drift detection so `apply` knows the difference between "repo
  changed", "I edited the file", and "both" - and refuses to clobber my edits
- `{{var}}` substitution, but only for files that opt in, because dotfiles
  are full of `${VAR}` and `{{ }}` that must never be touched
- permission globs (git doesn't store modes, ssh cares deeply)
- hooks that run only when the file they watch actually changed
- the seven commands: init / apply / diff / status / edit / add / sync
- a read-only TUI when you run bare `strata` - layers, files-per-OS matrix,
  var provenance, per-file drilldown
- migrated my real dotfiles over with byte-identical verification,
  then retired the old manager. It's not an experiment anymore, it's the thing
  managing my shell config right now.

## done - 2026.07.1: deleting a file isn't a trap anymore

Used to be that deleting a file from the repo just orphaned the copy in
`$HOME` forever. Now: if a file strata has written disappears from every
layer, `status` shows it as `removed` and `apply` deletes it - with the
same safety rules as overwrites (edited the file since last apply? it
refuses and makes me choose). Stale state entries clean themselves up,
and `strata rm <file>` deletes from the winning layer and applies in one
step. The open question from the plan - file leaves the work layer but
still exists in base - resolved exactly how the model predicts (base wins
again, file gets rewritten), and there's a test pinning that down.

## done - 2026.8.0: CI and real releases

GitHub Actions runs gofmt + vet + build + test on macOS, Linux, and Windows
for every push, and pushing a tag has GoReleaser build all six OS/arch
binaries with checksums and a changelog. The release workflow re-runs the
tests before publishing, so a tagged commit with a red suite can't ship.
(I tried auto-releasing on a `release:` commit prefix for about an hour and
killed it - too much magic. Tags are the release decision.)

Immediately worth it: the first-ever Windows run caught two test bugs (no
POSIX file modes there, and a fake home of `/Users/x` isn't absolute without
a drive letter), and the first-ever Linux run just passed. v2026.8.0 is live
with downloadable binaries. Still open from the original wishlist: the
Homebrew tap, which needs its own repo and token.

## done - 2026.9.0: the edges caught up with the core

The first real machine setup (my work Mac) surfaced something dumb, exactly
as predicted below - several somethings, actually. So I sat down for a proper
review of the whole thing, and the verdict was fair: a careful engine with
soft edges. The core was fine; the wiring around it wasn't. Every fix went in
test-first, and the command layer went from half-tested to about three
quarters:

- a `[permissions]` rule added later now actually reaches files that were
  already applied - new `chmod` status. It never loosens a mode I tightened
  by hand, and never fires on Windows.
- a failed hook isn't forgotten anymore: it stays pending in state.json, shows
  up in `status`, and the next apply retries it until it works. Hooks also run
  in `$HOME` now, so relative paths mean the same thing every time.
- `strata add` refuses to guess `base/` when it can't plan - it once put my
  work git identity in the layer every machine gets
- typos in `dots.toml`/`machine.toml` (`[hook]` for `[hooks]`) are errors
  instead of silent no-ops, and two equally specific permission rules that
  disagree are an error instead of a coin flip
- `status` exits 1 when something needs attention, so it's finally scriptable
- `--dry-run` tells the truth about blocked files and the all-or-nothing rule
- symlinked dotfiles don't get silently swapped for regular files; `--force`
  if I mean it
- `init` respects `--layers ""`, warns when the repo isn't a git clone (like
  a downloaded zip), and lists the vars still sitting on their defaults
- `edit` honors `$VISUAL` and `code --wait`-style editors
- state.json has a format version and a lock, and writes fsync before the
  rename
- `install.sh` stopped editing `.zshrc` - a managed dotfile, so the first
  apply would have flagged the installer's own line as drift. PATH goes in
  the login profile now.
- CI pins every action to a commit SHA and runs the race detector; releases
  ship signed build provenance

Still open: vars per layer (below) - the thing that actually bit me on the
work Mac.

## done - 2026.9.1: updating without a checkout

Updating strata used to mean `git pull` in the repo and `sh install.sh` - so
every machine needed the source and a Go toolchain. Now `strata upgrade`
replaces itself with the latest release, and a brand-new machine gets one
with a single `curl … get.sh | sh`. Neither installs anything it can't prove
is mine: release CI signs checksums.txt with a dedicated SSH key that lives
in a GitHub environment only tag builds can open, and strata checks that
signature - then "is this actually newer", then the checksum, then "does
the new binary even start" - before it swaps a single byte. Zero new
dependencies: the signature check is a few dozen lines of standard library.
I looked hard at Sigstore instead and walked away; it would have nearly
tripled the dependency tree of a tool whose whole appeal is being small.

The rules from the plan held up: no background update checks, ever;
Homebrew installs belong to Homebrew; and a binary I built from source is
mine to update, so `upgrade` leaves it alone. The first CI run after the
merge caught a very Windows bug - git rewrote the line endings of a signed
test fixture, so its signature stopped matching - which is exactly why the
Windows leg exists.

## done - September 2026: the first real runs

Two items that were never about writing code. The personal Mac went from
nothing to managed with one `get.sh` line and `strata init <git-url>` - the
first time init had cloned a real repo instead of a test fixture. And strata
ran on actual Linux in the homelab, so the distro detection from
`/etc/os-release` finally executed somewhere other than a unit test. I braced
for something dumb both times, the way the work Mac delivered in 2026.9.0.
Nothing showed up - which mostly says the fixture tests were testing the
right things.

## done - 2026.9.3: strata doctor

Every other command stops at the first broken thing, so fixing a new
machine's setup was one error per run. `strata doctor` keeps going and lists
every problem at once, each with a fix: machine.toml, the repo, dots.toml
entries that name no file, bad patterns, undefined `{{vars}}`, stale state,
and whether the `strata` on PATH is even this binary. It only reads, and it
reuses the same code apply does, so it can't disagree with what apply would
actually do.

## done - September 2026: vars per layer

The thing that bit me on the work Mac. `[layer_vars.work]` in dots.toml
means picking the work layer brings the work values with it, instead of me
remembering to hand-edit machine.toml. Vars stack like files: `[vars]`, then
each of the machine's layers in order, then machine.toml. A section naming
a layer the repo doesn't have is an error, same as a typo'd role.

## done - 2026.9.6: add takes several files

`strata add .zshrc .vimrc ~/.config/git/*` instead of one `add` per file.
Same all-or-nothing rule as apply: every path is checked and given a layer
before anything is written, so one typo adds nothing. Directories came
later (October, below).

## done - September 2026: deleting is opt-in

2026.07.1 made removal automatic, and a branch switch showed why that was
wrong. I `strata add`-ed a file on a branch, switched back to `main`, and the
next apply would have deleted the only copy: to strata, "not on this branch"
and "deleted on purpose" look identical, and the file was exactly what it
last wrote, so the "don't clobber my edits" rule didn't fire. Now a plain
`apply` keeps a removed file (state entry and all, so `status` keeps nagging
and switching back reads clean), and `apply --prune` is the explicit "yes,
delete". `strata rm` still deletes its own file, and only that one. The
same review found `--force` deleting edited removed files as a side effect
of settling an unrelated drift - `--force` now means "take the repo's
version" and nothing else.

## done - 2026.9.7: diffs say which side is newer

A `drifted` diff looked exactly like a pending `update`, so I couldn't tell
which copy had the newer edit. Now `diff`, `edit` and the TUI all say it in
words ("$HOME has the newer edit") and show each side's modified time. The
words come from the hashes, so they're reliable; the times are only there to
help read a conflict, because a `git pull` stamps files with the pull time,
not the time of the edit.

## done - October 2026: adding whole directories

`strata add ~/.config/nvim` adopts every file under it in one go, each to
the layer that wins for it, using the same ignore rules apply does. The walk
also skips `.git` folders (git won't commit them, so they'd only exist on
this machine) and symlinks, and says how many it skipped. One argument can
now pull in a lot, so `strata add ~` is refused outright and `add -n`
previews the list - `~/.config` holds things like the gh token, and I'd
rather see that before it's in a commit.

## done - 2026.10.1: Homebrew tap

The loose end from 2026.8.0. `brew install D1srupt3d/strata/strata` works
now: every release tag has GoReleaser write a cask to the `homebrew-strata`
tap, with a token that can write to that one repo and nothing else. A cask,
not a formula - GoReleaser deprecated formulas for prebuilt binaries. strata
isn't notarized by Apple, so the cask clears macOS's quarantine flag, and
the trust comes from the SHA-256 it pins for every archive, the same ones
the signed checksums.txt lists.

Wiring it up found two ways strata would have fought Homebrew. On an Intel
Mac, `strata upgrade` didn't recognize the Caskroom and would have replaced
a file Homebrew owns. And `strata uninstall` deleted the binary out from
under brew, which then still thought strata was installed. Both now step
aside and point at `brew upgrade` / `brew uninstall`.

## done - 2026.11.0: scripts and Tab can ask too

`strata status --json` lists every file - clean ones included, since a
script can drop what it doesn't need but can't recover what was never
printed - with its status and the layer it comes from, plus any pending
hooks. Same exit code as the text version. `diff --json` stays unbuilt until
something actually wants it.

`strata edit .z<Tab>` and `strata rm <Tab>` now complete to the files strata
manages, running the resolver on each Tab. It never falls back to plain file
names (that would offer files strata can't act on) and stays quiet on a
machine that isn't set up. The completion script itself was always free from
Cobra; the installers still don't load it, because that means editing
`.zshrc`, which strata manages. One line in your repo's `.zshrc` does it,
and the README says which.

## done - 2026.12.0: a way back, and a bug hunt

`strata upgrade 2026.11.1` installs that exact release, older ones included.
Plain `upgrade` still never downgrades - a re-served old release must never
install on its own - but naming the version is the explicit, eyes-open
exception, and it's how I back out of a bad release without get.sh and a
manual cleanup. Every other check still runs, and if GitHub answers with a
different release than the one I named, it refuses. (A positional argument,
not `--version`: that flag already means "print my version".)

Then a bug hunt across the whole codebase, where a bug only counted once a
failing test proved it. The ones that mattered:

- an update rewrote a file I'd `chmod 600`-ed by hand (no `[permissions]`
  rule) back to 644. 644 is a default for new files; an existing file now
  keeps its mode.
- a `$HOME` symlink whose target was missing (Dropbox not synced yet) read as
  "no file" and got replaced without `--force`.
- on macOS, renaming a folder's case in the repo made `apply --prune` delete
  the file it had just adopted under the new spelling.
- `strata add ~/.config` swept this machine's own machine.toml into `base/`,
  for every machine to get.
- `strata rm` could stop half done, and left a never-applied identical file
  in `$HOME`.
- `uninstall` turned a symlinked `.zprofile` into a regular file.

Plus housekeeping: the Homebrew cask's quarantine hook moved to Homebrew's
declarative `postflight_steps` (GoReleaser had deprecated the old form), Go
1.26.11 for a `net/http` fix, and the month's dependency updates.

## soon-ish

**Rehearse a key rotation.** The release-signing key is a single point of
trust. The plan is written down (ship one release that trusts both keys,
then switch), but I'd rather do it once calmly than for the first time in a
hurry - and decide what "the key leaked" really looks like beyond
"reinstall with get.sh".

## someday, maybe

Stuff I'd take a weekend on if the itch hits, in rough order of likelihood:

- **conflict merge assist** - when repo and $HOME both changed, all you can
  do today is pick a side. A three-way merge (or just launching `$EDITOR`
  on a merged view) would be kinder. Needs the state file to store content,
  not just hashes, so it's not free.
- **directory permissions** - my old setup made `~/.gnupg` itself 700. Folders
  strata *creates* are now as private as the file that needed them (a 600
  file gets a 700 folder), but there's still no way to set or enforce a mode
  on a folder that already exists.
- **hook globs and run-once** - `".config/nvim/**" = "restart nvim somehow"`,
  and a way to run machine-setup scripts exactly once per machine instead of
  on every change. The second one smells like scope creep; sitting on it.
- **TUI write actions** - apply/add from inside the TUI. I made it read-only
  on purpose (a viewer you can trust completely is worth a lot), so if this
  happens it'll be opt-in and obvious, not default.
- **Windows installer** - a `get.ps1` twin of get.sh, so Windows doesn't mean
  downloading a zip by hand. Waiting on me using strata on Windows for more
  than CI.
- **opt-in update notice** - a cached, at-most-daily "update available" line
  in the TUI. Off by default; the no-background-network rule stands.

## not doing

Writing these down so future me doesn't relitigate them:

- **a template language.** Other managers do templates extremely well -
  if I ever want them back, I know where to find them. Layers cover
  whole-file differences, vars cover one-line differences, and I have not
  hit a third case in real use.
- **symlink mode.** Symlinks can't express "base plus work bits", Windows
  hates them, and half my tools misbehave with symlinked config.
- **partial-file merging.** "Later layer wins the whole file" is the reason
  I can predict what any machine gets by looking at the repo. Not trading
  that away for cleverness.
- **files outside `$HOME`.** /etc is a job for real config management.
- **wrapping git.** `sync` pulls before applying because that's a workflow
  step; everything else is just git in a normal repo, which I already know
  how to use.
- **built-in secrets encryption.** Keys live in 1Password, the repo holds
  public halves and pointers. If that ever changes it'll be via age + a
  documented pattern, not a homegrown crypto layer.
