# Project Agent Instructions

This repository uses the `vibe-development` (Lean v3) workflow configured in [.vibe/project.yaml](.vibe/project.yaml).

## Workflow Summary

- **Fast Lane (default):** Implement in an isolated worktree/branch → pass `fast` (`make check`) → push & mark PR Ready → CI runs once → independent Reviewer checks & auto-merges on `APPROVE`.
- **Design Lane (breaking wire schemas, auth/TLS/secrets, SSH/remote-control security boundaries, or `design_paths`):** Planner writes `.vibe/designs/YYYY-MM-DD-<slug>.md` → human sign-off → Issue checklist → Implementer → CI → Reviewer → human merge.

## Workflow & Verification Rules

- Task-branch commits, pushes, Issue/PR creation, and PR comments are pre-authorized.
- Local iteration runs `make check` (`gofmt`, `go vet`, `go test`); pre-merge CI runs `verify.full` (`make check && go test -race ./... && make build`). Use `scripts/build-display-gui.sh` when changing LVGL/cgo display code (`internal/guirender/**`) and `make golden` when updating `60×20` reference screens.
- Keep records human-oriented: `.vibe/roadmap.md` (Chinese), `.vibe/designs/` (Chinese), GitHub Issues, PR descriptions, and PR review comments. Never commit `Review.md`, Manus files, or agent state files.

## Architecture & Public-Repo Guardrails

- **Two-node secret boundary:** Provider keys, cookies, `auth.json`, and raw upstream responses stay on `homepi-node` only—never send or persist them to `homepi-display`, snapshots, logs, or fixtures.
- **Read-only auth & upstream control:** Never log in, refresh tokens, or write back official CLI `auth.json` files; never perform mutating router/homelab calls (e.g., UCI writes or proxy switching).
- **Single-snapshot model:** Store at most one last-known-good snapshot on the Display; do not add historical metrics storage.
- **Restricted management surfaces:** Web Admin binds loopback (`127.0.0.1`/`::1`) only with self-contained embedded assets (no CDN). SSH Display deploy and remote display commands strictly use fixed allowlists—never arbitrary shell execution.
- **Public-repo hygiene:** Never commit real LAN IPs, private hostnames, proxy/airport node names, local user paths, or unredacted device screenshots; use RFC 5737 / generic placeholders (`192.168.10.x`, `DEV-MAC`, `lan-router`).

## Durable Specifications

- Product & Architecture: [.vibe/PRD.md](.vibe/PRD.md), [.vibe/HL-Spec.md](.vibe/HL-Spec.md), [.vibe/roadmap.md](.vibe/roadmap.md)
- Module & UI Contracts: `.vibe/Module-Spec-001..007*.md`, `.vibe/Test-Module-001..007*.md`, [.vibe/UI-Spec-001-ASCII-Design.md](.vibe/UI-Spec-001-ASCII-Design.md)
