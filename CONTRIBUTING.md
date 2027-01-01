# Contributing

Thanks for looking. Agent Workspace is a Go program, one binary with no daemon. These are the rules that keep it fast and safe.

## Before you open a pull request

```sh
gofmt -l internal acceptance
go vet ./...
go test ./...
(cd acceptance && go test ./...)
```

Behavior is specified by the scenarios in `acceptance/scenarios/`, which drive the `aw` binary from outside. A change in behavior comes with a scenario. Each scenario starts with `# req:`, `# source:` and `# milestone:` lines.

The real-Docker suite runs with `AW_E2E=1 go test -run TestE2E .` in `acceptance/`.

## Rules that are easy to break

- **Hot path.** `aw hook` and `aw git-hook` run on every tool call of every agent, and must stay within the budgets in `docs/spec/speed.md`. The packages on that path may not import `os/exec` or `net`; `internal/archtest` enforces it. A pull request that adds work there says why.
- **Uncertainty goes to the human.** When a rule in force depends on something `aw` cannot read in a call, the human is asked, and the call is refused only where the harness cannot ask or the rule at stake would refuse anyway. A guard that cannot run at all, such as one with a missing binary or a payload it does not recognize, refuses. The tiers are in [docs/spec/trust.md](docs/spec/trust.md).
- **Errors name the fix.** An error says what is wrong, then `→`, then what to do.
- **A released migration is never edited.** A change to the state is a new migration, in `internal/state/migrate.go`.
- **No product content.** The framework ships mechanism: nothing specific to one team or product.
- **Portable shell.** Scenarios and the launcher run under `dash`, BusyBox and macOS's tools.

Run the benchmarks (`go run ./bench`, from `acceptance/`) on a quiet machine when you touch anything that a budget covers, and record the result in `docs/dev/benchmarks.md`.

## Validating a release

Record each result against the exact commit to be released, and repeat what a later change affects.

| Check | Where | Required |
|---|---|---|
| Unit and acceptance suites | CI, on GitHub-hosted Linux and macOS runners, amd64 and arm64 | Yes |
| Relative benchmark | CI, on `ubuntu-24.04` and `macos-15` (Apple Silicon) | Yes |
| Real-Docker suite | The `e2e` workflow, on Linux | Yes |
| Every absolute budget | By hand, on an idle physical Linux laptop, recorded in [docs/dev/benchmarks.md](docs/dev/benchmarks.md) | Yes |
| Absolute budgets on macOS | Needs a physical Mac | No: unverified |
| Devcontainers on macOS, with Docker Desktop and OrbStack | By hand, with the [checklist](docs/dev/macos-devcontainer-checklist.md) | No: unverified |

No release needs a physical Mac or a self-hosted runner. List what is unverified as unverified: a passing CI job on macOS does not cover it. The release workflow checks that the milestone has a passing Linux laptop result, not which commit it measured, so check that before approving the release.

Security issues: please open a private advisory on GitHub rather than a public issue. What the guards do and do not promise is in [docs/safety.md](docs/safety.md).
