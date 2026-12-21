# Cadence

**Cadence** is an all-in-one event, competition, and hackathon operations platform. It brings together registration, digital QR passes, entry/exit attendance scanning, team formation, live judging, push notifications, and audit logging in one unified web application.

Whether you are an **event organizer** looking to run a smooth event or an **engineer** setting up and deploying the stack, this guide covers everything you need.

---

## Table of Contents

- [For Non-Technical Users: What Cadence Does](#for-non-technical-users-what-cadence-does)
  - [Who Uses Cadence? (Roles)](#who-uses-cadence-roles)
  - [Key Features](#key-features)
- [Architecture & Tech Stack](#architecture--tech-stack)
- [Quick Start (Local Development)](#quick-start-local-development)
  - [Prerequisites](#prerequisites)
  - [1. Configure Environment Variables](#1-configure-environment-variables)
  - [2. Start Infrastructure Services](#2-start-infrastructure-services)
  - [3. Run Database Migrations & Seed Admin](#3-run-database-migrations--seed-admin)
  - [4. Start the Backend & Frontend](#4-start-the-backend--frontend)
  - [5. Verify Everything Works](#5-verify-everything-works)
- [Production Deployment](#production-deployment)
- [Environment Configuration Reference](#environment-configuration-reference)
- [Testing & Verification](#testing--verification)
- [Monitoring, Health & Backups](#monitoring-health--backups)
- [Project Structure](#project-structure)

---

## For Non-Technical Users: What Cadence Does

Running a large fest, hackathon, or multi-track competition usually means juggling spreadsheets, email tools, QR generators, and judging forms. **Cadence** replaces all of that with a single workspace organized around **Events** (e.g., an annual tech fest) and **Competitions** inside each event (e.g., a 24-hour hackathon, a designathon, or a coding contest).

### Who Uses Cadence? (Roles)

Cadence gives each person a tailored dashboard based on their role in an event:

| Role | What They Can Do |
| :--- | :--- |
| **Participant** | Browse events and competitions, create or join teams, view their digital QR pass, and receive live event announcements. |
| **Volunteer** | Open the built-in camera QR scanner on any phone or laptop to check attendees in (and scan external guests out). |
| **Judge** | View assigned judging slots and queues, score teams against competition criteria, and export results. |
| **Admin / Owner** | Create and configure events & competitions, set team size limits, manage users and roles, track ticket email delivery, send push notifications, and review audit logs. |
| **Developer (`dev`)** | Platform-wide super-admin access across all events and system settings. |

### Key Features

- **Multi-Event & Multi-Competition Hierarchy**: Run multiple independent events from one deployment, each with its own logo, competitions, members, and role assignments.
- **Smart QR Passes & Attendance**:
  - Distinguishes **internal attendees** (e.g., students on a college email domain) from **external guests** via `INTERNAL_EMAIL_DOMAINS`.
  - Automatically emails QR passes to external guests and tracks delivery status.
  - Supports check-in sessions and external guest exit-scanning using the browser-based QR scanner.
- **Team Management**: Enforce minimum and maximum team sizes per competition, manage rosters, and handle team submissions.
- **Judging & Queue Tracking**: Dedicated judge portal for slot management, scoring, and exporting judging data (CSV).
- **Real-Time Announcements**: Send Web Push notifications directly to subscribed attendees' browsers alongside email delivery.
- **Built for Event-Day Traffic**: Designed to handle 1,000+ attendees signing in simultaneously from the same campus Wi-Fi network without triggering false IP rate-limit blocks.
- **Full Audit Trail**: Tracks critical actions across events, teams, tickets, judging, and user accounts.

---

## Architecture & Tech Stack

Cadence is split into a **Next.js** frontend (`client/`) and a **Go** backend (`server/`).

```mermaid
flowchart LR
    Browser["Web App (Next.js 16 / React 19)"] -->|"/api/v2 (REST + Cookies)"| API["Go API Server (Chi v5)"]
    API --> PG["PostgreSQL 16 (Primary Data)"]
    API --> Redis["Redis 7 (Rate Limits, Login Guard, Cache)"]
    API --> RMQ["RabbitMQ 4 (Async Queues)"]
    RMQ --> Mail["Mail Workers (SMTP)"]
    RMQ --> Push["Web Push Workers (VAPID)"]
    RMQ --> Audit["Audit Log Workers"]
    API -->|"Scheduled pg_dump"| R2["Cloudflare R2 (Optional Backups)"]
    Prom["Prometheus"] -->|"/metrics"| API
    Grafana["Grafana"] --> Prom
```

- **Frontend (`client/`)**:
  - [Next.js 16](https://nextjs.org/) (App Router + Turbopack), React 19, TypeScript
  - Tailwind CSS v4, TanStack Query v5, Axios
  - `jsQR` for in-browser camera QR scanning
  - Service Worker (`client/public/sw.js`) for Web Push notifications
- **Backend (`server/`)**:
  - Go 1.27, `go-chi/chi/v5`, `pgx/v5`, `golang-migrate/migrate/v4`
  - Redis 7 for sliding-window rate limiting, device-ID isolation behind NAT, login brute-force protection, and JWT blocklisting
  - RabbitMQ 4 (`amqp091-go`) for background email delivery, Web Push dispatch, and audit log ingestion
  - Prometheus & Grafana for HTTP RED metrics and DB/Redis pool telemetry
  - Optional scheduled `pg_dump` backups to Cloudflare R2

---

## Quick Start (Local Development)

### Prerequisites

Make sure you have the following installed:

- **Go** `1.27+` (see [`server/go.mod`](server/go.mod))
- **Node.js** `20+` and `npm`
- **Docker** and **Docker Compose** (for PostgreSQL, Redis, RabbitMQ, Prometheus, and Grafana)
- *(Optional)* **Air** (`go install github.com/air-verse/air@latest`) for Go hot-reloading
- *(Optional)* A local SMTP test server like **Mailpit** on port `1025` if you want to inspect outgoing emails locally

### 1. Configure Environment Variables

Copy the example environment file in `server/`:

```bash
cp server/.env.example server/.env
```

Review `server/.env` and update any values as needed. The defaults in `.env.example` are pre-configured to work with the local `docker-compose.yml` stack:
- Backend runs on port `8080`
- PostgreSQL runs on port `5434`
- Redis runs on port `6379`
- RabbitMQ runs on port `5672` (Management UI on `15672`)

For the frontend (`client/`), if your backend is running on `http://localhost:8080`, no extra config is needed—it defaults to `http://localhost:8080/api/v2`. To point to a different backend URL, create `client/.env.local`:

```bash
NEXT_PUBLIC_API_URL_V2=http://localhost:8080/api/v2
```

### 2. Start Infrastructure Services

Start PostgreSQL, Redis, RabbitMQ, Prometheus, and Grafana using Docker Compose:

```bash
cd server
docker compose up -d
```

### 3. Run Database Migrations & Seed Admin

Apply the SQL migrations in `server/migrations/` and create your initial `dev` admin user (configured via `SEED_ADMIN_*` in `server/.env`):

```bash
cd server
go run ./cmd/migrate
go run ./cmd/seed
```

*(Optional)* If you want to generate fresh Web Push VAPID keys for `VAPID_PUBLIC_KEY` and `VAPID_PRIVATE_KEY`:

```bash
go run ./cmd/vapid
```

### 4. Start the Backend & Frontend

In one terminal, start the Go API server:

```bash
cd server
go run ./cmd/api
# Or, if using Air for hot reload:
air
```

In a second terminal, install frontend dependencies and start Next.js:

```bash
cd client
npm install
npm run dev
```

### 5. Verify Everything Works

- **Frontend**: Open [http://localhost:3000](http://localhost:3000) and sign in with the seeded admin credentials (`SEED_ADMIN_EMAIL` / `SEED_ADMIN_PASSWORD` from `server/.env`, default `admin@cadence.local` / `AdminPassword123!`).
- **Backend Health Check**: Visit [http://localhost:8080/health](http://localhost:8080/health) to verify PostgreSQL, Redis, and RabbitMQ connectivity.
- **Grafana**: Visit [http://localhost:3001](http://localhost:3001) (default `admin` / `admin`).
- **RabbitMQ Management**: Visit [http://localhost:15672](http://localhost:15672) (default `user` / `password`).

---

## Production Deployment

The `server/` directory includes a multi-stage hardened [`Dockerfile`](server/Dockerfile) and [`docker-compose.prod.yml`](server/docker-compose.prod.yml):

- Builds static binaries for `cadence-api`, `cadence-migrate`, and `cadence-seed`.
- Runs as an unprivileged `cadence` user (`uid 10001`) on Alpine with `postgresql16-client` installed for scheduled backups.
- Exposes the backend on port `8083` (bound to `127.0.0.1` for reverse-proxying via Nginx/Caddy/Cloudflare Tunnel).

To deploy the production backend stack:

```bash
cd server
# Ensure server/.env has production secrets, APP_ENV=production, and COOKIE_SECURE=true
docker compose -f docker-compose.prod.yml up -d --build
```

Run migrations and seed the initial admin inside the backend container:

```bash
docker compose -f docker-compose.prod.yml exec backend /app/cadence-migrate
docker compose -f docker-compose.prod.yml exec backend /app/cadence-seed
```

For the frontend (`client/`), build and run with:

```bash
cd client
npm ci
NEXT_PUBLIC_API_URL_V2=https://api.yourdomain.com/api/v2 npm run build
npm run start
```

---

## Environment Configuration Reference

All backend variables are defined in [`server/internal/config/config.go`](server/internal/config/config.go) and [`server/.env.example`](server/.env.example).

### Core & URLs
| Variable | Description | Example / Default |
| :--- | :--- | :--- |
| `PORT` | Backend HTTP port | `8080` (`8083` in prod Dockerfile) |
| `APP_ENV` | Environment mode (`development` or `production`) | `development` |
| `FRONTEND_URL` | Allowed CORS origin & frontend base URL | `http://localhost:3000` |
| `FRONTEND_OAUTH_REDIRECT_URL` | Redirect target after Kael OIDC sign-in completes | `http://localhost:3000/auth/callback` |

### Datastores & Queues
| Variable | Description |
| :--- | :--- |
| `DATABASE_URL` | PostgreSQL connection string |
| `REDIS_URL` | Redis connection string |
| `RABBITMQ_URL` | RabbitMQ AMQP connection string |

### Authentication, Cookies & OAuth
| Variable | Description |
| :--- | :--- |
| `JWT_ACCESS_SECRET`, `JWT_REFRESH_SECRET` | Signing secrets for access and refresh JWTs |
| `JWT_ACCESS_EXPIRY`, `JWT_REFRESH_EXPIRY` | Token lifetimes (e.g. `15m`, `168h`) |
| `COOKIE_SECRET`, `COOKIE_DOMAIN`, `COOKIE_SECURE`, `COOKIE_SAMESITE` | Signed HTTP cookie settings (`COOKIE_SECURE=true` in HTTPS production) |
| `ACCESS_COOKIE_EXPIRY`, `REFRESH_COOKIE_EXPIRY` | Cookie lifetimes |
| `KAEL_ISSUER`, `KAEL_CLIENT_ID`, `KAEL_CLIENT_SECRET`, `KAEL_REDIRECT_URI` | Kael OIDC identity provider credentials (`KAEL_ISSUER` defaults to `https://api.kael.devclubxnst.com`) |

### Email, Web Push & Event Operations
| Variable | Description |
| :--- | :--- |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM_EMAIL`, `SMTP_FROM_NAME`, `SMTP_SSL` | Outgoing SMTP mail configuration |
| `MAIL_WORKERS` | Concurrent RabbitMQ email worker count (default `8`) |
| `VAPID_PUBLIC_KEY`, `VAPID_PRIVATE_KEY`, `VAPID_SUBJECT` | Web Push VAPID keys (generate via `go run ./cmd/vapid`) |
| `INTERNAL_EMAIL_DOMAINS` | Comma-separated internal email domains (e.g., `university.edu`). All other emails are treated as external guests (emailed QR passes & exit-scanned). |
| `GLOBAL_RATE_LIMIT`, `UNAUTH_RATE_LIMIT` | Per-minute sliding-window quotas (default `500` / `1000`) |
| `CAMPUS_IP_RATE_LIMIT`, `LOGIN_IP_FAILURE_LIMIT` | High-ceiling per-IP limits for shared campus NAT traffic (default `30000` / `3000`) |

### Backups & Observability
| Variable | Description |
| :--- | :--- |
| `METRICS_SCRAPE_TOKEN` | Bearer token protecting `GET /metrics` |
| `R2_BUCKET`, `R2_ACCOUNT_ID`, `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`, `R2_ENDPOINT` | Cloudflare R2 credentials (backups disabled if `R2_BUCKET` is empty) |
| `BACKUP_INTERVAL`, `BACKUP_PREFIX`, `BACKUP_RETENTION` | Automated `pg_dump` schedule, object prefix, and retention window |
| `GRAFANA_ADMIN_USER`, `GRAFANA_ADMIN_PASSWORD`, `GRAFANA_PORT`, `PROMETHEUS_PORT` | Local monitoring stack ports and credentials |

---

## Testing & Verification

### Backend (`server/`)

```bash
cd server

# Static analysis & binary builds
go vet ./...
go build ./cmd/...

# Unit tests with race detector
go test -v -race ./internal/... ./pkg/...

# End-to-end tests (uses Testcontainers for Postgres, Redis, RabbitMQ — requires Docker)
go test -v -race -count=1 -timeout 6m ./tests/e2e/...
```

### Frontend (`client/`)

```bash
cd client

# Lint
npm run lint

# Production build check
npm run build
```

---

## Monitoring, Health & Backups

- **Health Endpoint (`GET /health`)**: Checks PostgreSQL, Redis, and RabbitMQ queue health. Returns `degraded` if a dependency is unreachable without crashing the server.
- **Prometheus Metrics (`GET /metrics`)**: Exposes HTTP RED metrics alongside PostgreSQL and Redis connection pool statistics, protected by `METRICS_SCRAPE_TOKEN`.
- **Grafana Dashboards**: Pre-provisioned dashboards live in [`server/monitoring/grafana/`](server/monitoring/grafana/).
- **Automated Backups**: When Cloudflare R2 environment variables are configured, the backend runs scheduled `pg_dump` backups in the background and optionally prunes old backups based on `BACKUP_RETENTION`.

---

## Project Structure

```text
cadence/
├── .github/workflows/       # CI (unit + Testcontainers E2E) & deployment workflows
├── client/                  # Next.js 16 frontend
│   ├── app/                 # App Router pages (auth, events, role dashboards)
│   ├── components/          # UI & feature components (tickets, judging, teams, etc.)
│   ├── hooks/               # TanStack Query hooks per domain
│   ├── lib/                 # API client, tenant scoping, QR/CSV/push helpers
│   ├── providers/           # Auth, tenant, query, toast & notification providers
│   ├── public/sw.js         # Service Worker for Web Push notifications
│   ├── services/            # Typed API service modules
│   └── types/               # TypeScript domain models
└── server/                  # Go backend
    ├── cmd/
    │   ├── api/             # Main HTTP API server
    │   ├── migrate/         # Database migration runner
    │   ├── seed/            # Initial admin user seeder
    │   └── vapid/           # VAPID key generator
    ├── internal/
    │   ├── backup/          # Scheduled pg_dump -> Cloudflare R2 service
    │   ├── bootstrap/       # App wiring, middleware, and /api/v2 routes
    │   ├── config/          # Environment configuration parser
    │   ├── database/        # PostgreSQL & Redis client setup
    │   ├── mailer/          # SMTP client, templates & RabbitMQ mail queue
    │   ├── modules/         # Domain modules (auth, users, events, competitions, teams, tickets, judging, notifications, audit)
    │   └── ratelimit/       # Redis sliding-window rate limiter & login guard
    ├── migrations/          # SQL up/down migrations
    ├── monitoring/          # Prometheus configs & Grafana dashboards
    ├── pkg/                 # Shared logger, metrics, audit & AMQP utilities
    └── tests/e2e/           # Testcontainers end-to-end test suite
```
