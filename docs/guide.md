# Use GoHand

[Build and sign in](../README.md#build-and-start) first. These examples assume `gohand` is on your `PATH`. If you built it in the current folder, use `./gohand` instead.

## Start a task

1. Open a terminal in your project and run `gohand`.
2. Review **Do you trust this folder?** Trust loads project instructions, skills, commands, and MCP servers. **Use it without its instructions** skips those additions. Neither choice limits the model's shell permissions.
3. Type a request and press **Enter**. You can also start with a message, for example `gohand "Explain how this project starts"`.

Type `/` for commands or press `?` in an empty input for shortcuts. Use `@` to find a file or conversation topic, **Ctrl+O** to expand tool output, and **Ctrl+F** to search the conversation. To run a command yourself, type `!git status` to share the result with the model, or `!!git status` to keep it out of the model's context.

**Shift+Enter** inserts a new line. **Ctrl+C** clears the draft and its attachments without stopping the model. With an empty input, **Ctrl+C** quits GoHand. Press **Esc** to stop the current turn without quitting.

## Send a follow-up while GoHand works

Press **Enter** or **Cmd+Enter** to steer the current turn. Press **Alt+Enter** to queue a separate turn instead. GoHand runs queued messages in order, one turn per message. If GoHand is idle and the queue is empty, **Alt+Enter** sends immediately. Modified keys work only if your terminal forwards them.

Press **Up** with an empty input to take back the last queued turn for editing. **Esc** interrupts the current turn and pauses the queue. To resume, press **Alt+Enter** with an empty input when GoHand is idle.

To include a screenshot, press **Ctrl+V** to paste it or drag the image into the terminal. Each attachment appears as `[Image #1]`, `[Image #2]`, and so on. You can send up to eight images per message, with or without a caption.

In Kitty and Ghostty, GoHand shows small previews above the input while you edit. Delete an image marker to remove the attachment. If you take back a queued message, its previews return to the input.

When your message appears in the conversation, its previews appear just below it. Scroll up or press **Alt+↑** to revisit earlier messages and their images, even after you resume a session. GoHand uses the saved attachments, so you don't need the original files.

Other terminals, multiplexers such as tmux and screen, and small windows show the markers without previews. You can still send the images. To use markers only in every terminal, set `terminal.image_previews` to `false` in `~/.gohand/config.json` and restart GoHand.

- **Steering** means GoHand is sending the follow-up to the running response. You can't take it back while it's on its way.
- **At the next step** means the steering message is waiting locally. This happens while a tool runs or if the service doesn't support steering. If no separate turns are queued, press **Up** with an empty input to edit the last waiting message.

If the reply finishes first, GoHand sends waiting steering messages as a follow-up before starting queued turns. If you interrupt instead, GoHand returns undelivered steering messages to the editor.

## Follow up on a long-running task

Ask GoHand to “Check the experiment in 30 minutes and tell me when it finishes or needs attention.” You can keep chatting. GoHand can schedule its own checks and check again without posting a reply when nothing changes. Ask it to stop monitoring to cancel a pending check.

Checks use model calls and can run commands with your permissions. They start when this terminal session is idle. If you close it, overdue checks wait until you resume it interactively. Forks don't inherit checks, and rewinding clears pending checks.

## View a Mermaid diagram

Ask GoHand to draw a flowchart, sequence diagram, entity-relationship diagram, class diagram, or state diagram in a `mermaid` code block. The interactive terminal shows the source as it arrives, then draws the diagram with text characters when the block closes. No browser or extra command is needed.

You can chain flowchart steps, as in `A -->|yes| B --> C`. For sequence diagrams, use `->>` for messages and `-->>` for replies. If the diagram doesn't fit, widen the terminal. If the renderer can’t draw the diagram, GoHand shows the source. Some details, such as parallel arrows or activation bars, can disappear from the drawing. The saved reply keeps the original Markdown.

## Open a link

Use your terminal’s link shortcut on a web link, file, or image in a Markdown reply. On macOS, try **Command+click**. Your terminal decides how to open the link. If it doesn’t support hyperlinks, you can still copy the address shown beside the label.

## Open an attached image

In Kitty or Ghostty, click a thumbnail in the input or conversation to open the full attachment in your default image app. If the terminal selects text instead, enter `/mouse` to turn GoHand's mouse controls back on. Opening an image doesn't send a request or interrupt a reply. This shortcut isn't available over SSH.

GoHand saves new attachments in the session's `image-blobs` folder. Identical images share a file, but each attachment still appears in its message. Keep the folder with the session and use **Save As** in your image app if you want to edit a copy. The saved version may be smaller than the original if GoHand resized it for sending.

GoHand can also open unsent images and images embedded in older sessions. When it needs a temporary copy, it removes that copy when GoHand exits normally.

## Control when GoHand connects

By default, GoHand opens a WebSocket while you type in supported interactive sessions. The service receives connection headers, including authentication and a session ID when enabled. No model request starts until you submit. To wait until you submit before connecting, set `network.preconnect` to `false` in `~/.gohand/config.json` and restart GoHand.

GoHand reuses the connection between tool calls and messages. When the earlier context matches, GoHand sends only new input, such as a tool result, along with the previous response ID. If the connection drops or you change earlier context, GoHand sends the current context from your local transcript. You don't need to select a faster speed, and sending less data doesn't necessarily reduce billed tokens.

## Copy conversation text

Drag across a message, code block, table, or command output. GoHand highlights the text and copies it when you release the mouse button. To select beyond the visible conversation, hold the pointer at the top or bottom edge while dragging.

GoHand leaves out menus, the input area, the status line, and timeline decorations. It rejoins lines that wrap to fit the terminal and keeps line breaks in code. To use your terminal’s own selection instead, enter `/mouse`. Enter it again to restore GoHand’s mouse controls.

## Run independent commands together

When OpenAI streams a tool call, **Preparing command** or **Preparing parallel commands** appears before execution. GoHand shows descriptions as they arrive, with up to three visible at once. These previews aren't commands you need to run. Press **Esc** to interrupt the turn.

GoHand can run 2 to 8 Bash commands at once with the `parallel` tool. For example, ask it to “Run the backend and frontend tests in parallel.” The model decides when to use the tool. Ordinary Bash calls still run one at a time.

The commands share your working folder. Run them in sequence if they edit the same files or need each other's output. Each command has its own timeout. A failure doesn't stop the others. Press **Ctrl+O** to see individual commands and their output in request order, or **Esc** to stop the whole turn.

## Delegate tasks to background agents

Ask GoHand to split work that needs several steps. For example:

> Start two subagents. Have one implement the API handler and its tests, and the other update the CLI and its tests. Use parallel commands where useful. While they work, update the examples. Wait for both reports and run the full test suite.

Each agent can edit files, run Bash and `parallel`, use skills and MCP servers, and start other agents. **All agents work in the same folder with your permissions.** Give them different files to change, or ask them to use separate Git worktrees.

By default, agents start with the project instructions and their assigned task (`context: "fresh"`). When earlier decisions matter, ask GoHand to “fork this conversation into a subagent” (`context: "fork"`). The child starts with the parent's current conversation, including earlier tool results and attachments, up to the request that started the agent. It doesn't see other commands from that same batch or later messages. Forking uses more of the child's context window and can increase input token usage. Both modes keep subsequent conversations separate.

Agents use the parent's model and reasoning effort by default. You can ask for a different model on the same provider or a different effort for a particular task.

**Agents can keep editing files after GoHand replies.** The terminal shows their IDs, activity and token counts even while you type your next request. You can ask GoHand to wait for results, but it doesn't have to. The parent receives completion reports at its next model step or, if idle, on your next turn. Reports alone don’t start a new root turn.

To talk to a worker directly:

1. Enter `/subagents` and select a conversation. Use **Page Up** and **Page Down** to scroll.
2. Type a message and press **Enter**. A running worker receives it during generation when supported or at the next step. A finished or stopped worker resumes with its previous conversation. Agents can also message each other directly.
3. Press **Ctrl+C** in the worker view to stop just that worker. Its edits and conversation remain, and other workers continue. Press **Esc** to return to the parent.

In the parent view, **Esc** during a turn interrupts the parent and all running workers. Closing or switching sessions stops background work. Rewinding or changing providers, API endpoints, or auth methods also stops workers and jobs and clears pending agent messages. These actions don’t undo file edits. While work is running, another terminal can’t run or delete the same session. Each worker’s saved transcript and logs remain under `agents/ID/` in its parent's session folder.

Session totals include worker usage. The context meter shows only the main conversation. For scripts, `-p` lets workers finish before the process exits, without starting another parent review. With `--json`, look for `agent_progress` events. In an ACP editor, GoHand waits for workers to finish before it marks the turn complete.

## Try a follow-up during a slow command

By default, GoHand supports background commands and starts workers only when needed (`--actors 0`). Ask GoHand to run a slow test. While it runs, send a correction. The model can respond while the test continues. A command in the middle of a batch still finishes before the next one unless the model explicitly runs it in the background. The terminal shows how many jobs are running.

With `gohand --actors 3`, three fresh worker conversations are available when you send the first request. Use `/subagents` to see them. They make no model calls until assigned work. Listing their IDs uses some input tokens. You can choose 0–64 idle workers. That number doesn’t limit how many additional workers can start.

To allow private calls as well, use `gohand --actors 3 --private-lines`. An agent can use `ask_agent` to ask a question in a **new, separately metered conversation** based on an active agent’s latest model input. The caller gets the answer. The original conversation keeps running and doesn’t receive a copy. Use `send_message` instead to update that conversation. Private describes routing, not confidentiality: the branch has the same tools, permissions and files, and its transcript is saved locally.

**Jobs can keep editing files after a reply.** The model can cancel its own jobs or wait for an event. A result alone doesn’t start another model turn. Closing the session stops work, and `-p` waits for it to finish before a successful exit. With `-p`, check stderr for job output, or use `--json` and read the `result` field of each `job_end` event. Private calls are off by default. You can [save both subagent preferences](configuration.md#configure-subagents).

## Choose a model and effort

Use `/auth` to add or remove credentials. In the shell, `gohand auth` lists them, `gohand auth openai` saves an OpenAI key, and `gohand auth forget openai` removes the saved key. Replace `openai` with `chatgpt` or `openrouter` for those services. Credentials are shared across sessions.

- Run `gohand status` to check your sign-in. `gohand models` asks the selected service for its model list. `gohand models --sync` updates the local pricing and limits catalog from models.dev instead.
- To use an environment key, set `OPENAI_API_KEY` for GPT or `OPENROUTER_API_KEY` for OpenRouter. Run `gohand --provider openrouter` to select OpenRouter for a new session. Keys in the environment take precedence over saved keys of the same name.
- Use `/model` to choose a wallet and model. `/model codex:gpt-6.1-sol` uses your ChatGPT subscription. `/model openai:gpt-6.1-sol` uses your OpenAI API key. `/model openrouter:anthropic/claude-opus-5.5` uses OpenRouter. A bare model ID keeps the current wallet.
- Your choice takes effect immediately, without confirmation. Switching providers sends the conversation context to the new provider on your next request. Provider-specific reasoning doesn’t carry over.
- Use `/effort` to change reasoning effort. **Alt+<** and **Alt+>** step through the model's available effort levels.
- For a persistent GPT task, start a new OpenAI session with `gohand --persistent`. This selects `gpt-6.3-astra`. Each task has up to 24 hours and can finish earlier. API keys use the hosted clock. ChatGPT uses GoHand's local clock and deadline. Keep the process running. Persistent mode isn't an OpenRouter option.

Changes to wallet, model, effort, and speed apply only to this session, including when you resume it. Starting a new session, including with `/new`, uses the [defaults in your personal settings](configuration.md).

If you use ChatGPT sign-in, GoHand keeps the tool definitions and message labels stable after a successful persistent response. This helps OpenAI reuse cached input when you switch out of persistent mode and back. The clock stays unavailable at other effort levels. The first switch into persistent mode can still miss the cache.

The bottom bar shows reasoning effort next to the model name: **⊘** off, **◔** low, **◑** medium, **◕** high, **●** xhigh, **◉** max, or **∞** persistent. The `/effort` picker shows only the choices your model supports. If you can't adjust the effort, the bar shows no effort icon.

## Change speed

For supported OpenAI models, enter `/speed` and choose **standard**, **fast**, or **ultrafast**. You can also enter `/speed fast` directly. `Alt+;` (semicolon) slows down one step and `Alt+'` (apostrophe) speeds up one step. The keys don't wrap around. Change speed between turns. Your reasoning effort stays the same.

The bottom bar shows **⚡** for Fast, **🚀** for Ultrafast, and no icon for Standard. Enter `/speed standard` to return to standard processing. Changing speed affects only this session. GoHand restores its speed when you resume it. To override the speed at startup, use `gohand --speed fast` or `gohand --resume ID --speed standard`.

Faster speeds cost more. The picker only lists speeds supported by the model. Availability also depends on your account. The badge shows the requested speed. If OpenAI reports a different service tier, GoHand uses that tier for its [API price estimate](https://developers.openai.com/api/docs/pricing). ChatGPT plan usage can differ from API prices.

## Check cache reuse and response time

Enter `/usage` or `/session` to see the last model response below your session totals. For example, `30,000 of 40,000 input tokens cached (75.0%)` means the provider reused three quarters of that response's input. **Cache not reported** means the provider didn't give a usable count. It's different from a measured 0%. If any call lacks a cache count, GoHand shows **cache total unknown** for the session.

**TTFT** (time to first token) measures how long GoHand waits to receive the first chunk of nonblank response text. A chunk can contain several tokens. If the provider sends all the text at once, TTFT reflects when that reply arrives. **TTFP** (time to first preview) measures how long GoHand waits for the first tool preview. **Total** ends when the model finishes its response. Times start when GoHand submits the model request, include retries, and exclude tool execution. One task can use several model responses. A summary made by `/compact` counts toward your session totals but doesn't replace the last response.

The bottom bar shows `◉ 70%/272k · ⚡ 1.42s · ♻ 96.9%` when there's room. The icons show context usage (◉), TTFT (⚡), and the percentage of input tokens served from cache (♻). For tool-only responses, you’ll see TTFP (⚒) instead of TTFT.

## Change the context window

Enter `/window 500000` between turns to set GoHand’s local context budget to 500,000 tokens. This changes when GoHand summarizes older messages, not the model’s actual capacity.

If you [configure presets](configuration.md#set-a-budget-for-one-access-method), enter `/window` to choose one. Press `Alt+-` (minus) to go down one step or `Alt+=` (equals) to go up.

In the bottom bar, `70%/272k` means you’ve used 70% of a 272,000-token window. A size that is a whole multiple of 1,000 shows in thousands (`272k`) or millions (`1.05m`); otherwise, a whole multiple of 1,024 shows in binary thousands (`128k`) or millions (`1m`); any other size shows its exact count. Enter `/usage` for token counts.

A larger window doesn't raise your account's input limit or restore messages already summarized. [Longer requests can cost more](https://developers.openai.com/api/docs/pricing).

**Switch to a smaller window.** Enter a smaller token count or choose a smaller preset. GoHand checks the estimated conversation size plus space for the reply (16,384 tokens by default). For example, 490K tokens plus that reserve won't fit in 500K. GoHand keeps the larger window without dropping messages or calling the model. To make room, enter `/trim` while the larger window is active to shorten long older tool results without spending model tokens, or `/compact` to summarize them with the model, then try again.

**Resume a session.** `gohand --resume ID` restores the session's saved window, even if your preference for new sessions has changed. `/window` and the shortcuts also save your choice for new sessions with that model and access method. To set the window for just one session, use `gohand --model gpt-6.3-astra --window 500000` or `gohand --resume ID --window 872000`.

## Inspect agent activity

GoHand groups consecutive calls to the same tool. Silent follow-up checks stay hidden until you expand the conversation. A wait for input can end when a message or background job arrives. Errors stay visible. Press **Ctrl+O** to see individual calls, arguments, and results in order. Press it again to return to the summaries.

## Refer to an idea or quote a paragraph

An ID in the margin identifies an idea in this conversation. Type `@` followed by an ID or a word from a paragraph to find a topic alongside files. Select `@A00` to discuss the first idea. Type `@A00/` to see its revisions. The ID stays the same across revisions. IDs are case-insensitive. They run from `A00` through `Z99`, then continue at `A0A`, skipping used IDs. After 33,696 ideas, new paragraphs use ordinary quoting instead.

To refer to the exact wording, wait for the reply to finish and double-click the highlighted paragraph. GoHand inserts the reference at your cursor, for example `@A00/v2` for the second occurrence. If the paragraph has no ID, GoHand quotes its text above your draft instead. Drag to copy text as usual.

Clear any shell or slash command before quoting. Lines beginning with `> ` are literal: GoHand won’t expand paste markers or attach images from them.

## Recover an earlier detail

After `/trim` or `/compact`, ask GoHand to find a detail in the original conversation. For example, “Search this session for `retry_limit` and tell me what value the first test run used.”

GoHand can use `session_search` to find text in recorded messages, shared context, tool calls, and results. It searches only the current conversation and skips turns you rewound. Editing `/context` changes what the model sees next, but doesn't remove the original text from search.

## Resume, branch, or rewind

Run `gohand` to start a new conversation. To return to a saved conversation, run the `gohand --resume ID` command printed when you quit. Enter `/session` (also `/status`) before you quit to see the resume command, session title, start time, model, working directory, and where GoHand saves the session.

| To | Run |
| --- | --- |
| Find session IDs in this folder | `gohand sessions` |
| Find session IDs across folders | `gohand sessions --all` |
| Resume a conversation | `gohand --resume ID` |
| Continue a copy | `gohand --resume ID --fork` |
| Export a conversation | `gohand sessions export ID -o notes.md` |
| Check recorded model requests | `gohand trace ID --verify` |

Replace `ID` with a session ID or unique prefix. Forking copies the conversation, **not** the project files. Both sessions work in the same folder.

To rewind the conversation, press **Esc** twice with an empty input, select a message, and choose **Rewind conversation**. Rewinding leaves files and charges unchanged.

GoHand stores sessions in `~/.gohand/sessions/ID/`. Set `GOHAND_HOME` to change the directory that holds your settings and sessions. Commands the model runs can use `GOHAND_SESSION` to find the current session folder.

- `session.jsonl` is append-only. It records the conversation, tool calls, results, and usage. A rewind adds a boundary instead of deleting old entries.
- `metadata.json` is a local index. GoHand builds it from `session.jsonl` and updates it as the conversation grows. The first time you open an older session or check usage, indexing large logs can take a few seconds. You can delete the index without losing history.
- `transcript.json` is the model's editable context. `/context` opens it in your editor. Keep the `{"items": [...]}` structure. `/compact` uses the model to summarize earlier context; `/trim` instead shortens long older tool results locally. Neither operation rewrites the conversation you see on resume or export.

Editing context isn't a way to erase sensitive information. History, traces, and recovery files can still contain it.

## Record model requests for debugging

Request tracing is **off by default**. Traces can include earlier messages, images, and tool output. GoHand saves new request data in the session’s `traces` folder and can still read older traces embedded in `session.jsonl`. When backing up or moving a session, copy the entire folder, including `traces` and `image-blobs`.

1. Set `debug.trace_requests` to `true` in `~/.gohand/config.json` and restart GoHand. The setting applies to new and resumed sessions, including scripts and editor connections.
2. Reproduce the issue. Run `gohand trace ID` to list recorded requests or `gohand trace ID --verify` to check that GoHand can reconstruct them.
3. Set `debug.trace_requests` to `false` or remove the setting and restart GoHand. You can still inspect existing traces. Turning tracing off doesn't shrink old logs.

## Run a task in a script

```sh
gohand -p "Summarize the changes in this folder"
printf '%s\n' 'List the test commands' | gohand -p -
gohand --json --resume ID -p "Which of those tests cover the CLI?"
```

In the last example, replace `ID` with the session ID from the previous command. Plain output sends the answer to standard output and activity to standard error. `--json` emits one event per line, ending with a `result` containing the status and summary. A headless run doesn't prompt for folder trust. Start `gohand` interactively in the folder first if you want to enable its instructions.

## Connect Pi MCP servers

GoHand reads Pi's `mcp.json` from `PI_CODING_AGENT_DIR` if set. Otherwise, it checks `~/.pi/agent` and the `pi` folder under `XDG_CONFIG_HOME` (normally `~/.config/pi`). You can also use `~/.gohand/mcp.json`. A trusted project can override entries in `.pi/mcp.json` or `.gohand/mcp.json`.

For example, if you have a local server named `my-docs-server` on your `PATH`, use:

```json
{
  "mcpServers": {
    "docs": {"type": "stdio", "command": "my-docs-server", "args": []}
  }
}
```

For Streamable HTTP, use `"type": "http"` with `"url"` instead of `"command"` and `"args"`. Only use configurations you trust: server commands and `!` values in headers or environment settings can execute shell commands.

1. Run `gohand mcp list` to check the names without starting servers.
2. Run `gohand mcp tools docs` to connect and list tools. Substitute your server's name.
3. Start a new session to tell the model about the servers. The model reaches them through `gohand mcp` in Bash.
