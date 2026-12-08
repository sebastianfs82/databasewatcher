package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Client wraps the Databasement REST API, authenticating via Sanctum API tokens.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	// sleep waits between retries; replaced in tests.
	sleep func(time.Duration)
}

const (
	// requestTimeout bounds a single API call so a hung connection cannot
	// stall reconciliation.
	requestTimeout = 30 * time.Second
	// maxRateLimitRetries is how often a request answered with HTTP 429 is
	// retried before the error is returned.
	maxRateLimitRetries = 3
	// defaultRetryAfter is used when a 429 response carries no usable
	// Retry-After header; maxRetryAfter caps what the server may ask for.
	defaultRetryAfter = 5 * time.Second
	maxRetryAfter     = 60 * time.Second
)

// New creates a Client targeting baseURL, authenticated with apiKey.
func New(baseURL, apiKey string) *Client {
	return &Client{
		baseURL:    baseURL,
		apiKey:     apiKey,
		httpClient: &http.Client{Timeout: requestTimeout},
		sleep:      time.Sleep,
	}
}

// send executes the request built by newReq, retrying when Databasement
// rate-limits the call (HTTP 429). newReq is called once per attempt so the
// body can be re-read.
func (c *Client) send(newReq func() (*http.Request, error)) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		req, err := newReq()
		if err != nil {
			return nil, err
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusTooManyRequests || attempt >= maxRateLimitRetries {
			return resp, nil
		}
		wait := retryAfter(resp.Header.Get("Retry-After"))
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		c.sleep(wait)
	}
}

// retryAfter parses a Retry-After header given in seconds.
func retryAfter(v string) time.Duration {
	secs, err := strconv.Atoi(v)
	if err != nil || secs <= 0 {
		return defaultRetryAfter
	}
	return min(time.Duration(secs)*time.Second, maxRetryAfter)
}

// do executes an authenticated HTTP request. The caller is responsible for
// closing resp.Body on success; on error the body has already been drained.
func (c *Client) do(method, path string, body any) (*http.Response, error) {
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request body: %w", err)
		}
	}

	resp, err := c.send(func() (*http.Request, error) {
		var bodyReader io.Reader
		if data != nil {
			bodyReader = bytes.NewReader(data)
		}
		req, err := http.NewRequest(method, c.baseURL+"/api/v1"+path, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Accept", "application/json")
		if data != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("execute request %s %s: %w", method, path, err)
	}
	return resp, nil
}

// checkStatus verifies the response status code. On mismatch it drains and
// closes the body and returns an error; otherwise it leaves the body open.
func checkStatus(resp *http.Response, expected int) error {
	if resp.StatusCode != expected {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return fmt.Errorf("unexpected HTTP %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// decodeJSON decodes the response body as JSON into T and closes the body.
func decodeJSON[T any](resp *http.Response) (T, error) {
	var result T
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return result, fmt.Errorf("decode response JSON: %w", err)
	}
	return result, nil
}

// Ping verifies that the Databasement API is reachable and returns a
// non-server-error response. It issues a minimal request (page 1, 1 item)
// against the database-servers endpoint and succeeds on any 2xx or 4xx reply
// (authentication errors still prove the server is up).
func (c *Client) Ping(ctx context.Context) error {
	u, err := url.Parse(c.baseURL + "/api/v1/database-servers")
	if err != nil {
		return fmt.Errorf("parse URL: %w", err)
	}
	q := u.Query()
	q.Set("per_page", "1")
	q.Set("page", "1")
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("build ping request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("databasement API unreachable: %w", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode >= 500 {
		return fmt.Errorf("databasement API returned %d", resp.StatusCode)
	}
	return nil
}

// fetchAll retrieves all pages of a paginated list endpoint.
// It retries up to 3 times with exponential backoff when the server returns a
// 5xx response, which can happen when Databasement is temporarily unavailable
// (e.g. its database container is restarting).
func fetchAll[T any](c *Client, path string) ([]T, error) {
	const maxRetries = 3

	var all []T
	for page := 1; ; page++ {
		u, err := url.Parse(c.baseURL + "/api/v1" + path)
		if err != nil {
			return nil, fmt.Errorf("parse URL: %w", err)
		}
		q := u.Query()
		q.Set("per_page", "100")
		q.Set("page", strconv.Itoa(page))
		u.RawQuery = q.Encode()

		var resp *http.Response
		for attempt := 0; ; attempt++ {
			resp, err = c.send(func() (*http.Request, error) {
				req, err := http.NewRequest(http.MethodGet, u.String(), nil)
				if err != nil {
					return nil, err
				}
				req.Header.Set("Authorization", "Bearer "+c.apiKey)
				req.Header.Set("Accept", "application/json")
				return req, nil
			})
			if err != nil {
				return nil, fmt.Errorf("GET %s (page %d): %w", path, page, err)
			}
			if resp.StatusCode < 500 || attempt >= maxRetries {
				break
			}
			// Transient server error — drain body and retry with backoff.
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			c.sleep(time.Duration(1<<uint(attempt)) * 2 * time.Second)
		}

		if err := checkStatus(resp, http.StatusOK); err != nil {
			return nil, err
		}

		result, err := decodeJSON[paginatedResponse[T]](resp)
		if err != nil {
			return nil, err
		}
		all = append(all, result.Data...)

		if result.Meta.LastPage == 0 || page >= result.Meta.LastPage {
			break
		}
	}
	return all, nil
}

// --- Database Servers ---

// ListDatabaseServers returns all database servers across all pages.
func (c *Client) ListDatabaseServers() ([]DatabaseServer, error) {
	return fetchAll[DatabaseServer](c, "/database-servers")
}

// FindDatabaseServerByManagedBy returns the first server whose managed_by
// field equals the given value, or nil if none exists.
func (c *Client) FindDatabaseServerByManagedBy(managedBy string) (*DatabaseServer, error) {
	servers, err := c.ListDatabaseServers()
	if err != nil {
		return nil, err
	}
	for i := range servers {
		if servers[i].ManagedBy == managedBy {
			return &servers[i], nil
		}
	}
	return nil, nil
}

// FindDatabaseServerByManagedByAndName returns the first server whose managed_by
// equals managedBy and whose name equals name, or nil if none exists.
func (c *Client) FindDatabaseServerByManagedByAndName(managedBy, name string) (*DatabaseServer, error) {
	servers, err := c.ListDatabaseServers()
	if err != nil {
		return nil, err
	}
	for i := range servers {
		if servers[i].ManagedBy == managedBy && servers[i].Name == name {
			return &servers[i], nil
		}
	}
	return nil, nil
}

// CreateDatabaseServer creates a new database server and returns it.
func (c *Client) CreateDatabaseServer(req SaveDatabaseServerRequest) (*DatabaseServer, error) {
	resp, err := c.do(http.MethodPost, "/database-servers", req)
	if err != nil {
		return nil, err
	}
	if err := checkStatus(resp, http.StatusCreated); err != nil {
		return nil, err
	}
	w, err := decodeJSON[dataWrapper[DatabaseServer]](resp)
	if err != nil {
		return nil, err
	}
	return &w.Data, nil
}

// UpdateDatabaseServer updates the database server identified by id.
func (c *Client) UpdateDatabaseServer(id string, req SaveDatabaseServerRequest) (*DatabaseServer, error) {
	resp, err := c.do(http.MethodPut, "/database-servers/"+id, req)
	if err != nil {
		return nil, err
	}
	if err := checkStatus(resp, http.StatusOK); err != nil {
		return nil, err
	}
	w, err := decodeJSON[dataWrapper[DatabaseServer]](resp)
	if err != nil {
		return nil, err
	}
	return &w.Data, nil
}

// DeleteDatabaseServer deletes the database server identified by id.
func (c *Client) DeleteDatabaseServer(id string) error {
	resp, err := c.do(http.MethodDelete, "/database-servers/"+id, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return checkStatus(resp, http.StatusNoContent)
}

// --- Backup Schedules ---

// ListBackupSchedules returns all backup schedules.
func (c *Client) ListBackupSchedules() ([]BackupSchedule, error) {
	return fetchAll[BackupSchedule](c, "/backup-schedules")
}

// FindBackupScheduleByName returns the schedule with the given name, or nil.
func (c *Client) FindBackupScheduleByName(name string) (*BackupSchedule, error) {
	schedules, err := c.ListBackupSchedules()
	if err != nil {
		return nil, err
	}
	for i := range schedules {
		if schedules[i].Name == name {
			return &schedules[i], nil
		}
	}
	return nil, nil
}

// --- Volumes ---

// ListVolumes returns all volumes.
func (c *Client) ListVolumes() ([]Volume, error) {
	return fetchAll[Volume](c, "/volumes")
}

// FindVolumeByName returns the volume with the given name, or nil.
func (c *Client) FindVolumeByName(name string) (*Volume, error) {
	volumes, err := c.ListVolumes()
	if err != nil {
		return nil, err
	}
	for i := range volumes {
		if volumes[i].Name == name {
			return &volumes[i], nil
		}
	}
	return nil, nil
}
