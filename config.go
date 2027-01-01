package notifygit

import (
	"fmt"
	"os"
	"strings"
)

const (
	defaultGitHubAPIBaseURL = "https://api.github.com"
	defaultTitlePrefix      = "[Crashlytics]"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	GitHubOwner       string
	GitHubRepo        string
	GitHubToken       string
	GitHubAPIBaseURL  string
	Labels            []string
	TitlePrefix       string
	AllowedAlertTypes map[string]struct{}
}

// LoadConfigFromEnv reads and validates required and optional configuration from environment variables.
func LoadConfigFromEnv() (Config, error) {
	owner := strings.TrimSpace(os.Getenv("GITHUB_OWNER"))
	repo := strings.TrimSpace(os.Getenv("GITHUB_REPO"))
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))

	var missing []string
	if owner == "" {
		missing = append(missing, "GITHUB_OWNER")
	}
	if repo == "" {
		missing = append(missing, "GITHUB_REPO")
	}
	if token == "" {
		missing = append(missing, "GITHUB_TOKEN")
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required environment variable(s): %s", strings.Join(missing, ", "))
	}

	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("GITHUB_API_BASE_URL")), "/")
	if baseURL == "" {
		baseURL = defaultGitHubAPIBaseURL
	}

	titlePrefix := strings.TrimSpace(os.Getenv("GITHUB_TITLE_PREFIX"))
	if titlePrefix == "" {
		titlePrefix = defaultTitlePrefix
	}

	labels := parseCSVList(os.Getenv("GITHUB_LABELS"), []string{"bug", "crashlytics"})
	allowedTypes := parseAllowedAlertTypes(os.Getenv("ALLOWED_ALERT_TYPES"))

	return Config{
		GitHubOwner:       owner,
		GitHubRepo:        repo,
		GitHubToken:       token,
		GitHubAPIBaseURL:  baseURL,
		Labels:            labels,
		TitlePrefix:       titlePrefix,
		AllowedAlertTypes: allowedTypes,
	}, nil
}

func parseCSVList(raw string, fallback []string) []string {
	if strings.TrimSpace(raw) == "" {
		return fallback
	}
	parts := strings.Split(raw, ",")
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			items = append(items, trimmed)
		}
	}
	if len(items) == 0 {
		return fallback
	}
	return items
}

func parseAllowedAlertTypes(raw string) map[string]struct{} {
	list := parseCSVList(raw, []string{"crashlytics.newFatalIssue", "crashlytics.regression"})
	allowed := make(map[string]struct{}, len(list))
	for _, item := range list {
		allowed[item] = struct{}{}
	}
	return allowed
}

// IsAlertTypeAllowed reports whether an incoming Firebase alerttype should be processed.
func (c Config) IsAlertTypeAllowed(alertType string) bool {
	if len(c.AllowedAlertTypes) == 0 || alertType == "" {
		return true
	}
	if _, ok := c.AllowedAlertTypes["*"]; ok {
		return true
	}
	_, ok := c.AllowedAlertTypes[alertType]
	return ok
}
