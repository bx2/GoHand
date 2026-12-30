# GoHand

## Build and verify

Use macOS or Linux with Git, Make, Go 1.27.5 or later, Bash or `sh`, and a C compiler for the race detector. From the repository root, with `pipx` on `PATH`:

```sh
pipx install semgrep==1.189.0  # one-time setup, matching CI
make build                    # builds ./gohand with the Git version
./gohand --version
make lint                     # gofmt check, go vet, local .semgrep/ rules
make tests                    # go test -count=1 -race ./...
```

For a focused run, use `go test -count=1 -race ./internal/config -run '^TestExamplePreservesDefaults$'`. Fix formatting with `gofmt -w` on changed Go files.

The default suite needs no credentials. Keep live tests disabled unless requested. `./gohand check` uses a real account and runs a tool; it is not a build check.

## Where changes belong

`cmd/gohand` handles signals and calls `internal/cli.Run`. Keep command handling and rendering in `internal/cli`, terminal input and editing in `internal/termui`, and end-to-end CLI tests in `cmd/gohand/*_integration_test.go`.

`internal/agent` owns the turn loop, tools, and subagents. `internal/model` handles provider requests and streams. When changing a tool, check its embedded JSON schema in `internal/model` against its handler and the prompts in `internal/agent`.

`internal/session` stores history and traces. Test resume when changing persisted data. Put package tests beside the code and isolate state with `t.Setenv("GOHAND_HOME", t.TempDir())`.

`internal/config` owns defaults and project trust. Keep `config.example.json` and `docs/configuration.md` aligned with defaults. Folder trust gates project instructions and MCP servers; it does not sandbox commands run by `internal/shell`.
