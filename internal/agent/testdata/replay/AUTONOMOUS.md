# Do agent tools change how GoHand solves these tasks?

**The model worked alone in all six attempts that offered delegation.** It made no `spawn_agent` calls and started no workers. All 123 tool calls across both arms were Bash calls. Neither arm used `parallel`. These trials tell us what the model chose on three small tasks, not whether parallel workers would have helped.

## Matched results, December 21, 2026

We replayed each [historical request](tasks.json) twice with both tool sets, alternating which went first per task. The prompt, reconstructed history, acceptance tests and limits were identical within each pair. The benchmark neither assigned workers nor requested a review. All 135 model calls used `gpt-6.3-astra`, medium effort, standard speed and ChatGPT sign-in.

| Tools available | Passed | Model calls | Median elapsed | Total elapsed | Input tokens | Uncached input | Output tokens |
|---|---:|---:|---:|---:|---:|---:|---:|
| Bash and `parallel` | 4/6 | 68 | 128.3 s | 593.2 s | 928,267 | 107,449 | 15,672 |
| Same plus unified agents | 5/6 | 67 | 113.5 s | 603.6 s | 991,368 | 117,312 | 15,627 |

**The lower group median was not a consistent speedup.** With agents available, the model finished sooner in two of six matched pairs and later in four. The median within-pair change was **+4.0 seconds** (unified minus single). The one additional passing patch took 17.6 seconds longer than its counterpart. Parent reply and end of work coincided in all 12 attempts.

All attempts finished within the limits and passed their focused visible tests. Both arms passed the timing label and Ctrl-G tasks twice. Only one of the four table patches passed `TestMarkdownTableClippedBorderFallback`, which checks the stacked layout at 23 columns. That unified attempt used no workers. The original code failed and the reference fix passed the held-back checks for every task.

The [fixed-assignment pilot](PILOT.md) used the same historical checks, but different instructions. This time the prompts spelled out the Ctrl-G display and narrow table requirements. The limit went from 12 to 24 model steps per turn and from three to five minutes per attempt. The earlier team runs also required a sequential review. Differences between pilots cannot isolate the effect of the runtime.

## Separate live protocol check

In a [two-turn test](../../worker_live_test.go), the parent and one fresh worker each used `parallel`. The parent replied while the worker was still running. Only then did the controller create the file that let the worker finish. The parent received its report and used `send_message` and `wait_agent` on the same ID. The worker wrote its previous answer into a file without being told the answer again. All five files matched. This check required delegation and used 10 model calls, excluded from the results above.

[Regenerate the reports](README.md#inspect-the-saved-pilot-without-using-quota) from the [12 saved trial records](autonomous.jsonl). The records include relative filenames, grades, timings and usage, not model text or command arguments.
