# shipo

The command line of [Shipo](https://shipo.sh), the European cloud made for agents: deploy apps,
workers, cron jobs, databases and buckets from your terminal, hosted in France, billed in euros.

```sh
curl -fsSL https://shipo.sh/install.sh | sh     # macOS and Linux; or: go install github.com/shipo-sh/cli/cmd/shipo@latest

shipo login                    # approve in the browser (CI: shipo login --token shp_…)
shipo init my-project          # link this folder to a project and a service
shipo up                       # build (Dockerfile or auto-detected) and deploy
shipo db add postgres          # managed Postgres, DATABASE_URL injected
```

The script checks the download against the release's SHA-256 checksums and installs to
`/usr/local/bin` (or `~/.local/bin`). On Windows, take `shipo_windows_amd64.zip` from the
[releases](https://github.com/shipo-sh/cli/releases).

`shipo help` lists every command; `shipo help run`, `shipo run --help` or `-h` after any command prints
that command's help and does nothing else (no request is sent). The CLI only talks to the public Shipo API.

For a cron service, `shipo status` lists its recent runs (scheduled and `shipo run`): pending (no machine
has taken it yet), running, succeeded or failed, how long, and why it waits or failed, e.g. `no machine has
8 GB of memory free right now (largest free: 5.5 GB)`. A size larger than any machine has is said by
`shipo set memory=…`, `shipo status` and `shipo run`. `shipo events` shows `cron.stuck` when a run has
waited 5 minutes for a machine.

## License

MIT, see [LICENSE](LICENSE).

## With Claude Code

Install the Shipo plugin: it adds the MCP server (`https://mcp.shipo.sh`, sign in from the browser) and a
skill that teaches Claude Code to deploy safely.

```
/plugin marketplace add shipo-sh/cli
/plugin install shipo@shipo
```

Or only the MCP server: `claude mcp add --transport http shipo https://mcp.shipo.sh`.

Agents act with their own key: deleting, domains, restores and making a variable public wait for your approval
(`shipo approvals`), secrets are never shown to them, and everything they do is in `shipo journal`.
