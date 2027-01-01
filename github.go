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

// FindIssueByTitle searches issues in the configured repository and returns an exact
// case-insensitive match for targetTitle. When includeClosed is true, open issues are
// preferred over closed ones; when false, only open issues are searched.
func (c *GitHubClient) FindIssueByTitle(ctx context.Context, targetTitle string, includeClosed bool) (*GitHubIssue, error) {
	// Replace double quotes in the search phrase so they do not break the quoted in:title:"..." qualifier.
	searchPhrase := strings.ReplaceAll(targetTitle, `"`, " ")
	stateFilter := "is:open "
	if includeClosed {
		stateFilter = ""
	}
	query := fmt.Sprintf(`repo:%s/%s is:issue %sin:title:"%s"`, c.Owner, c.Repo, stateFilter, searchPhrase)

	params := url.Values{}
	params.Set("q", query)
	params.Set("per_page", "100")

	endpoint := fmt.Sprintf("%s/search/issues?%s", c.BaseURL, params.Encode())
	var searchResp GitHubSearchResponse
	if err := c.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &searchResp); err != nil {
		return nil, fmt.Errorf("search GitHub issues: %w", err)
	}

	var closedMatch *GitHubIssue
	for i := range searchResp.Items {
		item := searchResp.Items[i]
		if !strings.EqualFold(item.Title, targetTitle) {
			continue
		}
		if strings.EqualFold(item.State, "open") || !includeClosed {
			return &item, nil
		}
		if closedMatch == nil {
			matchCopy := item
			closedMatch = &matchCopy
		}
	}
	return closedMatch, nil
}

// CreateIssue creates a new issue in the configured repository.
func (c *GitHubClient) CreateIssue(ctx context.Context, payload CreateIssueRequest) (*GitHubIssue, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues", c.BaseURL, url.PathEscape(c.Owner), url.PathEscape(c.Repo))
	var created GitHubIssue
	if err := c.doJSONRequest(ctx, http.MethodPost, endpoint, payload, &created); err != nil {
		return nil, fmt.Errorf("create GitHub issue: %w", err)
	}
	return &created, nil
}

// ReopenIssue reopens a closed GitHub issue by number.
func (c *GitHubClient) ReopenIssue(ctx context.Context, issueNumber int) (*GitHubIssue, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d", c.BaseURL, url.PathEscape(c.Owner), url.PathEscape(c.Repo), issueNumber)
	var updated GitHubIssue
	if err := c.doJSONRequest(ctx, http.MethodPatch, endpoint, UpdateIssueRequest{State: "open"}, &updated); err != nil {
		return nil, fmt.Errorf("reopen GitHub issue #%d: %w", issueNumber, err)
	}
	return &updated, nil
}

// AddIssueComment posts a Markdown comment on an existing GitHub issue.
func (c *GitHubClient) AddIssueComment(ctx context.Context, issueNumber int, body string) error {
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", c.BaseURL, url.PathEscape(c.Owner), url.PathEscape(c.Repo), issueNumber)
	if err := c.doJSONRequest(ctx, http.MethodPost, endpoint, CreateCommentRequest{Body: body}, nil); err != nil {
		return fmt.Errorf("comment on GitHub issue #%d: %w", issueNumber, err)
	}
	return nil
}

func (c *GitHubClient) doJSONRequest(ctx context.Context, method, endpoint string, reqBody any, respOut any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	c.setCommonHeaders(req)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("GitHub API returned status %d: %s", resp.StatusCode, readBoundedBody(resp.Body))
	}

	if respOut != nil {
		if err := json.NewDecoder(resp.Body).Decode(respOut); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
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
