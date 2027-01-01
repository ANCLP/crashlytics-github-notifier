# Firebase Crashlytics to GitHub Issue Notifier

Go (`1.22+`) Google Cloud Run function (2nd gen) and container image that listens to Firebase Crashlytics Alerts via Eventarc (`google.firebase.firebasealerts.alerts.v1.published`) and automatically opens or reopens deduplicated GitHub issues.

## Features
- **Deduplicated issue tracking:** Formats titles as `[Crashlytics] <title>` (omitting `appVersion`) and searches open GitHub issues (`is:issue is:open in:title:"..."`) for an exact case-insensitive match before creating a new issue.
- **Regression reopening (`crashlytics.regression`):** Searches both open and closed issues (`is:issue in:title:"..."`). If a matching closed issue exists, it reopens it and posts a comment with the regressed version and Crashlytics issue ID; if no match exists, it creates a new issue.
- **Rich Markdown issue body:** Includes `Error`, `Location` (`subtitle`), `First Seen Version` (`appVersion`), `Crashlytics Issue ID` (`id`), and optional `Alert Type` / `Firebase App ID`, labeled with `bug` and `crashlytics` by default.
- **Pub/Sub & direct CloudEvent compatible:** Handles both direct Eventarc CloudEvents (`data.payload.issue`) and Pub/Sub-wrapped `CE_PUBSUB_BINDING` payloads (`data.message.data`).
- **Multi-project reusable:** All repo and secret bindings (`GITHUB_OWNER`, `GITHUB_REPO`, `GITHUB_TOKEN`, optional `GITHUB_LABELS`, `ALLOWED_ALERT_TYPES`) come from environment variables and Google Cloud Secret Manager.

---

## Prerequisites

1. **Firebase project requirements:**
   - Ensure your project is on the **Blaze (pay-as-you-go)** plan.
   - Ensure **Crashlytics** is active and **New fatal issues** / **Regressions** alerts are enabled in **Firebase Console → Project Settings → Alerts**.

2. **Enable required Google Cloud APIs** *(note: `firebasealerts.googleapis.com` is an Eventarc event source identifier, not an API you enable via `gcloud services enable`—enabling it directly returns `SERVICE_CONFIG_NOT_FOUND_OR_PERMISSION_DENIED`)*:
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

3. **Create the GitHub token secret and grant Secret Manager access BEFORE deploying:**
   - Create a fine-grained GitHub PAT with **Issues: Read and write** on the target repository (or classic PAT with `repo`), and store it in Secret Manager:
     ```bash
     printf '%s' 'YOUR_GITHUB_TOKEN' | gcloud secrets create github-token --data-file=-
     ```
   - Grant the Cloud Run runtime service account (by default `<PROJECT_NUMBER>-compute@developer.gserviceaccount.com`) `roles/secretmanager.secretAccessor` **before** the first deploy—otherwise the Cloud Run revision will fail, leaving a broken service with no URL (`409` or `Invalid push endpoint given` on subsequent deploys):
     ```bash
     PROJECT_NUMBER="$(gcloud projects describe YOUR_PROJECT_ID --format='value(projectNumber)')"
     gcloud secrets add-iam-policy-binding github-token \
       --member="serviceAccount:${PROJECT_NUMBER}-compute@developer.gserviceaccount.com" \
       --role="roles/secretmanager.secretAccessor"
     ```

4. **Grant Eventarc & Pub/Sub IAM permissions:**
   - If your project contains conditional IAM bindings, pass `--condition=None` on `gcloud projects add-iam-policy-binding` to avoid interactive prompts.
   - Ensure these bindings are present:
     - Trigger service account: `roles/eventarc.eventReceiver` (project) and `roles/run.invoker` (on the Cloud Run service / function)
     - Eventarc service agent (`service-<PROJECT_NUMBER>@gcp-sa-eventarc.iam.gserviceaccount.com`): `roles/eventarc.serviceAgent`
     - Pub/Sub service agent (`service-<PROJECT_NUMBER>@gcp-sa-pubsub.iam.gserviceaccount.com`): `roles/pubsub.serviceAgent` and `roles/iam.serviceAccountTokenCreator` (needed so Pub/Sub push attaches valid OIDC tokens and avoids `401 Empty Authorization header value`)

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

To receive **both** `crashlytics.newFatalIssue` and `crashlytics.regression` on a single Eventarc trigger, set `ALERT_TYPE=all` in your `.env` file (this uses `--trigger-event-filters-path-pattern="alerttype=crashlytics.*"` and lets `ALLOWED_ALERT_TYPES` filter inside the container; if your region/provider only allows exact `alerttype` filters, create one trigger per `alerttype`).

> **Safe redeploy behavior:** Both `deploy.sh` and `deploy.ps1` inspect the target before deploying. Healthy (`ACTIVE`) Gen 2 functions update in place, while failed functions or orphaned Cloud Run services (`goog-managed-by=cloudfunctions`) are cleaned up before redeploying. If a standalone Cloud Run service with the same name exists, pass `-ForceReplace` (PowerShell) or `FORCE_REPLACE=true`.

### Option B: Container Images (GHCR & Docker Hub) on Cloud Run

Multi-arch images (`linux/amd64`, `linux/arm64`) are built via `.github/workflows/docker-publish.yml`:
- **GHCR:** `ghcr.io/anclp/crashlytics-github-notifier:latest`
- **Docker Hub:** `docker.io/devjayaditya/crashlytics-github-notifier:latest` (or `vars.DOCKERHUB_USERNAME` when configured)

1. Deploy to Cloud Run (keep **Ingress = All**, **Default HTTPS endpoint = Enable**, and **Require authentication** so Eventarc Pub/Sub push works while unauthenticated callers are rejected):
   ```bash
   gcloud run deploy crashlytics-github-notifier \
     --image=ghcr.io/anclp/crashlytics-github-notifier:latest \
     --region=us-central1 \
     --no-allow-unauthenticated \
     --memory=128Mi \
     --set-env-vars="GITHUB_OWNER=your-owner,GITHUB_REPO=your-repo" \
     --set-secrets="GITHUB_TOKEN=github-token:latest"
   ```
2. Grant `roles/run.invoker` to your trigger service account on that same region, then create the Eventarc trigger in `--location=global` (`alerttype` is required by Eventarc for `google.firebase.firebasealerts.alerts.v1.published`; use `--event-filters-path-pattern="alerttype=crashlytics.*"` to receive both `newFatalIssue` and `regression`, or create separate exact `--event-filters="alerttype=..."` triggers):
   ```bash
   gcloud eventarc triggers create crashlytics-to-github \
     --location=global \
     --destination-run-service=crashlytics-github-notifier \
     --destination-run-region=us-central1 \
     --service-account=YOUR_TRIGGER_SA@YOUR_PROJECT_ID.iam.gserviceaccount.com \
     --event-filters="type=google.firebase.firebasealerts.alerts.v1.published" \
     --event-filters-path-pattern="alerttype=crashlytics.*"
   ```

---

## GitHub Actions Setup (GHCR + Docker Hub)

The workflow in `.github/workflows/docker-publish.yml` automatically:
1. Runs `go vet`, `go test -v -race`, and builds both the library package and `./cmd/server`.
2. Builds the Docker image and runs an end-to-end CloudEvent smoke test against the container.
3. Publishes multi-arch images to **GHCR** (`secrets.GITHUB_TOKEN`) and **Docker Hub** (when `secrets.DOCKERHUB_TOKEN` is set).

Optional repository settings in GitHub **Settings -> Secrets and variables -> Actions**:
- **Secret:** `DOCKERHUB_TOKEN` — Docker Hub access token (if omitted, publishes to GHCR only).
- **Variable:** `DOCKERHUB_USERNAME` — Docker Hub namespace (defaults to `devjayaditya`).

---

## Environment Variables

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `GITHUB_OWNER` | Yes | — | GitHub user or organization name |
| `GITHUB_REPO` | Yes | — | Target GitHub repository name |
| `GITHUB_TOKEN` | Yes | — | GitHub token injected via Secret Manager |
| `GITHUB_LABELS` | No | `bug,crashlytics` | Comma-separated labels applied to created issues |
| `GITHUB_TITLE_PREFIX` | No | `[Crashlytics]` | Prefix prepended to issue titles |
| `ALLOWED_ALERT_TYPES` | No | `crashlytics.newFatalIssue,crashlytics.regression` | Comma-separated Firebase alert types to process (`*` allows all) |
| `GITHUB_API_BASE_URL` | No | `https://api.github.com` | Override for GitHub Enterprise or local `httptest` mocks |

---

## Troubleshooting & Testing Notes

- **App crashes don't appear immediately:** Crashlytics caches fatal crash reports on disk and **uploads them on the next app launch**—always reopen the app after a crash.
- **Repeated crashes don't fire `newFatalIssue`:** `crashlytics.newFatalIssue` fires **only once** per unique Crashlytics issue (even if the Firebase Console still shows the 7-day *Fresh issue* badge). To test again on the same crash, either throw a crash with a new stack trace or close the issue in Crashlytics and trigger it again to fire `crashlytics.regression`.
- **Harmless `Permission denied on 'locations/me-central2'` in Console UI:** When opening *Eventarc → Edit trigger* in the Google Cloud Console, the region/destination dropdown queries all GCP regions including opt-in regions like `me-central2`. This UI banner does not affect `global` triggers or your Cloud Run destination.
- **Manual Pub/Sub smoke test:** Publish directly to the trigger's Pub/Sub topic (`gcloud eventarc triggers describe ... --format='value(transport.pubsub.topic)'`) to verify Pub/Sub → OIDC → Cloud Run → GitHub end-to-end:
  ```bash
  gcloud pubsub topics publish YOUR_EVENTARC_TOPIC \
    --attribute="ce-specversion=1.0,ce-id=pubsub-test-1,ce-source=//firebasealerts.googleapis.com/projects/YOUR_PROJECT_ID,ce-type=google.firebase.firebasealerts.alerts.v1.published,content-type=application/json" \
    --message='{"payload":{"issue":{"id":"test-1","title":"PubSubSmokeTest","subtitle":"MainActivity.kt:1","appVersion":"1.0.0"}}}'
  ```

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
