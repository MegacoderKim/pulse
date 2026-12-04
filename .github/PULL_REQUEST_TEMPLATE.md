## Summary

<!-- Describe what this PR changes and why in 1–3 concise bullet points. Keep one logical change per PR. -->

-

## Linked Issue / Task

<!-- Optional: Closes #123 -->

## Verification

<!-- List the commands or manual checks you ran locally. -->

- [ ] `go vet ./...`
- [ ] `go test -race -count=1 ./...`
- [ ] `mkdocs build --strict` (if docs changed)
- [ ] Verified affected example(s) live in browser with 0 console / CSP errors (if UI/templates changed)

## Contributor Checklist

- [ ] Focused on **one single change** (no unrelated refactors bundled)
- [ ] Preserves **zero external Go dependencies** in `go.mod`
- [ ] Adds or updates unit / browserless (`app.NewTestSession`) tests
- [ ] No inline JS event handlers (`onclick`/`onchange`); any inline `<script>` uses `nonce="{{.CSPNonce}}"`
- [ ] Documentation updated where behavior or API changed
