# Output triggers

Open **Settings → Terminal → Completion & automation → Output triggers → Manage** to add, edit, enable,
disable or delete rules. Each rule matches a regular expression against received
terminal output and performs the selected **Action**. Enabled rules run
automatically. Rules start disabled. New Send Text rules start with **Only once
per session** and **Send Enter after text** selected. New Run Command rules also
default to once per session. Other action types default to repeated matching.

The editor offers the following actions. The parameter label and available
options follow the selected action. Parameters are encrypted in the vault.
Actions without a parameter can run without reading the vault.

| Action | Parameter and effect |
| --- | --- |
| Send Text | Type text into this session, with an optional final Enter. |
| Post Notification | Show a system notification with the expanded parameter. The notification preference and rate limit apply. |
| Show Alert | Show the parameter in a scrollable alert dialog. Existing dialogs are allowed to finish first. |
| Ring Bell | Play the system sound, following the terminal bell preference and rate limit. No parameter. |
| Set Title | Set a transient session/tab title. Manually named tabs retain their names. |
| Highlight Text | Change the foreground/background of the regex match. |
| Highlight Line | Change the foreground/background of the whole logical line. |
| Make Hyperlink | Associate the matching text with an absolute URL, up to 2048 bytes. |
| Inject Data | Feed text or terminal control sequences into the display as received output. This sends no remote input and does not recursively fire output triggers. |
| Run Command (local) | Run a background shell command on this computer, including when the session is SSH. Output is discarded. Running commands are canceled when the window closes. |
| Report Directory | Report an absolute working directory to the session and file panel, without executing `cd`. |
| Stop Processing Triggers | Immediately skip rules below this one for the matching line. No parameter, delay or once-per-session setting. |

Drag rules by their handles in the manager to change evaluation order. Order is
saved and restored. A stop rule affects subsequent rules for the current text.
Actions already matched earlier remain valid.

Color parameters accept `#rgb`, `#rrggbb`, or a pair such as
`{#ffffff,#cc0000}` for foreground and background. Either side of a pair can be
empty to leave it unchanged. A single color changes the foreground for
Highlight Text and the background for Highlight Line. Styling and hyperlinks
apply to the retained matching cells. They follow scrolling and reflow, and
are discarded if the matched text was overwritten or evicted before a delayed
action runs. Existing rules created before action selection continue as Send Text.

For the login workflow in [#2591](https://github.com/t8y2/motty/issues/2591), use
`^Last login:` as the output pattern, select the host or group in **Scope**, and
enter the following text.

```sh
cd /data/logs/recsys/$(ls /data/logs/recsys | grep -E 202[0-9]{5}$ | tail -1)
ll -tr
```

Enable the rule and keep **Only once per session** selected. Set the delay to
`1000` milliseconds if the remote shell needs time to finish its startup output.
The next matching login banner sends both lines and a final Enter. A new shell,
including a reconnect or another tab, gets its own trigger state.

Patterns use Go's RE2 syntax. Each hard-ended logical line is evaluated after
terminal escape sequences have been interpreted. Screen-width wrapping is joined,
so changing the window width does not split a pattern. A newline or cursor-moving
escape sequence evaluates the line before it moves out of view. Output arriving
in separate network reads is handled as one line. Written trailing spaces are
preserved. The alternate screen, local status messages and input prediction do
not fire triggers. Remote echoes are received output and can match a rule.

Select **Match partial lines immediately** for prompts such as `Password: $`
that have no following newline. An Instant rule fires at most once per logical
line, even when later output extends that line. Other rules send once for each
regex match in a completed line. **Only once per session** limits either kind to
one match for that rule in the live shell. Scope accepts comma-separated host
labels and group names, compared without case sensitivity. An empty scope applies
to all hosts.

The parameter accepts actual multiple lines and iTerm2-style escapes.

| Parameter | Sent value |
| --- | --- |
| `\0` | The complete regex match |
| `\1` through `\9` | The corresponding capture group, or empty if unmatched |
| `\a` | BEL |
| `\b` | Backspace |
| `\e` | Escape |
| `\n` | LF |
| `\r` | CR / Enter |
| `\t` | Tab |
| `\xNN` | A hexadecimal byte |
| `\\` | A literal backslash |

For Send Text, actual line breaks in the editor send CR, as typing Enter would.
Other action parameters keep literal line breaks. Capture values
are inserted literally, without interpreting their contents as another set of
escapes. For example, the pattern `^Connect (\w+):` and parameter `ssh \1\r`
send `ssh app` followed by Enter when the session prints `Connect app:`.
Turn off the separate Enter option when the parameter already ends in `\r`.

Text is encrypted in the vault. The rule settings contain its name, pattern, action and
options. Send Text uses the session's input encoding and stays out of workspace
broadcast and typed-input recording. Actions with parameters require an available, unlocked vault.
Delayed actions are discarded when a session ends, enters the alternate screen,
starts a file transfer, or the application locks. Editing, disabling or deleting
a rule also invalidates its previously queued sends.

Use **Import .it2triggers** to read iTerm2 JSON files containing supported action types.
A file can contain one rule object or an array. **Run Command (local)**,
**Send Text** and **Inject Data** always import disabled, even when exported
from Motty. Open each rule in the manager to review its pattern, scope and
parameter before enabling it. Other actions retain their enabled state.
All imported rules retain their Instant option. Unsupported actions, event match types, Job
filters, invalid action parameters, and patterns that RE2 cannot compile are
skipped and counted in the result. Select rules in the manager and choose **Export selected triggers** to
write an `.it2triggers` file. The file includes plaintext parameters. Extra
`motty_*` fields preserve scope, delay, once-only behavior, the original editor
text and the Enter option when imported back into Motty.

This implements the regular-expression workflow with the twelve actions above.
Event triggers, Job filtering, Python API calls, coprocesses, workgroups, marks,
annotations, profile setting changes and other iTerm2 actions are not implemented.
ICU-only regex features and trigger URLs are also outside this feature.
Matching uses rendered text, so BEL and NUL controls are omitted. Up to 32 rules are supported. Patterns and saved text each have a
4096-byte limit, matching is bounded to a retained logical line of 16 KiB, and
each shell queues up to 64 pending actions. Further matches are dropped while the
queue is full. Action delays range from 0 to 60000 milliseconds.

Up to four local trigger commands run at once per window. Additional command
actions fail with a status message while all slots are occupied. Alert dialogs
queue up to sixteen pending messages. System notifications and bells honor their
existing settings and frequency limits.
