package teams

import (
	"bytes"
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

// errUnauthorized: Graph refused the token even after it was refreshed.
var errUnauthorized = errors.New("Microsoft Graph refused the token")

// apiError is an error answer of Graph.
type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("Graph %d %s: %s", e.Status, e.Code, e.Message)
}

// graph is a minimal Microsoft Graph client.
type graph struct {
	base string
	http *http.Client
	auth *authenticator
}

// query builds a query string. Spaces are written %20, not +, which OData
// servers read literally.
func query(kv ...string) string {
	var parts []string
	for i := 0; i+1 < len(kv); i += 2 {
		parts = append(parts, kv[i]+"="+strings.ReplaceAll(url.QueryEscape(kv[i+1]), "+", "%20"))
	}
	return "?" + strings.Join(parts, "&")
}

// graphTime is how Graph filters write a time.
func graphTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// maxRetries is how often a throttled request is repeated.
const maxRetries = 3

// do sends a request and decodes the JSON answer into out (if not nil). path
// is relative to the Graph URL, or an absolute @odata.nextLink. A 401 is
// retried once with a fresh token, a 429 or 503 a few times after the wait
// Graph asks for.
func (g *graph) do(ctx context.Context, method, path string, in, out any) error {
	target := g.base + path
	if strings.HasPrefix(path, "http") {
		if !strings.HasPrefix(path, g.base+"/") {
			return fmt.Errorf("refusing to follow a link outside Graph: %s", path)
		}
		target = path
	}
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	refreshed := false
	for attempt := 0; ; attempt++ {
		token, err := g.auth.access(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := g.http.Do(req)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if err != nil {
			return err
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized && !refreshed:
			refreshed = true
			if _, err := g.auth.refresh(ctx); err != nil {
				return err
			}
			continue
		case resp.StatusCode == http.StatusUnauthorized:
			return errUnauthorized
		case (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable) && attempt < maxRetries:
			select {
			case <-time.After(retryAfter(resp)):
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		case resp.StatusCode >= 300:
			return parseAPIError(resp.StatusCode, data)
		}
		if out == nil || len(bytes.TrimSpace(data)) == 0 {
			return nil
		}
		return json.Unmarshal(data, out)
	}
}

// retryAfter is how long Graph asks to wait: 2 seconds if it does not say,
// 30 at most.
func retryAfter(resp *http.Response) time.Duration {
	d := 2 * time.Second
	if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs >= 0 {
		d = time.Duration(secs) * time.Second
	}
	return min(d, 30*time.Second)
}

func parseAPIError(status int, data []byte) error {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	json.Unmarshal(data, &e) //nolint:errcheck // an unreadable body is reported by its status
	return &apiError{Status: status, Code: e.Error.Code, Message: e.Error.Message}
}

// page is one page of a collection.
type page[T any] struct {
	Value []T    `json:"value"`
	Next  string `json:"@odata.nextLink"`
}

// list reads a collection, following next links for at most maxPages pages.
func list[T any](ctx context.Context, g *graph, path string, maxPages int) ([]T, error) {
	var all []T
	for range maxPages {
		var p page[T]
		if err := g.do(ctx, http.MethodGet, path, nil, &p); err != nil {
			return all, err
		}
		all = append(all, p.Value...)
		if p.Next == "" {
			break
		}
		path = p.Next
	}
	return all, nil
}
