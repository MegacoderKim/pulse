# Contributing to Pulse

Every change to `main` — code, examples, CI, or documentation — **must be submitted via a Pull Request (PR)**. Direct pushes, force pushes, and branch deletions on `main` are blocked by the repository's [`Protect main`](https://github.com/MegacoderKim/pulse/rules/28724372) ruleset.

!!! info "One Change = One Pull Request"
    Keep each PR scoped to a single logical change (one bug fix, one feature, or one documentation update). Small, focused PRs review faster, pass CI cleanly, and make `git bisect` and rollbacks painless.

---

## Quick PR Workflow

```bash
# 1. Start from an up-to-date main branch
git switch main
git pull --ff-only origin main
git switch -c feat/my-change

# 2. Make your change and verify locally
go vet ./...
go test -race -timeout=60s -count=1 ./...
mkdocs build --strict

# 3. Commit using Conventional Commits and push your branch
git add -A
git commit -m "feat(app): concise summary of change"
git push -u origin feat/my-change

# 4. Open a Pull Request
gh pr create --fill
```

---

## CI & Required Status Checks

Before a PR can merge into `main`, GitHub enforces that the branch is **up to date with `main`** and that the **4 ruleset-required checks** pass; `.github/workflows/ci.yml` also runs **2 additional integration & E2E jobs** on every pull request:

| Check Name | Workflow | Ruleset Required | Scope |
|---|---|---|---|
| `Go Test, Race & Cross-Build` | `ci.yml` | Yes | `go vet`, `go test -race -cover ./...`, benchmark smoke, CLI/Gallery/all 25 examples + Linux & macOS cross-compile, `pulse new` & single-VM Docker smoke |
| `MkDocs Strict Build` | `ci.yml` | Yes | `mkdocs build --strict` |
| `Go Vulnerability Check (govulncheck)` | `security.yml` | Yes | Reachable Go vulnerability scan |
| `Static Security Analysis (gosec)` | `security.yml` | Yes | Static security scan on all core framework packages |
| `PostgreSQL Persistence Integration` | `ci.yml` | CI PR job | Real PostgreSQL 17 integration suite, loopback Compose & startup secret enforcement, external module consumer build |
| `Keycloak SAML Broker Compose E2E` | `ci.yml` | CI PR job | Live Keycloak 26 + PostgreSQL + Incident Console SAML→OIDC discovery, provisioning, RBAC & logout revocation |

If `main` advances while your PR is open, rebase your feature branch:

```bash
git fetch origin
git rebase origin/main
git push --force-with-lease
```

---

## Engineering Guardrails

- **Zero external Go dependencies:** `go.mod` must stay 100% Go standard library.
- **Strict CSP compliance:** Never introduce inline JS attributes (`onclick`, `onchange`). Any required inline `<script>` must carry `nonce="{{.CSPNonce}}"`.
- **Test coverage:** Include deterministic tests (`app.NewTestSession` for app/HTML flows) passing cleanly with `-race`.
- **Examples:** If you touch templates, CSS/JS assets, or HTTP middleware, run `make gallery` (or `make examples`, which binds `127.0.0.1` by default) and confirm zero browser console or CSP violations.

---

## Security Disclosures

Please do **not** open public Issues or PRs for security vulnerabilities — follow [`SECURITY.md`](https://github.com/MegacoderKim/pulse/blob/main/SECURITY.md) instead.
