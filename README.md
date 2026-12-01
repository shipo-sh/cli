# shipo

The command line of [Shipo](https://shipo.dev): deploy apps, workers, cron jobs and databases
from your terminal, billed in dinars.

```sh
go install github.com/shipo-sh/cli/cmd/shipo@latest

shipo login --token shp_…
shipo init my-project          # link this folder to a project and a service
shipo up                       # build (Dockerfile or auto-detected) and deploy
shipo db add postgres          # managed Postgres, DATABASE_URL injected
```

`shipo help` lists every command. The CLI only talks to the public Shipo API.

## License

MIT, see [LICENSE](LICENSE).
