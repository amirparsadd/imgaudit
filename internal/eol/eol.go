// Package eol looks up end-of-life dates for well-known images using the
// endoflife.date API.
package eol

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// DefaultAPI is the public endoflife.date API.
const DefaultAPI = "https://endoflife.date/api"

// products maps an image name (last path segment) to its endoflife.date product.
var products = map[string]string{
	"postgres": "postgresql", "mysql": "mysql", "mariadb": "mariadb", "redis": "redis",
	"valkey": "valkey", "mongo": "mongodb", "node": "nodejs", "nginx": "nginx",
	"python": "python", "php": "php", "ruby": "ruby", "golang": "go", "ubuntu": "ubuntu",
	"debian": "debian", "alpine": "alpine", "rabbitmq": "rabbitmq",
	"elasticsearch": "elasticsearch", "traefik": "traefik", "grafana": "grafana",
	"memcached": "memcached",
}

var debianCodenames = map[string]string{"buster": "10", "bullseye": "11", "bookworm": "12", "trixie": "13"}

var versionRe = regexp.MustCompile(`^v?(\d+(?:\.\d+){0,2})`)

// Life describes the support status of one release cycle.
type Life struct {
	Product string
	Cycle   string
	EOL     time.Time // zero when the cycle has no end-of-life date
}

type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = flexString(s)
		return nil
	}
	*f = flexString(strings.Trim(string(b), `"`))
	return nil
}

type cycle struct {
	Cycle flexString      `json:"cycle"`
	EOL   json.RawMessage `json:"eol"`
}

// Client queries the endoflife.date API and caches results per product.
type Client struct {
	api   string
	http  *http.Client
	mu    sync.Mutex
	cache map[string][]cycle
}

// NewClient returns a Client. An empty api falls back to $IMGAUDIT_EOL_API,
// then to DefaultAPI.
func NewClient(api string) *Client {
	if api == "" {
		api = os.Getenv("IMGAUDIT_EOL_API")
	}
	if api == "" {
		api = DefaultAPI
	}
	return &Client{api: strings.TrimSuffix(api, "/"), http: &http.Client{Timeout: 15 * time.Second}, cache: map[string][]cycle{}}
}

func (c *Client) cycles(ctx context.Context, product string) []cycle {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.cache[product]; ok {
		return v
	}
	var out []cycle
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api+"/"+product+".json", nil)
	if err == nil {
		if res, doErr := c.http.Do(req); doErr == nil {
			if res.StatusCode == http.StatusOK {
				_ = json.NewDecoder(res.Body).Decode(&out)
			}
			_ = res.Body.Close()
		}
	}
	c.cache[product] = out
	return out
}

// Lookup returns the support status of repo:tag, or nil when the image or tag
// is not covered (unknown image, non-numeric tag, API unavailable).
func (c *Client) Lookup(ctx context.Context, repo, tag string) *Life {
	name := repo[strings.LastIndex(repo, "/")+1:]
	product, ok := products[name]
	if !ok || tag == "" {
		return nil
	}
	cycles := c.cycles(ctx, product)
	if len(cycles) == 0 {
		return nil
	}
	t := tag
	if product == "debian" {
		if v, found := debianCodenames[strings.SplitN(tag, "-", 2)[0]]; found {
			t = v
		}
	}
	m := versionRe.FindStringSubmatch(t)
	if m == nil {
		return nil
	}
	parts := strings.Split(m[1], ".")
	for n := len(parts); n >= 1; n-- {
		want := strings.Join(parts[:n], ".")
		for _, cy := range cycles {
			if string(cy.Cycle) == want {
				return &Life{Product: product, Cycle: want, EOL: parseEOL(cy.EOL)}
			}
		}
	}
	return nil
}

func parseEOL(raw json.RawMessage) time.Time {
	s := strings.TrimSpace(string(raw))
	switch s {
	case "", "null", "false":
		return time.Time{}
	case "true":
		return time.Unix(0, 0).UTC()
	}
	var d string
	if err := json.Unmarshal(raw, &d); err != nil {
		return time.Time{}
	}
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		return time.Time{}
	}
	return t
}
