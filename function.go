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

const maxGitHubTitleRunes = 256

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
	alertData, err := parseFirebaseAlertData(e)
	if err != nil {
		return err
	}

	issue := alertData.Payload.Issue
	if strings.TrimSpace(issue.Title) == "" {
		return fmt.Errorf("missing Crashlytics issue title in event %q", e.ID())
	}

	targetTitle := formatIssueTitle(cfg.TitlePrefix, issue.Title)

	existing, err := ghClient.FindOpenIssueByTitle(ctx, targetTitle)
	if err != nil {
		return fmt.Errorf("search existing GitHub issues: %w", err)
	}
	if existing != nil {
		slog.InfoContext(ctx, "matching open GitHub issue already exists; skipping creation",
			"issue_number", existing.Number,
			"issue_url", existing.HTMLURL,
			"crashlytics_issue_id", issue.ID,
			"repo", cfg.GitHubOwner+"/"+cfg.GitHubRepo,
		)
		return nil
	}

	created, err := ghClient.CreateIssue(ctx, CreateIssueRequest{
		Title:  targetTitle,
		Body:   buildIssueBody(issue),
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

func buildIssueBody(issue CrashlyticsIssue) string {
	subtitle := strings.TrimSpace(issue.Subtitle)
	if subtitle == "" {
		subtitle = "N/A"
	}

	appVersion := strings.TrimSpace(issue.AppVersion)
	if appVersion == "" {
		appVersion = "Unknown"
	}

	issueID := strings.TrimSpace(issue.ID)
	if issueID == "" {
		issueID = "N/A"
	}

	return fmt.Sprintf(
		"### Firebase Crashlytics Fatal Issue\n\n"+
			"- **Error:** %s\n"+
			"- **Location:** `%s`\n"+
			"- **First Seen Version:** `%s`\n"+
			"- **Crashlytics Issue ID:** `%s`\n",
		strings.TrimSpace(issue.Title),
		subtitle,
		appVersion,
		issueID,
	)
}
