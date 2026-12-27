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
waited 5 minutes for a machine. Each run shows the most memory it used against its size, e.g.
`peak 3.1 GB of 4 GB` (from the metrics; absent while none were measured).

A private image (e.g. on ghcr.io) needs a login to the registry, given once per service; the token is read
from stdin only, checked with the registry, stored encrypted and never shown again:

```sh
echo "$GHCR_TOKEN" | shipo image login ghcr.io --username my-bot --password-stdin   # ghcr.io: a token with read:packages
shipo up --image ghcr.io/my-org/app:1.4
shipo image                    # the registry and user it pulls with
shipo image logout             # remove it
```

A database's memory per instance is changed with `shipo db set NAME memory=2GB` (256 MB to 8 GB). Postgres'
connections and buffers follow; with replicas, they restart first and the primary is switched over, a
single instance restarts (about a minute). MySQL and Redis restart on their disk (about 30 s). A Redis
keeps 75 % of its memory for data; `shipo db add redis --cache` (or `shipo db set NAME eviction=allkeys-lru`)
makes it a cache that drops its least recently used keys when full, instead of refusing writes.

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
