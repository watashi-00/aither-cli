package devkit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/watashi-00/aither-cli/internal/tokenurl"
)

// Client talks to GitHub pull requests and GitHub Packages. The token
// comes from GH_TOKEN or GITHUB_TOKEN when set, otherwise from the
// configured gh account. It is held in memory only and never logged.
type Client struct {
	HTTP          *http.Client
	APIBase       string
	NPMRegistry   string
	MavenRegistry string
	Owner         string
	Repository    string
	Token         string

	tokenLoaded bool
}

// NewClient returns a client for the Aither repository and packages.
func NewClient() *Client {
	return &Client{
		HTTP:          &http.Client{Timeout: 60 * time.Second},
		APIBase:       "https://api.github.com",
		NPMRegistry:   "https://npm.pkg.github.com",
		MavenRegistry: "https://maven.pkg.github.com",
		Owner:         DefaultOwner,
		Repository:    DefaultRepository,
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) token(ctx context.Context) string {
	if c.Token != "" {
		return c.Token
	}
	if c.tokenLoaded {
		return ""
	}
	c.tokenLoaded = true
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			c.Token = value
			return value
		}
	}
	output, err := exec.CommandContext(ctx, "gh", "auth", "token",
		"--hostname", "github.com").Output()
	if err == nil {
		c.Token = strings.TrimSpace(string(output))
	}
	return c.Token
}

// APIError is a GitHub response the caller can act on.
type APIError struct {
	Status  int
	Message string
	Hint    string
}

func (e *APIError) Error() string {
	if e.Hint != "" {
		return fmt.Sprintf("GitHub returned HTTP %d: %s (%s)", e.Status, e.Message, e.Hint)
	}
	return fmt.Sprintf("GitHub returned HTTP %d: %s", e.Status, e.Message)
}

func (c *Client) request(ctx context.Context, rawURL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "aither-cli")
	// Registry metadata names the tarball URL. Only send the
	// GitHub Packages token to the configured GitHub hosts, never
	// to an arbitrary host named by that metadata, and only over
	// TLS or to a loopback address.
	if token := c.token(ctx); token != "" && c.trustedHost(req.URL) {
		if err := tokenurl.Check(rawURL); err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return tokenurl.GuardRedirects(c.httpClient()).Do(req)
}

func (c *Client) trustedHost(target *url.URL) bool {
	for _, base := range []string{c.APIBase, c.NPMRegistry, c.MavenRegistry} {
		parsed, err := url.Parse(base)
		if err == nil && parsed.Host != "" &&
			strings.EqualFold(parsed.Host, target.Host) &&
			(target.Scheme == "https" || target.Scheme == parsed.Scheme) {
			return true
		}
	}
	return false
}

func readAPIError(resp *http.Response) error {
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var payload struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &payload)
	message := payload.Message
	if message == "" {
		message = strings.TrimSpace(string(body))
	}
	if message == "" {
		message = resp.Status
	}
	hint := ""
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		hint = "configure gh and grant read:packages, or set GH_TOKEN to a classic token with read:packages"
	}
	return &APIError{Status: resp.StatusCode, Message: message, Hint: hint}
}

func (c *Client) getJSON(ctx context.Context, rawURL string, target any) error {
	resp, err := c.request(ctx, rawURL, "application/vnd.github+json")
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return readAPIError(resp)
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(target)
}

type githubPullRequest struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	URL    string `json:"html_url"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"head"`
	UpdatedAt time.Time  `json:"updated_at"`
	MergedAt  *time.Time `json:"merged_at"`
}

func (p githubPullRequest) convert() PullRequest {
	out := PullRequest{
		Number: p.Number, Title: p.Title, State: p.State,
		Author: p.User.Login, URL: p.URL, HeadSHA: p.Head.SHA,
		HeadRef: p.Head.Ref, UpdatedAt: p.UpdatedAt,
	}
	if p.MergedAt != nil {
		out.MergedAt = p.MergedAt
		out.State = "merged"
	}
	return out
}

func (c *Client) pullRequests(ctx context.Context, filter Filter) ([]PullRequest, error) {
	state := filter.State
	if state == "" {
		state = "all"
	}
	if state != "open" && state != "closed" && state != "all" {
		return nil, fmt.Errorf("state must be open, closed, or all")
	}
	var pulls []PullRequest
	seen := map[int]bool{}
	for page := 1; ; page++ {
		endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls?state=%s&sort=updated&direction=desc&per_page=100&page=%d",
			strings.TrimRight(c.APIBase, "/"), url.PathEscape(c.Owner),
			url.PathEscape(c.Repository), url.QueryEscape(state), page)
		var raw []githubPullRequest
		if err := c.getJSON(ctx, endpoint, &raw); err != nil {
			return nil, err
		}
		for _, pull := range raw {
			converted := pull.convert()
			pulls = append(pulls, converted)
			seen[converted.Number] = true
		}
		if len(raw) < 100 {
			break
		}
	}
	if filter.PR > 0 && !seen[filter.PR] {
		endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d",
			strings.TrimRight(c.APIBase, "/"), url.PathEscape(c.Owner),
			url.PathEscape(c.Repository), filter.PR)
		var pull githubPullRequest
		if err := c.getJSON(ctx, endpoint, &pull); err != nil {
			return nil, err
		}
		pulls = append([]PullRequest{pull.convert()}, pulls...)
	}
	sort.SliceStable(pulls, func(i, j int) bool {
		return pulls[i].UpdatedAt.After(pulls[j].UpdatedAt)
	})
	return pulls, nil
}

type githubPackage struct {
	Name        string `json:"name"`
	PackageType string `json:"package_type"`
	HTMLURL     string `json:"html_url"`
}

type githubPackageVersion struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	HTMLURL   string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (c *Client) packageMatches(catalog CatalogEntry, pkg githubPackage) bool {
	if pkg.PackageType != catalog.PackageType {
		return false
	}
	if catalog.PackageType == "npm" {
		// The packages API names npm packages without the scope:
		// @watashi-00/aither-devkit-js-linux-x64 lists as
		// aither-devkit-js-linux-x64. Accept both shapes.
		return pkg.Name == catalog.PackageName ||
			"@"+c.Owner+"/"+pkg.Name == catalog.PackageName
	}
	// The Maven registry names packages from group and artifact. Accept
	// both separators GitHub has used and keep the returned name for
	// the versions endpoint.
	return pkg.Name == catalog.GroupID+":"+catalog.ArtifactID ||
		pkg.Name == catalog.GroupID+"."+catalog.ArtifactID
}

// List joins recent pull requests with published devkit package
// versions. A package namespace that does not exist yet is a warning,
// because the publisher side can land after the client.
func (c *Client) List(ctx context.Context, filter Filter) (Result, error) {
	if filter.PR < 0 {
		return Result{}, fmt.Errorf("pull request number must be positive")
	}
	if filter.Limit < 0 {
		return Result{}, fmt.Errorf("limit must not be negative")
	}
	pulls, err := c.pullRequests(ctx, filter)
	if err != nil {
		return Result{}, err
	}
	byNumber := map[int]PullRequest{}
	for _, pull := range pulls {
		byNumber[pull.Number] = pull
	}

	packagesByCatalog := map[string]githubPackage{}
	var warnings []string
	for _, packageType := range []string{"npm", "maven"} {
		for page := 1; ; page++ {
			endpoint := fmt.Sprintf("%s/users/%s/packages?package_type=%s&per_page=100&page=%d",
				strings.TrimRight(c.APIBase, "/"), url.PathEscape(c.Owner), packageType, page)
			var packages []githubPackage
			if err := c.getJSON(ctx, endpoint, &packages); err != nil {
				if apiErr, ok := err.(*APIError); ok && apiErr.Status == http.StatusNotFound {
					warnings = append(warnings,
						fmt.Sprintf("no %s packages published for %s yet", packageType, c.Owner))
					break
				}
				return Result{}, err
			}
			for _, catalog := range Catalog() {
				if catalog.PackageType != packageType {
					continue
				}
				for _, pkg := range packages {
					if c.packageMatches(catalog, pkg) {
						packagesByCatalog[catalog.ID] = pkg
					}
				}
			}
			if len(packages) < 100 {
				break
			}
		}
	}

	var entries []Entry
	for _, catalog := range Catalog() {
		pkg, ok := packagesByCatalog[catalog.ID]
		if !ok {
			warnings = append(warnings,
				fmt.Sprintf("devkit %s is not published to GitHub Packages yet", catalog.ID))
			continue
		}
		var versions []githubPackageVersion
		for page := 1; ; page++ {
			endpoint := fmt.Sprintf("%s/users/%s/packages/%s/%s/versions?per_page=100&page=%d",
				strings.TrimRight(c.APIBase, "/"), url.PathEscape(c.Owner),
				catalog.PackageType, url.PathEscape(pkg.Name), page)
			var pageVersions []githubPackageVersion
			if err := c.getJSON(ctx, endpoint, &pageVersions); err != nil {
				if apiErr, ok := err.(*APIError); ok && apiErr.Status == http.StatusNotFound {
					warnings = append(warnings,
						fmt.Sprintf("devkit %s has no published versions yet", catalog.ID))
					break
				}
				return Result{}, err
			}
			versions = append(versions, pageVersions...)
			if len(pageVersions) < 100 {
				break
			}
		}
		for _, version := range versions {
			base, pr, commit, ok := ParseVersion(version.Name)
			if !ok {
				continue
			}
			published := version.CreatedAt
			if published.IsZero() {
				published = version.UpdatedAt
			}
			entry := Entry{
				ID: catalog.ID, Kind: catalog.Kind, Platform: catalog.Platform,
				PackageType: catalog.PackageType, PackageName: catalog.PackageName,
				Version: version.Name, BaseVersion: base, PRNumber: pr,
				Commit: commit, PublishedAt: published, PackageURL: version.HTMLURL,
				catalog: catalog,
			}
			if pull, ok := byNumber[pr]; ok {
				entry.Author = pull.Author
				entry.PRTitle = pull.Title
				entry.PRState = pull.State
				entry.PRURL = pull.URL
				entry.HeadCommit = pull.HeadSHA
				entry.Current = strings.HasPrefix(strings.ToLower(pull.HeadSHA), commit)
			}
			if filter.matches(entry) {
				entries = append(entries, entry)
			}
		}
	}

	// Enrich npm entries with registry integrity and tarball location.
	// Failure here is a warning for listing; download retries and fails
	// explicitly if the registry still cannot answer.
	enriched := map[string]map[string]npmVersion{}
	for _, catalog := range Catalog() {
		if catalog.PackageType != "npm" {
			continue
		}
		hasEntry := false
		for _, entry := range entries {
			if entry.ID == catalog.ID {
				hasEntry = true
				break
			}
		}
		if !hasEntry {
			continue
		}
		versions, err := c.npmVersions(ctx, catalog.PackageName)
		if err != nil {
			warnings = append(warnings,
				fmt.Sprintf("could not read npm metadata for %s: %v", catalog.ID, err))
			continue
		}
		enriched[catalog.ID] = versions
	}
	for i := range entries {
		if version, ok := enriched[entries[i].ID][entries[i].Version]; ok {
			entries[i].Integrity = version.Dist.Integrity
			entries[i].downloadURL = version.Dist.Tarball
		}
	}

	sortEntries(entries)
	if filter.Limit > 0 && len(entries) > filter.Limit {
		entries = entries[:filter.Limit]
	}
	if entries == nil {
		entries = []Entry{}
	}
	return Result{Entries: entries, PullRequests: pulls, Warnings: warnings}, nil
}

type npmVersion struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dist    struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
	} `json:"dist"`
}

func (c *Client) npmVersions(ctx context.Context, packageName string) (map[string]npmVersion, error) {
	endpoint := strings.TrimRight(c.NPMRegistry, "/") + "/" + url.PathEscape(packageName)
	resp, err := c.request(ctx, endpoint, "application/json")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, readAPIError(resp)
	}
	defer resp.Body.Close()
	var payload struct {
		Versions map[string]npmVersion `json:"versions"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Versions, nil
}
