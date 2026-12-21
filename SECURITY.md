# Security

## Reporting a vulnerability

Report it privately through
[GitHub's security advisories](https://github.com/ficaa1/micko/security/advisories/new),
not in a public issue. Include the output of `micko --version`, your Argo
Workflows version and the steps to reproduce.

Fixes go into the latest release.

## How micko handles credentials

- During interactive SSO login, micko checks the local clipboard for up to
  three minutes. It accepts a new Argo `/userinfo` export only when the
  browser address matches the profile. It never runs the copied commands
  or clears the clipboard. Set `MICKO_NO_CLIPBOARD=1` to use manual paste.
  The token is saved in a private [per-profile cache](docs/usage.md#sign-in-with-sso).
- In token mode, the bearer token comes from an environment variable
  (`tokenEnv`) or a file (`tokenFile`, `--token-file`). micko reads it on
  every request, sends it only in the Authorization header and never puts
  it in a URL, an error or a log. Startup errors name the missing setting,
  never its value. Keep literal tokens out of command lines and committed
  configs.
- micko uses the Argo Server in your profile. With port-forward it runs
  `kubectl port-forward` against your kubeconfig context and stops it on exit.
- On SSO profiles, setting `fallbackKubeContext` allows `kubectl` to read
  live resources directly from Kubernetes when Argo denies access. Pick a
  context for the same cluster and check its permissions. These credentials
  stay with `kubectl`. Actions and their identity checks always use SSO.
- HTTPS certificates are verified. `caFile` adds a private CA, and
  `insecureSkipTLSVerify: true` or `--insecure-skip-tls-verify` turns
  verification off. Plain HTTP is allowed when configured, and redirects
  are refused.
- What an action may do is decided by the Argo Server and the token's
  permissions. Every action asks first, and `--read-only` turns them off for
  a session. `--demo` uses no cluster and no credentials.
- Parameter and output values are shown by default; `redactValues` or
  `--redact-values` hides them. Logs, copied text and pipe output can still
  contain whatever your workflows print.
- `--debug` output is sanitized, and token-shaped text is masked.
