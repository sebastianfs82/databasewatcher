package client

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// helpers ----------------------------------------------------------------

func newTestClient(t *testing.T, handler http.Handler) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(srv.URL, "test-token"), srv
}

func jsonResp(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func singlePage[T any](items []T) paginatedResponse[T] {
	return paginatedResponse[T]{
		Data: items,
		Meta: struct {
			CurrentPage int `json:"current_page"`
			LastPage    int `json:"last_page"`
			PerPage     int `json:"per_page"`
			Total       int `json:"total"`
		}{CurrentPage: 1, LastPage: 1, PerPage: 100, Total: len(items)},
	}
}

// --- auth header --------------------------------------------------------

func TestClient_SendsBearerToken(t *testing.T) {
	var gotAuth string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		jsonResp(w, http.StatusOK, singlePage([]DatabaseServer{}))
	}))

	if _, err := c.ListDatabaseServers(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAuth != "Bearer test-token" {
		t.Errorf("Authorization header: got %q, want %q", gotAuth, "Bearer test-token")
	}
}

// --- ListDatabaseServers ------------------------------------------------

func TestListDatabaseServers_EmptyPage(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResp(w, http.StatusOK, singlePage([]DatabaseServer{}))
	}))

	servers, err := c.ListDatabaseServers()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(servers) != 0 {
		t.Errorf("expected 0 servers, got %d", len(servers))
	}
}

func TestListDatabaseServers_MultiplePages(t *testing.T) {
	page := 0
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page++
		var resp paginatedResponse[DatabaseServer]
		resp.Meta.CurrentPage = page
		resp.Meta.LastPage = 2
		resp.Meta.PerPage = 1
		if page == 1 {
			resp.Data = []DatabaseServer{{ID: "s1", Name: "first"}}
		} else {
			resp.Data = []DatabaseServer{{ID: "s2", Name: "second"}}
		}
		jsonResp(w, http.StatusOK, resp)
	}))

	servers, err := c.ListDatabaseServers()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("expected 2 servers, got %d", len(servers))
	}
	if servers[0].ID != "s1" || servers[1].ID != "s2" {
		t.Errorf("unexpected server IDs: %v", servers)
	}
}

func TestListDatabaseServers_ErrorStatus(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))

	_, err := c.ListDatabaseServers()
	if err == nil {
		t.Fatal("expected error on non-200 response")
	}
}

// --- FindDatabaseServerByManagedBy --------------------------------------

func TestFindDatabaseServerByManagedBy_Found(t *testing.T) {
	servers := []DatabaseServer{
		{ID: "s1", ManagedBy: "docker:abc"},
		{ID: "s2", ManagedBy: "docker:xyz"},
	}
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResp(w, http.StatusOK, singlePage(servers))
	}))

	found, err := c.FindDatabaseServerByManagedBy("docker:abc")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found == nil || found.ID != "s1" {
		t.Errorf("expected server s1, got %v", found)
	}
}

func TestFindDatabaseServerByManagedBy_NotFound(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResp(w, http.StatusOK, singlePage([]DatabaseServer{}))
	}))

	found, err := c.FindDatabaseServerByManagedBy("docker:nobody")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found != nil {
		t.Errorf("expected nil, got %v", found)
	}
}

// --- CreateDatabaseServer -----------------------------------------------

func TestCreateDatabaseServer_Success(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody SaveDatabaseServerRequest

	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		jsonResp(w, http.StatusCreated, dataWrapper[DatabaseServer]{
			Data: DatabaseServer{ID: "new-1", Name: gotBody.Name},
		})
	}))

	req := SaveDatabaseServerRequest{Name: "mydb", DatabaseType: "mysql"}
	srv, err := c.CreateDatabaseServer(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method: got %s, want POST", gotMethod)
	}
	if gotPath != "/api/v1/database-servers" {
		t.Errorf("path: got %s", gotPath)
	}
	if gotBody.Name != "mydb" {
		t.Errorf("request body name: got %q", gotBody.Name)
	}
	if srv.ID != "new-1" {
		t.Errorf("returned ID: got %q", srv.ID)
	}
}

func TestCreateDatabaseServer_ErrorStatus(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "validation error", http.StatusUnprocessableEntity)
	}))

	_, err := c.CreateDatabaseServer(SaveDatabaseServerRequest{Name: "x", DatabaseType: "mysql"})
	if err == nil {
		t.Fatal("expected error on 422 response")
	}
}

// --- UpdateDatabaseServer -----------------------------------------------

func TestUpdateDatabaseServer_SendsPUT(t *testing.T) {
	var gotMethod, gotPath string

	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		jsonResp(w, http.StatusOK, dataWrapper[DatabaseServer]{
			Data: DatabaseServer{ID: "srv-1"},
		})
	}))

	if _, err := c.UpdateDatabaseServer("srv-1", SaveDatabaseServerRequest{Name: "updated"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Errorf("method: got %s, want PUT", gotMethod)
	}
	if gotPath != "/api/v1/database-servers/srv-1" {
		t.Errorf("path: got %s", gotPath)
	}
}

// --- DeleteDatabaseServer -----------------------------------------------

func TestDeleteDatabaseServer_SendsDELETE(t *testing.T) {
	var gotMethod, gotPath string

	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	}))

	if err := c.DeleteDatabaseServer("srv-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotMethod != http.MethodDelete {
		t.Errorf("method: got %s, want DELETE", gotMethod)
	}
	if gotPath != "/api/v1/database-servers/srv-1" {
		t.Errorf("path: got %s", gotPath)
	}
}

// --- FindBackupScheduleByName -------------------------------------------

func TestFindBackupScheduleByName_Found(t *testing.T) {
	schedules := []BackupSchedule{
		{ID: "sc-1", Name: "Daily", Expression: "0 2 * * *", CreatedAt: time.Now(), UpdatedAt: time.Now()},
	}
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResp(w, http.StatusOK, singlePage(schedules))
	}))

	found, err := c.FindBackupScheduleByName("Daily")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found == nil || found.ID != "sc-1" {
		t.Errorf("expected schedule sc-1, got %v", found)
	}
}

func TestFindBackupScheduleByName_NotFound(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResp(w, http.StatusOK, singlePage([]BackupSchedule{}))
	}))

	found, err := c.FindBackupScheduleByName("Weekly")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found != nil {
		t.Errorf("expected nil, got %v", found)
	}
}

// --- FindVolumeByName ---------------------------------------------------

func TestFindVolumeByName_Found(t *testing.T) {
	volumes := []Volume{
		{ID: "v-1", Name: "s3-backups"},
	}
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResp(w, http.StatusOK, singlePage(volumes))
	}))

	found, err := c.FindVolumeByName("s3-backups")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found == nil || found.ID != "v-1" {
		t.Errorf("expected volume v-1, got %v", found)
	}
}

func TestFindVolumeByName_NotFound(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResp(w, http.StatusOK, singlePage([]Volume{}))
	}))

	found, err := c.FindVolumeByName("missing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found != nil {
		t.Errorf("expected nil, got %v", found)
	}
}

// --- rate limiting -------------------------------------------------------

func TestClient_RetriesOnRateLimit(t *testing.T) {
	var calls int
	var bodies []string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if calls == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		jsonResp(w, http.StatusCreated, dataWrapper[DatabaseServer]{Data: DatabaseServer{ID: "srv-1"}})
	}))
	var waited []time.Duration
	c.sleep = func(d time.Duration) { waited = append(waited, d) }

	srv, err := c.CreateDatabaseServer(SaveDatabaseServerRequest{Name: "db", DatabaseType: "mysql"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if srv.ID != "srv-1" {
		t.Errorf("id: got %q, want srv-1", srv.ID)
	}
	if calls != 2 {
		t.Errorf("calls: got %d, want 2", calls)
	}
	if len(waited) != 1 || waited[0] != 7*time.Second {
		t.Errorf("waits: got %v, want [7s]", waited)
	}
	if len(bodies) != 2 || bodies[0] == "" || bodies[0] != bodies[1] {
		t.Errorf("retry must resend the same body, got %q", bodies)
	}
}

func TestClient_GivesUpAfterRepeatedRateLimits(t *testing.T) {
	var calls int
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	var waited []time.Duration
	c.sleep = func(d time.Duration) { waited = append(waited, d) }

	if _, err := c.ListVolumes(); err == nil {
		t.Fatal("expected error after repeated 429s")
	}
	if calls != maxRateLimitRetries+1 {
		t.Errorf("calls: got %d, want %d", calls, maxRateLimitRetries+1)
	}
	for _, d := range waited {
		if d != defaultRetryAfter {
			t.Errorf("wait without Retry-After: got %v, want %v", d, defaultRetryAfter)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"":      defaultRetryAfter,
		"abc":   defaultRetryAfter,
		"0":     defaultRetryAfter,
		"3":     3 * time.Second,
		"10000": maxRetryAfter,
	} {
		if got := retryAfter(in); got != want {
			t.Errorf("retryAfter(%q): got %v, want %v", in, got, want)
		}
	}
}
