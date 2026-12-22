# Using micko

How to connect micko to a cluster and what each part of it does. Every key is
listed in [keybindings](keybindings.md); every config key is in
[the example config](micko.config.example.yaml).

micko requires a terminal of at least 60 columns × 12 rows.

## Connect

With no profiles, `micko` opens setup; `P` then `+ new profile` opens it
later. It lists your kube contexts (the current one marked), the Argo Server
services in the one you pick, and the namespace to watch, which defaults to
the server's own. It then starts the port-forward and makes one request:

- the server answers without a token: the profile uses `authMode: server`;
- if credentials are required, choose `token`, `kube` or `sso`. For SSO, enter
  the browser address of Argo and sign in after saving the profile.
- its certificate is self-signed: `t` trusts it for this profile
  (`insecureSkipTLSVerify: true`), `c` takes a CA file instead.

Name the profile (it defaults to the context's name) and enter saves it to the
config file, keeping the rest of the file and its comments, and connects.
Setup needs `kubectl` on PATH and never asks for a token itself.

To write a profile by hand, copy [the example config](micko.config.example.yaml)
to `~/.config/micko/config.yaml` and edit it. One profile per cluster:

```yaml
currentProfile: dev
profiles:
  dev:
    kubeContext: my-cluster
    service: argo-workflows-server
    serviceNamespace: argo
    remotePort: 2746
    server: http://127.0.0.1:2746
    namespace: workflows
    tokenEnv: MICKO_TOKEN
```

Run `micko` to connect to `currentProfile` (or open the picker when multiple
profiles have no `currentProfile`), or `micko --profile dev` to choose a
profile explicitly. `P` switches profile at any time; a switch is a full
reconnection.

If startup takes more than 150 ms, the wordmark animates until the workflow
list is loaded or an error occurs.

With `kubeContext` and `service` set, micko runs `kubectl port-forward` for
you on a free loopback port and closes it on exit; it needs `kubectl` on PATH
and access through that context. The profile's `server` then supplies only
the scheme and path prefix. For an endpoint you can already reach, leave out
`kubeContext`, `service`, `serviceNamespace` and `remotePort`, and `server` is
used as it is. Direct connections with kube authentication can keep `kubeContext`.

micko reads `$XDG_CONFIG_HOME/micko/config.yaml`, then
`~/.config/micko/config.yaml`, then the OS user config directory, and uses the
first that exists; `--config PATH` names one. Setup saves to that file.

### Authentication and TLS

Choose the profile's `authMode` to match how Argo authenticates requests.

| Mode | Credential |
| --- | --- |
| `server` | Argo authenticates requests itself. micko sends no bearer header. |
| `token` (default) | Set exactly one of `tokenEnv` or an absolute `tokenFile`. micko reads it on each request and accepts a token with or without the `Bearer` prefix. |
| `kube` | For Argo client auth, use the kubeconfig user's token, token file or non-interactive v1/v1beta1 ExecCredential plugin. Set `kubeContext` to select a context, or omit it on direct connections to use kubectl's current context. |
| `sso` | For Argo SSO, sign in with a named profile using the browser flow below. |

`--auth-mode` overrides the profile's mode. Only `token` accepts `tokenEnv` or
`tokenFile`. Kube credentials are cached per connection. Expiring tokens refresh
before expiry. A 401 discards the rejected token, and a read retries once if
the refreshed credential changes. Mutating requests are sent once. Press `r`
if polling has stopped after a kube authentication error.

#### Sign in with SSO

1. Set the profile’s `webURL` to the Argo UI's address,
   including any path prefix. A non-loopback HTTPS `server` also works as the
   browser address when `webURL` is omitted.
2. Run `micko login [PROFILE]`, or press `Ctrl+L` or type `:login` in the TUI
   to open the browser. The CLI uses `currentProfile` when you
   omit the profile name, and accepts `--profile NAME` as an alternative
   to a positional name. Use `--config PATH` to select the config file and
   `--no-browser` to open the printed URL yourself. In the TUI login view,
   `ctrl+o` reopens the browser and `ctrl+y` copies the URL.
3. After sign-in, click **Copy to clipboard** on Argo's `/userinfo` page.
   When the prompt says **Watching the clipboard**, micko saves the token
   automatically and the TUI refreshes the current view.

For up to three minutes, micko checks the local clipboard for a new Argo
export matching the profile's browser address, including its port and path
prefix. It uses `pbpaste` on macOS, PowerShell on Windows, and `wl-paste`
(Wayland), `xclip` or `xsel` (X11) on Linux. Set `MICKO_NO_CLIPBOARD=1` to
disable these reads. SSH sessions skip them automatically, as does
`micko login` when you pipe in a token. In the interactive TUI, `Ctrl+L`
can still check the clipboard when standard input is redirected.

If sign-in doesn't finish, paste the whole block or the token into micko
and press Enter. This can happen on macOS and Linux if the same block was
already on the clipboard. Typing, pasting or cancelling stops the check.
Terminal input stays hidden. The copied token remains on your clipboard.

If the profile used another authentication mode, micko saves `authMode: sso`
and removes its `tokenEnv` and `tokenFile` settings.

micko stores the token in a private file under `$XDG_CACHE_HOME/micko/tokens`
(default `~/.cache/micko/tokens`). The filename is keyed to the profile and
its endpoints. Requests read this file each time. If the SSO token expires,
press `Ctrl+L` or run `:login` to sign in and refresh the current view. After a
CLI login, press `r` in a running SSO session if a 401 paused polling. If the
CLI changed that session’s authentication mode, reconnect to use the new settings.

HTTPS verifies certificates; `caFile` or `--ca-file` selects a PEM CA bundle, and
`insecureSkipTLSVerify: true` (or `--insecure-skip-tls-verify`) turns verification
off. Plain HTTP is allowed when configured, and redirects are rejected. Never
put a literal token in a command line or a committed config.

#### Kubernetes read fallback

If Argo denies a read that your Kubernetes user can perform, you can
choose a fallback context for that SSO profile. It starts off.

1. Press `P`, select the profile, and press `e`.
2. Move to `fallbackKubeContext` under `authMode` and press Enter.
3. Type to filter the list. Use ↑/↓ to select a context for **the same
   cluster** and press Enter. You can also paste a name or choose `(off)`.
4. Press Esc to save the profile. Esc inside the context list cancels the choice.

You can also set the context in your config file.

```yaml
profiles:
  prod:
    server: https://argo.example.com
    namespace: workflows
    authMode: sso
    fallbackKubeContext: my-personal-context
```

The fallback uses that exact context, independently of the current
context and the profile's port-forward `kubeContext`. Switching profiles
switches the fallback too. Clear `fallbackKubeContext` to turn it off.

micko asks Argo first. On HTTP 401 or 403, or an equivalent denial before
a stream delivers data, it uses `kubectl` to read directly from Kubernetes.
Your Kubernetes permissions determine which reads succeed. Look for the
context in the header when a view uses Kubernetes, or in the log pane's title
when Kubernetes delivers log lines.

| View | Kubernetes access used |
| --- | --- |
| Workflows, details and watched runs | `list`, `get` or `watch` on `workflows.argoproj.io` |
| Logs and Explain | `get` on `pods` for one pod or `list` on `pods` for a workflow, plus `get` on `pods/log` |
| Events and Explain | `watch` on `events` |
| Cron workflows and templates | `list` on `cronworkflows`, `workflowtemplates` or `clusterworkflowtemplates` in the `argoproj.io` group |
| Namespace picker | `list` on `namespaces` |

micko checks each pod's workflow owner and UID. You can follow the whole
workflow, including pods that start later. It streams up to five pods
continuously and checks the rest for new lines every five seconds, in
batches. Open a single pod for continuous updates from that pod. If a
pod disappears, the other pods keep streaming. Kubernetes cannot recover
deleted pods, the Argo archive, or node data stored only in Argo's database.

Actions, including their identity checks and read-back, always use Argo
with SSO. A missing login, an empty response or a connection failure does
not trigger fallback. A 401 can also mean your SSO token expired. Press
`Ctrl+L` to sign in again even if Kubernetes reads still work.

## Features

### The workflow list

Every run in the namespace, refreshed every five seconds. The phase is a
glyph, a word and a colour, so it reads without colour too. Suspended
workflows sort first and their waiting nodes are marked `AWAITING RESUME`.
`enter` opens a run; `T`, `X` and `E` open it straight on its timeline,
explanation or events, and `l` on its logs.

`w` adds wide columns: PROGRESS (the server's done/total pod count, with a
bar), STARTED and FINISHED in local time, TEMPLATE, CRON and LABELS. As the
pane narrows they drop in the order LABELS, CRON, FINISHED, MESSAGE,
TEMPLATE, STARTED, PROGRESS. A pane of 120 columns or more shows PROGRESS
without `w`.

### Filtering

`/` filters as you type, with a small query language. A plain word matches
names:

| Query | Matches |
| --- | --- |
| `etl report` | names containing `etl` and `report` (every term must match) |
| `etl\|report` | names containing either |
| `!etl` | names not containing `etl`; `!a\|b` is "not a, or b" |
| `/^demo-.*-\d+$/` | names matching a Go regular expression, case-insensitive |
| `~ddp` | names containing `d`, `d`, `p` in that order (fuzzy) |
| `phase=failed`, `phase!=succeeded` | the phase; `running` includes `suspended` |
| `age<2h`, `age>1d` | time since it started, or was created if it has not |
| `dur>10m` | run time; a running workflow counts until now |
| `label:team=data`, `label:team`, `label:!team` | a label's value, presence or absence |
| `param:layers=infra` | parameter `layers` contains `infra`, case-insensitive |
| `param:layers~mntinf`, `param:~mon` | a fuzzy match on one parameter's value, or on any parameter's |
| `param:layers` | has parameter `layers` |
| `tmpl=nightly` | started from this WorkflowTemplate or ClusterWorkflowTemplate |
| `cron=etl-hourly` | started by this CronWorkflow |

Durations combine `s`, `m`, `h` and `d`, as in `1d12h`. A term that does not
parse shows its error in the toolbar and keeps the previous filter; `esc`
cancels the edit. The toolbar shows the filter as it was read, such as
`phase=Failed & age<2h`. `p` cycles a phase filter. Filtering and sorting run
on the collected snapshot, not on the server.

### Nodes

The Nodes tab draws the workflow the way it runs, not the way the controller
records it. Steps sit under their Steps node in order. A DAG lists its tasks
in dependency order with what each waits for (`← extract`). Retry attempts
sit under their Retry node with their exit codes, loop items under their
task group, and the exit handler is a tree of its own.

Above the tree, a progress line gives `done/total` with a bar, the work by
state (`✓ 7  ● 3  ○ 1  ✗ 1`) and the elapsed time against the controller's
estimate (`elapsed 4m12s of ~9m`). As the terminal widens, rows gain the
template, the duration, a timing bar and the message.

`space` folds a subtree, `left` folds or climbs to the parent, `right`
unfolds; earlier retry attempts start folded. `i` opens everything the
workflow says about a node: IDs, template, phase and message, times, pod,
host, exit code, resource usage, inputs and outputs. `/` finds a node by name
and `n`/`N` step through the matches.

### Timeline

`T` draws the run as a Gantt chart. Pods and approval gates are bars coloured
by phase; DAG, Steps and Retry nodes bracket the time their children took.
The axis steps in seconds, minutes, hours or days as the run needs, and a
running workflow ends at a `now` line.

A shaded stretch (`░`) before a bar is time the node waited after what it
depended on had finished: a retry's backoff, or a queue for a free slot.
Nodes marked `◆` follow the dependency chain ending last, also called the
critical path. While the run is active, this chain can change as nodes finish.
The status line shows its node count. Rows share the Nodes tab's order and
folds, `i` opens the same info panel and
`enter` opens the pod's log.

### Explain

Press `X` to open the report. micko applies local rules to workflow data,
pod logs and Kubernetes events. Each finding has a card with a severity
(`✗ ERROR`, `▲ WARNING` or `◇ INFO`), a headline and the evidence. The card
includes a next step when the rule suggests one.

The rules find the node that failed first, not the groups that failed because
of it; the attempts of an exhausted retry and whether they failed the same
way; out-of-memory kills; what exit codes 1, 2, 126, 127, 137, 139 and 143
mean; image pull errors and other reasons a pod never started; deadlines; a
spec the controller rejected; nodes that never ran; the exit handler; a gate
waiting for a person; a run past its estimate; and, for a run that succeeded,
steps that needed a retry.

For each failed pod with a card of its own (the first three failures) it
reads the last 200 lines of the `main` container's log and quotes up to
eight: error lines, whole tracebacks and the line before each. `y` copies the
report as plain text for an incident channel, and `l` opens the failing pod's
full log. With more than one failure, `n`/`N` pick the card `l` opens; the
picked card's rule is drawn heavy (`┃`).

### Logs

Reopening pod or workflow logs shows the saved lines immediately and catches
up with new output. Once micko has read a finished log to the end, opening it
again uses the saved copy. Press `r` to read it from the start.

A workflow's logs mix every pod, so each line starts with the step that wrote
it, coloured per step; `L` hides the labels. `f` follows the tail, `space`
pauses scrolling (collection carries on), `c` picks the container and `w`
wraps long lines. Lines whose level is `ERROR`, `WARN` or similar, in text or
in a JSON `level` or `severity` field, get that word coloured.

`/` searches, `n`/`N` step through matches, and `&` shows only matching lines,
as in `less`. `ctrl+t` shows or hides the server timestamps on retained and
incoming lines without reloading. `|` pipes the retained lines to a command
through `/bin/sh`; `pipeCommand` sets the default (`lnav`). Logs keep at most
10,000 lines or 8 MiB.

### Events

`E` streams the Kubernetes events about the workflow and its pods while the
section is open: `WorkflowRunning`, `WorkflowNodeFailed`, `Scheduled`,
`Pulled`, `BackOff`, `FailedScheduling` and the like, with time, type, reason,
object, count and message. `s` puts warnings first, `/` filters and `y`
copies the table. A dropped stream reconnects with back-off. Kubernetes keeps
events for about an hour by default, and the token needs permission to watch
events in the namespace.

### Command palette

`:` opens the palette on every screen. Commands rank as you type. `tab`
fills in the highlighted suggestion and `enter` accepts it and runs the
command. The palette reports a command word that matches nothing. After
`ns` or `profile`, a space lists names. `ctrl+p`/`ctrl+n` step through
earlier commands.

See [keybindings](keybindings.md#palette-commands) for every command.

### Cron workflows, templates and the archive

`:cron` lists CronWorkflows with their schedules, time zone, suspend state,
active runs, last run and NEXT RUN, which micko computes the way the
controller does, time zones and daylight saving included. `i` opens an info
panel with the next five runs, the policies and history limits, the
controller's conditions and the arguments each run gets.

`:tmpl` and `:cwftmpl` list WorkflowTemplates and ClusterWorkflowTemplates:
entrypoint, template and parameter counts, age and description; `i` lists
every argument and template. On all three, `enter` lists the workflows that
row started, `v` hides or reveals values and `F` shows the manifest.
Press `a` (or `:actions`) on the list or its info panel for actions: choose
with `↑`/`↓` or `j`/`k` and `enter`, or use the quick-keys: `s` submits a
template or runs a cron workflow now; cron also offers `z` suspend and `r`
resume. A cluster template submits into the session namespace shown
in confirmation (change it with `:ns NAME`); other resources submit into
their own namespace, including from an all-namespaces list.

Submission confirmation uses `↑`/`↓`, `e`, `enter` and `esc` to edit parameter
overrides, just like resubmit. Required parameters must be supplied; only
edited values are sent. With values hidden, edits start empty and remain
redacted on screen. Artifact overrides, arbitrary manifests, entrypoint and
service-account overrides are not offered. Running a cron workflow now does
not change its schedule or suspend state, and suspend/resume leave active
runs running. Every action checks the originating resource identity before
sending once. A successful submission opens the new workflow; `UNKNOWN`
stays on screen and must be inspected before trying again. Read-only and
demo modes refuse these actions too.

`:aw` lists the workflow archive, newest first, including runs already gone
from the cluster. `enter` opens one in the detail view; actions apply to live
workflows only, and an archived run's logs are usually gone unless the
workflow set `archiveLogs`.

### Actions

Actions are on and every one asks first. `--read-only` turns them off for a
session and the header says `READ ONLY`. Press `a` on the list or in a run:

| Key | Verb | Applies to |
| --- | --- | --- |
| `r` | resume | a suspended workflow |
| `z` | suspend | a running workflow that is not suspended |
| `R` | retry | a failed or errored workflow |
| `b` | resubmit | a finished workflow |
| `s` | stop | a running workflow; graceful, runs exit handlers |
| `t` | terminate | a running workflow; no exit handlers |
| `d` | delete | any workflow |

`enter` (or `y`) confirms; `esc` or `c` cancels. Terminate and delete use the
same single confirmation with a warning.

Resubmit opened on a loaded workflow lists its parameters. `↑`/`↓` choose
one, `e` edits its value (`enter` keeps the edit, `esc` drops it) and `m`
turns on memoized. While editing, a paste is typed in and `ctrl+backspace`
or `cmd+backspace` clears the value. Only edited parameters are sent; the rest keep their
values. With values hidden, an edit starts empty. From the list, open the
workflow first to edit its parameters. A confirmed resubmit opens the new
workflow.

Before sending, micko reads the workflow again and refuses if its identity
changed or the verb no longer applies. It sends one request and never retries
a write. The outcome is `CONFIRMED` when the end state was observed,
`ACCEPTED` when the server applied it but the end state was not seen within
five seconds, `REFUSED` when nothing was sent, and `UNKNOWN` when it may or may
not have been applied, so inspect the workflow before acting again.

`space` marks rows (`◆`); marks survive refreshes, sorting and filtering.
With marks, `a` acts on all of them: the menu counts how many each verb
applies to, and the requests go one at a time, each checked on its own.
`esc` stops the run after the request in flight. The result lists every
outcome until you close it.

Every write attempt, refused ones included, adds one JSON line to
`~/.local/state/micko/actions.jsonl` (under `$XDG_STATE_HOME` when set):
time, profile, server, resource kind, namespace, name, UID, verb, outcome and
error. Resource submissions also record the destination namespace, without
parameter values; server errors for these actions are summarized to avoid
recording echoed input. Set
`journal: false` to turn it off. A journal that cannot be written never
blocks an action.

### Namespaces and profiles

`n` opens the namespace picker: configured `namespaces`, the ones micko
discovers, or a name you type. `0` or `:all` lists every namespace the token
may read, with a NAMESPACE column, and `/` then matches `namespace/name`.
`P` opens the profile picker. On startup without `--profile`, micko connects
to `currentProfile` or the sole configured profile automatically, and opens the
picker when multiple profiles have no `currentProfile`. Press `/` to filter by
name and `enter` to finish filtering. A star marks the connected profile and
`(default)` marks the startup default. Press `d` to make the selected profile
the default, or press it again to clear the default. Press `x` to delete a
profile, then `y` to confirm or `n`/`esc` to cancel. Deleting the connected
profile disconnects it and leaves the picker open.

Press `e` to edit a profile, including its name.
Move between settings with `↑` and `↓`. Press `enter` to cycle a choice or
edit text, then `enter` to apply the text. Cosmetic fields (`skin` and
`redactValues`) save and apply immediately without reconnecting; all other
changes save automatically when you press `esc` to leave (reconnecting if the
edited profile is active). If saving fails validation, fix the error or press
`esc` a second time to discard. The last picker row, `+ new profile`, opens
setup.

Press `g` in the picker or run `:settings` (alias `:config`) to edit the
startup default, refresh interval, skin, mascot, journal, value redaction and
notifications. The global editor uses the same keys. Each notification channel
can be toggled independently. Turning them all off silences delivery.
Cosmetic fields (`skin`, `mascot`, `redactValues`) save and apply live as you
cycle them; all other settings save and apply when you press `esc` to leave.
Profile-specific skin and redaction settings and explicit CLI overrides retain
precedence.

`o` opens the workflow in the Argo UI when the profile sets `webURL`. `y`
copies through OSC52, so it depends on your terminal. `F` (or `ctrl+f`) shows
the current view full screen without borders.

### Notifications

`W` on the list watches the selected workflow, or every marked one, and
micko notifies you on each of its phase changes, including a suspend, and
when it is deleted. A watched row shows `◉`; `W` on it again stops watching.
Watches last the session: they carry across namespace switches, where micko
reads the watched workflows itself once per refresh interval, and a profile
switch ends them. Set `notifications.suspended: true` to also hear when any
listed workflow becomes suspended.

The `notifications` section of the config picks how:

| `via` | What it does |
| --- | --- |
| `desktop` | A Notification Center banner (macOS) |
| `bell` | The terminal bell |
| `terminal` | An OSC 9 notification, for terminals and multiplexers that understand it |
| `sound` | A system sound from `/System/Library/Sounds` (macOS) |

The default is `desktop` and `bell` on macOS, `bell` elsewhere. With
[terminal-notifier](https://github.com/julienXX/terminal-notifier) installed
(`brew install terminal-notifier`), banners come from micko, with the
favicon of micko's site as the icon, and a click brings your terminal
forward. micko builds that app
from terminal-notifier on the first notification, at
`~/Library/Application Support/micko/micko.app`, and macOS asks once whether
micko may notify. The click goes to the app micko was started from; set
`activate` to a bundle identifier (`osascript -e 'id of app "Alacritty"'`)
to pick it. Without terminal-notifier, banners come from Script Editor and a
click does nothing.

Under zellij, a bell only marks the tab with `[!]`. To have Alacritty bounce
its Dock icon, use `via: [desktop, terminal]` and set
`host_notification_protocol "bell"` in zellij's `config.kdl`: zellij then
rings Alacritty's bell for each notification, and Alacritty bounces while it
is in the background.

### Skins

micko has two skins of its own, `micko-dark` and `micko-light`. Without a
setting, or with `skin: auto`, it picks one from your terminal's background.
`default` uses your terminal's own 16 colours instead. Thirteen other
truecolor skins are built in: `catppuccin-mocha`, `catppuccin-latte`,
`gruvbox-dark`, `gruvbox-light`, `nord`, `dracula`, `tokyo-night`,
`solarized-dark`, `solarized-light`, `one-dark`, `rose-pine`,
`rose-pine-dawn` and `monokai`.

Set `skin:` globally or per profile to distinguish clusters by colour.
`--skin NAME` overrides both settings and works with `--demo`.
`NO_COLOR` turns every skin into plain text, and colour never carries meaning
on its own.

### Mićko

micko is named after Mićko, my eastern rosella, and he is its mascot. He is
off by default. `--mascot`, `mascot: true` or `:mascot` perches him on top of
the pane, where he blinks, dozes and looks around. `--mascot=floor`,
`mascot: floor` or a second `:mascot` sits him in the pane's bottom corner,
where now and then he hops over to kiss himself in his mirror. He needs a
terminal of 80×40 or larger and costs the pane three rows perched, four on
the floor.

## Flags

| Flag | Purpose |
| --- | --- |
| `--auth-mode server\|token\|kube\|sso` | Override the profile authentication mode |
| `--config PATH` | Select the configuration file |
| `--profile NAME` | Connect to this profile instead of opening the picker |
| `--server URL`, `--namespace NAME` | Override the profile endpoint or workflow namespace |
| `--token-file PATH`, `--ca-file PATH` | Override the credential file or CA bundle |
| `--refresh-interval DURATION` | Poll interval, default `5s`, from `1s` to `10m` |
| `--read-only` | Turn off all write actions |
| `--insecure-skip-tls-verify` | Disable TLS certificate verification |
| `--redact-values` | Start with parameter and output values hidden (`v` toggles for the session) |
| `--skin NAME` | Colour skin, overriding the config file |
| `--mascot`, `--mascot=floor` | Put Mićko on the pane, perched or on the floor |
| `--debug` | Emit sanitized lifecycle diagnostics |
| `--demo` | Run the offline, read-only demo |
| `--version` | Print version and commit, then exit |

`--token-file` cannot be combined with a profile's `tokenEnv`.

## Limits and troubleshooting

- Startup errors name the missing or invalid setting, never a secret.
- A 401 means the token or Argo's auth mode; a 403 means access to the
  namespace. The server's permissions always decide what an action may do.
- When the connection drops, a stale banner keeps the last data on screen
  while micko recovers.
- Large live workflow lists load in pages. The all-namespaces view can take
  longer and use more memory than a single namespace.
- Parameter and output values are shown. Set `redactValues: true` in the
  config or on a profile, or pass `--redact-values`, to hide them until `v`.
  Logs, copied text and pipe output can still contain sensitive data.
- Submission starts from WorkflowTemplates, ClusterWorkflowTemplates and
  CronWorkflows; arbitrary workflow creation and artifact overrides are not offered.
- Argo's action and submission endpoints address resources by name, so a
  same-name replacement between the identity check and write is possible.
- Tested live against Argo Workflows v4.1.2 on macOS arm64, through
  `kubectl port-forward` to an Argo Server in server auth mode without TLS.
  The optional
  [disposable compatibility runner](development.md#disposable-deployment-compatibility)
  exercises direct HTTPS with a private CA and bearer authentication, plus
  managed forwarding. Windows CI covers build, unit tests and HTTP fixture
  journeys; Windows PTY and live clusters remain untested. Log piping needs `/bin/sh`.
