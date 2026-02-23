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

### `get_kindergarten_info`

Get kindergarten contact information: name, address, department, manager, phone, and email.

## Architecture

```
LLM Agent → MCP Client → mykid (MCP/SSE) → mykid.no (HTML scraping)
```

- **mykid**: MCP server (Go, deployable to Knative with scale-to-zero)
- Authenticates with mykid.no via phone + password login
- Sessions last ~60 days; re-authenticates automatically on expiry
- All data is HTML — parsed with `golang.org/x/net/html`

## Authentication

Bearer token authentication matching the other MCP servers. When `MCP_AUTH_TOKEN` is set, all requests except `/health` require `Authorization: Bearer <token>`.

## Configuration

| Env Var                | Description                                       |
| ---------------------- | ------------------------------------------------- |
| `MYKID_PHONE`          | Phone number for mykid.no login (required)        |
| `MYKID_PASSWORD`       | Password for mykid.no login (required)            |
| `MYKID_SESSION_COOKIE` | Existing session cookie to reuse (optional)       |
| `MYKID_URL`            | Base URL override (default: `https://mykid.no`)   |
| `MCP_AUTH_TOKEN`       | Bearer token for MCP auth (empty = auth disabled) |
| `BASE_URL`             | MCP SSE base URL                                  |

## Deploy

### Kubernetes (Knative)

```bash
# Create credentials secret (one-time)
kubectl create secret generic mykid-credentials \
  --namespace=mcp \
  --from-literal=phone='PHONE_NUMBER' \
  --from-literal=password='PASSWORD' \
  --from-literal=session_cookie=''

# Build and deploy
mise run full-deploy
```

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
