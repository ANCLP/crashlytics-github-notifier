package notifygit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	githubAPIVersion    = "2022-11-28"
	githubAcceptHeader  = "application/vnd.github+json"
	githubUserAgent     = "crashlytics-github-notifier"
	defaultHTTPTimeout  = 15 * time.Second
	maxErrorBodyBytes   = 4096
)

// GitHubClient interacts with the GitHub REST API for issue search and creation.
type GitHubClient struct {
	BaseURL    string
	Owner      string
	Repo       string
	Token      string
	HTTPClient *http.Client
}

// NewGitHubClient constructs a GitHubClient configured from runtime Config.
func NewGitHubClient(cfg Config) *GitHubClient {
	return &GitHubClient{
		BaseURL: strings.TrimRight(cfg.GitHubAPIBaseURL, "/"),
		Owner:   cfg.GitHubOwner,
		Repo:    cfg.GitHubRepo,
		Token:   cfg.GitHubToken,
		HTTPClient: &http.Client{
			Timeout: defaultHTTPTimeout,
		},
	}
}

// FindOpenIssueByTitle searches open issues in the configured repository and returns
// the first issue matching targetTitle case-insensitively, or nil if none exists.
func (c *GitHubClient) FindOpenIssueByTitle(ctx context.Context, targetTitle string) (*GitHubIssue, error) {
	// Replace double quotes in the search phrase so they do not break the quoted in:title:"..." qualifier.
	searchPhrase := strings.ReplaceAll(targetTitle, `"`, " ")
	query := fmt.Sprintf(`repo:%s/%s is:issue is:open in:title:"%s"`, c.Owner, c.Repo, searchPhrase)

	params := url.Values{}
	params.Set("q", query)
	params.Set("per_page", "100")

	endpoint := fmt.Sprintf("%s/search/issues?%s", c.BaseURL, params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create search request: %w", err)
	}
	c.setCommonHeaders(req)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute GitHub search request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("GitHub search API returned status %d: %s", resp.StatusCode, readBoundedBody(resp.Body))
	}

	var searchResp GitHubSearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&searchResp); err != nil {
		return nil, fmt.Errorf("decode GitHub search response: %w", err)
	}

	for i := range searchResp.Items {
		if strings.EqualFold(searchResp.Items[i].Title, targetTitle) {
			match := searchResp.Items[i]
			return &match, nil
		}
	}
	return nil, nil
}

// CreateIssue creates a new issue in the configured repository.
func (c *GitHubClient) CreateIssue(ctx context.Context, payload CreateIssueRequest) (*GitHubIssue, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal create issue request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues", c.BaseURL, url.PathEscape(c.Owner), url.PathEscape(c.Repo))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("create issue request: %w", err)
	}
	c.setCommonHeaders(req)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute GitHub create issue request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("GitHub create issue API returned status %d: %s", resp.StatusCode, readBoundedBody(resp.Body))
	}

	var created GitHubIssue
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		return nil, fmt.Errorf("decode GitHub create issue response: %w", err)
	}
	return &created, nil
}

func (c *GitHubClient) setCommonHeaders(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", githubAcceptHeader)
	req.Header.Set("X-GitHub-Api-Version", githubAPIVersion)
	req.Header.Set("User-Agent", githubUserAgent)
}

func (c *GitHubClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

func readBoundedBody(r io.Reader) string {
	data, err := io.ReadAll(io.LimitReader(r, maxErrorBodyBytes))
	if err != nil {
		return fmt.Sprintf("<failed to read body: %v>", err)
	}
	return strings.TrimSpace(string(data))
}
