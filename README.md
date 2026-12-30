# GoHand

GoHand is an independent Go project that originated as a port of Microsoft's FreeHand (https://github.com/microsoft/FreeHand) and has since evolved independently.

It is a standalone coding agent for the terminal. It connects to GPT with a ChatGPT subscription or OpenAI API key, or to OpenRouter.

## Install and update

On macOS or Linux (arm64 or amd64), install the latest release with `curl` and either `sha256sum` or `shasum`:

```sh
curl -fsSL https://raw.githubusercontent.com/bx2/GoHand/main/install.sh | sh
```

The installer checks the download against the release's SHA-256 checksum and installs `~/.local/bin/gohand`. Add `~/.local/bin` to your `PATH` if needed. Run `gohand --version`, then continue with step 2 below, using `gohand` instead of `./gohand`.

Interactive sessions check GitHub for newer releases in the background. Use `/changelog` to read the latest release notes. Run `/update` in the session or `gohand update` in your shell to verify and install the latest release, then restart GoHand.

## Build and start

Use Git, Make, Go 1.27.5 or later, Bash or `sh`, and a Unix terminal.

1. From this directory, build the executable:

   ```sh
   make
   ./gohand --version
   ```

   A clean release build shows the Git tag (for example, `0.1.0`). Later builds include the commit count and short hash (`0.1.0-12-gabc1234`). Uncommitted changes to tracked files add `-dirty`. Without Git history or when building directly with `go build`, the version is `dev`.

   Use `make run` to build and start GoHand in one step. To pass arguments, use `make run ARGS="--version"`.

   Alternatively, [install with Fish](#install-and-update-with-fish) and use `gohand` instead of `./gohand` in the following steps.

2. Run one of these commands to add a wallet and set the default for new sessions. ChatGPT opens a browser. OpenAI and OpenRouter read an API key without displaying it. To add another wallet without setting a default, omit `--default`.

   ```sh
   ./gohand auth chatgpt --default
   ./gohand auth openai --default
   ./gohand auth openrouter --default
   ```

3. Run `./gohand doctor` to check the local setup. Look for **credentials configured**. This doesn't send a model request.
4. Run `./gohand` to open the terminal. Press `?` for shortcuts or enter `/quit` to exit. To check a real model and tool call, run `./gohand check`. This uses your account.

**GoHand runs commands with your permissions, without a sandbox or approval prompts.** Only run it where you're comfortable letting the model execute commands. Folder trust controls which project instructions and servers load, not what a command can do.

See [Use GoHand](docs/guide.md) for tasks, persistent mode, sessions, and Pi MCP servers. To change the defaults, see [Configure GoHand](docs/configuration.md) and the [complete example configuration](config.example.json).

## Install and update with Fish

This setup installs `gohand` in `~/.local/bin` so it stays on your `PATH` when you switch Go versions. It sets `GOBIN` only for this install.

Run these commands once in Fish. If your checkout is elsewhere, replace `$HOME/Projects/GoHand` with its path. Choose different shortcut names if you already use `ghd` or `ghd-update`.

```fish
mkdir -p "$HOME/.local/bin"
fish_add_path "$HOME/.local/bin"
alias --save ghd gohand
alias --save ghd-update 'env GOBIN="$HOME/.local/bin" make -C "$HOME/Projects/GoHand" install'
ghd-update
ghd --version
```

You should see `gohand` and a version number. Run `gohand` or `ghd` from any folder. Both accept the same arguments, such as `ghd sessions`.

To refresh an existing `ghd-update` shortcut, rerun the `alias --save ghd-update` command above.

After changing the code or merging a branch, run `ghd-update` from any folder. It rebuilds the installed command from that checkout, including uncommitted changes. It doesn’t pull from Git or replace `./gohand` in the repository. Restart GoHand to use the new build.

For other shells, add `~/.local/bin` to your `PATH` and run `env GOBIN="$HOME/.local/bin" make install` from the repository to install or update GoHand.

## Verify the build

Run `make lint` to check formatting with `gofmt`, run `go vet`, and scan with [Semgrep](https://semgrep.dev/docs/getting-started/). Install the Semgrep CLI for this target. It loads only local rules from `.semgrep/`. The empty `rules: []` in `.semgrep/rules.yml` runs no Semgrep checks until you add rules.

Run `make tests` to run the full suite with the race detector and without cached test results.

The Go test suite builds the CLI and runs it in temporary folders with local test servers. It checks terminal input and output, session resume, model requests, and tool execution without using your account.

## License

GoHand is licensed under the [MIT license](LICENSE) and is based on Microsoft’s [FreeHand](https://github.com/microsoft/FreeHand).
