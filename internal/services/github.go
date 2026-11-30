package services

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// cacheTTL keeps the portfolio from calling GitHub on every page view.
const cacheTTL = 5 * time.Minute

type GitHubService struct {
	pat        string
	login      string
	httpClient *http.Client

	mu       sync.Mutex
	cached   *LastPushResponse
	cachedAt time.Time
}

type GitHubUser struct {
	Login string `json:"login"`
}

type PushEvent struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Actor     Actor     `json:"actor"`
	Repo      Repo      `json:"repo"`
	Payload   Payload   `json:"payload"`
	CreatedAt time.Time `json:"created_at"`
}

type Actor struct {
	Login string `json:"login"`
}

type Repo struct {
	Name string `json:"name"`
}

type Payload struct {
	Ref     string   `json:"ref"`
	Head    string   `json:"head"`
	Commits []Commit `json:"commits"`
}

type Commit struct {
	Message string `json:"message"`
	SHA     string `json:"sha"`
}

type LastPushResponse struct {
	Repo     string    `json:"repo"`
	Branch   string    `json:"branch"`
	Message  string    `json:"message"`
	SHA      string    `json:"sha"`
	Author   string    `json:"author"`
	PushedAt time.Time `json:"pushed_at"`
}

func NewGitHubService(pat string) *GitHubService {
	return &GitHubService{
		pat: pat,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (s *GitHubService) getAuthenticatedUser() (string, error) {
	req, err := http.NewRequest("GET", "https://api.github.com/user", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.pat)
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("User-Agent", "Portfolio-Backend")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("github user request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github user API returned status %d", resp.StatusCode)
	}

	var user GitHubUser
	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil {
		return "", fmt.Errorf("failed to decode user response: %w", err)
	}

	return user.Login, nil
}

// GetLastPush returns the most recent push to a public repository, cached for cacheTTL.
func (s *GitHubService) GetLastPush() (*LastPushResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != nil && time.Since(s.cachedAt) < cacheTTL {
		return s.cached, nil
	}
	push, err := s.fetchLastPush()
	if err != nil {
		if s.cached != nil {
			return s.cached, nil // a stale answer beats an error on the home page
		}
		return nil, err
	}
	if push != nil {
		s.cached, s.cachedAt = push, time.Now()
	}
	return push, nil
}

func (s *GitHubService) fetchLastPush() (*LastPushResponse, error) {
	if s.pat == "" {
		return nil, fmt.Errorf("GITHUB_PAT not configured")
	}

	// Get username dynamically if not cached
	if s.login == "" {
		login, err := s.getAuthenticatedUser()
		if err != nil {
			return nil, err
		}
		s.login = login
	}

	// The public events feed carries branch and commit but can lag by days, and the
	// repos list is current but has no branch detail: ask both and keep the newest.
	fromEvents, errEvents := s.getLastPushFromEvents()
	fromRepos, errRepos := s.getLastPushFromRepos()
	switch {
	case fromEvents == nil && fromRepos == nil:
		if errRepos != nil {
			return nil, errRepos
		}
		return nil, errEvents
	case fromEvents == nil:
		return fromRepos, nil
	case fromRepos == nil:
		return fromEvents, nil
	case fromRepos.PushedAt.After(fromEvents.PushedAt.Add(time.Minute)):
		return fromRepos, nil
	default:
		return fromEvents, nil
	}
}

func (s *GitHubService) getLastPushFromEvents() (*LastPushResponse, error) {
	url := fmt.Sprintf("https://api.github.com/users/%s/events/public", s.login)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+s.pat)
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("User-Agent", "Portfolio-Backend")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github events API request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github events API returned status %d", resp.StatusCode)
	}

	var events []PushEvent
	if err := json.NewDecoder(resp.Body).Decode(&events); err != nil {
		return nil, fmt.Errorf("failed to decode events response: %w", err)
	}

	// Find the most recent push event from any repo
	for _, event := range events {
		if event.Type != "PushEvent" {
			continue
		}
		// GitHub stopped sending commits in PushEvent payloads; use them only when present.
		msg, sha := "", event.Payload.Head
		if n := len(event.Payload.Commits); n > 0 {
			msg, sha = event.Payload.Commits[n-1].Message, event.Payload.Commits[n-1].SHA
		}
		if len(sha) > 7 {
			sha = sha[:7]
		}
		return &LastPushResponse{
			Repo:     event.Repo.Name,
			Branch:   strings.TrimPrefix(event.Payload.Ref, "refs/heads/"),
			Message:  msg,
			SHA:      sha,
			Author:   event.Actor.Login,
			PushedAt: event.CreatedAt,
		}, nil
	}

	return nil, nil
}

// GitHubRepo represents a repository from the GitHub API
type GitHubRepo struct {
	FullName  string    `json:"full_name"`
	PushedAt  time.Time `json:"pushed_at"`
	Private   bool      `json:"private"`
	DefaultBranch string `json:"default_branch"`
}

func (s *GitHubService) getLastPushFromRepos() (*LastPushResponse, error) {
	// Get user's repos sorted by most recently pushed
	// users/{login}/repos only lists public repos, so private names never reach the site.
	url := fmt.Sprintf("https://api.github.com/users/%s/repos?type=owner&sort=pushed&direction=desc&per_page=1", s.login)

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+s.pat)
	req.Header.Set("Accept", "application/vnd.github.v3+json")
	req.Header.Set("User-Agent", "Portfolio-Backend")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github repos API request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github repos API returned status %d", resp.StatusCode)
	}

	var repos []GitHubRepo
	if err := json.NewDecoder(resp.Body).Decode(&repos); err != nil {
		return nil, fmt.Errorf("failed to decode repos response: %w", err)
	}

	if len(repos) == 0 {
		return nil, nil
	}

	repo := repos[0]
	return &LastPushResponse{
		Repo:     repo.FullName,
		Branch:   repo.DefaultBranch,
		Message:  "",
		SHA:      "",
		Author:   s.login,
		PushedAt: repo.PushedAt,
	}, nil
}
