package reconciler

import (
	"slices"
	"strings"
	"testing"

	"github.com/sebastianfs82/databasewatcher/internal/client"
)

// newTypeTestClient returns a fake client with one schedule and three volumes.
func newTypeTestClient() *fakeClient {
	return &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes: []client.Volume{
			{ID: "vol-1", Name: "local"},
			{ID: "vol-2", Name: "s3"},
			{ID: "vol-3", Name: "sftp"},
		},
	}
}

// containerWith returns a container with the required labels for dbType,
// merged with extra.
func containerWith(dbType string, extra map[string]string) ContainerInfo {
	labels := map[string]string{
		"databasement.enabled":  "true",
		"databasement.type":     dbType,
		"databasement.schedule": "Daily",
		"databasement.volume":   "local",
	}
	for k, v := range extra {
		labels[k] = v
	}
	return ContainerInfo{ID: "abc", Name: "mydb", Labels: labels}
}

func TestReconcile_UpdateKeepsExistingBackupID(t *testing.T) {
	fc := newTypeTestClient()
	fc.servers = []client.DatabaseServer{{
		ID:        "srv-1",
		Name:      "mydb",
		ManagedBy: managedByValue,
		Backups:   []client.Backup{{ID: "backup-42"}},
	}}
	r := New(fc, discardLogger)

	if err := r.Reconcile(containerWith("mysql", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.updateCount != 1 {
		t.Fatalf("expected 1 update, got %d", fc.updateCount)
	}
	if got := fc.lastUpdateReq.Backups[0].ID; got != "backup-42" {
		t.Errorf("backup id: got %q, want %q", got, "backup-42")
	}
}

func TestReconcile_CreateSendsNoBackupID(t *testing.T) {
	fc := newTypeTestClient()
	r := New(fc, discardLogger)

	if err := r.Reconcile(containerWith("mysql", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.createCount != 1 {
		t.Fatalf("expected 1 create, got %d", fc.createCount)
	}
	if got := fc.lastCreateReq.Backups[0].ID; got != "" {
		t.Errorf("backup id on create: got %q, want empty", got)
	}
}

func TestBuildRequest_MultipleVolumes(t *testing.T) {
	r := New(newTypeTestClient(), discardLogger)
	req, err := r.buildRequest(containerWith("mysql", map[string]string{
		"databasement.volume": "local, s3 ,sftp",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"vol-1", "vol-2", "vol-3"}
	if got := req.Backups[0].VolumeIDs; !slices.Equal(got, want) {
		t.Errorf("volume ids: got %v, want %v", got, want)
	}
}

func TestBuildRequest_MultipleVolumes_UnknownName(t *testing.T) {
	r := New(newTypeTestClient(), discardLogger)
	_, err := r.buildRequest(containerWith("mysql", map[string]string{
		"databasement.volume": "local,missing",
	}))
	if err == nil || !strings.Contains(err.Error(), `"missing"`) {
		t.Fatalf("expected error naming the missing volume, got %v", err)
	}
}

func TestBuildRequest_DefaultPorts(t *testing.T) {
	cases := map[string]int{
		"mysql":    3306,
		"postgres": 5432,
		"mongodb":  27017,
		"redis":    6379,
		"mssql":    1433,
		"firebird": 3050,
	}
	for dbType, want := range cases {
		t.Run(dbType, func(t *testing.T) {
			extra := map[string]string{}
			if identifiesDatabasesByPath(dbType) {
				extra["databasement.databases"] = "/data/db.fdb"
			}
			r := New(newTypeTestClient(), discardLogger)
			req, err := r.buildRequest(containerWith(dbType, extra))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if req.Port != want {
				t.Errorf("port: got %d, want %d", req.Port, want)
			}
		})
	}
}

func TestBuildRequest_UnsupportedType(t *testing.T) {
	r := New(newTypeTestClient(), discardLogger)
	if _, err := r.buildRequest(containerWith("oracle", nil)); err == nil {
		t.Fatal("expected error for unsupported type")
	}
}

func TestBuildRequest_PathBasedTypes(t *testing.T) {
	for _, dbType := range []string{"sqlite", "firebird"} {
		t.Run(dbType+"/paths", func(t *testing.T) {
			r := New(newTypeTestClient(), discardLogger)
			req, err := r.buildRequest(containerWith(dbType, map[string]string{
				"databasement.databases": "/data/a.db, /data/b.db",
			}))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			b := req.Backups[0]
			if b.DatabaseSelectionMode != "" {
				t.Errorf("selection mode should be empty, got %q", b.DatabaseSelectionMode)
			}
			if want := []string{"/data/a.db", "/data/b.db"}; !slices.Equal(b.DatabaseNames, want) {
				t.Errorf("database names: got %v, want %v", b.DatabaseNames, want)
			}
		})
		t.Run(dbType+"/missing", func(t *testing.T) {
			r := New(newTypeTestClient(), discardLogger)
			if _, err := r.buildRequest(containerWith(dbType, nil)); err == nil {
				t.Fatal("expected error when databases label is missing")
			}
		})
	}
}

func TestBuildRequest_RedisSendsNoSelection(t *testing.T) {
	r := New(newTypeTestClient(), discardLogger)
	req, err := r.buildRequest(containerWith("redis", nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b := req.Backups[0]
	if b.DatabaseSelectionMode != "" || len(b.DatabaseNames) != 0 {
		t.Errorf("redis should send no selection fields, got mode %q names %v", b.DatabaseSelectionMode, b.DatabaseNames)
	}

	if _, err := r.buildRequest(containerWith("redis", map[string]string{"databasement.databases": "db0"})); err == nil {
		t.Error("expected error for databases label on redis")
	}
}

func TestBuildRequest_PostgresOptions(t *testing.T) {
	r := New(newTypeTestClient(), discardLogger)

	t.Run("defaults", func(t *testing.T) {
		req, err := r.buildRequest(containerWith("postgres", nil))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.DumpFormat == nil || *req.DumpFormat != "plain" {
			t.Errorf("dump format: got %v, want plain", req.DumpFormat)
		}
		if req.DumpPrivileges == nil || *req.DumpPrivileges {
			t.Errorf("dump privileges: got %v, want explicit false", req.DumpPrivileges)
		}
		if req.ConnectionDatabase == nil || *req.ConnectionDatabase != "" {
			t.Errorf("connection database: got %v, want explicit empty", req.ConnectionDatabase)
		}
	})

	t.Run("set", func(t *testing.T) {
		req, err := r.buildRequest(containerWith("postgres", map[string]string{
			"databasement.dump-format":         "custom",
			"databasement.dump-privileges":     "true",
			"databasement.connection-database": "app",
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if *req.DumpFormat != "custom" || !*req.DumpPrivileges || *req.ConnectionDatabase != "app" {
			t.Errorf("got format %q privileges %v conn %q", *req.DumpFormat, *req.DumpPrivileges, *req.ConnectionDatabase)
		}
	})

	for name, labels := range map[string]map[string]string{
		"bad format":     {"databasement.dump-format": "tar"},
		"bad privileges": {"databasement.dump-privileges": "maybe"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := r.buildRequest(containerWith("postgres", labels)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestBuildRequest_MongoAuthSource(t *testing.T) {
	r := New(newTypeTestClient(), discardLogger)
	req, err := r.buildRequest(containerWith("mongodb", map[string]string{
		"databasement.auth-source": "admin",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.AuthSource == nil || *req.AuthSource != "admin" {
		t.Errorf("auth source: got %v, want admin", req.AuthSource)
	}
	if req.DumpFormat != nil {
		t.Error("postgres options must not be sent for mongodb")
	}
}

func TestBuildRequest_ExcludedTables(t *testing.T) {
	r := New(newTypeTestClient(), discardLogger)
	req, err := r.buildRequest(containerWith("mysql", map[string]string{
		"databasement.excluded-tables": "sessions, cache_$items",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := []string{"sessions", "cache_$items"}; !slices.Equal(req.Backups[0].ExcludedTables, want) {
		t.Errorf("excluded tables: got %v, want %v", req.Backups[0].ExcludedTables, want)
	}

	if _, err := r.buildRequest(containerWith("mysql", map[string]string{
		"databasement.excluded-tables": "app.sessions",
	})); err == nil {
		t.Error("expected error for invalid table name")
	}
}

func TestBuildRequest_TypeOnlyLabelsRejectedOnOtherTypes(t *testing.T) {
	cases := []struct {
		dbType, label string
	}{
		{"mysql", "databasement.dump-format"},
		{"mysql", "databasement.auth-source"},
		{"postgres", "databasement.auth-source"},
		{"mongodb", "databasement.connection-database"},
		{"mongodb", "databasement.excluded-tables"},
		{"mssql", "databasement.dump-privileges"},
	}
	for _, c := range cases {
		t.Run(c.dbType+"/"+c.label, func(t *testing.T) {
			r := New(newTypeTestClient(), discardLogger)
			_, err := r.buildRequest(containerWith(c.dbType, map[string]string{c.label: "x"}))
			if err == nil || !strings.Contains(err.Error(), c.label) {
				t.Fatalf("expected error naming %s, got %v", c.label, err)
			}
		})
	}
}

func TestNeedsUsername(t *testing.T) {
	for dbType, want := range map[string]bool{
		"mysql": true, "postgres": true, "mssql": true, "firebird": true,
		"mongodb": false, "redis": false, "sqlite": false,
	} {
		if got := needsUsername(dbType); got != want {
			t.Errorf("needsUsername(%q): got %v, want %v", dbType, got, want)
		}
	}
}
