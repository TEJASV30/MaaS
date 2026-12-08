# MaaS — Model as a Service portal

A small Go web portal for requesting vLLM model deployments. Admins vet models and GPUs. Clients request deployments, and the portal renders the Helm values YAML for each request.

## Run

```bash
go run ./cmd/maasui -addr :8090
```

Open http://localhost:8090 and sign in as `admin` or `client`. The password for both is `12345`.

| Flag | Default | Purpose |
|---|---|---|
| `-addr` | `:8090` | Listen address |
| `-data` | `maas_data.json` | Data file. It's created with seed data on first run. |
| `-scan-cmd` | `scripts/hf_fetch_scan_local.sh` | Scan script, run as `<cmd> <hf repo> <revision>`. It prints `HTML: <report path>`. The default runs garuda locally with Docker (`mishrarajat91/garuda`) and keeps models in `~/maas-models`. On the jump VM, use `/models/hf_fetch_scan.sh`. |
| `-loadtest-cmd` | `true` (always passes) | Load test, run as `<cmd> <model name>`. Exit code 0 means it passed. |

## Flow

**Admin**
1. **Models:** add a model by its Hugging Face name and set its default config. Then run **Scan** and **Load test**. A model becomes `AVAILABLE` to clients only after both pass.
   Statuses: `ADDED → SCANNING → SCAN_PASSED/FAILED → LOAD_TESTING → AVAILABLE/LOAD_TEST_FAILED`.
2. **GPUs:** set each GPU's nodepool, max memory, max CPU and extra node metadata.
3. **Variables:** decide which `vllm.*` keys and `extraArgs` flags clients may edit.
4. **Requests:** open a request and press **Create YAML**.

**Client**
- Request a deployment: pick a model and GPU, enter a use case, and edit only the variables the admin opened.
- Ask the admin to add a model: give the model's name and the name your team prefers.

## Layout

```
cmd/maasui/        Portal: Go server, handlers, YAML rendering, scan runner
  web/src/app.ts   TypeScript UI (built into web/dist/app.js, which the Go binary embeds)
DB_Plan.md         Planned database tables
*.go (root)        Earlier MaaS API prototype (SQLite, :8080)
```

## UI development

```bash
cd cmd/maasui/web && npm install && npm run build
```

Commit `web/dist/app.js` too, because the Go binary embeds it.

## Test

```bash
go test ./...
```

## Limits

- Data lives in one JSON file and sessions are in memory. Move to the tables in `DB_Plan.md` before real use.
- Sign-in uses fixed demo users. There's no SSO.
