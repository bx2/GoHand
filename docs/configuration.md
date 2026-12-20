# Configure GoHand

GoHand works without a configuration file. To change a default, edit `~/.gohand/config.json` and restart GoHand. If you set `GOHAND_HOME`, use `config.json` in that directory instead.

## Change a setting

1. Open your personal `config.json`. If the file doesn't exist, create it. Use a single JSON object, without comments or trailing commas.
2. Add only the keys you want to change. For example, to turn off image previews and wait for **Enter** before connecting to the model:

   ```json
   {
     "image_previews": false,
     "preconnect": false
   }
   ```

3. Run `gohand doctor` to check the file and your sign-in. Start a new session to use the new settings.

[See the complete default configuration](../config.example.json). The example shows the OpenAI defaults for a new installation. If you use the default directory and don't already have a file, run these commands from the repository root:

```sh
mkdir -p ~/.gohand
cp -n config.example.json ~/.gohand/config.json
```

Don't overwrite an existing file. GoHand also saves folder trust, provider choices, and preferences you change in the terminal there. Delete a key to restore its current default. Copying the full example pins explicit values, including the model and API address.

**New and resumed sessions.** New sessions read your personal settings. A matching entry in `model_options` overrides the general model settings. You can override effort, speed, and window for one session with command-line options. Changing effort or speed in the terminal leaves your personal defaults unchanged. Resuming restores the session's saved provider, model, effort, speed, and folder trust. The terminal reads your current display and connection preferences even on resume. The `config.json` inside a session folder is a snapshot, not a template for personal settings.

## Use your own instruction files

To share instructions with other agents, add either or both paths to your personal `config.json`:

```json
{
  "system_prompt_path": "~/.agents/SYSTEM.md",
  "global_agents_path": "~/.agents/AGENTS.md"
}
```

- `system_prompt_path` replaces GoHand's [built-in base prompt](../internal/agent/prompt.md). GoHand still adds interactive and progress instructions when enabled. You can use `{transcript_path}` for the session's editable transcript and `{image_part}` for the provider's image format.
- `global_agents_path` tells GoHand to read this file instead of `AGENTS.md` in your GoHand settings directory. GoHand sends up to 40,000 characters as user instructions on the first turn, before any trusted project instructions. Folder trust doesn't limit personal instructions.

Use an absolute path, `~/` for your home directory, or a path relative to the directory containing `config.json`. GoHand doesn't look in the project for these files. A missing, unreadable, or empty file prevents a new session from starting. Run `gohand doctor` to check the paths. Remove the setting or set it to `""` to restore the default.

Start a new session with `/new` to use your changes. Resuming or forking keeps the saved system prompt and conversation. GoHand reads the personal instructions again if you rewind to the first message.

## Choose what to send before Enter

These switches apply when you type a message in an idle terminal using Responses WebSockets. GoHand skips local commands, sign-in prompts and searches. It keeps a healthy connection rather than replacing it. **None of these options sends your draft, unsent attachments, or conversation history before you submit.**

| Setting | Default | What the service receives before you submit |
| --- | --- | --- |
| `preconnect` | `true` | A WebSocket handshake with authentication and, when enabled, a session ID. No model request by default. Set to `false` to disable both warmups as well. |
| `request_prewarm` | `false` | A [request without generation](https://developers.openai.com/api/docs/guides/websocket-mode) containing model settings, the system prompt (including any override), and tool definitions. These can include your local username and session path. No project context. |
| `prompt_cache_prewarm` | `false` | A separate [prompt cache request](https://developers.openai.com/api/docs/guides/prompt-caching#prewarm-the-cache) containing the same settings, instructions and tools, plus the initial context described below. This can cost money. |

For example, to prepare the request without sending the project context, add `"request_prewarm": true`. You can enable either warmup or both. If a warmup fails or isn't ready in time, GoHand can still submit your message normally. Neither option guarantees a faster reply.

**What cache prewarming shares.** GoHand can send your working directory, OS, shell, date, Git root, personal instructions, visible skill names, descriptions and paths, and MCP server names. A trusted folder can also contribute project instructions (`AGENTS.md` or `CLAUDE.md`), skills and server names. GoHand checks the context again when you submit, so later edits take effect even if the cache can't be reused.

**What cache prewarming costs.** OpenAI can charge for writes even if you clear the draft or quit. At the [default 30-minute API rate](https://developers.openai.com/api/docs/guides/prompt-caching#cache-lifetime), a write costs 1.25 times the ordinary input rate. For example, writing 10,000 tokens at a base rate of $2 per million costs $0.025. Later reads are billed separately. ChatGPT plan usage can differ. GoHand includes reported cache usage when it takes over the warmed connection. Abandoned or disconnected requests may not appear in local totals.

GoHand schedules at most one cache attempt when you start typing in a newly opened, empty session. It requires a supported GPT-6 or later WebSocket model, prompt caching, and no session cost limit. It skips cache warming in ChatGPT persistent mode because the instructions include a changing clock. Only request prewarming can run on a conversation that already has messages. Neither warmup applies to scripts, editor sessions, OpenRouter, or HTTPS-only requests.

## Choose a provider and model

Use [the sign-in commands](../README.md#build-and-start) to switch providers. Changing just `provider` in the full example can leave the old endpoint and model in place. Never put an API key in `config.json`.

| Setting | Default | How to use it |
| --- | --- | --- |
| `provider` | `"openai-responses"` | `openai` also selects Responses. `openrouter` or `openai-chat` selects Chat Completions. |
| `api_base` | `"https://api.openai.com/v1"` | Provider base URL, without `/responses` or `/chat/completions`. OpenRouter defaults to `https://openrouter.ai/api/v1`. |
| `auth` | `"auto"` | Use an available ChatGPT sign-in or API key. Choose `chatgpt` for OpenAI only, `api_key` for a key, or `none` for a service that doesn't require credentials. |
| `api_key_env` | `""` | Name of the variable, not its value. Automatic names are `OPENAI_API_KEY` and `OPENROUTER_API_KEY` at their respective official endpoints. Set a name explicitly for a custom endpoint. |
| `model` | `"gpt-6.1-sol"` | Model ID for new sessions. OpenRouter defaults to `anthropic/claude-opus-5.5`. Run `gohand models` to list choices. |
| `reasoning_effort` | `"high"` | Supported levels vary by model. Use `/effort` to see the choices. |
| `service_tier` | `""` | Leave empty to inherit the service default. `default` requests Standard, `priority` requests Fast, and `ultrafast` requests Ultrafast on supported models. [Faster speeds can cost more](guide.md#change-speed). |
| `context_window` | `0` | Use the model catalog. A positive token count sets a local budget, not the provider's limit. |
| `max_output_tokens` | `0` | Omit the output limit. A positive value caps output tokens where supported. ChatGPT sign-in omits this field on Responses. |
| `image_max_bytes` | `4000000` | Size target in bytes when preparing an attachment. |
| `progress_updates` | `null` | Use the mode default: on for interactive sessions, off for `-p`. Set `true` or `false` to override. |
| `send_reasoning` | `null` | Automatically decide whether to resend earlier reasoning fields in Chat Completions. Set `true` or `false` to override. |
| `request_extra` | `{}` | Extra Chat Completions request fields. They can replace generated fields. Not used for Responses. |
| `model_options` | `{}` | Override settings by exact model ID, as shown below. |
| `model_catalog_url` | `"https://models.dev/api.json"` | Source for `gohand models --sync`. Use `null` or `""` to disable sync. |

For example, increase the window only for GPT-6.3 Astra:

```json
{
  "model_options": {
    "gpt-6.3-astra": {"context_window": 500000}
  }
}
```

Each entry accepts `reasoning_effort`, `service_tier`, `context_window`, `max_output_tokens`, `image_max_bytes`, and `request_extra`. You can also use `/window` and `/speed` in the terminal.

## Record requests for debugging

`trace_requests` defaults to `false`. Set it to `true` and restart to [record and verify model requests](guide.md#record-model-requests-for-debugging) for new and resumed sessions, including scripts and editor connections. Traces can contain messages, images and tool results. The speculative warmups themselves aren't recorded in the request trace.

## Control retries and timeouts

| Setting | Default | How to use it |
| --- | --- | --- |
| `request_max_retries` | `4` | Retry eligible connection and server errors before a response. |
| `stream_max_retries` | `5` | Retry interrupted streams and other eligible failures. |
| `unbounded_connection_retries` | `true` | Keep waiting for the network after ordinary connection retries. Turn off to stop after the configured limits. |
| `retry_budget_s` | `null` | No separate limit on total retry waits. Set seconds to cap waiting, not generation time. |
| `stream_idle_timeout_ms` | `300000` | Wait up to five minutes between stream events before treating a response as stalled. |
| `bash_timeout_s` | `120` | Default timeout in seconds for a Bash tool call. |

## Manage long conversations

Set these keys inside `compaction`. GoHand can still summarize at the model window limit, on overflow, or when you enter `/compact`, even when `enabled` is `false`. Summaries use model tokens.

| Key | Default | How to use it |
| --- | --- | --- |
| `enabled` | `false` | Enable an earlier custom threshold. |
| `threshold_tokens` | `null` | Use the window minus the reserve. Set a positive token count for an earlier threshold. |
| `reserve_tokens` | `16384` | Leave this much room for the reply. |
| `keep_recent_tokens` | `20000` | Target amount of recent context to retain without summarizing. |
| `model_overrides` | `{}` | Override the three token settings by `provider/model`, for example `openai-responses/gpt-6.3-astra`. |

## Customize the terminal

| Setting | Default | Choices |
| --- | --- | --- |
| `theme` | `"auto"` | `auto`, `dark`, `light`. Change it with `/theme`. |
| `editor_mode` | `"emacs"` | `emacs` or `vim`. Toggle with `/vim`. |
| `thinking` | `"off"` | `off` or `full` for available reasoning summaries. |
| `mouse` | `true` | Toggle terminal mouse controls with `/mouse`. |
| `image_previews` | `true` | Set to `false` to show only attachment markers in Kitty and Ghostty. |
| `notify` | `"bell"` | For turns lasting at least 30 seconds, use `bell`, `system` (macOS), or `off`. |
| `session_titles` | `"auto"` | Set to `off` to skip automatic title generation, which can use a separate model request. |

## Configure shell commands, hooks, and folder trust

**GoHand runs commands with your permissions.** Environment filtering isn't a sandbox. By default Bash tools inherit your environment, which can include credentials. `shell_environment_policy` controls what the tools inherit. It doesn't filter commands you enter yourself with `!` or `!!`.

| Key in `shell_environment_policy` | Default | How to use it |
| --- | --- | --- |
| `inherit` | `"all"` | Choose `all`, `core` for a smaller set such as home, path and locale, or `none`. |
| `ignore_default_excludes` | `true` | Set to `false` to exclude variable names containing `KEY`, `SECRET`, or `TOKEN`. |
| `exclude` | `[]` | Remove names matching these case-insensitive wildcard patterns. |
| `include_only` | `[]` | If nonempty, keep only names matching these patterns. |
| `set` | `{}` | Add or replace variables after filtering. GoHand sets `GOHAND_SESSION` for session tools. |

The following are top-level settings. All three default to `{}`.

- `hooks`: Map `on_session_start`, `pre_bash`, `post_bash`, or `post_turn` to a shell command, a `{"command": "…", "timeout_s": 15}` object, or an array of either. Hooks receive JSON on standard input. A failed `pre_bash` hook can block the command. Use only commands you trust.
- `mcp_servers`: Map names to [MCP server definitions](guide.md#connect-pi-mcp-servers). `gohand mcp add` and `gohand mcp remove` manage these entries. An empty map doesn't disable separate `mcp.json` files.
- `projects`: Map absolute project paths to `trusted` or `untrusted`. Let the folder prompt manage these entries. Trust controls project instructions, skills, commands, and MCP servers, not shell permissions.
