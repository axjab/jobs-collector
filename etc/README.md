# Example config

This folder is just a starter kit. Copy what you need, change the values, and don't feel like you have to keep everything.

- `config.yaml` — the main daemon config. The paths point at `/var/lib/jobs-collector` for a normal system install; for a local run, copy it to wherever you keep config and change `paths.state_dir` and `paths.spool_dir` to writable directories. `paths.spool_dir` is the local spool (read-only for consumers); the pending-delivery outbox lives in `paths.state_dir/state.json`. The filter is left commented out here, so a plain copy emits every new posting. The health endpoint is optional: set `health: {}` (or leave `health.addr` empty) to disable it.
- `filter.yaml` — an optional posting filter. If you put it next to your config as `filter.yaml` (or `filter.yml`), the daemon finds it automatically at startup and reloads it between passes. This example keeps analyst/remote matches and drops manager titles; edit the `include` and `exclude` lists to taste, or simply don't copy this file if you want everything.

See the project README and `docs/SPEC.md` for the full config and filter details.
