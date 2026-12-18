// Package hetzner is a small, read-only client for the Hetzner Cloud API and
// the Hetzner Storage Box API. It only ever sends GET requests.
package hetzner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultCloudBase = "https://api.hetzner.cloud/v1"
	DefaultBoxBase   = "https://api.hetzner.com/v1"
)

// RateLimit mirrors the RateLimit-* headers of the last response.
type RateLimit struct {
	Limit, Remaining int
	Reset            time.Time
}

// Client talks to both Hetzner APIs with one project token.
type Client struct {
	CloudBase, BoxBase string
	Token              string
	HTTP               *http.Client
	Rate               RateLimit
	Requests           int // requests sent so far, for callers that budget them
}

// New returns a client with the production base URLs.
func New(token string) *Client {
	return &Client{
		CloudBase: DefaultCloudBase,
		BoxBase:   DefaultBoxBase,
		Token:     token,
		HTTP:      &http.Client{Timeout: 15 * time.Second},
	}
}

// APIError is a non-200 answer from Hetzner. It never contains the token.
type APIError struct {
	Status        int
	Code, Message string
	URL           string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("hetzner: HTTP %d (%s) for %s: %s", e.Status, e.Code, e.URL, msg)
}

func statusIs(err error, status int) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == status
}

func IsNotFound(err error) bool     { return statusIs(err, http.StatusNotFound) }
func IsUnauthorized(err error) bool { return statusIs(err, http.StatusUnauthorized) }
func IsForbidden(err error) bool    { return statusIs(err, http.StatusForbidden) }
func IsRateLimited(err error) bool  { return statusIs(err, http.StatusTooManyRequests) }

// get performs a GET (the only method this package ever sends) and decodes
// JSON into out.
func (c *Client) get(ctx context.Context, base, path string, q url.Values, out any) error {
	u := base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")

	c.Requests++
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// url.Error includes the URL only, never headers.
		return fmt.Errorf("hetzner: %w", err)
	}
	defer resp.Body.Close()
	c.updateRate(resp.Header)

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		ae := &APIError{Status: resp.StatusCode, URL: base + path}
		var eb struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if json.Unmarshal(body, &eb) == nil {
			ae.Code, ae.Message = eb.Error.Code, eb.Error.Message
		}
		if ae.Message == "" {
			ae.Message = strings.TrimSpace(string(body))
		}
		return ae
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("hetzner: decode %s: %w", base+path, err)
	}
	return nil
}

func (c *Client) updateRate(h http.Header) {
	if v, err := strconv.Atoi(h.Get("RateLimit-Limit")); err == nil {
		c.Rate.Limit = v
	}
	if v, err := strconv.Atoi(h.Get("RateLimit-Remaining")); err == nil {
		c.Rate.Remaining = v
	}
	if v, err := strconv.ParseInt(h.Get("RateLimit-Reset"), 10, 64); err == nil {
		c.Rate.Reset = time.Unix(v, 0)
	}
}

type pagination struct {
	Meta struct {
		Pagination struct {
			NextPage *int `json:"next_page"`
		} `json:"pagination"`
	} `json:"meta"`
}

// list walks all pages of a list endpoint. decode receives each page's body.
func list[T any](ctx context.Context, c *Client, base, path, key string) ([]T, error) {
	var all []T
	page := 1
	for {
		q := url.Values{"page": {strconv.Itoa(page)}, "per_page": {"50"}}
		var raw map[string]json.RawMessage
		if err := c.get(ctx, base, path, q, &raw); err != nil {
			return nil, err
		}
		var items []T
		if b, ok := raw[key]; ok {
			if err := json.Unmarshal(b, &items); err != nil {
				return nil, fmt.Errorf("hetzner: decode %s: %w", path, err)
			}
		}
		all = append(all, items...)
		var p pagination
		if b, ok := raw["meta"]; ok {
			_ = json.Unmarshal([]byte(`{"meta":`+string(b)+`}`), &p)
		}
		if p.Meta.Pagination.NextPage == nil || *p.Meta.Pagination.NextPage <= page {
			return all, nil
		}
		page = *p.Meta.Pagination.NextPage
	}
}

// Ping checks that the token works (one cheap GET).
func (c *Client) Ping(ctx context.Context) error {
	var out map[string]json.RawMessage
	return c.get(ctx, c.CloudBase, "/servers", url.Values{"per_page": {"1"}}, &out)
}

// Servers lists all servers of the project.
func (c *Client) Servers(ctx context.Context) ([]Server, error) {
	raw, err := list[serverJSON](ctx, c, c.CloudBase, "/servers", "servers")
	if err != nil {
		return nil, err
	}
	out := make([]Server, len(raw))
	for i, s := range raw {
		out[i] = s.toServer()
	}
	return out, nil
}

// Volumes lists all volumes of the project.
func (c *Client) Volumes(ctx context.Context) ([]Volume, error) {
	raw, err := list[volumeJSON](ctx, c, c.CloudBase, "/volumes", "volumes")
	if err != nil {
		return nil, err
	}
	out := make([]Volume, len(raw))
	for i, v := range raw {
		out[i] = Volume{ID: v.ID, Name: v.Name, SizeGB: v.Size, ServerID: v.Server, Labels: v.Labels}
	}
	return out, nil
}

// FloatingIPs lists all floating IPs of the project.
func (c *Client) FloatingIPs(ctx context.Context) ([]FloatingIP, error) {
	raw, err := list[floatingIPJSON](ctx, c, c.CloudBase, "/floating_ips", "floating_ips")
	if err != nil {
		return nil, err
	}
	out := make([]FloatingIP, len(raw))
	for i, f := range raw {
		out[i] = FloatingIP{ID: f.ID, Name: f.Name, IP: f.IP, ServerID: f.Server, Labels: f.Labels}
	}
	return out, nil
}

// StorageBoxes lists the project's storage boxes (Storage Box API).
func (c *Client) StorageBoxes(ctx context.Context) ([]StorageBox, error) {
	raw, err := list[storageBoxJSON](ctx, c, c.BoxBase, "/storage_boxes", "storage_boxes")
	if err != nil {
		return nil, err
	}
	out := make([]StorageBox, len(raw))
	for i, b := range raw {
		out[i] = StorageBox{
			ID: b.ID, Name: b.Name, Status: b.Status, Labels: b.Labels,
			CapacityBytes: b.StorageBoxType.Size,
			UsedBytes:     b.Stats.Size, DataBytes: b.Stats.SizeData, SnapshotBytes: b.Stats.SizeSnapshots,
		}
	}
	return out, nil
}
