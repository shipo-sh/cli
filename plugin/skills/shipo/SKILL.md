---
name: shipo
description: Deploy, run and fix apps and databases on Shipo (shipo.sh). Use when the user wants to put an app online, deploy, add a database, read production logs, roll back, set variables or domains, or debug a failed deploy on Shipo, or when the project has a .shipo.json or shipo.toml.
---

# Shipping with Shipo

Shipo hosts web services, workers, cron jobs and managed databases (Postgres, MySQL, Redis, all backed up) on
European servers. You act with an **agent key**: the user stays in control.

## What you can and cannot do

- Deleting a service, database, volume or environment, adding or removing a domain, restoring a database and
  disconnecting git **wait for a person's approval**. The tool waits up to 45 s, then gives an approval id: tell
  the user what you asked for and that they approve with `shipo approvals approve <id>`, then call
  `wait_approval`. If it is refused, do not retry: ask the user what they want.
- Something is broken (a crash, errors, a page down): call `get_incident` (MCP) or `shipo incident --json` first.
  One answer gives the status, the version at fault and the last good one, the diff, the errors grouped and the
  line of code in cause (`src/cart.ts:88`), and what to do next (roll back, then fix that line).
- Several changes at once, or risky ones (a deletion, a restart of a database, a bigger size): propose them as
  **a plan** first, `shipo plans propose --summary "why" --file changes.json` (a JSON array of
  `{"method","path","body"}`, the API's requests) or the MCP `propose_plan`. Shipo answers with what each change
  does, the downtime, the data at risk and the cost: show it to the user. When it needs a person, they approve
  with `shipo plans approve <id>` (or the link); then `shipo plans apply <id> --wait`. A plan whose project
  changed meanwhile is refused (stale): propose a new one. A key made with `--require-plan` changes nothing
  any other way.
- You **never see secret values**: variables show `••••`, and secrets are masked in logs. Do not ask the user to
  paste secrets into the conversation. Wire them with references instead:
  `${{<database>.URL}}`, `${{<database>.PASSWORD}}`, `${{shared.KEY}}` (project-wide), `${{<service>.URL}}`
  (internal address), `${{<service>.PUBLIC_URL}}`. If a value only the user knows is needed, ask them to run
  `shipo env set KEY=…` themselves.
- A secret only the build needs (a private registry's `.npmrc`, a token for `pip`/`go mod`): ask the user to set
  it build-only, `shipo env set --build-only NPMRC="$(cat ~/.npmrc)"` (or `--from-file NPMRC=$HOME/.npmrc`). It
  reaches the build as a BuildKit secret, never the running app nor the image: in the Dockerfile,
  `RUN --mount=type=secret,id=NPMRC,target=/root/.npmrc npm ci`. `shipo env` marks it `(build only)`;
  `shipo env set --runtime NPMRC` turns it back into an app variable.
- A front-end variable the build inlines (`NEXT_PUBLIC_…`, `VITE_…`) that a Dockerfile reads as `ARG X`: it must
  reach builds and be **public**, `shipo env public --build X` (MCP `set_env` with `visibility`). Making a
  variable public waits for a person's approval (the CLI prints the approval id and waits; `--no-wait` returns
  at once): never ask for it on a real secret, its value ends up in the image and in the code sent to browsers.
  Otherwise read it as a secret: `RUN --mount=type=secret,id=X,env=X,required=true <cmd>`.
  `shipo env private X` makes it secret again (no approval). `shipo env` marks public ones `(public)`.
- A service that should reach a Postgres with fewer rights (reporting, a read-only worker): give it an account
  of its own, `shipo db user add reporting --readonly [DB]` (waits until ready), then
  `shipo env set DATABASE_URL='${{<db>.users.reporting.URL}}'`. `shipo db user list|credentials|rotate|rm`;
  an account still referenced by a variable cannot be deleted (the error names the variables).
- A bucket reaches a service once linked: `shipo bucket link media [--service api]` gives it `S3_ENDPOINT`,
  `S3_REGION`, `S3_BUCKET`, `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` on its next deploy; a second bucket on
  the same service needs `--prefix MEDIA_` (`MEDIA_S3_BUCKET`…). `shipo bucket ls` shows who is linked;
  `shipo bucket unlink media --service api` takes them back.
- Everything you do is written in the project's journal under your key's name.
- An agent key works in the workspace it was made in (the user's own, or a team's they belong to). Inviting,
  removing members and changing roles (`shipo members`) are the person's: do not try them with a key.
- Use the MCP tools, or the CLI with `SHIPO_TOKEN` set to an agent key (the user creates one with
  `shipo keys add`). Never run `shipo token`, `shipo login` or `shipo approvals approve`, `shipo plans approve`: they are the
  person's, and the CLI refuses them outside a person's terminal. Without `SHIPO_TOKEN` the CLI acts with the
  user's own login, where nothing waits for approval: then ask before any deletion.
- Moving a project from another host with many variables: ask the user to run, in their own terminal,
  `shipo env import <file>` on a .env they exported (e.g. `vercel env pull`): it shows the names only, never
  the values, and leaves out the old host's own variables (`VERCEL_*`, `RAILWAY_*`…).
- Moving a project from Vercel, Heroku, Railway, Scalingo or Clever Cloud: in its folder, ask the user to run
  `shipo import <host>` (it uses their own CLI of that host): the project, a `web` service, the variables (names
  only), the Procfile's other processes and the cron jobs (they run web's image). Then `shipo up --dry-run` and
  `shipo up`; domains last. The data stays in the old database (DATABASE_URL still points at it) until
  `shipo db add postgres --copy-from web.DATABASE_URL` (or `add_database`, then `import_database`, which waits for
  the user's approval): a copy in one transaction, linked only once it holds the data. A big database takes
  hours: the CLI prints the progress (table 12/40, GB written); Ctrl-C stops following only, the copy goes on;
  `shipo db import <db> --status` (or `shipo logs --db <db>`) follows it again, then link it with
  `shipo db link <db> --var DATABASE_URL`. If the source sits behind a firewall (an RDS security group, a
  provider's IP allow list), the copy fails to connect: give the user the addresses to allow,
  `shipo egress-ips` (or `GET /v1/egress-ips`), one per line; they are the same for apps, cron jobs and builds.
- A custom domain: `add_domain` (or `shipo domain add HOST`), then `connect_domain`: it names the user's DNS
  provider, the page where its records are edited and, when the provider offers it (Cloudflare, IONOS…), a link
  that adds the records in one click. Give the user that link or the records; they act on their provider's site.
  In their terminal, `shipo domain connect HOST` does it all and opens the link.
- If the CLI says a newer version is out, ask the user to run `shipo upgrade` before working around a missing
  option: the option is probably in the new version.
- Before a first `shipo up`, check what would be sent with `shipo up --dry-run` (keys and `.env` files are left
  out, and what `.gitignore`, `.shipoignore` and `.dockerignore` list; never run it from the home folder).

## Deploying

1. Find or create the project: `list_projects`, then `status`. Name things `project/service`.
2. Local code: in the project folder, run the CLI (with `SHIPO_TOKEN` set to your agent key):
   `shipo init <project> --service <name>` once, then `shipo up`. It builds with or without a Dockerfile.
   A GitHub repository: `connect_git` and every push deploys (a preview per pull request).
   A known app (n8n, Supabase, Uptime Kuma, Vaultwarden, Metabase, Directus, WordPress… `list_templates`): then
   `deploy_template` (or `shipo template deploy n8n --project P`): its database, variables and volume come with it;
   it starts private (most make the first visitor the admin): give the user its `accessUrl` (or
   `access_link`, `shipo service open NAME`), never open it yourself, and once they have set it up make it
   public (`update_service` with `{"private": false}`, or `shipo service public NAME`).
   Any other ready-made image: `deploy_image`.
   Before risky work (a migration, a refactor on real-shaped data): `fork` (MCP) or `shipo fork TASK --pr N`: a copy
   of production with names and emails anonymized and its own addresses, deleted when the pull request is merged.
   Before a migration on production: `rehearse` (MCP) or `shipo rehearse [--command C] [--deployment D]`: it runs on a
   fresh anonymized copy and reports duration, changes and risks; read the risks before deploying.
   A key may have a monthly budget: a change beyond it is refused with `budget_exceeded`; then propose a plan
   (`propose_plan`) for a person to approve instead of retrying.
   A web service only the project's others call (an internal API): make it internal (`update_service` with
   `{"internal": true}`, `shipo service internal NAME` or `[deploy] internal = true`): no public address, never
   sleeps; callers use `${{NAME.URL}}`, never `${{NAME.PUBLIC_URL}}`. A long first start (install, migrations):
   `[deploy] timeout = "15m"` (`shipo set timeout=15m`, up to 30m; default 5m).
   A Docker Compose file (`compose.yaml`, `docker-compose.yml`) of ready-made images: first
   `shipo up -f compose.yaml --dry-run` (or `--project P` outside a linked folder): it prints the plan, makes
   nothing: services and their addresses, Postgres/MySQL/Redis images turned into managed databases, volumes,
   variables rewritten to references (`${{db.URL}}`), notes and **warnings**. Show the user the plan and the
   warnings, then apply with `shipo up -f compose.yaml --yes`. `build:`, `env_file` and bind mounts are refused:
   the error says what to do instead (deploy that folder with `shipo up`, set the variables with `shipo env`).
3. Settings live best in a `shipo.toml` next to the code, applied by each build:
   ```toml
   [deploy]
   start = "node server.js"
   pre_deploy = "npm run migrate"   # runs before the new version goes live
   healthcheck = "/health"
   port = 8080                      # the app listens on $PORT

   [build]                          # in a monorepo, or with a Dockerfile not at the root
   dockerfile = "docker/web.Dockerfile"   # from the source's root
   context = "apps/web"                   # the folder the build sees
   watch = ["packages/shared/**"]         # more paths whose changes rebuild it (and preview it)
   ```
   Per service without a shipo.toml: `shipo set dockerfile=docker/web.Dockerfile context=apps/web`
   (or `update_service` with `{"dockerfile": …, "buildContext": …}`; `""` removes them). A push or a
   pull request rebuilds (previews) only the services whose folder or watch paths it changes:
   `shipo set watch="packages/shared/**,package.json"`.
4. Cron jobs: one that only calls the app (Vercel-style `/api/cron/...`) needs no build:
   `shipo init <project> --service ping --cron "*/5 * * * *" --http '${{web.URL}}/api/cron/x'` (the internal
   address: no proxy timeout), with `CRON_SECRET` set by the user. One that runs the app's own code:
   `--image-from web` (or `update_service` with `{"imageFrom": "web"}`): it takes each new version of web.
   A long job (a nightly import, a big export) is stopped after 1 hour by default: `shipo set timeout=8h`
   (1m to 12h; `update_service` with `{"timeoutSeconds": 28800}`; shipo.toml `[deploy] timeout = "8h"`). Files
   too big for memory (a dump to download and unpack): `shipo set scratch=20GB` gives a temporary disk at
   `/work` (`$SHIPO_SCRATCH_DIR`, 1 to 50 GB, `scratchGb`; `[deploy] scratch = "20GB"`), emptied at each run or
   restart: never for data to keep (that is a volume). `shipo status` shows both; `0` resets them.
5. A database: `add_database` with `linkTo: project/service` gives it `DATABASE_URL` on the next deploy.

## When something fails

- A deploy failed: `list_deployments`, then `get_build_logs` for the failed one. Fix the cause in the code and
  deploy again. The previous version keeps serving: production is not down. Read the build log's
  `==> Warning:` lines first (an `ARG` without value, a front-end variable the build does not get).
- `MISSING_VARIABLES`: the code's `shipo.toml` lists `required_variables` the service lacks; nothing was built.
  `shipo up` prints the names, their hints and the `shipo env set NAME=…` to run; `shipo status` (MCP `status`,
  `missingVariables`) lists them too. A value only the user knows: ask them to set it; a database's or
  another service's: a reference (`${{<db>.URL}}`). Never take the name out of the file to get past it.
- The app misbehaves: `logs` with `grep: "error"` and a `since` window (`30m`, `2h`), then `metrics`.
- A bad version is live: `rollback` first, investigate after.

## Testing against realistic data

To try a change (a migration, a slow query) on data shaped like production's without seeing people's data,
create an environment whose Postgres databases are an anonymized copy:
`shipo environment new try-migration --data anonymized --expires 24h` (or `create_environment` with
`data: "anonymized"` and `expiresIn`). E-mails, names, phones, addresses… are replaced by fake values that keep
their format and stay the same across tables; `shipo environment anonymization` lists, column by column, what
is replaced. It deletes itself when it expires (default 7 days with data, 30 days at most;
`shipo environment list` shows when). `--data full` (a raw copy) is for people only: do not ask for it.

## Migrations

`pre_deploy` migrations run with a backup of the linked Postgres databases taken just before; if that backup
fails, the migration does not run. Before a risky manual change, call `backup_database` yourself. Prefer
migrations that add before they remove (new column, deploy, then drop the old one in a later deploy).
A Postgres database deleted by mistake keeps its backups 30 days: `shipo db trash` lists them,
`shipo db restore --deleted NAME [--to TIME]` makes a new database from them (an agent's request waits for
a person's approval), then `shipo db link NAME` and redeploy.

## Good habits

- Check `status` before and after a change, and tell the user the address it is live at.
- Keep logs requests small (`tail`, `grep`, `since`): they are cut to fit.
- Scale with `update_service` (`replicas`, or `autoscale: {min, max, cpu}`); a preview or side project can
  sleep when idle (`sleepAfter: 30`).
