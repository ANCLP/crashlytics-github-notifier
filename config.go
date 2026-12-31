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
	GitHubOwner      string
	GitHubRepo       string
	GitHubToken      string
	GitHubAPIBaseURL string
	Labels           []string
	TitlePrefix      string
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

	labels := parseLabels(os.Getenv("GITHUB_LABELS"))

	return Config{
		GitHubOwner:      owner,
		GitHubRepo:       repo,
		GitHubToken:      token,
		GitHubAPIBaseURL: baseURL,
		Labels:           labels,
		TitlePrefix:      titlePrefix,
	}, nil
}

func parseLabels(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{"bug", "crashlytics"}
	}
	parts := strings.Split(raw, ",")
	labels := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			labels = append(labels, trimmed)
		}
	}
	if len(labels) == 0 {
		return []string{"bug", "crashlytics"}
	}
	return labels
}
