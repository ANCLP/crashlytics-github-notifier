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

# GitHub target & Secret Manager configuration
GITHUB_OWNER="${GITHUB_OWNER:-}"
GITHUB_REPO="${GITHUB_REPO:-}"
GITHUB_SECRET="${GITHUB_SECRET:-github-token:latest}"
GITHUB_LABELS="${GITHUB_LABELS:-}"
GITHUB_TITLE_PREFIX="${GITHUB_TITLE_PREFIX:-}"
TRIGGER_SERVICE_ACCOUNT="${TRIGGER_SERVICE_ACCOUNT:-}"

if [[ -z "${GCP_PROJECT}" ]]; then
  echo "Error: GCP_PROJECT is not set and no active gcloud project is configured." >&2
  exit 1
fi
if [[ -z "${GITHUB_OWNER}" || -z "${GITHUB_REPO}" ]]; then
  echo "Error: GITHUB_OWNER and GITHUB_REPO must be set (via environment variables or an env file)." >&2
  exit 1
fi

ENV_VARS="^@^GITHUB_OWNER=${GITHUB_OWNER}@GITHUB_REPO=${GITHUB_REPO}"
if [[ -n "${GITHUB_LABELS}" ]]; then
  ENV_VARS="${ENV_VARS}@GITHUB_LABELS=${GITHUB_LABELS}"
fi
if [[ -n "${GITHUB_TITLE_PREFIX}" ]]; then
  ENV_VARS="${ENV_VARS}@GITHUB_TITLE_PREFIX=${GITHUB_TITLE_PREFIX}"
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
  --trigger-event-filters="alerttype=${ALERT_TYPE}"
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
