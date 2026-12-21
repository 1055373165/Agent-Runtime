package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/1055373165/Agent-Runtime/internal/domain"
)

type ForgeAdapter interface {
	Name() string
	CreateChangeRequest(ctx context.Context, spec domain.PRSpec, bodyPath string) (string, error)
}

type ForgeConfig struct {
	Kind       string
	BaseURL    string
	Repository string
	Token      string
	HTTPClient *http.Client
}

func NewForgeAdapter(cfg ForgeConfig) (ForgeAdapter, error) {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}

	kind := strings.ToLower(strings.TrimSpace(cfg.Kind))
	if kind == "" {
		kind = "generic"
	}

	switch kind {
	case "generic", "git":
		return &GenericGitAdapter{}, nil
	case "gitlab":
		baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		if baseURL == "" {
			baseURL = "https://gitlab.com"
		}
		if strings.TrimSpace(cfg.Repository) == "" {
			return nil, errors.New("gitlab adapter requires repository path or project id (e.g. group/project)")
		}
		return &GitLabAdapter{
			baseURL:    baseURL,
			repository: strings.TrimSpace(cfg.Repository),
			token:      strings.TrimSpace(cfg.Token),
			client:     httpClient,
		}, nil
	case "gitea", "forgejo":
		baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		if baseURL == "" {
			return nil, errors.New("gitea adapter requires --forge-url (e.g. https://gitea.corp.internal)")
		}
		if strings.TrimSpace(cfg.Repository) == "" {
			return nil, errors.New("gitea adapter requires repository slug (owner/repo)")
		}
		return &GiteaAdapter{
			baseURL:    baseURL,
			repository: strings.TrimSpace(cfg.Repository),
			token:      strings.TrimSpace(cfg.Token),
			client:     httpClient,
		}, nil
	case "github":
		baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
		if baseURL == "" {
			baseURL = "https://api.github.com"
		}
		if strings.TrimSpace(cfg.Repository) == "" {
			return nil, errors.New("github adapter requires repository slug (owner/repo)")
		}
		return &GitHubAdapter{
			baseURL:    baseURL,
			repository: strings.TrimSpace(cfg.Repository),
			token:      strings.TrimSpace(cfg.Token),
			client:     httpClient,
		}, nil
	case "webhook":
		endpoint := strings.TrimSpace(cfg.BaseURL)
		if endpoint == "" {
			return nil, errors.New("webhook adapter requires --forge-url pointing to target webhook endpoint")
		}
		return &WebhookAdapter{
			endpoint: endpoint,
			token:    strings.TrimSpace(cfg.Token),
			client:   httpClient,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported forge adapter %q (supported: generic, gitlab, gitea, github, webhook)", cfg.Kind)
	}
}

type GenericGitAdapter struct{}

func (*GenericGitAdapter) Name() string {
	return "generic"
}

func (*GenericGitAdapter) CreateChangeRequest(_ context.Context, _ domain.PRSpec, bodyPath string) (string, error) {
	if bodyPath == "" {
		return "", nil
	}
	return "file://" + bodyPath, nil
}

type GitLabAdapter struct {
	baseURL    string
	repository string
	token      string
	client     *http.Client
}

func (*GitLabAdapter) Name() string {
	return "gitlab"
}

func (a *GitLabAdapter) CreateChangeRequest(ctx context.Context, spec domain.PRSpec, _ string) (string, error) {
	if a.token == "" {
		return "", errors.New("gitlab adapter requires an access token")
	}
	title := spec.Title
	if spec.Draft && !strings.HasPrefix(strings.ToLower(title), "draft:") {
		title = "Draft: " + title
	}
	endpoint := fmt.Sprintf("%s/api/v4/projects/%s/merge_requests", a.baseURL, url.PathEscape(a.repository))
	payload := map[string]any{
		"source_branch": spec.HeadBranch,
		"target_branch": spec.BaseBranch,
		"title":         title,
		"description":   spec.Body,
	}
	respBody, err := postJSON(ctx, a.client, endpoint, map[string]string{
		"PRIVATE-TOKEN": a.token,
	}, payload)
	if err != nil {
		return "", fmt.Errorf("gitlab merge request: %w", err)
	}
	var out struct {
		WebURL string `json:"web_url"`
	}
	_ = json.Unmarshal(respBody, &out)
	return out.WebURL, nil
}

type GiteaAdapter struct {
	baseURL    string
	repository string
	token      string
	client     *http.Client
}

func (*GiteaAdapter) Name() string {
	return "gitea"
}

func (a *GiteaAdapter) CreateChangeRequest(ctx context.Context, spec domain.PRSpec, _ string) (string, error) {
	if a.token == "" {
		return "", errors.New("gitea adapter requires an access token")
	}
	title := spec.Title
	if spec.Draft && !strings.HasPrefix(strings.ToLower(title), "wip:") {
		title = "WIP: " + title
	}
	endpoint := fmt.Sprintf("%s/api/v1/repos/%s/pulls", a.baseURL, strings.Trim(a.repository, "/"))
	payload := map[string]any{
		"head":  spec.HeadBranch,
		"base":  spec.BaseBranch,
		"title": title,
		"body":  spec.Body,
	}
	respBody, err := postJSON(ctx, a.client, endpoint, map[string]string{
		"Authorization": "token " + a.token,
	}, payload)
	if err != nil {
		return "", fmt.Errorf("gitea pull request: %w", err)
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	_ = json.Unmarshal(respBody, &out)
	return out.HTMLURL, nil
}

type GitHubAdapter struct {
	baseURL    string
	repository string
	token      string
	client     *http.Client
}

func (*GitHubAdapter) Name() string {
	return "github"
}

func (a *GitHubAdapter) CreateChangeRequest(ctx context.Context, spec domain.PRSpec, _ string) (string, error) {
	if a.token == "" {
		return "", errors.New("github adapter requires an access token")
	}
	endpoint := fmt.Sprintf("%s/repos/%s/pulls", a.baseURL, strings.Trim(a.repository, "/"))
	payload := map[string]any{
		"head":  spec.HeadBranch,
		"base":  spec.BaseBranch,
		"title": spec.Title,
		"body":  spec.Body,
		"draft": spec.Draft,
	}
	respBody, err := postJSON(ctx, a.client, endpoint, map[string]string{
		"Authorization":        "Bearer " + a.token,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}, payload)
	if err != nil {
		return "", fmt.Errorf("github pull request: %w", err)
	}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	_ = json.Unmarshal(respBody, &out)
	return out.HTMLURL, nil
}

type WebhookAdapter struct {
	endpoint string
	token    string
	client   *http.Client
}

func (*WebhookAdapter) Name() string {
	return "webhook"
}

func (a *WebhookAdapter) CreateChangeRequest(ctx context.Context, spec domain.PRSpec, bodyPath string) (string, error) {
	headers := map[string]string{}
	if a.token != "" {
		headers["Authorization"] = "Bearer " + a.token
	}
	payload := map[string]any{
		"base_branch": spec.BaseBranch,
		"head_branch": spec.HeadBranch,
		"title":       spec.Title,
		"body":        spec.Body,
		"draft":       spec.Draft,
		"body_path":   bodyPath,
	}
	respBody, err := postJSON(ctx, a.client, a.endpoint, headers, payload)
	if err != nil {
		return "", fmt.Errorf("webhook change request: %w", err)
	}
	var out struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(respBody, &out)
	return out.URL, nil
}

func ParseRemoteRepoSlug(remoteURL string) string {
	raw := strings.TrimSpace(remoteURL)
	if raw == "" {
		return ""
	}
	raw = strings.TrimSuffix(raw, ".git")

	if strings.Contains(raw, "://") {
		parsed, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		return strings.Trim(parsed.Path, "/")
	}

	if colonIdx := strings.IndexByte(raw, ':'); colonIdx > 0 {
		return strings.Trim(raw[colonIdx+1:], "/")
	}
	return ""
}

func postJSON(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	headers map[string]string,
	payload any,
) ([]byte, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http post %s: %w", endpoint, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return respBytes, fmt.Errorf("http status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return respBytes, nil
}
