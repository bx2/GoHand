# GoHand

GoHand (`gohand`) is a standalone coding agent for the terminal. It connects to GPT with a ChatGPT subscription or OpenAI API key, or to OpenRouter. The executable doesn’t require Python.

## Build and start

Use Go 1.26.5 or later, Bash or `sh`, and a Unix terminal. Install Git if you want file snapshots, `/diff`, and `/undo`.

1. From this directory, build the executable:

   ```sh
   go build -o gohand .
   ./gohand --version
   ```

2. Choose **one** sign-in method. The first opens a browser. The others read a key without displaying it.

   ```sh
   ./gohand login chatgpt --default
   ./gohand login openai --default
   ./gohand login openrouter --default
   ```

3. Run `./gohand doctor` to check the local setup. Look for **credentials configured**. This doesn't send a model request.
4. Run `./gohand` to open the terminal. Press `?` for shortcuts or enter `/quit` to exit. To check a real model and tool call, run `./gohand check`. This uses your account.

**GoHand runs commands with your permissions, without a sandbox or approval prompts.** Only run it where you're comfortable letting the model execute commands. Folder trust controls which project instructions and servers load, not what a command can do.

To use `gohand` in other folders, run `go install .` and put Go's binary directory on your `PATH`. See [Use GoHand](docs/guide.md) for tasks, persistent mode, sessions, and Pi MCP servers.

## Verify the build

```sh
go vet ./...
go test -race ./...
```

The optional comparison tests use the [original project](#license) as a reference. Set `GOHAND_REFERENCE` to the absolute path of a checkout with its Python environment and test fixtures installed. Install `tmux` to include screen comparisons.

```sh
go build -o gohand .
export GOHAND_REFERENCE=/path/to/reference-checkout
"$GOHAND_REFERENCE/.venv/bin/python" -m unittest discover -s tests -p '*.py' -v
```

The tests use temporary homes and local servers. They compare model requests, tool results, context files, CLI events, and terminal interactions without real credentials. Set `GOHAND_BINARY` to the absolute path of another build to test it instead.

## License

GoHand is an independent Go project based on Microsoft’s [FreeHand](https://github.com/microsoft/FreeHand).

Run `gohand license` to read the [MIT license](LICENSE) or `gohand license --third-party` to read the [third-party notices](THIRD_PARTY_NOTICES.md). Both commands work offline without signing in.

When packaging a release, include `LICENSE` and `THIRD_PARTY_NOTICES.md` alongside the executable.
