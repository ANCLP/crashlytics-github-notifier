package notifygit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	cloudevents "github.com/cloudevents/sdk-go/v2"
)

func newTestCrashlyticsEvent(t *testing.T, issue CrashlyticsIssue) cloudevents.Event {
	t.Helper()

	e := cloudevents.NewEvent()
	e.SetID("evt-123")
	e.SetSource("//firebasealerts.googleapis.com/projects/calcnote-prod")
	e.SetType("google.firebase.firebasealerts.alerts.v1.published")
	e.SetExtension("alerttype", "crashlytics.newFatalIssue")

	payload := FirebaseAlertData{
		CreateTime: "2026-12-31T12:00:00Z",
		EndTime:    "2026-12-31T12:00:00Z",
		Payload: CrashlyticsPayload{
			Type:  "type.googleapis.com/google.events.firebase.firebasealerts.v1.CrashlyticsNewFatalIssuePayload",
			Issue: issue,
		},
	}
	if err := e.SetData(cloudevents.ApplicationJSON, payload); err != nil {
		t.Fatalf("failed to set event data: %v", err)
	}
	return e
}

func assertGitHubHeaders(t *testing.T, r *http.Request, expectedToken string) {
	t.Helper()

	if got := r.Header.Get("Authorization"); got != "Bearer "+expectedToken {
		t.Errorf("Authorization header = %q, want %q", got, "Bearer "+expectedToken)
	}
	if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
		t.Errorf("Accept header = %q, want %q", got, "application/vnd.github+json")
	}
	if got := r.Header.Get("X-GitHub-Api-Version"); got != "2022-11-28" {
		t.Errorf("X-GitHub-Api-Version header = %q, want %q", got, "2022-11-28")
	}
}

func TestHandleCrashlyticsAlert_CreatesIssueWhenNoDuplicate(t *testing.T) {
	var searchCalls atomic.Int32
	var createCalls atomic.Int32
	var capturedCreateReq CreateIssueRequest
	var capturedSearchQuery string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertGitHubHeaders(t, r, "test-secret-token")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			searchCalls.Add(1)
			capturedSearchQuery = r.URL.Query().Get("q")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubSearchResponse{
				TotalCount: 0,
				Items:      []GitHubIssue{},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/repos/example-org/example-app/issues":
			createCalls.Add(1)
			if got := r.Header.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if err := json.NewDecoder(r.Body).Decode(&capturedCreateReq); err != nil {
				t.Fatalf("decode create request: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(GitHubIssue{
				Number:  42,
				Title:   capturedCreateReq.Title,
				HTMLURL: "https://github.com/example-org/example-app/issues/42",
				State:   "open",
			})

		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_OWNER", "example-org")
	t.Setenv("GITHUB_REPO", "example-app")
	t.Setenv("GITHUB_TOKEN", "test-secret-token")
	t.Setenv("GITHUB_API_BASE_URL", srv.URL)

	ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{
		ID:         "crash-issue-991",
		Title:      "NullPointerException",
		Subtitle:   "MainActivity.onCreate(MainActivity.kt:48)",
		AppVersion: "2.4.1 (20401)",
	})

	if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
		t.Fatalf("HandleCrashlyticsAlert returned unexpected error: %v", err)
	}

	if searchCalls.Load() != 1 {
		t.Fatalf("searchCalls = %d, want 1", searchCalls.Load())
	}
	if createCalls.Load() != 1 {
		t.Fatalf("createCalls = %d, want 1", createCalls.Load())
	}

	wantQuery := `repo:example-org/example-app is:issue is:open in:title:"[Crashlytics] NullPointerException"`
	if capturedSearchQuery != wantQuery {
		t.Errorf("search q = %q, want %q", capturedSearchQuery, wantQuery)
	}

	wantTitle := "[Crashlytics] NullPointerException"
	if capturedCreateReq.Title != wantTitle {
		t.Errorf("created title = %q, want %q", capturedCreateReq.Title, wantTitle)
	}
	if strings.Contains(capturedCreateReq.Title, "2.4.1") {
		t.Errorf("created title should omit appVersion, got %q", capturedCreateReq.Title)
	}

	if len(capturedCreateReq.Labels) != 2 || capturedCreateReq.Labels[0] != "bug" || capturedCreateReq.Labels[1] != "crashlytics" {
		t.Errorf("created labels = %v, want [bug crashlytics]", capturedCreateReq.Labels)
	}

	expectedBodyParts := []string{
		"Error:",
		"NullPointerException",
		"Location:",
		"MainActivity.onCreate(MainActivity.kt:48)",
		"First Seen Version:",
		"2.4.1 (20401)",
		"Crashlytics Issue ID:",
		"crash-issue-991",
	}
	for _, part := range expectedBodyParts {
		if !strings.Contains(capturedCreateReq.Body, part) {
			t.Errorf("created body missing %q; body:\n%s", part, capturedCreateReq.Body)
		}
	}
}

func TestHandleCrashlyticsAlert_SkipsDuplicateCaseInsensitive(t *testing.T) {
	var searchCalls atomic.Int32
	var createCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertGitHubHeaders(t, r, "test-secret-token")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			searchCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubSearchResponse{
				TotalCount: 2,
				Items: []GitHubIssue{
					{
						Number:  10,
						Title:   "[Crashlytics] NullPointerException in unrelated place",
						HTMLURL: "https://github.com/example-org/example-app/issues/10",
						State:   "open",
					},
					{
						Number:  17,
						Title:   "[crashlytics] nullpointerexception",
						HTMLURL: "https://github.com/example-org/example-app/issues/17",
						State:   "open",
					},
				},
			})

		case r.Method == http.MethodPost:
			createCalls.Add(1)
			t.Fatalf("did not expect issue creation when duplicate exists")

		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_OWNER", "example-org")
	t.Setenv("GITHUB_REPO", "example-app")
	t.Setenv("GITHUB_TOKEN", "test-secret-token")
	t.Setenv("GITHUB_API_BASE_URL", srv.URL)

	ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{
		ID:         "crash-issue-992",
		Title:      "NullPointerException",
		Subtitle:   "MainActivity.onResume(MainActivity.kt:80)",
		AppVersion: "2.5.0",
	})

	if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
		t.Fatalf("HandleCrashlyticsAlert returned unexpected error: %v", err)
	}

	if searchCalls.Load() != 1 {
		t.Fatalf("searchCalls = %d, want 1", searchCalls.Load())
	}
	if createCalls.Load() != 0 {
		t.Fatalf("createCalls = %d, want 0", createCalls.Load())
	}
}

func TestHandleCrashlyticsAlert_CreatesWhenOnlySubstringMatches(t *testing.T) {
	var createCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubSearchResponse{
				TotalCount: 1,
				Items: []GitHubIssue{
					{
						Number: 5,
						Title:  "[Crashlytics] IllegalStateException in BackupWorker",
						State:  "open",
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/anclp/demo-app/issues":
			createCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(GitHubIssue{
				Number:  6,
				Title:   "[Crashlytics] IllegalStateException",
				HTMLURL: "https://github.com/anclp/demo-app/issues/6",
				State:   "open",
			})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_OWNER", "anclp")
	t.Setenv("GITHUB_REPO", "demo-app")
	t.Setenv("GITHUB_TOKEN", "org-token")
	t.Setenv("GITHUB_API_BASE_URL", srv.URL)

	ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{
		ID:         "crash-sub-1",
		Title:      "IllegalStateException",
		Subtitle:   "EditorFragment.save(EditorFragment.kt:19)",
		AppVersion: "1.0.0",
	})

	if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
		t.Fatalf("HandleCrashlyticsAlert returned unexpected error: %v", err)
	}
	if createCalls.Load() != 1 {
		t.Fatalf("createCalls = %d, want 1", createCalls.Load())
	}
}

func TestHandleCrashlyticsAlert_QuotesAndLongTitleTruncation(t *testing.T) {
	var searchQuery string
	var createdTitle string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			searchQuery = r.URL.Query().Get("q")
			_ = json.NewEncoder(w).Encode(GitHubSearchResponse{})
		case http.MethodPost:
			var req CreateIssueRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode create body: %v", err)
			}
			createdTitle = req.Title
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(GitHubIssue{Number: 1})
		}
	}))
	defer srv.Close()

	cfg := Config{
		GitHubOwner:       "example-org",
		GitHubRepo:        "example-app",
		GitHubToken:       "tok",
		GitHubAPIBaseURL:  srv.URL,
		Labels:            []string{"bug", "crashlytics"},
		TitlePrefix:       defaultTitlePrefix,
		AllowedAlertTypes: parseAllowedAlertTypes(""),
	}

	longTitle := `Fatal Exception: "bad state" ` + strings.Repeat("a", 300)
	ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{
		ID:    "long-1",
		Title: longTitle,
	})

	if err := handleCrashlyticsAlert(context.Background(), ev, cfg, NewGitHubClient(cfg)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if gotLen := utf8.RuneCountInString(createdTitle); gotLen != maxGitHubTitleRunes {
		t.Errorf("createdTitle rune length = %d, want %d", gotLen, maxGitHubTitleRunes)
	}
	if !strings.HasSuffix(createdTitle, "...") {
		t.Errorf("expected truncated title to end with '...', got %q", createdTitle)
	}
	// Quotes inside the search phrase should be neutralized so in:title:"..." remains balanced.
	if strings.Count(searchQuery, `"`) != 2 {
		t.Errorf("expected exactly 2 enclosing quotes in search query, got %q", searchQuery)
	}
}

func TestHandleCrashlyticsAlert_ErrorCases(t *testing.T) {
	t.Run("missing env vars", func(t *testing.T) {
		t.Setenv("GITHUB_OWNER", "")
		t.Setenv("GITHUB_REPO", "")
		t.Setenv("GITHUB_TOKEN", "")

		ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{ID: "1", Title: "Boom"})
		err := HandleCrashlyticsAlert(context.Background(), ev)
		if err == nil {
			t.Fatal("expected error for missing env vars, got nil")
		}
	})

	t.Run("missing issue title", func(t *testing.T) {
		t.Setenv("GITHUB_OWNER", "example-org")
		t.Setenv("GITHUB_REPO", "example-app")
		t.Setenv("GITHUB_TOKEN", "tok")

		ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{ID: "1", Title: "   "})
		err := HandleCrashlyticsAlert(context.Background(), ev)
		if err == nil {
			t.Fatal("expected error for empty issue title, got nil")
		}
	})

	t.Run("malformed event JSON", func(t *testing.T) {
		t.Setenv("GITHUB_OWNER", "example-org")
		t.Setenv("GITHUB_REPO", "example-app")
		t.Setenv("GITHUB_TOKEN", "tok")

		ev := cloudevents.NewEvent()
		ev.SetID("bad-json")
		ev.SetSource("test")
		ev.SetType("google.firebase.firebasealerts.alerts.v1.published")
		_ = ev.SetData(cloudevents.ApplicationJSON, []byte(`{invalid-json`))

		err := HandleCrashlyticsAlert(context.Background(), ev)
		if err == nil {
			t.Fatal("expected error for malformed JSON, got nil")
		}
	})

	t.Run("GitHub search API failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
		}))
		defer srv.Close()

		t.Setenv("GITHUB_OWNER", "example-org")
		t.Setenv("GITHUB_REPO", "example-app")
		t.Setenv("GITHUB_TOKEN", "bad-token")
		t.Setenv("GITHUB_API_BASE_URL", srv.URL)

		ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{ID: "1", Title: "Crash"})
		err := HandleCrashlyticsAlert(context.Background(), ev)
		if err == nil || !strings.Contains(err.Error(), "401") {
			t.Fatalf("expected 401 error, got %v", err)
		}
	})

	t.Run("GitHub create API failure", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(GitHubSearchResponse{})
				return
			}
			http.Error(w, `{"message":"Validation Failed"}`, http.StatusUnprocessableEntity)
		}))
		defer srv.Close()

		t.Setenv("GITHUB_OWNER", "example-org")
		t.Setenv("GITHUB_REPO", "example-app")
		t.Setenv("GITHUB_TOKEN", "tok")
		t.Setenv("GITHUB_API_BASE_URL", srv.URL)

		ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{ID: "1", Title: "Crash"})
		err := HandleCrashlyticsAlert(context.Background(), ev)
		if err == nil || !strings.Contains(err.Error(), "422") {
			t.Fatalf("expected 422 error, got %v", err)
		}
	})
}

func TestLoadConfigFromEnv_CustomLabels(t *testing.T) {
	t.Setenv("GITHUB_OWNER", "anclp")
	t.Setenv("GITHUB_REPO", "mobile")
	t.Setenv("GITHUB_TOKEN", "tok")
	t.Setenv("GITHUB_LABELS", " crashlytics , high-priority , , android ")

	cfg, err := LoadConfigFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"crashlytics", "high-priority", "android"}
	if got := cfg.Labels; len(got) != len(want) {
		t.Fatalf("labels = %v, want %v", cfg.Labels, want)
	}
	for i := range want {
		if cfg.Labels[i] != want[i] {
			t.Errorf("labels[%d] = %q, want %q", i, cfg.Labels[i], want[i])
		}
	}
}

func TestHandleCrashlyticsAlert_PubSubWrappedPayload(t *testing.T) {
	var createdTitle string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(GitHubSearchResponse{})
		case http.MethodPost:
			var req CreateIssueRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode create body: %v", err)
			}
			createdTitle = req.Title
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(GitHubIssue{Number: 99})
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_OWNER", "example-org")
	t.Setenv("GITHUB_REPO", "example-app")
	t.Setenv("GITHUB_TOKEN", "tok")
	t.Setenv("GITHUB_API_BASE_URL", srv.URL)

	rawAlert, err := json.Marshal(FirebaseAlertData{
		Payload: CrashlyticsPayload{
			Issue: CrashlyticsIssue{
				ID:         "ps-1",
				Title:      "PubSubWrappedCrash",
				Subtitle:   "Worker.kt:12",
				AppVersion: "1.2.3",
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal inner alert: %v", err)
	}

	ev := cloudevents.NewEvent()
	ev.SetID("24253476510751780")
	ev.SetSource("//pubsub.googleapis.com/projects/test/topics/t")
	ev.SetType("google.cloud.pubsub.topic.v1.messagePublished")
	_ = ev.SetData(cloudevents.ApplicationJSON, map[string]any{
		"message": map[string]any{
			"data": rawAlert,
		},
	})

	if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
		t.Fatalf("HandleCrashlyticsAlert failed on Pub/Sub-wrapped event: %v", err)
	}
	if createdTitle != "[Crashlytics] PubSubWrappedCrash" {
		t.Errorf("createdTitle = %q, want %q", createdTitle, "[Crashlytics] PubSubWrappedCrash")
	}
}

func TestHandleCrashlyticsAlert_RegressionReopensClosedIssue(t *testing.T) {
	var searchQuery string
	var patchCalls atomic.Int32
	var commentCalls atomic.Int32
	var createCalls atomic.Int32
	var patchPayload UpdateIssueRequest
	var commentPayload CreateCommentRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertGitHubHeaders(t, r, "tok")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			searchQuery = r.URL.Query().Get("q")
			_ = json.NewEncoder(w).Encode(GitHubSearchResponse{
				TotalCount: 1,
				Items: []GitHubIssue{
					{
						Number:  23,
						Title:   "[crashlytics] RuntimeException - CalcNote Debug Test Fatal Crash",
						HTMLURL: "https://github.com/example-org/example-app/issues/23",
						State:   "closed",
					},
				},
			})

		case r.Method == http.MethodPatch && r.URL.Path == "/repos/example-org/example-app/issues/23":
			patchCalls.Add(1)
			if err := json.NewDecoder(r.Body).Decode(&patchPayload); err != nil {
				t.Fatalf("decode patch payload: %v", err)
			}
			_ = json.NewEncoder(w).Encode(GitHubIssue{
				Number:  23,
				Title:   "[Crashlytics] RuntimeException - CalcNote Debug Test Fatal Crash",
				HTMLURL: "https://github.com/example-org/example-app/issues/23",
				State:   "open",
			})

		case r.Method == http.MethodPost && r.URL.Path == "/repos/example-org/example-app/issues/23/comments":
			commentCalls.Add(1)
			if err := json.NewDecoder(r.Body).Decode(&commentPayload); err != nil {
				t.Fatalf("decode comment payload: %v", err)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":1}`))

		case r.Method == http.MethodPost && r.URL.Path == "/repos/example-org/example-app/issues":
			createCalls.Add(1)
			t.Fatalf("did not expect new issue creation when closed issue exists")

		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_OWNER", "example-org")
	t.Setenv("GITHUB_REPO", "example-app")
	t.Setenv("GITHUB_TOKEN", "tok")
	t.Setenv("GITHUB_API_BASE_URL", srv.URL)

	ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{
		ID:         "reg-issue-1",
		Title:      "RuntimeException - CalcNote Debug Test Fatal Crash",
		Subtitle:   "CalculatorScreen.kt:649",
		AppVersion: "2.6.0",
	})
	ev.SetExtension("alerttype", "crashlytics.regression")
	ev.SetExtension("appid", "1:1006440114007:android:abc123")

	if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
		t.Fatalf("HandleCrashlyticsAlert returned unexpected error: %v", err)
	}

	if strings.Contains(searchQuery, "is:open") {
		t.Errorf("regression search query should search open and closed issues, got %q", searchQuery)
	}
	if patchCalls.Load() != 1 || patchPayload.State != "open" {
		t.Errorf("patchCalls=%d state=%q, want 1 and open", patchCalls.Load(), patchPayload.State)
	}
	if commentCalls.Load() != 1 || !strings.Contains(commentPayload.Body, "2.6.0") || !strings.Contains(commentPayload.Body, "reg-issue-1") {
		t.Errorf("unexpected regression comment calls=%d body=%q", commentCalls.Load(), commentPayload.Body)
	}
	if createCalls.Load() != 0 {
		t.Errorf("createCalls = %d, want 0", createCalls.Load())
	}
}

func TestHandleCrashlyticsAlert_RegressionCreatesWhenNoMatch(t *testing.T) {
	var createCalls atomic.Int32
	var createdBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			_ = json.NewEncoder(w).Encode(GitHubSearchResponse{TotalCount: 0})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/example-org/example-app/issues":
			createCalls.Add(1)
			var req CreateIssueRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			createdBody = req.Body
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(GitHubIssue{Number: 55, State: "open"})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_OWNER", "example-org")
	t.Setenv("GITHUB_REPO", "example-app")
	t.Setenv("GITHUB_TOKEN", "tok")
	t.Setenv("GITHUB_API_BASE_URL", srv.URL)

	ev := cloudevents.NewEvent()
	ev.SetID("reg-new-1")
	ev.SetSource("//firebasealerts.googleapis.com/projects/test")
	ev.SetType("google.firebase.firebasealerts.alerts.v1.published")
	_ = ev.SetData(cloudevents.ApplicationJSON, FirebaseAlertData{
		AlertType: "crashlytics.regression",
		Payload: CrashlyticsPayload{
			Type: "type.googleapis.com/google.events.firebase.firebasealerts.v1.CrashlyticsRegressionAlertPayload",
			Issue: CrashlyticsIssue{
				ID:         "reg-2",
				Title:      "OutOfMemoryError",
				Subtitle:   "BitmapLoader.kt:44",
				AppVersion: "3.0.0",
			},
		},
	})

	if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
		t.Fatalf("HandleCrashlyticsAlert error: %v", err)
	}
	if createCalls.Load() != 1 {
		t.Fatalf("createCalls = %d, want 1", createCalls.Load())
	}
	if !strings.Contains(createdBody, "crashlytics.regression") {
		t.Errorf("expected Alert Type in created issue body, got:\n%s", createdBody)
	}
}

func TestHandleCrashlyticsAlert_RegressionSkipsWhenOpenExists(t *testing.T) {
	var patchCalls atomic.Int32
	var createCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/search/issues":
			_ = json.NewEncoder(w).Encode(GitHubSearchResponse{
				TotalCount: 2,
				Items: []GitHubIssue{
					{Number: 11, Title: "[Crashlytics] Segfault", State: "closed"},
					{Number: 12, Title: "[Crashlytics] Segfault", State: "open"},
				},
			})
		case r.Method == http.MethodPatch:
			patchCalls.Add(1)
		case r.Method == http.MethodPost:
			createCalls.Add(1)
		}
	}))
	defer srv.Close()

	t.Setenv("GITHUB_OWNER", "example-org")
	t.Setenv("GITHUB_REPO", "example-app")
	t.Setenv("GITHUB_TOKEN", "tok")
	t.Setenv("GITHUB_API_BASE_URL", srv.URL)

	ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{ID: "seg-1", Title: "Segfault"})
	ev.SetExtension("alerttype", "crashlytics.regression")

	if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if patchCalls.Load() != 0 || createCalls.Load() != 0 {
		t.Fatalf("expected 0 patch and 0 create calls, got patch=%d create=%d", patchCalls.Load(), createCalls.Load())
	}
}

func TestHandleCrashlyticsAlert_IgnoresUnconfiguredAndNonIssueAlerts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("expected no GitHub API calls, got %s %s", r.Method, r.URL.String())
	}))
	defer srv.Close()

	t.Setenv("GITHUB_OWNER", "example-org")
	t.Setenv("GITHUB_REPO", "example-app")
	t.Setenv("GITHUB_TOKEN", "tok")
	t.Setenv("GITHUB_API_BASE_URL", srv.URL)

	t.Run("unconfigured alerttype", func(t *testing.T) {
		ev := newTestCrashlyticsEvent(t, CrashlyticsIssue{ID: "v-1", Title: "Velocity"})
		ev.SetExtension("alerttype", "crashlytics.velocity")

		if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
			t.Fatalf("expected nil for unconfigured alerttype, got %v", err)
		}
	})

	t.Run("wildcard non-issue alert without issue title", func(t *testing.T) {
		t.Setenv("ALLOWED_ALERT_TYPES", "*")
		ev := cloudevents.NewEvent()
		ev.SetID("vel-1")
		ev.SetSource("//firebasealerts.googleapis.com/projects/test")
		ev.SetType("google.firebase.firebasealerts.alerts.v1.published")
		ev.SetExtension("alerttype", "crashlytics.velocity")
		_ = ev.SetData(cloudevents.ApplicationJSON, map[string]any{
			"payload": map[string]any{"crashPercentage": 2.5},
		})

		if err := HandleCrashlyticsAlert(context.Background(), ev); err != nil {
			t.Fatalf("expected nil for non-issue alert payload, got %v", err)
		}
	})
}
