# nikkahify-admin-api

Admin-only API service.

## Run

1. Copy `.env.example` to `.env`
2. Export env vars
3. Run: `go run ./cmd/admin-api`

## Authentication

- OIDC JWT bearer tokens are validated by issuer and audience.
- Set `AUTH_ENABLED=false` only for local development without an IdP.
- Admin routes are protected by role guards.
- HTTP requests are audit-logged into `audit_events`.

## Database-backed endpoints (current)

- `GET /v1/admin/reports`
- `POST /v1/admin/reports/:report_id/review`
- `GET /v1/admin/verifications`
- `POST /v1/admin/verifications/:case_id/review`
- `GET /v1/admin/wali-requests`
- `POST /v1/admin/wali-requests/:request_id/review`
- `GET /v1/admin/wali-candidates`
- `GET /v1/admin/data-export-requests`
- `POST /v1/admin/data-export-requests/:record_id/review`
- `POST /v1/admin/actions`
