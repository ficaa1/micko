# micko

```text
    .---.                _        _
   ( o o )    _ __ ___  (_)  ___ | | __  ___
  ((  V  ))  | '_ ` _ \ | | / __|| |/ / / _ \
   (     )   | | | | | || || (__ |   < | (_) |
  ~~"~~~"~~  |_| |_| |_||_| \___||_|\_\ \___/
```

A keyboard-first terminal UI for [Argo Workflows](https://argoproj.github.io/workflows/).

![micko: the workflow list, a failed run's timeline and explanation, the filter and the cron list](docs/demo.gif)

## Features

- **Workflow list** with phase, progress and failure messages. Filters support completion and history. Use a query like `phase=failed param:env=prod` to match workflow fields and parameters.
- **Timeline** of each run as a Gantt chart, with the critical path marked
- **Explain** builds a local failure report from workflow data, pod logs and Kubernetes events.
- **Node tree** with retry attempts grouped under their Retry node and DAG tasks listed in dependency order. The exit handler has a separate tree.
- **Logs** are labelled by step and support search, filtering and piping. The **Events** view streams Kubernetes events.
- **Actions** require confirmation. Resume, suspend, retry, stop, terminate or delete a selected run or a group of marked runs. You can override parameters when resubmitting a run, submitting a template or starting a CronWorkflow immediately. You can also suspend or resume a CronWorkflow schedule.
- **Notifications**: `W` watches runs and tells you when their phase changes, by desktop banner, terminal bell, terminal notification or sound
- **Cron workflows, templates and the archive**, with next-run times computed locally
- **Profiles** per cluster, set up in the app, with managed `kubectl port-forward`
- **15 colour skins**, and my bird Mićko, as an optional mascot. He won't be offended if you don't turn it on :)

## Install

```sh
brew install ficaa1/tap/micko
```

With [mise](https://mise.jdx.dev):

```sh
mise use -g github:ficaa1/micko
```

Or `go install github.com/ficaa1/micko/cmd/micko@latest`, or download a binary
from [the releases page](https://github.com/ficaa1/micko/releases).

With [Nix](https://nixos.org/download/) and flakes enabled:

```sh
nix profile install github:ficaa1/micko/stable
```

Nix: Linux x86_64/ARM64 and macOS ARM64; Intel macOS is not supported.

## Quick start

Run `micko`. With no profiles it opens setup: pick a kube context, the Argo
Server found in it and a namespace, and micko forwards to the server and
checks it. If it needs credentials, choose a token source, kubeconfig or
browser SSO. For a self-signed certificate, `t` trusts it or `c` takes a CA
file. Name the profile, and `enter` saves it to `~/.config/micko/config.yaml`
and connects. Setup needs `kubectl` on your PATH.

Press `P` to manage profiles. Use `/` to filter, `e` to edit or rename, `d` to
set or clear the startup default, and `x` then `y` to delete. Choose
`+ new profile` to run setup again. Press `g` in the picker or run `:settings`
(alias `:config`) to edit global settings. Cosmetic changes (`skin`, `mascot`,
`redactValues`) apply and save immediately; other changes save on `esc`.

To write profiles by hand:

**Through `kubectl port-forward`**, when the Argo Server is not exposed.
micko starts the forward itself on a free local port, using your kubeconfig,
and closes it on exit:

```yaml
profiles:
  dev:
    kubeContext: my-cluster          # the kubeconfig context to use
    service: argo-workflows-server   # the Argo Server's Service...
    serviceNamespace: argo           # ...in this namespace
    remotePort: 2746                 # ...on this port
    server: https://127.0.0.1:2746   # https or http, matching the Argo Server;
                                     # micko swaps in the forwarded host and port
    namespace: workflows             # where your workflows run
    tokenEnv: MICKO_TOKEN            # the environment variable holding your Argo token
    # insecureSkipTLSVerify: true    trusts a self-signed certificate; forwarded profiles only
```

**Straight to a reachable Argo Server**, with a bearer token:

```yaml
profiles:
  prod:
    server: https://argo.example.com # the Argo Server's address
    namespace: workflows
    tokenEnv: ARGO_TOKEN             # or tokenFile: /absolute/path/to/token
    # caFile: /absolute/path/to/ca.pem   for a private CA
```

```sh
export ARGO_TOKEN="$(argo auth token)"
micko --profile prod
```

Run `micko --demo` to browse synthetic workflows offline in read-only mode.
The same demo runs in a browser at
<https://www.filipbiljic.com/micko/demo/>.

## Login modes

Each profile has an `authMode` that tells micko how to sign in to Argo. Pick
the one that matches how your Argo Server is set up.

| Mode | Use it when | What you set |
| --- | --- | --- |
| `token` (default) | You have an Argo token | `tokenEnv` (an environment variable) or `tokenFile` (a file path) |
| `server` | Argo doesn't ask for a login | Nothing |
| `kube` | Argo accepts your Kubernetes login | Nothing; micko uses your kubeconfig, and refreshes the login when it expires |
| `sso` | You sign in to Argo in a browser | `webURL`, the address you open Argo at in your browser (not needed if `server` is already that HTTPS address) |

Setup asks which mode to use when Argo needs a login. To change it later,
press `P`, pick the profile and press `e`.

**Signing in with SSO:**

1. Run `micko login prod`, or press `Ctrl+L` in micko.
2. Sign in to Argo in the browser that opens.
3. On the page Argo shows next, click **Copy to clipboard**. When micko
   is watching the clipboard, that finishes sign-in.

If micko can't read the clipboard, paste into the login prompt and press
`enter`. micko remembers the login until it expires. Press `Ctrl+L` to sign
in again. See the [SSO guide](docs/usage.md#sign-in-with-sso) for clipboard
tools and how to turn off automatic reading.

If SSO can open a workflow but can't read its logs, press `P`, select the
profile and press `e`. Press Enter on `fallbackKubeContext` and choose a context
for the same cluster. With this [per-profile fallback](docs/usage.md#kubernetes-read-fallback),
micko can use `kubectl` for denied reads. Actions always use SSO.

## Compatibility

Tested live against Argo Workflows v4.1.2 on macOS arm64, through
`kubectl port-forward` to an Argo Server in server auth mode, so with no
token. A direct connection with a bearer token and other Argo versions are
untested; an issue saying how micko fared on yours is welcome.

Releases include macOS, Linux and Windows binaries. CI runs the Windows
build's unit tests and a startup smoke check, but it has not been used in a
real Windows terminal; an issue saying how it ran for you is welcome.

## Documentation

The [user guide](https://www.filipbiljic.com/micko/guide/) and the
[docs](https://www.filipbiljic.com/micko/docs/) are on micko's site. In this
repository:

- [Usage guide](docs/usage.md): connecting, authentication, every feature, flags and limits
- [Keybindings](docs/keybindings.md): every key and palette command
- [Example config](docs/micko.config.example.yaml): every config key

## Building from source

Requires Go 1.25 or later. With the default `GOTOOLCHAIN`, `go` fetches
Go 1.27.3, the version releases are built with.

```sh
git clone https://github.com/ficaa1/micko.git
cd micko
make build        # or: go build -o dist/micko ./cmd/micko
./dist/micko --demo
```

## Security

See [SECURITY.md](SECURITY.md) to report a vulnerability and for how micko
handles your token.

## Contributing

Issues and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md)
first, and [docs/development.md](docs/development.md) for the architecture
and the checks to run before pushing. Release notes are in the
[changelog](CHANGELOG.md).

## License

[GPL-3.0](LICENSE). Copyright (C) 2026 Filip Biljic.
