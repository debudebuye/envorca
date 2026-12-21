# Configuration

The daemon reads an optional YAML config file. Location: `ENVORCA_CONFIG`,
or none (defaults apply). The `--config` flag on any CLI command reads the
same file to locate the daemon's IPC endpoint.

## Defaults

| Setting     | Windows                  | Linux/macOS                       |
|-------------|--------------------------|-----------------------------------|
| `state_dir` | `%LOCALAPPDATA%\Envorca` | `$XDG_DATA_HOME/envorca` (`~/.local/share/envorca`) |
| `log_level` | `info`                   | `info`                            |
| `socket`    | `\\.\pipe\envorca`       | `<state_dir>/run/envorca.sock`    |
| `monitor_interval` | `5m`              | `5m`                              |
| `auto_repair` | `false`                | `false`                           |

## Background monitoring

The daemon checks the environment on startup and then every
`monitor_interval` (a Go duration such as `5m` or `90s`; minimum `30s`; `0`
or `off` disables it). When a component's status changes it publishes a
`status_changed` event (and `overall_changed` for the overall status), visible
in `envorca events`, and records a diagnostic snapshot. Unchanged checks are
not recorded, so the history is not flooded.

Background checks are passive: they never boot a stopped WSL distribution, so
monitoring does not keep an idle WSL VM (and its memory) alive. While the
distribution is stopped, the container check is skipped and keeps its last
known status. `envorca status` and `envorca doctor` still run full checks.

With `auto_repair: true`, the monitor applies repairs that need no
confirmation (today `wsl.start`), once per incident: it does not retry until
the component has been healthy again. Repairs that need confirmation
(`wsl.restart`) are never applied automatically.

## Example

```yaml
state_dir: C:\Users\me\AppData\Local\Envorca
log_level: debug
socket: \\.\pipe\envorca
monitor_interval: 5m
auto_repair: false
```

## Endpoint overrides

Clients and the daemon resolve the IPC endpoint from the same rule
(`api/ipc`): the `socket` setting if set, then the `ENVORCA_SOCKET`
environment variable, then the platform default. This keeps one endpoint
resolution rule across daemon, CLI, and tests.

When a config file is present (via `ENVORCA_CONFIG` or `--config`), the CLI
reads its `socket` field to locate the daemon, so a custom socket set in the
config is respected by both daemon and clients.

## Daemon binary

`envorca start` launches the daemon binary from, in order: the
`ENVORCA_DAEMON_BIN` environment variable, the directory containing the
`envorca` executable, then `PATH`. The config file the CLI resolved is passed
to the daemon through `ENVORCA_CONFIG`.

## State layout

```
<state_dir>/
  config.yaml       (optional)
  state.db          SQLite: settings, diagnostics history, repair history
  logs/
    envorca.log     structured JSON daemon log
    daemon.out.log  raw daemon process output while detached-starting
  run/
    envorca.sock    IPC endpoint (Unix); envorca.pid
```

### History tables

Two history tables are recorded automatically:

- **`diagnostics`** — status snapshots recorded on every `GetStatus` call
  (capped at 200 most recent).
- **`repair_history`** — outcomes of every repair action (capped at 1,000
  most recent).

Records are pruned on insert so the database cannot grow without bound.
