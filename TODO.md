# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-014** · P1 · mid · First release 0.1.0
  - Done when: `bash .todo/check.sh` passes and the release notes are in CHANGELOG.md
  - Links: Depends: FEAT-009, FEAT-019 · Lane: release
  - [!] **FEAT-014.6** · low · Trademark searches and a last check of the artifact names, before the first publish (ADR-014, ADR-045)
    - Done when: `bash .todo/check.sh` passes and docs/releasing.md has the date and the result of each search
    - Links: Ref: tier=cheap; files=docs/releasing.md; docs=docs/adr/045-project-name.md
    - Blocked: the trademark searches are the owner's by ADR-045 → the artifact names were checked on 2026-12-24 and are free, no trademark register was searched → the owner searches the UAE and Saudi registers and looks again at Dastra and M.N. Dastur
  - [ ] **FEAT-014.4** · low · Turn the Unreleased section of CHANGELOG.md into the 0.1.0 release notes (the notes are written; the heading with the date is left)
    - Done when: `grep -c "## \[0.1.0\]" CHANGELOG.md` prints 1 and `bash .todo/todo-lint.sh TODO.md CHANGELOG.md` passes
    - Links: Depends: FEAT-014.2, FEAT-014.6 · Ref: tier=cheap; files=CHANGELOG.md,VERSION
