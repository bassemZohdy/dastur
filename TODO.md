# Active Backlog

## 🌳 Task Tree

- [ ] **FEAT-014** · P1 · mid · First release 0.1.0
  - Done when: `bash .todo/check.sh` passes and the release notes are in CHANGELOG.md
  - Links: Depends: FEAT-009, FEAT-019 · Lane: release
  - [!] **FEAT-014.6** · low · Trademark searches and a last check of the artifact names, before the first publish (ADR-014, ADR-045)
    - Done when: `bash .todo/check.sh` passes and docs/releasing.md has the date and the result of each search
    - Links: Ref: tier=cheap; files=docs/releasing.md; docs=docs/adr/045-project-name.md
    - Blocked: the searches are the owner's by ADR-045 → no register was searched → the owner searches the UAE and Saudi registers and looks again at Dastra and M.N. Dastur
  - [ ] **FEAT-014.4** · low · Turn the Unreleased section of CHANGELOG.md into the 0.1.0 release notes
    - Done when: `grep -c "## \[0.1.0\]" CHANGELOG.md` prints 1 and `bash .todo/todo-lint.sh TODO.md CHANGELOG.md` passes
    - Links: Depends: FEAT-014.2, FEAT-014.6 · Ref: tier=cheap; files=CHANGELOG.md,VERSION
- [ ] **FEAT-034** · P1 · mid · A rate limit per caller on the decision interfaces of Verdict (ADR-049)
  - Done when: `go test -race ./verdict/... ./config/... ./spec/...` and `bash .todo/check.sh` pass
  - Links: Ref: tier=mid; files=verdict/http.go,verdict/grpc.go,config/config.schema.json; docs=docs/adr/049-decide-rate-limit.md · Lane: adapters
