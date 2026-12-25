# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-014** · P1 · mid · First release 0.1.0
  - Done when: `bash .todo/check.sh` passes and the release notes are in CHANGELOG.md
  - Links: Depends: FEAT-009, FEAT-019 · Lane: release
  - [!] **FEAT-014.4** · low · Turn the Unreleased section of CHANGELOG.md into the 0.1.0 release notes (the notes are written; the heading with the date is left)
    - Done when: `grep -c "## \[0.1.0\]" CHANGELOG.md` prints 1 and `bash .todo/todo-lint.sh TODO.md CHANGELOG.md` passes
    - Links: Depends: FEAT-014.2, FEAT-014.6 · Ref: tier=cheap; files=CHANGELOG.md,VERSION
    - Blocked: the heading carries the date of the release → the owner holds the release, and the PyPI publisher and the npm token (docs/releasing.md) are not set up → the owner sets them up and says when to release
