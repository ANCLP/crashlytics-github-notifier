# Firebase Crashlytics to GitHub Issue Notifier

Go (`1.27+`) Google Cloud Run function (2nd gen) and container image that listens to Firebase Crashlytics Alerts via Eventarc (`google.firebase.firebasealerts.alerts.v1.published`) and opens deduplicated GitHub issues.

## Features
- **Deduplicated issue tracking:** Formats titles as `[Crashlytics] <title>` (omitting `appVersion`) and searches open GitHub issues (`is:issue is:open in:title:"..."`) for an exact case-insensitive match before creating a new issue.
- **Rich Markdown issue body:** Includes `Error`, `Location` (`subtitle`), `First Seen Version` (`appVersion`), and `Crashlytics Issue ID` (`id`), labeled with `bug` and `crashlytics` by default.
- **Multi-project reusable:** All repo and secret bindings (`GITHUB_OWNER`, `GITHUB_REPO`, `GITHUB_TOKEN`, optional `GITHUB_LABELS`) come from environment variables and Google Cloud Secret Manager.
- **Flexible deployment:** Deploy directly from source as a Cloud Run function (2nd gen) or run the multi-arch container image from GHCR / Docker Hub.

---

## Prerequisites

1. Enable required Google Cloud APIs in your Firebase/GCP project:
   ```bash
   gcloud services enable \
       cloudfunctions.googleapis.com \
       run.googleapis.com \
       cloudbuild.googleapis.com \
       artifactregistry.googleapis.com \
       eventarc.googleapis.com \
       eventarcpublishing.googleapis.com \
       secretmanager.googleapis.com \
       firebase.googleapis.com
   ```

2. Store a GitHub Personal Access Token (fine-grained PAT with **Issues: Read and write** on the target repository, or classic PAT with `repo`) in Secret Manager:
   ```bash
   printf '%s' 'YOUR_GITHUB_TOKEN' | gcloud secrets create github-token --data-file=-
   ```

3. Ensure the runtime/trigger service account has permissions:
   - `roles/secretmanager.secretAccessor` on the `github-token` secret
   - `roles/eventarc.eventReceiver`
   - `roles/run.invoker`

---

## Deploying

### Option A: Cloud Run Function (2nd Gen) via `deploy.sh` / `deploy.ps1`

Copy `.env.example` (for example `.env.my-app`), fill in `GCP_PROJECT`, `GITHUB_OWNER`, `GITHUB_REPO`, and `GITHUB_SECRET`, and run:

```bash
./deploy.sh .env.my-app
```

On Windows PowerShell:

```powershell
.\deploy.ps1 .env.my-app
```

> **Safe redeploy behavior:** Both `deploy.sh` and `deploy.ps1` inspect the target before deploying. Healthy (`ACTIVE`) Gen 2 functions update in place, while failed functions or orphaned Cloud Run services (`goog-managed-by=cloudfunctions`) are cleaned up before redeploying. If a standalone Cloud Run service with the same name exists, pass `-ForceReplace` (PowerShell) or `FORCE_REPLACE=true` to replace it.

Or pass environment variables inline:

```bash
GCP_PROJECT=your-firebase-project-id \
GITHUB_OWNER=your-github-owner \
GITHUB_REPO=your-github-repo \
./deploy.sh
```

### Option B: Container Images (GHCR & Docker Hub)

Multi-arch images (`linux/amd64`, `linux/arm64`) are built via `.github/workflows/docker-publish.yml`:
- **GHCR:** `ghcr.io/anclp/crashlytics-github-notifier:latest`
- **Docker Hub:** `docker.io/anclp/crashlytics-github-notifier:latest` (or `vars.DOCKERHUB_USERNAME` when configured)

Run locally:
```bash
docker run --rm -p 8080:8080 \
  -e GITHUB_OWNER=your-github-owner \
  -e GITHUB_REPO=your-github-repo \
  -e GITHUB_TOKEN=your-token \
  ghcr.io/anclp/crashlytics-github-notifier:latest
```

---

## GitHub Actions Setup (GHCR + Docker Hub)

The workflow in `.github/workflows/docker-publish.yml` automatically:
1. Runs `go vet`, `go test -v -race`, and builds both the library package and `./cmd/server`.
2. Builds the Docker image and runs an end-to-end CloudEvent smoke test against the container.
3. Publishes multi-arch images to **GHCR** (`secrets.GITHUB_TOKEN`) and **Docker Hub** (when `secrets.DOCKERHUB_TOKEN` is set).

Optional repository settings in GitHub **Settings -> Secrets and variables -> Actions**:
- **Secret:** `DOCKERHUB_TOKEN` — Docker Hub access token (if omitted, publishes to GHCR only).
- **Variable:** `DOCKERHUB_USERNAME` — Docker Hub namespace (defaults to `anclp`).

---

## Environment Variables

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `GITHUB_OWNER` | Yes | — | GitHub user or organization name |
| `GITHUB_REPO` | Yes | — | Target GitHub repository name |
| `GITHUB_TOKEN` | Yes | — | GitHub token injected via Secret Manager |
| `GITHUB_LABELS` | No | `bug,crashlytics` | Comma-separated labels applied to created issues |
| `GITHUB_TITLE_PREFIX` | No | `[Crashlytics]` | Prefix prepended to issue titles |
| `GITHUB_API_BASE_URL` | No | `https://api.github.com` | Override for GitHub Enterprise or local `httptest` mocks |

---

## Local Verification

```bash
go mod tidy
go test -v ./...
go vet ./...
go build ./... ./cmd/server
```

---

## License

[MIT](LICENSE)
