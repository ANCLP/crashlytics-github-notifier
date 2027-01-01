package notifygit

// FirebaseAlertData matches the data payload of a google.firebase.firebasealerts.alerts.v1.published CloudEvent.
type FirebaseAlertData struct {
	CreateTime string             `json:"createTime,omitempty"`
	EndTime    string             `json:"endTime,omitempty"`
	AlertType  string             `json:"alertType,omitempty"`
	AppID      string             `json:"appId,omitempty"`
	Payload    CrashlyticsPayload `json:"payload"`
}

// CrashlyticsPayload represents the nested payload object for Crashlytics alerts.
type CrashlyticsPayload struct {
	Type  string           `json:"@type,omitempty"`
	Issue CrashlyticsIssue `json:"issue"`
}

// CrashlyticsIssue contains the Crashlytics issue details extracted from data.payload.issue.
type CrashlyticsIssue struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle"`
	AppVersion string `json:"appVersion"`
}

// GitHubSearchResponse represents the response returned by GET /search/issues.
type GitHubSearchResponse struct {
	TotalCount int           `json:"total_count"`
	Items      []GitHubIssue `json:"items"`
}

// GitHubIssue represents a subset of fields on a GitHub issue returned by the REST API.
type GitHubIssue struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
}

// CreateIssueRequest is the request payload for POST /repos/{owner}/{repo}/issues.
type CreateIssueRequest struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Labels []string `json:"labels,omitempty"`
}

// UpdateIssueRequest is the request payload for PATCH /repos/{owner}/{repo}/issues/{issue_number}.
type UpdateIssueRequest struct {
	State string `json:"state"`
}

// CreateCommentRequest is the request payload for POST /repos/{owner}/{repo}/issues/{issue_number}/comments.
type CreateCommentRequest struct {
	Body string `json:"body"`
}
