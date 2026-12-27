---
name: document-change
description: Use after landing a non-trivial script, configuration, or
  system change, to record it in the private system changelog, the
  machine-state docs, or the public script index. Also use when unsure
  where a change should be documented.
---

# Documenting changes

## Where things live

- Private repo: `~/Projects/machine-priv` (plain Git, remote on GitHub).
  It hosts sensitive and system-level documentation for the whole
  machine, across all setups that live here.
  - `CHANGELOG.md` — system changelog for durable state that public Git
    does not capture and cannot rebuild from tracked sources: `/etc` files,
    sudoers, service states, locally installed artifacts with no tracked
    build, private data (databases, schemas, backups, Drive wiring), and
    cross-repo interfaces. It is **not** a changelog for dotlessdots feature
    or UI work, nor for build outputs reproducible from tracked dotlessdots
    source.
  - `docs/machine-state.md` — current state of everything outside Git.
  - `docs/public-scrub.md` — the word list that public text is
    scrubbed against. Never quote it in public files.
- Public repo: dotlessdots (bare repo, `$HOME` worktree, `dotfiles`
  frontend). `README.md` holds the script index. Git history is the
  changelog for tracked files; no separate changelog is kept there.

## What belongs where

Apply one test first: **if dotlessdots were deleted, would this change
still matter in the private repo or on the system?**

- **No** -> it is a dotlessdots change. Commit it there and stop. Do not
  add a private changelog entry, even if you also edited the private
  README to describe it. The public README script index changes only
  when a script was added, renamed, or changed purpose.
- **Yes** -> add one private changelog entry describing only the private
  or system delta. Never duplicate public feature details there.

Examples:

| Change | Private changelog |
| --- | --- |
| Public script, TUI, theme, search, or config change under dotlessdots | No — dotlessdots history only |
| Private README/docs wording updated to mirror a public change | No — the docs commit is its own history |
| `/etc` file, sudoers rule, systemd unit state, installed artifact not reproducible from tracked dotlessdots source | Yes (+ `machine-state.md` if durable) |
| Compiled binary ignored by Git whose source and build command are tracked in dotlessdots (e.g. Go `wj` built to `~/.local/bin/wj`) | No — dotlessdots source, README build step, and git history cover it |
| Private data, DB schema/migration, backup path, Drive snapshot wiring | Yes (+ `machine-state.md` if durable) |
| Shared interface between repos (DB path, file format, hook contract) | Yes — describe the interface, reference the public commit in Notes |
| Both repos changed for one feature | One entry for the private delta only; commit the repos separately |

Never commit a private-repo file to dotlessdots or vice versa.

## Workflow

1. Classify the change with the test above. Decide whether dotlessdots
   also needs a README script-index update.
2. Verify facts before writing: run the relevant commands (file
   existence and modes, `systemctl is-enabled/is-active`,
   `sudo -l`). Never document from memory.
3. For public text, scrub against `~/Projects/machine-priv/docs/public-scrub.md`.
   If it cannot be read, write generic wording without naming the
   underlying setup, and say so in the response. Commit subjects in the
   public repo follow the same scrub rules.
4. Update the changelog using the entry template:

   ```
   ## YYYY-MM-DD — short title
   What:       bullet list of changed files/scripts/units
   Machine:    /etc or service state not in Git (mode, owner, scope)
   Verify:     commands that prove the change is in effect
   Notes:      deliberate omissions, related commits elsewhere
   ```

   Prepend under the header; never rewrite old entries.
5. If durable machine state changed (a new `/etc` file, a service
   enablement, an installed artifact that must exist and cannot be rebuilt
   from tracked repos), update `docs/machine-state.md` in the same private
   commit, including the new Verify command and a fresh "Last verified"
   date. Build outputs reproducible from tracked dotlessdots source and
   documented in its README (such as a locally built `wj` binary) are not
   machine-state entries; the README rebuild step suffices.
6. Commit:
   - machine-priv: plain `git add` / `git commit`. A state change and its
     changelog entry go in one commit; docs-only changes get their own
     commit and do not need a changelog entry.
   - dotlessdots: follow the `commit` skill (staging, message format,
     trailer). A README index update rides along with the script
     change commit; never push without explicit approval.
7. Skip the changelog entirely for trivial changes: typo fixes,
   one-line value tweaks, formatting. The `commit` skill's threshold
   applies.
