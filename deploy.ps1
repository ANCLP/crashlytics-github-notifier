[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [string]$EnvFile,

    [switch]$ForceReplace
)

$ErrorActionPreference = 'Stop'

# Optional: load variables from a project-specific env file, e.g. .\deploy.ps1 .env.my-app
if ($EnvFile) {
    if (-not (Test-Path -LiteralPath $EnvFile -PathType Leaf)) {
        Write-Error "Env file '$EnvFile' not found."
        exit 1
    }

    foreach ($rawLine in Get-Content -LiteralPath $EnvFile) {
        $line = $rawLine.Trim()
        if (-not $line -or $line.StartsWith('#')) {
            continue
        }
        if ($line.StartsWith('export ')) {
            $line = $line.Substring(7).Trim()
        }
        $idx = $line.IndexOf('=')
        if ($idx -lt 1) {
            continue
        }
        $key = $line.Substring(0, $idx).Trim()
        $val = $line.Substring($idx + 1).Trim()
        if (($val.StartsWith('"') -and $val.EndsWith('"')) -or ($val.StartsWith("'") -and $val.EndsWith("'"))) {
            if ($val.Length -ge 2) {
                $val = $val.Substring(1, $val.Length - 2)
            }
        }
        [Environment]::SetEnvironmentVariable($key, $val, 'Process')
    }
}

function Get-EnvOrDefault {
    param(
        [string]$Name,
        [string]$Default = ''
    )
    $value = [Environment]::GetEnvironmentVariable($Name, 'Process')
    if ([string]::IsNullOrWhiteSpace($value)) {
        return $Default
    }
    return $value.Trim()
}

function Invoke-GcloudQuery {
    param([string[]]$Arguments)
    $prevEAP = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $output = & gcloud @Arguments 2>$null
        $code = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $prevEAP
    }
    return [PSCustomObject]@{
        Success = ($code -eq 0)
        Output  = (($output | Out-String).Trim())
    }
}

$GcpProject = Get-EnvOrDefault 'GCP_PROJECT'
if (-not $GcpProject) {
    $projQuery = Invoke-GcloudQuery -Arguments @('config', 'get-value', 'project')
    if ($projQuery.Success) {
        $GcpProject = $projQuery.Output
    }
}

$FunctionName          = Get-EnvOrDefault 'FUNCTION_NAME' 'crashlytics-github-notifier'
$Region                = Get-EnvOrDefault 'REGION' 'us-central1'
$TriggerLocation       = Get-EnvOrDefault 'TRIGGER_LOCATION' 'global'
$AlertType             = Get-EnvOrDefault 'ALERT_TYPE' 'crashlytics.newFatalIssue'
$Memory                = Get-EnvOrDefault 'MEMORY' '128Mi'
$Timeout               = Get-EnvOrDefault 'TIMEOUT' '60s'
$ShouldForceReplace    = $ForceReplace.IsPresent -or ((Get-EnvOrDefault 'FORCE_REPLACE' 'false').ToLowerInvariant() -eq 'true')

$GitHubOwner           = Get-EnvOrDefault 'GITHUB_OWNER'
$GitHubRepo            = Get-EnvOrDefault 'GITHUB_REPO'
$GitHubSecret          = Get-EnvOrDefault 'GITHUB_SECRET' 'github-token:latest'
$GitHubLabels          = Get-EnvOrDefault 'GITHUB_LABELS'
$GitHubTitlePrefix     = Get-EnvOrDefault 'GITHUB_TITLE_PREFIX'
$AllowedAlertTypes     = Get-EnvOrDefault 'ALLOWED_ALERT_TYPES'
$TriggerServiceAccount = Get-EnvOrDefault 'TRIGGER_SERVICE_ACCOUNT'

if (-not $GcpProject) {
    Write-Error 'GCP_PROJECT is not set and no active gcloud project is configured.'
    exit 1
}
if (-not $GitHubOwner -or -not $GitHubRepo) {
    Write-Error 'GITHUB_OWNER and GITHUB_REPO must be set (via environment variables or an env file).'
    exit 1
}

function Remove-RunServiceIfNeeded {
    $runCheck = Invoke-GcloudQuery -Arguments @(
        'run', 'services', 'describe', $FunctionName,
        "--region=$Region",
        "--project=$GcpProject",
        "--format=value(metadata.labels['goog-managed-by'])"
    )
    if (-not $runCheck.Success) {
        return
    }

    $managedBy = $runCheck.Output
    if ($managedBy -eq 'cloudfunctions' -or $ShouldForceReplace) {
        $labelText = if ($managedBy) { $managedBy } else { 'manual' }
        Write-Host "Removing existing Cloud Run service '$FunctionName' (managed-by='$labelText') before redeploy..."
        & gcloud run services delete $FunctionName "--region=$Region" "--project=$GcpProject" --quiet
        if ($LASTEXITCODE -ne 0) {
            exit $LASTEXITCODE
        }
    } else {
        Write-Error "A standalone Cloud Run service named '$FunctionName' already exists in '$Region' (not managed by Cloud Functions). Re-run with -ForceReplace (or FORCE_REPLACE=true) to replace it, or set a different FUNCTION_NAME."
        exit 1
    }
}

# Safe pre-flight check to avoid 409 conflicts when a prior deploy left an unhealthy function or orphaned Cloud Run service
$fnCheck = Invoke-GcloudQuery -Arguments @(
    'functions', 'describe', $FunctionName,
    '--gen2',
    "--region=$Region",
    "--project=$GcpProject",
    '--format=value(state)'
)

if ($fnCheck.Success) {
    if ($fnCheck.Output -eq 'ACTIVE') {
        Write-Host "Existing Gen 2 function '$FunctionName' is ACTIVE; updating in place..."
    } else {
        Write-Host "Existing Gen 2 function '$FunctionName' is in state '$($fnCheck.Output)'; deleting before clean redeploy..."
        & gcloud functions delete $FunctionName --gen2 "--region=$Region" "--project=$GcpProject" --quiet
        if ($LASTEXITCODE -ne 0) {
            exit $LASTEXITCODE
        }
        Remove-RunServiceIfNeeded
    }
} else {
    Remove-RunServiceIfNeeded
}

$EnvVars = "^@^GITHUB_OWNER=$GitHubOwner@GITHUB_REPO=$GitHubRepo"
if ($GitHubLabels) {
    $EnvVars += "@GITHUB_LABELS=$GitHubLabels"
}
if ($GitHubTitlePrefix) {
    $EnvVars += "@GITHUB_TITLE_PREFIX=$GitHubTitlePrefix"
}
if ($AllowedAlertTypes) {
    $EnvVars += "@ALLOWED_ALERT_TYPES=$AllowedAlertTypes"
}

$DeployArgs = @(
    'functions', 'deploy', $FunctionName,
    '--gen2',
    '--runtime=go122',
    "--project=$GcpProject",
    "--region=$Region",
    '--source=.',
    '--entry-point=HandleCrashlyticsAlert',
    '--trigger-event-filters=type=google.firebase.firebasealerts.alerts.v1.published'
)

if ($AlertType -and $AlertType -ne 'all') {
    $DeployArgs += "--trigger-event-filters=alerttype=$AlertType"
} else {
    $DeployArgs += '--trigger-event-filters-path-pattern=alerttype=crashlytics.*'
}

$DeployArgs += @(
    "--trigger-location=$TriggerLocation",
    "--set-env-vars=$EnvVars",
    "--set-secrets=GITHUB_TOKEN=$GitHubSecret",
    "--memory=$Memory",
    "--timeout=$Timeout",
    '--no-allow-unauthenticated'
)

if ($TriggerServiceAccount) {
    $DeployArgs += "--trigger-service-account=$TriggerServiceAccount"
}

Write-Host "Deploying $FunctionName to project=$GcpProject (region=$Region) -> GitHub $GitHubOwner/$GitHubRepo..."
& gcloud @DeployArgs
if ($LASTEXITCODE -ne 0) {
    exit $LASTEXITCODE
}
