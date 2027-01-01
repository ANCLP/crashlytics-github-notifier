#!/usr/bin/env bash
set -euo pipefail

# Optional: pass a project-specific env file, e.g. ./deploy.sh .env.my-app
if [[ $# -ge 1 && -n "${1:-}" ]]; then
  if [[ ! -f "$1" ]]; then
    echo "Error: env file '$1' not found." >&2
    exit 1
  fi
  set -a
  # shellcheck disable=SC1090
  source "$1"
  set +a
fi

# Project & Cloud Function settings (override via env vars or an env file for multi-project reuse)
GCP_PROJECT="${GCP_PROJECT:-$(gcloud config get-value project 2>/dev/null || true)}"
FUNCTION_NAME="${FUNCTION_NAME:-crashlytics-github-notifier}"
REGION="${REGION:-us-central1}"
TRIGGER_LOCATION="${TRIGGER_LOCATION:-global}"
ALERT_TYPE="${ALERT_TYPE:-crashlytics.newFatalIssue}"
MEMORY="${MEMORY:-128Mi}"
TIMEOUT="${TIMEOUT:-60s}"
FORCE_REPLACE="${FORCE_REPLACE:-false}"

# GitHub target & Secret Manager configuration
GITHUB_OWNER="${GITHUB_OWNER:-}"
GITHUB_REPO="${GITHUB_REPO:-}"
GITHUB_SECRET="${GITHUB_SECRET:-github-token:latest}"
GITHUB_LABELS="${GITHUB_LABELS:-}"
GITHUB_TITLE_PREFIX="${GITHUB_TITLE_PREFIX:-}"
ALLOWED_ALERT_TYPES="${ALLOWED_ALERT_TYPES:-}"
TRIGGER_SERVICE_ACCOUNT="${TRIGGER_SERVICE_ACCOUNT:-}"

if [[ -z "${GCP_PROJECT}" ]]; then
  echo "Error: GCP_PROJECT is not set and no active gcloud project is configured." >&2
  exit 1
fi
if [[ -z "${GITHUB_OWNER}" || -z "${GITHUB_REPO}" ]]; then
  echo "Error: GITHUB_OWNER and GITHUB_REPO must be set (via environment variables or an env file)." >&2
  exit 1
fi

cleanup_run_service_if_needed() {
  local run_managed_by=""
  if run_managed_by=$(gcloud run services describe "${FUNCTION_NAME}" \
    --region="${REGION}" \
    --project="${GCP_PROJECT}" \
    --format="value(metadata.labels['goog-managed-by'])" 2>/dev/null); then
    if [[ "${run_managed_by}" == "cloudfunctions" || "${FORCE_REPLACE}" == "true" ]]; then
      echo "Removing existing Cloud Run service '${FUNCTION_NAME}' (managed-by='${run_managed_by:-manual}') before redeploy..."
      gcloud run services delete "${FUNCTION_NAME}" \
        --region="${REGION}" \
        --project="${GCP_PROJECT}" \
        --quiet
    else
      echo "Error: A standalone Cloud Run service named '${FUNCTION_NAME}' already exists in '${REGION}' (not managed by Cloud Functions)." >&2
      echo "Set FORCE_REPLACE=true to replace it, or override FUNCTION_NAME." >&2
      exit 1
    fi
  fi
}

# Safe pre-flight check to avoid 409 conflicts when a prior deploy left an unhealthy function or orphaned Cloud Run service
if fn_state=$(gcloud functions describe "${FUNCTION_NAME}" \
  --gen2 \
  --region="${REGION}" \
  --project="${GCP_PROJECT}" \
  --format="value(state)" 2>/dev/null); then
  if [[ "${fn_state}" == "ACTIVE" ]]; then
    echo "Existing Gen 2 function '${FUNCTION_NAME}' is ACTIVE; updating in place..."
  else
    echo "Existing Gen 2 function '${FUNCTION_NAME}' is in state '${fn_state}'; deleting before clean redeploy..."
    gcloud functions delete "${FUNCTION_NAME}" \
      --gen2 \
      --region="${REGION}" \
      --project="${GCP_PROJECT}" \
      --quiet
    cleanup_run_service_if_needed
  fi
else
  cleanup_run_service_if_needed
fi

ENV_VARS="^@^GITHUB_OWNER=${GITHUB_OWNER}@GITHUB_REPO=${GITHUB_REPO}"
if [[ -n "${GITHUB_LABELS}" ]]; then
  ENV_VARS="${ENV_VARS}@GITHUB_LABELS=${GITHUB_LABELS}"
fi
if [[ -n "${GITHUB_TITLE_PREFIX}" ]]; then
  ENV_VARS="${ENV_VARS}@GITHUB_TITLE_PREFIX=${GITHUB_TITLE_PREFIX}"
fi
if [[ -n "${ALLOWED_ALERT_TYPES}" ]]; then
  ENV_VARS="${ENV_VARS}@ALLOWED_ALERT_TYPES=${ALLOWED_ALERT_TYPES}"
fi

DEPLOY_ARGS=(
  "${FUNCTION_NAME}"
  --gen2
  --runtime=go122
  --project="${GCP_PROJECT}"
  --region="${REGION}"
  --source=.
  --entry-point=HandleCrashlyticsAlert
  --trigger-event-filters="type=google.firebase.firebasealerts.alerts.v1.published"
)

if [[ -n "${ALERT_TYPE}" && "${ALERT_TYPE}" != "all" ]]; then
  DEPLOY_ARGS+=(--trigger-event-filters="alerttype=${ALERT_TYPE}")
else
  DEPLOY_ARGS+=(--trigger-event-filters-path-pattern="alerttype=crashlytics.*")
fi

DEPLOY_ARGS+=(
  --trigger-location="${TRIGGER_LOCATION}"
  --set-env-vars="${ENV_VARS}"
  --set-secrets="GITHUB_TOKEN=${GITHUB_SECRET}"
  --memory="${MEMORY}"
  --timeout="${TIMEOUT}"
  --no-allow-unauthenticated
)

if [[ -n "${TRIGGER_SERVICE_ACCOUNT}" ]]; then
  DEPLOY_ARGS+=(--trigger-service-account="${TRIGGER_SERVICE_ACCOUNT}")
fi

echo "Deploying ${FUNCTION_NAME} to project=${GCP_PROJECT} (region=${REGION}) -> GitHub ${GITHUB_OWNER}/${GITHUB_REPO}..."
gcloud functions deploy "${DEPLOY_ARGS[@]}"
