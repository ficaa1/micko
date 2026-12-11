# Keybindings

Press `?` in micko for the same list on screen. Keys are case-sensitive:
`T` is shift+t.

| View | Keys |
| --- | --- |
| Navigation | `j`/`k` or arrows; `pgup`/`pgdn`; `gg`/`G` or `home`/`end` |
| Workflow list | `enter` open, `T` timeline, `X` explain, `E` events, `l` logs, `/` filter, `s` sort, `p` phase, `r` refresh, `n` namespace, `0` all namespaces, `space` mark, `W` watch for notifications, `a` actions, `w` wide columns, `esc` clear marks then filter |
| Cron workflows, templates, archive | `enter` its workflows, `i` info panel, `v` hide or reveal values, `/` search, `s` sort, `n` namespace, `0` all namespaces, `F` manifest |
| Detail | `tab`/`shift+tab` switch Summary, Nodes, Timeline, Explain, Events and Resource; `1`–`9` jump to a section; `T`, `X`, `E` jump; `r` refresh; `a` actions; `v` reveal values |
| Nodes and Timeline | `enter`/`l` logs, `space` fold, `left`/`right` fold/unfold, `i` node info, `/` find, `n`/`N` matches, `h` skipped nodes, `s` sort, `p` phase |
| Explain | `y` copy the report, `l` open failing pod's log, `n`/`N` pick failure |
| Events | `s` warnings first, `/` filter, `y` copy, `r` restart the stream |
| Logs | `f` follow, `G` newest, `space` pause, `c` container, `/` search, `n`/`N` matches, `&` only matching, `w` wrap, `L` labels, `ctrl+t` show/hide server timestamps, `\|` pipe |
| Actions | `↑`/`↓` or `j`/`k` choose, `enter` select/confirm, `esc`/`c` cancel; quick-keys: `r` resume, `z` suspend, `R` retry, `b` resubmit, `s` stop, `t` terminate, `d` delete |
| Profile picker | `/` filter, `enter` finish filtering, `e` edit or rename, `d` toggle default, `x` delete with confirmation, `g` global settings, `enter` connect, `+ new profile` open setup |
| Profile and settings editors | Arrows or `j`/`k` move, `enter` edit or cycle, cosmetic settings apply & save live, `esc` save & back (second `esc` discards on error) |
| Profile setup | `enter` choose, `esc` back a step, `t` trust a self-signed certificate, `c` give a CA file |
| Anywhere | `:` palette, `P` profile, `ctrl+l` sign in with SSO, `F`/`ctrl+f` full screen, `y` copy, `o` open in Argo UI, `?` help (`j`/`k` scroll it), `esc` back, `q` quit outside text entry, `ctrl+c` quit |

## Palette commands

`:` opens the command palette on every screen. Use `↑`/`↓` to move the highlight.
`tab` fills in the highlighted suggestion. `enter` runs the highlighted
command or uses the highlighted name. After `ns` or `profile`, a space lists
names. With no name typed or chosen with the arrows, `enter` opens the
picker. `ctrl+p`/`ctrl+n` step through earlier commands.

| Command | Does |
| --- | --- |
| `workflows`, `wf` | Show the workflow list |
| `cronworkflows`, `cwf`, `cron` | Show the cron workflow list |
| `workflowtemplates`, `wftmpl`, `tmpl` | Show the workflow template list |
| `clusterworkflowtemplates`, `cwftmpl` | Show the cluster workflow template list |
| `archived`, `aw` | Show the archived workflow list |
| `ns [namespace]` | Switch namespace; with no name, open the namespace picker |
| `all` | Toggle the all-namespaces view |
| `profile [name]`, `ctx [name]` | Switch profile; with no name, open the profile picker |
| `settings`, `config` | Edit global micko settings |
| `login` | Sign in to the active profile with SSO |
| `mascot` | Move Mićko: perch, floor, off |
| `help` | Show every key |
| `quit`, `q` | Quit |

## Filter queries

`/` on a list filters it as you type. Terms separated by spaces must all
match; see [Filtering](usage.md#filtering) for the full query language.

On template and cron lists and their info panels, `a` or `:actions` opens
the action menu. `↑`/`↓` or `j`/`k` and `enter` pick an action, or use the
quick-keys: `s` submits a template or runs cron now; `z` suspends cron
and `r` resumes cron. `y` confirms; `enter` or `esc` cancels. Submission
parameters use `↑`/`↓`, `e`, `enter` to keep, and `esc` to discard an edit.
