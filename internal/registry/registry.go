// Package registry talks to OCI/Docker registries to inspect image manifests.
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxBody = 8 << 20
	accept  = "application/vnd.oci.image.index.v1+json, " +
		"application/vnd.docker.distribution.manifest.list.v2+json, " +
		"application/vnd.oci.image.manifest.v1+json, " +
		"application/vnd.docker.distribution.manifest.v2+json"
)

// Status is the outcome of inspecting an image.
type Status int

// Inspection outcomes.
const (
	StatusOK Status = iota
	StatusMissing
	StatusUnverifiable
)

// Info is what the registry told us about an image.
type Info struct {
	Status    Status
	Platforms []string  // e.g. linux/amd64, linux/arm64/v8
	Created   time.Time // zero when unknown
	Reason    string    // set when Status is StatusUnverifiable
}

// Client inspects images. It is safe for concurrent use.
type Client struct {
	http   *http.Client
	auths  map[string]string
	mu     sync.Mutex
	tokens map[string]string
}

// NewClient returns a Client that reads credentials from the Docker config
// (DOCKER_CONFIG or ~/.docker/config.json) when present.
func NewClient() *Client {
	return &Client{
		http:   &http.Client{Timeout: 20 * time.Second},
		auths:  loadDockerAuths(),
		tokens: map[string]string{},
	}
}

type manifest struct {
	Manifests []descriptor `json:"manifests"`
	Config    *struct {
		Digest string `json:"digest"`
	} `json:"config"`
}

type descriptor struct {
	Digest   string    `json:"digest"`
	Platform *platform `json:"platform"`
}

type platform struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	Variant      string `json:"variant"`
}

func (p platform) String() string {
	s := p.OS + "/" + p.Architecture
	if p.Variant != "" {
		s += "/" + p.Variant
	}
	return s
}

type imageConfig struct {
	Created      string `json:"created"`
	Architecture string `json:"architecture"`
	OS           string `json:"os"`
}

// Inspect asks the registry about registry/repo@reference (a tag or a digest).
func (c *Client) Inspect(ctx context.Context, registry, repo, reference string) Info {
	var m manifest
	status, err := c.getJSON(ctx, registry, repo, "/v2/"+repo+"/manifests/"+reference, accept, &m)
	switch {
	case err != nil:
		return Info{Status: StatusUnverifiable, Reason: describe(err)}
	case status == http.StatusNotFound:
		return Info{Status: StatusMissing}
	case status != http.StatusOK:
		return Info{
			Status: StatusUnverifiable,
			Reason: fmt.Sprintf("registry answered HTTP %d (private image or rate limit?)", status),
		}
	}

	info := Info{Status: StatusOK}
	cfgSource := m
	if len(m.Manifests) > 0 {
		var pick *descriptor
		for i := range m.Manifests {
			d := &m.Manifests[i]
			if d.Platform == nil || d.Platform.Architecture == "unknown" {
				continue // attestation manifests
			}
			info.Platforms = append(info.Platforms, d.Platform.String())
			if pick == nil || (d.Platform.OS == "linux" && d.Platform.Architecture == "amd64") {
				pick = d
			}
		}
		cfgSource = manifest{}
		if pick != nil {
			var sub manifest
			st, subErr := c.getJSON(ctx, registry, repo, "/v2/"+repo+"/manifests/"+pick.Digest, accept, &sub)
			if subErr == nil && st == http.StatusOK {
				cfgSource = sub
			}
		}
	}

	if cfgSource.Config != nil && cfgSource.Config.Digest != "" {
		var cfg imageConfig
		st, cfgErr := c.getJSON(ctx, registry, repo, "/v2/"+repo+"/blobs/"+cfgSource.Config.Digest, "", &cfg)
		if cfgErr == nil && st == http.StatusOK {
			if t, parseErr := time.Parse(time.RFC3339Nano, cfg.Created); parseErr == nil {
				info.Created = t
			}
			if len(info.Platforms) == 0 && cfg.Architecture != "" {
				osName := cfg.OS
				if osName == "" {
					osName = "linux"
				}
				info.Platforms = []string{osName + "/" + cfg.Architecture}
			}
		}
	}
	return info
}

func (c *Client) getJSON(ctx context.Context, registry, repo, p, acc string, v any) (int, error) {
	res, err := c.get(ctx, registry, repo, p, acc)
	if err != nil {
		return 0, err
	}
	defer closeBody(res.Body)
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(v); err != nil {
		return res.StatusCode, err
	}
	return res.StatusCode, nil
}

// get performs an authenticated GET, transparently completing the registry's
// bearer-token challenge when it answers 401.
func (c *Client) get(ctx context.Context, registry, repo, p, acc string) (*http.Response, error) {
	u := baseURL(registry) + p
	key := registry + "/" + repo

	c.mu.Lock()
	token := c.tokens[key]
	c.mu.Unlock()

	res, err := c.do(ctx, u, acc, token)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusUnauthorized {
		return res, nil
	}
	ch := parseChallenge(res.Header.Get("WWW-Authenticate"))
	if ch == nil || ch["realm"] == "" {
		return res, nil
	}
	closeBody(res.Body)

	tok, err := c.fetchToken(ctx, ch, registry, repo)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.tokens[key] = tok
	c.mu.Unlock()
	return c.do(ctx, u, acc, tok)
}

func (c *Client) do(ctx context.Context, rawURL, acc, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	if acc != "" {
		req.Header.Set("Accept", acc)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("User-Agent", "imgaudit")
	return c.http.Do(req)
}

func (c *Client) fetchToken(ctx context.Context, ch map[string]string, registry, repo string) (string, error) {
	u, err := url.Parse(ch["realm"])
	if err != nil {
		return "", err
	}
	q := u.Query()
	if s := ch["service"]; s != "" {
		q.Set("service", s)
	}
	scope := ch["scope"]
	if scope == "" {
		scope = "repository:" + repo + ":pull"
	}
	q.Set("scope", scope)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "imgaudit")
	if a := c.authFor(registry); a != "" {
		req.Header.Set("Authorization", "Basic "+a)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer closeBody(res.Body)
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint answered HTTP %d", res.StatusCode)
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(&body); err != nil {
		return "", err
	}
	if body.Token != "" {
		return body.Token, nil
	}
	if body.AccessToken != "" {
		return body.AccessToken, nil
	}
	return "", errors.New("token endpoint returned no token")
}

func (c *Client) authFor(registry string) string {
	candidates := []string{registry, "https://" + registry}
	if registry == "docker.io" {
		candidates = append(candidates, "https://index.docker.io/v1/", "index.docker.io", "registry-1.docker.io")
	}
	for _, k := range candidates {
		if a, ok := c.auths[k]; ok {
			return a
		}
	}
	return ""
}

func loadDockerAuths() map[string]string {
	dir := os.Getenv("DOCKER_CONFIG")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		dir = filepath.Join(home, ".docker")
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return nil
	}
	var cfg struct {
		Auths map[string]struct {
			Auth string `json:"auth"`
		} `json:"auths"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return nil
	}
	out := map[string]string{}
	for host, a := range cfg.Auths {
		if a.Auth != "" {
			out[host] = a.Auth
		}
	}
	return out
}

var challengeParamRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

func parseChallenge(h string) map[string]string {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(h)), "bearer") {
		return nil
	}
	out := map[string]string{}
	for _, m := range challengeParamRe.FindAllStringSubmatch(h, -1) {
		out[m[1]] = m[2]
	}
	return out
}

func baseURL(registry string) string {
	host := registry
	if registry == "docker.io" {
		host = "registry-1.docker.io"
	}
	if strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "127.0.0.1") {
		return "http://" + host
	}
	return "https://" + host
}

func describe(err error) string {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return "registry timed out"
	}
	return "network error: " + err.Error()
}

func closeBody(c io.Closer) { _ = c.Close() }
