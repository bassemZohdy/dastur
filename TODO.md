# Active Backlog

## 🌳 Task Tree

- [ ] **TASK-017** · P2 · mid · The operator runs as a pod in a CI cluster
  - Done when: a CI job starts a local cluster, installs the manifests of deploy/kubernetes with the built image, and a created Policy object reaches the status Published against a Studio in the cluster; `bash .todo/check.sh`
  - Links: Depends: TASK-013
- [ ] **TASK-020** · P2 · mid · Java SDK and CRD names under bassem.dev, SDKs versioned with the product (ADR-037, ADR-039)
  - Done when: the Java package and Maven group are dev.bassem.policymanager, the CRD group is policymanager.bassem.dev, the SDKs take the product's version, the docs name them, and ADR-037 and ADR-039 are Accepted; `bash .todo/check.sh`