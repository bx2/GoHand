# Configure GoHand

GoHand works without a configuration file. To change a default, edit `~/.gohand/config.json` and restart GoHand. If you set `GOHAND_HOME`, use `config.json` in that directory instead.

## Change a setting

1. Open your personal `config.json`. If the file doesn't exist, create it. Use a single JSON object, without comments or trailing commas.
2. Add only the keys you want to change. For example, to turn off image previews and wait for **Enter** before connecting to the model:

   ```json
   {
     "terminal": {"image_previews": false},
     "network": {"preconnect": false}
   }
   ```

3. Run `gohand doctor` to check the file and your sign-in. Start a new session to use the new settings.

[See the complete default configuration](../config.example.json). The example shows the OpenAI defaults for a new installation. If you use the default directory and don't already have a file, run these commands from the repository root:

```sh
mkdir -p ~/.gohand
cp -n config.example.json ~/.gohand/config.json
```

Don't overwrite an existing file. GoHand also saves folder trust, provider choices, and preferences you change in the terminal there. Delete a key to restore its current default. Copying the full example pins explicit values, including the model and API address.

Names such as `network.preconnect` mean the `preconnect` key inside the `network` object. Existing flat settings still work. Grouped values take precedence, even when set to `false` or `null`. GoHand migrates old keys when it saves preferences. Back up your file first if you plan to use an older version.

## Set defaults for new sessions

Group these four settings under `defaults`.

```json
{
  "defaults": {
    "provider": "openai-responses",
    "model": "gpt-6.3-astra",
    "reasoning_effort": "medium",
    "service_tier": "default"
  }
}
```

**New and resumed sessions.** New sessions read your personal settings. Matching entries in `models.overrides` take precedence over general settings. You can override effort, speed, and window for one session with command-line options. Changing effort or speed in the terminal leaves your personal defaults unchanged. Resuming restores the session's saved provider, model, effort, speed, and folder trust. The terminal reads your current display and connection preferences even on resume. The `config.json` inside a session folder is a snapshot, not a template for personal settings.

## Use your own instruction files

To share instructions with other agents, add either or both paths under `globals` in your personal `config.json`:

```json
{
  "globals": {
    "system_prompt_path": "~/.agents/SYSTEM.md",
    "agents_path": "~/.agents/AGENTS.md"
  }
}
```

- `system_prompt_path` replaces GoHand's [built-in base prompt](../internal/agent/prompt.md). GoHand still adds interactive and progress instructions when enabled. You can use `{transcript_path}` for the session's editable transcript and `{image_part}` for the provider's image format.
- `agents_path` tells GoHand to read this file instead of `AGENTS.md` in your GoHand settings directory. GoHand sends up to 40,000 characters as user instructions on the first turn, before any trusted project instructions. Folder trust doesn't limit personal instructions.

Use an absolute path, `~/` for your home directory, or a path relative to the directory containing `config.json`. GoHand doesn't look in the project for these files. If a file is missing, GoHand warns you and continues without asking. It uses the built-in system prompt or your settings directory’s `AGENTS.md` (if present) for the missing override. GoHand keeps your configured paths and tries them again next session. An empty or unreadable file still prevents startup. Run `gohand doctor` to check the paths. Remove the setting or set it to `""` to restore the default.

Start a new session with `/new` to use your changes. Resuming or forking keeps the saved system prompt and conversation. GoHand reads the personal instructions again if you rewind to the first message.

## Choose what to send before Enter

By default, GoHand opens a WebSocket when you start typing a message in an idle terminal. The service receives authentication headers and, when enabled, a session ID. GoHand sends no model request, project context, conversation history, draft, or attachments until you submit. It skips local commands, sign-in prompts and searches, and keeps an existing healthy connection.

To wait until you submit before connecting, set `network.preconnect` to `false` and restart GoHand. This preference also applies when you resume a session. It doesn't disable normal prompt caching or connection reuse after submission.

## Choose a provider and model

Use [`gohand auth SERVICE --default`](../README.md#build-and-start) to set the default for new sessions. Use `/model` to [switch wallets in the current session](guide.md#choose-a-model-and-effort). Changing just `defaults.provider` in the full example can leave the old endpoint and model in place. Never put an API key in `config.json`.

| Setting | Default | How to use it |
| --- | --- | --- |
| `defaults.provider` | `"openai-responses"` | `openai` also selects Responses. `openrouter` or `openai-chat` selects Chat Completions. |
| `api.base_url` | `"https://api.openai.com/v1"` | Provider base URL, without `/responses` or `/chat/completions`. OpenRouter defaults to `https://openrouter.ai/api/v1`. |
| `api.auth` | `"auto"` | At the OpenAI endpoint, prefer a ChatGPT sign-in with plan access over `OPENAI_API_KEY`. A configured nonstandard key takes precedence when available. Choose `chatgpt` for the plan only, `api_key` for a key only, or `none` for a service that doesn't require credentials. `/model` can pick the wallet per session. |
| `api.key_env` | `""` | Name of the variable, not its value. Automatic names are `OPENAI_API_KEY` and `OPENROUTER_API_KEY` at their respective official endpoints. Set a name explicitly for a custom endpoint. |
| `defaults.model` | `"gpt-6.1-sol"` | Model ID for new sessions. OpenRouter defaults to `anthropic/claude-opus-5.5`. Run `gohand models` to list choices. |
| `defaults.reasoning_effort` | `"high"` | Supported levels vary by model. Use `/effort` to see the choices. |
| `defaults.service_tier` | `""` | Leave empty to inherit the service default. `default` requests Standard, `priority` requests Fast, and `ultrafast` requests Ultrafast on supported models. [Faster speeds can cost more](guide.md#change-speed). |
| `limits.context_window` | `0` | Use the model catalog. A positive token count sets a local budget, not the provider's limit. |
| `limits.max_output_tokens` | `0` | Omit the output limit. A positive value caps output tokens where supported. ChatGPT sign-in omits this field on Responses. |
| `limits.max_image_bytes` | `4000000` | Size target in bytes when preparing an attachment. |
| `limits.max_cost_usd` | `null` | Stop making model calls once the recorded session cost reaches this amount in USD. A request can exceed the limit. If GoHand can’t determine the cost, it stops. |
| `sessions.progress_updates` | `null` | Use the mode default: on for interactive sessions, off for `-p`. Set `true` or `false` to override. |
| `api.resend_reasoning` | `null` | Automatically decide whether to resend earlier reasoning fields in Chat Completions. Set `true` or `false` to override. |
| `api.mid_turn_steering` | `null` | Use WebSockets automatically for supported OpenAI Responses models. Set `false` to disable steering or `true` to try it on another Responses endpoint. |
| `api.prompt_cache_key` | `true` | Send a cache key and session header on Responses requests. Turning this off doesn't disable provider-side caching or OpenRouter session routing. |
| `api.extra_params` | `{}` | Extra Chat Completions request fields. They can replace generated fields. Not used for Responses. |
| `models.overrides` | `{}` | Override settings by access method, model ID, or model prefix. |
| `models.catalog_url` | `"https://models.dev/api.json"` | Source for `gohand models --sync`. Use `null` or `""` to disable sync. |

### Set a budget for one access method

For example, keep a smaller context budget for a Codex subscription without limiting the same model through an OpenAI API key or OpenRouter:

```json
{
  "models": {
    "overrides": {
      "codex:gpt-6.3-astra": {
        "context_window": 272000,
        "context_presets": [272000, 500000, 872000]
      }
    }
  }
}
```

In `/model`, `codex:` marks ChatGPT-plan models and `openai:` marks models billed to an OpenAI API key; both appear when you hold both credentials.

Use `codex:gpt-6.3-astra` for a ChatGPT subscription, `openai:gpt-6.3-astra` for direct API access, or `openrouter:openai/gpt-6.3-astra` for OpenRouter. A bare model ID still works. For a custom model whose ID starts with `openai:`, `codex:`, or `openrouter:`, add a leading colon to its override key. For example, use `:openai:latest` for the local model `openai:latest`. If both entries match, the scoped entry wins for each field it sets. To restrict an existing override to one access method, rename its key rather than copying it.

Each entry accepts `reasoning_effort`, `service_tier`, `context_window`, `context_presets`, `max_output_tokens`, `max_image_bytes`, `resend_reasoning`, `mid_turn_steering`, `prompt_cache_key`, and `extra_params`. Set `context_window` to choose the starting budget. `context_presets` only supplies choices for `/window`. Use positive token counts in increasing order. The first is `default`, the last is `maximum`, and the first intermediate size is `extended`. You can always enter an exact token count.

### Configure a model family

End a key with `*` to match any suffix, including `/`. For example, set an output limit for OpenRouter, enable [automatic prompt caching](https://openrouter.ai/docs/guides/best-practices/prompt-caching) for Anthropic models, and increase the limit for one model:

```json
{
  "models": {
    "overrides": {
      "openrouter:*": {"max_output_tokens": 8192},
      "openrouter:anthropic/*": {
        "extra_params": {"cache_control": {"type": "ephemeral"}}
      },
      "openrouter:anthropic/claude-opus-5.5": {"max_output_tokens": 16384}
    }
  }
}
```

GoHand applies shorter prefixes first and exact IDs last. For the same pattern, a scoped key beats a bare key. Nested `extra_params` fields merge with `api.extra_params` and each other. Arrays replace earlier arrays. Use a specific model ID, not a wildcard, with `/model` and `--model`.

When `--api-base` points to a different endpoint, GoHand skips bare wildcard overrides and API request parameters from the configured endpoint. GoHand also drops paid speed preferences from that endpoint. Exact model limits, window presets, and explicit Standard settings (`service_tier: "default"`) still apply. Use a scoped key such as `openai:*` to target the official endpoint.

GoHand no longer adds cache markers to Claude messages automatically. The example sends a single request-level `cache_control` instead. Matching uses the model ID you select, so `openrouter:anthropic/*` doesn't match `openrouter/auto-code` even if it routes to Claude.

## Record requests for debugging

`debug.trace_requests` defaults to `false`. Set it to `true` and restart to [record and verify model requests](guide.md#record-model-requests-for-debugging) for new and resumed sessions, including scripts and editor connections. Traces can contain messages, images and tool results.

## Control retries and timeouts

| Setting | Default | How to use it |
| --- | --- | --- |
| `network.request_max_retries` | `4` | Retry eligible connection and server errors before a response. |
| `network.stream_max_retries` | `5` | Retry interrupted streams and other eligible failures. |
| `network.retry_until_connected` | `true` | Keep waiting for the network after ordinary connection retries. Turn off to stop after the configured limits. |
| `network.retry_budget_s` | `null` | No separate limit on total retry waits. Set seconds to cap waiting, not generation time. |
| `network.stream_idle_timeout_ms` | `300000` | Wait up to five minutes between stream events before treating a response as stalled. |
| `shell.timeout_s` | `120` | Default timeout in seconds for a Bash tool call. |

## Manage long conversations

Set these keys inside `compaction`. GoHand can still compact at the model window limit, on overflow, or when you enter `/compact` or `/trim`, even when `use_custom_threshold` is `false`. Automatic recovery first trims long older tool results locally, which costs no model tokens, and summarizes only when trimming cannot make enough room.

| Key | Default | How to use it |
| --- | --- | --- |
| `background` | `false` | Try automatic compaction early while the current task continues. See below. |
| `use_custom_threshold` | `false` | Enable an earlier custom threshold. |
| `threshold_tokens` | `null` | Use the window minus the reserve. Set a positive token count for an earlier threshold. |
| `reserve_tokens` | `16384` | Leave this much room for the reply. |
| `keep_recent_tokens` | `20000` | Target amount of recent context to retain without summarizing. |
| `model_overrides` | `{}` | Override the three token settings by `provider/model`, for example `openai-responses/gpt-6.3-astra`. |

### Start compaction in the background

Set `compaction.background` to `true` to try trimming when context reaches 95% of the automatic threshold. If there's nothing to trim, GoHand can start one summary in parallel with the current task. It keeps recent messages, new messages and tool results, and discards a summary if the earlier context changes. If you reach the threshold or the provider reports an overflow, GoHand waits for the summary and falls back to normal compaction if needed.

This can use extra quota. GoHand cancels unfinished summaries when the task ends. Completed summary calls count toward usage even if GoHand discards the result. A session cost cap or request tracing turns off early compaction. `/trim` and `/compact` still run immediately in the foreground.

## Customize the terminal

| Setting | Default | Choices |
| --- | --- | --- |
| `terminal.theme` | `"auto"` | `auto`, `dark`, `light`. Change it with `/theme`. |
| `terminal.editor_mode` | `"emacs"` | `emacs` or `vim`. Toggle with `/vim`. |
| `terminal.reasoning_display` | `"off"` | `off` or `full` for available reasoning summaries. |
| `terminal.mouse` | `true` | Toggle terminal mouse controls with `/mouse`. |
| `terminal.image_previews` | `true` | Set to `false` to show only attachment markers in Kitty and Ghostty. |
| `terminal.notifications` | `"bell"` | For turns lasting at least 30 seconds, use `bell`, `system` (macOS), or `off`. |
| `sessions.auto_titles` | `"auto"` | Set to `off` to skip automatic title generation, which can use a separate model request. |

## Configure subagents

These settings apply to new and resumed CLI sessions, including `-p`. Command-line flags override them for that run.

Set `subagents.actors` to an integer from 0 to 64. The default (`0`) starts workers on demand. A positive value prepares that many idle workers without limiting how many more can start. Use `--actors 0` to skip idle workers.

Set `subagents.private_lines` to `true` to allow [private calls](guide.md#try-a-follow-up-during-a-slow-command). Each call uses a separately metered conversation. The default is `false`. Use `--private-lines` to enable calls or `--private-lines=false` to disable them.

## Configure shell commands, hooks, and folder trust

**GoHand runs commands with your permissions.** Environment filtering isn't a sandbox. By default Bash tools inherit your environment, which can include credentials. `shell.environment` controls what the tools inherit. It doesn't filter commands you enter yourself with `!` or `!!`.

| Key in `shell.environment` | Default | How to use it |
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
