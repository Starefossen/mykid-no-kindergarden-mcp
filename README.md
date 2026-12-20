# mykid

MCP server for accessing kindergarten information from [mykid.no](https://mykid.no). Scrapes the web portal's AJAX endpoints and exposes structured data as MCP tools for LLM agents.

## Tools

### `get_week_plan`

Get the weekly activity plan from kindergarten. Shows meals, activities, trips, attendance times, and absence markers for each day.

| Parameter | Required | Description                   |
| --------- | -------- | ----------------------------- |
| `week`    | No       | `current` (default) or `next` |

### `get_daily_summary`

Get the daily summary — what the child did that day.

| Parameter | Required | Description                                  |
| --------- | -------- | -------------------------------------------- |
| `date`    | No       | Date in `YYYY-MM-DD` format. Default: today. |

### `get_newsletters`

List newsletters from kindergarten with title, date, and ID.

### `get_newsletter`

Read a specific newsletter by ID (use `get_newsletters` to find IDs).

| Parameter | Required | Description                          |
| --------- | -------- | ------------------------------------ |
| `id`      | Yes      | Newsletter ID from `get_newsletters` |

### `get_messages`

Get messages between parents and kindergarten.

### `get_watch_items`

For the model-free watcher on mediaserver3 (RFC-025, home-zlkp). Returns messages from the last 31 days and the wall notes as JSON `{items:[{key,source,action,line}]}`. `key` is stable per item (a hash, no content); `action` is true when a keyword rule (pickup, bring, closed, change, cancelled, ill, earlier or shorter day, any *frist, sign-up, payment, trips, parents' meeting; matched on whitespace-normalized text) says a parent must act; `line` is the short text to relay. Any MyKid failure, an empty messages page, message text without a known header, or a wall page that is neither notes nor a logged-in parent page is a tool error, never an empty list. Keys hash whitespace-normalized content; empty notes are skipped.

### `get_kindergarten_info`

Get kindergarten contact information: name, address, department, manager, phone, and email.

## Architecture

```
LLM Agent → MCP Client → mykid (MCP/SSE) → mykid.no (HTML scraping)
```

- **mykid**: MCP server (Go, deployable to Knative with scale-to-zero)
- Authenticates with mykid.no via phone + password login
- Reuses the `MYKIDUID` session (seeded from `MYKID_SESSION_COOKIE`, otherwise from the last login in the running pod). Pods scale to zero, so a cold start without a valid seed means one fresh login. Session lifetime upstream is not documented; plan for days, not months.
- A redirect to login or a 401 triggers one re-login and one retry
- After a failed login there are no upstream calls for 15 minutes; tools answer "Innlogging mot MyKid feilet (prøver igjen om N min)" and an ntfy alert goes out (at most once a day per pod)
- All data is HTML — parsed with `golang.org/x/net/html`

## Authentication

Per-caller bearer keys via [mcpauth](https://github.com/starefossen/mcpauth), matching the other MCP servers. Keys are files in `MCP_CALLERS_DIR` (Secret `mcp-callers`, one file per caller). All requests except `/health` require `Authorization: Bearer <key>`. Fail-closed: startup fails if the directory holds no key, so auth cannot be switched off.

## Configuration

| Env Var                | Description                                       |
| ---------------------- | ------------------------------------------------- |
| `MYKID_PHONE`          | Phone number for mykid.no login (required)        |
| `MYKID_PASSWORD`       | Password for mykid.no login (required)            |
| `MYKID_SESSION_COOKIE` | Existing session cookie to reuse (optional)       |
| `KIDS_CONFIG`          | JSON `[{"name":"Emma","group":"Blå"}]`: child to group, for `child` (optional) |
| `MYKID_GROUPS`         | Comma-separated groups in the department, e.g. `Blå,Gul`; week-plan events naming another group are hidden (optional) |
| `MYKID_URL`            | Base URL override (default: `https://mykid.no`)   |
| `MCP_CALLERS_DIR`      | Directory of per-caller keys (required)           |
| `BASE_URL`             | MCP SSE base URL                                  |
| `NTFY_TOPIC`           | ntfy drift topic for login-failure alerts (opt.)  |
| `DOCLING_URL`          | Docling PDF service (LAN hostname, via Kourier)   |

## Deploy

### Kubernetes (Knative)

```bash
# Create credentials secret (one-time)
kubectl create secret generic mykid-credentials \
  --namespace=mcp \
  --from-literal=phone='PHONE_NUMBER' \
  --from-literal=password='PASSWORD' \
  --from-literal=session_cookie=''

# ntfy alert topic, shared with vigilo (one-time)
(cd ../vigilo && mise run ntfy-secret)

# Build and deploy
mise run full-deploy
```

### Password change, 2FA and recovery

Missing `MYKID_PHONE` or `MYKID_PASSWORD` stops the server at startup.

- **Password changed:** update the secret, then roll a new revision so the pod reads it:
  ```bash
  kubectl -n mcp patch secret mykid-credentials --type merge -p '{"stringData":{"password":"NEW","session_cookie":""}}'
  kubectl -n mcp patch ksvc mykid --type merge -p "{\"spec\":{\"template\":{\"metadata\":{\"annotations\":{\"restarted\":\"$(date +%s)\"}}}}}"
  ```
  A pod in login backoff retries after 15 minutes; the new revision starts without backoff.
- **Stale `session_cookie`:** harmless. The server tries it once with a GET, then logs in normally. Set it to `''` to skip that step.
- **2FA:** mykid.no has no 2FA on this login today. If it is turned on, login will fail and the alert fires; this server cannot answer a second factor, so turn 2FA off for the account or seed a browser session in `session_cookie` (value of the `MYKIDUID` cookie) and restart.

### Local

```bash
MYKID_PHONE=... MYKID_PASSWORD=... go run main.go
```

## Test Data

Test fixtures are fetched from the live site and contain PII (child names, staff contacts). They are gitignored.

```bash
# Fetch fresh testdata
MYKID_PHONE=... MYKID_PASSWORD=... mise run test:fetch

# Run unit tests (requires testdata/)
mise run test:unit
```
