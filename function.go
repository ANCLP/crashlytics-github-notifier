package notifygit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/GoogleCloudPlatform/functions-framework-go/functions"
	"github.com/cloudevents/sdk-go/v2/event"
)

const (
	maxGitHubTitleRunes = 256
	alertTypeNewFatal   = "crashlytics.newFatalIssue"
	alertTypeRegression = "crashlytics.regression"
)

func init() {
	functions.CloudEvent("HandleCrashlyticsAlert", HandleCrashlyticsAlert)
}

// HandleCrashlyticsAlert is the CloudEvent entry point for Firebase Crashlytics Eventarc alerts.
func HandleCrashlyticsAlert(ctx context.Context, e event.Event) error {
	cfg, err := LoadConfigFromEnv()
	if err != nil {
		slog.ErrorContext(ctx, "invalid configuration", "error", err)
		return err
	}

	ghClient := NewGitHubClient(cfg)
	return handleCrashlyticsAlert(ctx, e, cfg, ghClient)
}

func handleCrashlyticsAlert(ctx context.Context, e event.Event, cfg Config, ghClient *GitHubClient) error {
	extAlertType := extensionString(e, "alerttype")
	extAppID := extensionString(e, "appid")

	slog.InfoContext(ctx, "received CloudEvent",
		"event_id", e.ID(),
		"event_type", e.Type(),
		"event_source", e.Source(),
		"alerttype", extAlertType,
		"appid", extAppID,
	)

	alertData, err := parseFirebaseAlertData(e)
	if err != nil {
		return err
	}

	alertType := resolveAlertType(extAlertType, alertData)
	appID := firstNonEmpty(extAppID, alertData.AppID)

	if alertType != "" && !cfg.IsAlertTypeAllowed(alertType) {
		slog.InfoContext(ctx, "ignoring unconfigured Firebase alert type",
			"event_id", e.ID(),
			"alerttype", alertType,
			"appid", appID,
		)
		return nil
	}

	issue := alertData.Payload.Issue
	if strings.TrimSpace(issue.Title) == "" {
		if isNonIssueAlertType(alertType) {
			slog.InfoContext(ctx, "ignoring non-issue Firebase alert without issue payload",
				"event_id", e.ID(),
				"alerttype", alertType,
			)
			return nil
		}
		return fmt.Errorf("missing Crashlytics issue title in event %q", e.ID())
	}

	targetTitle := formatIssueTitle(cfg.TitlePrefix, issue.Title)
	isRegression := alertType == alertTypeRegression

	existing, err := ghClient.FindIssueByTitle(ctx, targetTitle, isRegression)
	if err != nil {
		return fmt.Errorf("search existing GitHub issues: %w", err)
	}
	if existing != nil {
		if strings.EqualFold(existing.State, "open") || !isRegression {
			slog.InfoContext(ctx, "matching open GitHub issue already exists; skipping creation",
				"issue_number", existing.Number,
				"issue_url", existing.HTMLURL,
				"crashlytics_issue_id", issue.ID,
				"alerttype", alertType,
				"repo", cfg.GitHubOwner+"/"+cfg.GitHubRepo,
			)
			return nil
		}

		reopened, err := ghClient.ReopenIssue(ctx, existing.Number)
		if err != nil {
			return err
		}
		if err := ghClient.AddIssueComment(ctx, reopened.Number, buildRegressionComment(issue, appID)); err != nil {
			slog.WarnContext(ctx, "reopened GitHub issue but failed to post regression comment",
				"issue_number", reopened.Number,
				"error", err,
			)
		}
		slog.InfoContext(ctx, "reopened closed GitHub issue for Crashlytics regression",
			"issue_number", reopened.Number,
			"issue_url", reopened.HTMLURL,
			"crashlytics_issue_id", issue.ID,
			"app_version", issue.AppVersion,
			"repo", cfg.GitHubOwner+"/"+cfg.GitHubRepo,
		)
		return nil
	}

	created, err := ghClient.CreateIssue(ctx, CreateIssueRequest{
		Title:  targetTitle,
		Body:   buildIssueBody(issue, alertType, appID),
		Labels: cfg.Labels,
	})
	if err != nil {
		return fmt.Errorf("create GitHub issue: %w", err)
	}

	slog.InfoContext(ctx, "created GitHub issue for Crashlytics alert",
		"issue_number", created.Number,
		"issue_url", created.HTMLURL,
		"crashlytics_issue_id", issue.ID,
		"app_version", issue.AppVersion,
		"alerttype", alertType,
		"repo", cfg.GitHubOwner+"/"+cfg.GitHubRepo,
	)
	return nil
}

// parseFirebaseAlertData extracts FirebaseAlertData from direct Firebase Alerts CloudEvents
// as well as Pub/Sub-wrapped CloudEvents (data.message.data) when delivered via CE_PUBSUB_BINDING.
func parseFirebaseAlertData(e event.Event) (FirebaseAlertData, error) {
	var alertData FirebaseAlertData
	if err := e.DataAs(&alertData); err != nil {
		return FirebaseAlertData{}, fmt.Errorf("parse Firebase alert CloudEvent data: %w", err)
	}
	if strings.TrimSpace(alertData.Payload.Issue.Title) != "" {
		return alertData, nil
	}

	var pubsubWrapper struct {
		Message struct {
			Data []byte `json:"data"`
		} `json:"message"`
	}
	if err := e.DataAs(&pubsubWrapper); err == nil && len(pubsubWrapper.Message.Data) > 0 {
		if err := json.Unmarshal(pubsubWrapper.Message.Data, &alertData); err != nil {
			return FirebaseAlertData{}, fmt.Errorf("parse Pub/Sub-wrapped Firebase alert data: %w", err)
		}
		if strings.TrimSpace(alertData.Payload.Issue.Title) != "" {
			return alertData, nil
		}

		// Handle full CloudEvent JSON serialized inside Pub/Sub message.data
		var nestedCE struct {
			Data FirebaseAlertData `json:"data"`
		}
		if err := json.Unmarshal(pubsubWrapper.Message.Data, &nestedCE); err == nil &&
			strings.TrimSpace(nestedCE.Data.Payload.Issue.Title) != "" {
			return nestedCE.Data, nil
		}
	}

	return alertData, nil
}

// formatIssueTitle constructs `[Crashlytics] <title>` without appVersion so identical crashes
// across app versions map to the same issue title, capped at GitHub's 256-rune title limit.
func formatIssueTitle(prefix, rawTitle string) string {
	cleanTitle := strings.Join(strings.Fields(rawTitle), " ")
	full := fmt.Sprintf("%s %s", prefix, cleanTitle)
	if utf8.RuneCountInString(full) <= maxGitHubTitleRunes {
		return full
	}

	runes := []rune(full)
	return string(runes[:maxGitHubTitleRunes-3]) + "..."
}

func buildIssueBody(issue CrashlyticsIssue, alertType, appID string) string {
	subtitle := fallbackTrimmed(issue.Subtitle, "N/A")
	appVersion := fallbackTrimmed(issue.AppVersion, "Unknown")
	issueID := fallbackTrimmed(issue.ID, "N/A")

	var sb strings.Builder
	fmt.Fprintf(&sb,
		"### Firebase Crashlytics Issue\n\n"+
			"- **Error:** %s\n"+
			"- **Location:** `%s`\n"+
			"- **First Seen Version:** `%s`\n"+
			"- **Crashlytics Issue ID:** `%s`\n",
		strings.TrimSpace(issue.Title),
		subtitle,
		appVersion,
		issueID,
	)
	if alertType != "" {
		fmt.Fprintf(&sb, "- **Alert Type:** `%s`\n", alertType)
	}
	if appID != "" {
		fmt.Fprintf(&sb, "- **Firebase App ID:** `%s`\n", appID)
	}
	return sb.String()
}

func buildRegressionComment(issue CrashlyticsIssue, appID string) string {
	appVersion := fallbackTrimmed(issue.AppVersion, "Unknown")
	subtitle := fallbackTrimmed(issue.Subtitle, "N/A")
	issueID := fallbackTrimmed(issue.ID, "N/A")

	var sb strings.Builder
	fmt.Fprintf(&sb,
		"Reopened automatically due to a **Firebase Crashlytics regression** alert.\n\n"+
			"- **Regressed Version:** `%s`\n"+
			"- **Location:** `%s`\n"+
			"- **Crashlytics Issue ID:** `%s`\n",
		appVersion,
		subtitle,
		issueID,
	)
	if appID != "" {
		fmt.Fprintf(&sb, "- **Firebase App ID:** `%s`\n", appID)
	}
	return sb.String()
}

func extensionString(e event.Event, key string) string {
	val, ok := e.Extensions()[key]
	if !ok || val == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(val))
}

func resolveAlertType(extAlertType string, data FirebaseAlertData) string {
	if t := firstNonEmpty(extAlertType, data.AlertType); t != "" {
		return t
	}
	switch {
	case strings.HasSuffix(data.Payload.Type, "CrashlyticsRegressionAlertPayload"):
		return alertTypeRegression
	case strings.HasSuffix(data.Payload.Type, "CrashlyticsNewFatalIssuePayload"):
		return alertTypeNewFatal
	case strings.HasSuffix(data.Payload.Type, "CrashlyticsNewAnrIssuePayload"):
		return "crashlytics.newAnrIssue"
	case strings.HasSuffix(data.Payload.Type, "CrashlyticsNewNonfatalIssuePayload"):
		return "crashlytics.newNonfatalIssue"
	default:
		return ""
	}
}

func isNonIssueAlertType(alertType string) bool {
	return alertType == "crashlytics.velocity" ||
		alertType == "crashlytics.stabilityDigest" ||
		(alertType != "" && !strings.HasPrefix(alertType, "crashlytics."))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func fallbackTrimmed(raw, fallback string) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return trimmed
	}
	return fallback
}
