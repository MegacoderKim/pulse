# Contributing to Pulse

Thank you for contributing to **Pulse**!

Every change to `main` — whether a bug fix, new feature, example app, security improvement, or documentation update — **must go through a Pull Request (PR)**. Direct pushes to `main`, force pushes, and branch deletions are blocked by the repository's [`Protect main`](https://github.com/MegacoderKim/pulse/rules/28724372) ruleset.

---

## Core Contribution Principles

1. **One Change = One Pull Request**
   - Keep each PR focused on a single logical change (one bug fix, one feature, one doc section, or one refactor).
   - Avoid bundling unrelated cleanups or formatting sweeps into feature PRs — open a separate PR instead so reviews, `git bisect`, and reverts stay clean.
2. **Zero External Go Dependencies**
   - Pulse's `go.mod` must remain **100% Go standard library**. Do not add third-party Go modules to `go.mod`.
3. **Security & CSP by Default**
   - Never add inline JavaScript event handlers (`onclick`, `onchange`, etc.) to templates — all templates run under a strict nonce-based `Content-Security-Policy` (`nonce="{{.CSPNonce}}"`).
   - Keep `safeHTML` opt-in, escape dynamic SVG/HTML strings with `html.EscapeString`, and ensure `gosec` and `govulncheck` pass with zero findings.
4. **Tests Required**
   - Every behavioral change or bug fix must include unit or browserless integration tests (`app.NewTestSession`) that pass under `go test -race`.

---

## Pull Request Workflow

### 1. Sync `main` and create a dedicated branch

Never commit directly to `main`. Branch from the latest `main` using a descriptive prefix (`feat/`, `fix/`, `docs/`, `refactor/`, `test/`, `chore/`):

```bash
git switch main
git pull --ff-only origin main
git switch -c feat/short-description
```

*(External contributors: fork `MegacoderKim/pulse`, clone your fork, and branch from your synced `main`.)*

### 2. Make your change and verify locally

Before pushing, run the exact checks that GitHub Actions enforces on your PR:

```bash
# 1. Static vet + full race-detector test suite across all packages & examples
go vet ./...
go test -race -timeout=60s -count=1 ./...

# 2. Verify CLI, Gallery Hub & all 24 examples compile cleanly
go build ./cmd/pulse ./examples/...

# 3. Verify MkDocs documentation builds with zero warnings (if you touched docs/)
mkdocs build --strict
```

If you modified an example UI, templates, CSS/JS assets, or CSP headers, also verify interactively:

```bash
make gallery
# Opens all 24 showcase examples in one hub on http://localhost:8090
# Or run the classic 6 examples on loopback ports 127.0.0.1:8080 through :8085:
make examples
```

### 3. Commit with clear messages

Use [Conventional Commits](https://www.conventionalcommits.org/) so release notes stay accurate:

- `feat(app): add ...`
- `fix(reactive): prevent ...`
- `docs(guide): document ...`
- `test(security): cover ...`
- `refactor(session): simplify ...`

```bash
git add -A
git commit -m "feat(app): short imperative summary"
```

### 4. Push your branch and open a Pull Request

```bash
git push -u origin feat/short-description
gh pr create --fill
```

Fill out the [PR template](.github/PULL_REQUEST_TEMPLATE.md) clearly explaining **what changed**, **why**, and **how you verified it**.

### 5. Pass all required checks & keep branch up to date

The `Protect main` ruleset enforces **strict status checks** (your branch must be up to date with `main`) and requires **4 GitHub Actions checks** to pass before merging; CI also runs **2 additional integration & E2E jobs** on every pull request:

| Check Name | Workflow | Ruleset Required | What It Verifies |
|---|---|---|---|
| `Go Test, Race & Cross-Build` | `.github/workflows/ci.yml` | Yes | `go vet`, `go test -race -cover ./...`, reactive benchmark smoke, CLI/Gallery/all 24 examples + Linux/macOS cross-builds, `pulse new` & single-VM Docker smoke |
| `MkDocs Strict Build` | `.github/workflows/ci.yml` | Yes | `mkdocs build --strict` catches broken links, nav errors, or invalid Markdown |
| `Go Vulnerability Check (govulncheck)` | `.github/workflows/security.yml` | Yes | Scans stdlib and packages for reachable Go CVEs |
| `Static Security Analysis (gosec)` | `.github/workflows/security.yml` | Yes | Static security analysis across all core Pulse packages |
| `PostgreSQL Persistence Integration` | `.github/workflows/ci.yml` | CI PR job | Real PostgreSQL 17 integration suite, loopback Compose & startup secret enforcement, external module consumer build |
| `Keycloak SAML Broker Compose E2E` | `.github/workflows/ci.yml` | CI PR job | Live Keycloak 26 + PostgreSQL + Incident Console SAML→OIDC discovery, provisioning, RBAC & logout revocation |

If `main` moves ahead while your PR is open, update your branch cleanly:

```bash
git fetch origin
git rebase origin/main
git push --force-with-lease
```

*(Force-pushing with `--force-with-lease` is fine on your own feature branch, never on `main`.)*

### 6. Merge & clean up

Once all CI & security checks are green and review feedback is addressed, merge the PR via GitHub (prefer **Squash and merge** for multi-commit feature branches) and delete the merged branch.

---

## Reporting Security Vulnerabilities

Do **not** open a public Issue or Pull Request for sensitive security vulnerabilities. Follow the private disclosure instructions in [SECURITY.md](SECURITY.md).
