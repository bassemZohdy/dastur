# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-014** · P1 · mid · First release 0.1.0
  - Done when: `bash .todo/check.sh` passes and the release notes are in CHANGELOG.md
  - Links: Depends: FEAT-009, FEAT-019 · Lane: release
  - [!] **FEAT-014.6** · low · Trademark searches and a last check of the artifact names, before the first publish (ADR-014, ADR-045)
    - Done when: `bash .todo/check.sh` passes and docs/releasing.md has the date and the result of each search
    - Links: Ref: tier=cheap; files=docs/releasing.md; docs=docs/adr/045-project-name.md
    - Blocked: whether the name stays is the owner's decision by ADR-045 → the artifact names (2026-12-24) and the trademarks (2026-12-25) were checked and are in docs/releasing.md, no software mark "dastur" was found for the UAE and Saudi Arabia, Dastra (EU, UK, Switzerland) and M.N. Dastur (India) hold marks in class 42 → the owner confirms the name, with a paid UAE search or a lawyer's opinion first if they want one
  - [ ] **FEAT-014.4** · low · Turn the Unreleased section of CHANGELOG.md into the 0.1.0 release notes (the notes are written; the heading with the date is left)
    - Done when: `grep -c "## \[0.1.0\]" CHANGELOG.md` prints 1 and `bash .todo/todo-lint.sh TODO.md CHANGELOG.md` passes
    - Links: Depends: FEAT-014.2, FEAT-014.6 · Ref: tier=cheap; files=CHANGELOG.md,VERSION
