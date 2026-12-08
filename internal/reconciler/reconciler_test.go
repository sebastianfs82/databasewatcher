package reconciler

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/sebastianfs82/databasewatcher/internal/client"
)

// fakeClient implements ClientAPI for unit tests. Each field holds the stub
// return value for the corresponding method. Unset fields return zero values.
type fakeClient struct {
	servers   []client.DatabaseServer
	schedules []client.BackupSchedule
	volumes   []client.Volume

	createCount   int
	updateCount   int
	deleteCalled  int
	lastUpdateReq client.SaveDatabaseServerRequest
	lastCreateReq client.SaveDatabaseServerRequest

	createErr   error
	scheduleErr error
	volumeErr   error
}

func (f *fakeClient) FindDatabaseServerByManagedByAndName(managedBy, name string) (*client.DatabaseServer, error) {
	for i := range f.servers {
		if f.servers[i].ManagedBy == managedBy && f.servers[i].Name == name {
			return &f.servers[i], nil
		}
	}
	return nil, nil
}
func (f *fakeClient) ListDatabaseServers() ([]client.DatabaseServer, error) {
	return f.servers, nil
}
func (f *fakeClient) CreateDatabaseServer(req client.SaveDatabaseServerRequest) (*client.DatabaseServer, error) {
	f.createCount++
	f.lastCreateReq = req
	if f.createErr != nil {
		return nil, f.createErr
	}
	srv := client.DatabaseServer{ID: "new-id", Name: req.Name, ManagedBy: req.ManagedBy}
	return &srv, nil
}
func (f *fakeClient) UpdateDatabaseServer(id string, req client.SaveDatabaseServerRequest) (*client.DatabaseServer, error) {
	f.updateCount++
	f.lastUpdateReq = req
	return &client.DatabaseServer{ID: id, Name: req.Name}, nil
}
func (f *fakeClient) DeleteDatabaseServer(id string) error {
	f.deleteCalled++
	return nil
}
func (f *fakeClient) FindBackupScheduleByName(name string) (*client.BackupSchedule, error) {
	if f.scheduleErr != nil {
		return nil, f.scheduleErr
	}
	for i := range f.schedules {
		if f.schedules[i].Name == name {
			return &f.schedules[i], nil
		}
	}
	return nil, nil
}
func (f *fakeClient) FindVolumeByName(name string) (*client.Volume, error) {
	if f.volumeErr != nil {
		return nil, f.volumeErr
	}
	for i := range f.volumes {
		if f.volumes[i].Name == name {
			return &f.volumes[i], nil
		}
	}
	return nil, nil
}

var discardLogger = slog.New(slog.NewTextHandler(noopWriter{}, nil))

type noopWriter struct{}

func (noopWriter) Write(p []byte) (int, error) { return len(p), nil }

// --- buildRequest tests ---

func TestBuildRequest_MissingTypeLabel(t *testing.T) {
	r := New(&fakeClient{}, discardLogger)
	_, err := r.buildRequest(ContainerInfo{
		ID:     "abc",
		Name:   "mydb",
		Labels: map[string]string{"databasement.enabled": "true"},
	})
	if err == nil {
		t.Fatal("expected error for missing type label")
	}
}

func TestBuildRequest_DefaultsFromContainerName(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "s3"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "mysql",
			"databasement.schedule": "Daily",
			"databasement.volume":   "s3",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Name != "mydb" {
		t.Errorf("name: got %q, want %q", req.Name, "mydb")
	}
	if req.Host != "mydb" {
		t.Errorf("host: got %q, want %q", req.Host, "mydb")
	}
	if req.Port != 3306 {
		t.Errorf("port: got %d, want 3306", req.Port)
	}
	if !req.BackupsEnabled {
		t.Error("backups_enabled should be true")
	}
}

func TestBuildRequest_ExplicitNameHostPort(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "s3"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "container-name",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "postgres",
			"databasement.name":     "My PG",
			"databasement.host":     "10.0.0.5",
			"databasement.port":     "5433",
			"databasement.schedule": "Daily",
			"databasement.volume":   "s3",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Name != "My PG" {
		t.Errorf("name: got %q, want %q", req.Name, "My PG")
	}
	if req.Host != "10.0.0.5" {
		t.Errorf("host: got %q, want %q", req.Host, "10.0.0.5")
	}
	if req.Port != 5433 {
		t.Errorf("port: got %d, want 5433", req.Port)
	}
}

func TestBuildRequest_InvalidPort(t *testing.T) {
	r := New(&fakeClient{}, discardLogger)
	_, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled": "true",
			"databasement.type":    "mysql",
			"databasement.port":    "not-a-number",
		},
	})
	if err == nil {
		t.Fatal("expected error for invalid port")
	}
}

func TestBuildRequest_MissingScheduleLabel(t *testing.T) {
	r := New(&fakeClient{}, discardLogger)
	_, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled": "true",
			"databasement.type":    "mysql",
			// no databasement.schedule
			"databasement.volume": "s3",
		},
	})
	if err == nil {
		t.Fatal("expected error for missing schedule label")
	}
}

func TestBuildRequest_MissingVolumeLabel(t *testing.T) {
	r := New(&fakeClient{}, discardLogger)
	_, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "mysql",
			"databasement.schedule": "Daily",
			// no databasement.volume
		},
	})
	if err == nil {
		t.Fatal("expected error for missing volume label")
	}
}

func TestBuildRequest_PasswordFromLabel(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "s3"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "mysql",
			"databasement.password": "s3cr3t",
			"databasement.schedule": "Daily",
			"databasement.volume":   "s3",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Password != "s3cr3t" {
		t.Errorf("password: got %q, want %q", req.Password, "s3cr3t")
	}
}

func TestBuildRequest_BackupConfig_AllDatabases(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "s3-backups"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":   "true",
			"databasement.type":      "mysql",
			"databasement.schedule":  "Daily",
			"databasement.volume":    "s3-backups",
			"databasement.databases": "all",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !req.BackupsEnabled {
		t.Error("backups_enabled should be true")
	}
	if len(req.Backups) != 1 {
		t.Fatalf("expected 1 backup, got %d", len(req.Backups))
	}
	b := req.Backups[0]
	if b.BackupScheduleID != "sched-1" {
		t.Errorf("schedule id: got %q, want %q", b.BackupScheduleID, "sched-1")
	}
	if len(b.VolumeIDs) != 1 || b.VolumeIDs[0] != "vol-1" {
		t.Errorf("volume ids: got %v, want [vol-1]", b.VolumeIDs)
	}
	if b.VolumeID != "" {
		t.Errorf("deprecated volume_id should not be sent, got %q", b.VolumeID)
	}
	if b.DatabaseSelectionMode != "all" {
		t.Errorf("selection mode: got %q, want %q", b.DatabaseSelectionMode, "all")
	}
	if b.RetentionPolicy != "forever" {
		t.Errorf("retention policy: got %q, want %q", b.RetentionPolicy, "forever")
	}
}

func TestBuildRequest_BackupConfig_SelectedDatabases(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Weekly"}},
		volumes:   []client.Volume{{ID: "vol-2", Name: "local"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":          "true",
			"databasement.type":             "postgres",
			"databasement.schedule":         "Weekly",
			"databasement.volume":           "local",
			"databasement.databases":        "app, analytics",
			"databasement.retention-policy": "days",
			"databasement.retention-days":   "30",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b := req.Backups[0]
	if b.DatabaseSelectionMode != "selected" {
		t.Errorf("selection mode: got %q, want %q", b.DatabaseSelectionMode, "selected")
	}
	if len(b.DatabaseNames) != 2 || b.DatabaseNames[0] != "app" || b.DatabaseNames[1] != "analytics" {
		t.Errorf("database names: got %v", b.DatabaseNames)
	}
	if b.RetentionPolicy != "days" {
		t.Errorf("retention policy: got %q, want %q", b.RetentionPolicy, "days")
	}
	if b.RetentionDays == nil || *b.RetentionDays != 30 {
		t.Errorf("retention days: expected 30")
	}
}

func TestBuildRequest_BackupConfig_PatternDatabases(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "s3"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":   "true",
			"databasement.type":      "mysql",
			"databasement.schedule":  "Daily",
			"databasement.volume":    "s3",
			"databasement.databases": "prod_*",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b := req.Backups[0]
	if b.DatabaseSelectionMode != "pattern" {
		t.Errorf("selection mode: got %q, want %q", b.DatabaseSelectionMode, "pattern")
	}
	if b.DatabaseIncludePattern != "prod_*" {
		t.Errorf("pattern: got %q, want %q", b.DatabaseIncludePattern, "prod_*")
	}
}

func TestBuildRequest_BackupConfig_GFSRetention(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "s3"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":               "true",
			"databasement.type":                  "mysql",
			"databasement.schedule":              "Daily",
			"databasement.volume":                "s3",
			"databasement.retention-policy":      "gfs",
			"databasement.retention-gfs-daily":   "7",
			"databasement.retention-gfs-weekly":  "4",
			"databasement.retention-gfs-monthly": "12",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b := req.Backups[0]
	if b.RetentionPolicy != "gfs" {
		t.Errorf("retention policy: got %q, want %q", b.RetentionPolicy, "gfs")
	}
	if b.GFSKeepDaily == nil || *b.GFSKeepDaily != 7 {
		t.Errorf("gfs keep daily: expected 7, got %v", b.GFSKeepDaily)
	}
	if b.GFSKeepWeekly == nil || *b.GFSKeepWeekly != 4 {
		t.Errorf("gfs keep weekly: expected 4, got %v", b.GFSKeepWeekly)
	}
	if b.GFSKeepMonthly == nil || *b.GFSKeepMonthly != 12 {
		t.Errorf("gfs keep monthly: expected 12, got %v", b.GFSKeepMonthly)
	}
}

func TestBuildRequest_RetentionForever(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "local"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":          "true",
			"databasement.type":             "postgres",
			"databasement.schedule":         "Daily",
			"databasement.volume":           "local",
			"databasement.retention-policy": "forever",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b := req.Backups[0]
	if b.RetentionPolicy != "forever" {
		t.Errorf("retention policy: got %q, want %q", b.RetentionPolicy, "forever")
	}
	if b.RetentionDays != nil {
		t.Errorf("retention days: expected nil, got %v", b.RetentionDays)
	}
}

func TestBuildRequest_RetentionDays(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "local"}},
	}
	r := New(fc, discardLogger)
	req, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":          "true",
			"databasement.type":             "postgres",
			"databasement.schedule":         "Daily",
			"databasement.volume":           "local",
			"databasement.retention-policy": "days",
			"databasement.retention-days":   "3",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b := req.Backups[0]
	if b.RetentionPolicy != "days" {
		t.Errorf("retention policy: got %q, want %q", b.RetentionPolicy, "days")
	}
	if b.RetentionDays == nil || *b.RetentionDays != 3 {
		t.Errorf("retention days: expected 3, got %v", b.RetentionDays)
	}
}

func TestBuildRequest_RetentionDays_InvalidValue(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "local"}},
	}
	r := New(fc, discardLogger)
	_, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":          "true",
			"databasement.type":             "postgres",
			"databasement.schedule":         "Daily",
			"databasement.volume":           "local",
			"databasement.retention-policy": "days",
			"databasement.retention-days":   "notanumber",
		},
	})
	if err == nil {
		t.Fatal("expected error for invalid retention-days value")
	}
}

func TestBuildRequest_ScheduleNotFound(t *testing.T) {
	r := New(&fakeClient{}, discardLogger)
	_, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "mysql",
			"databasement.schedule": "NonExistent",
			"databasement.volume":   "s3",
		},
	})
	if err == nil {
		t.Fatal("expected error when schedule not found")
	}
}

func TestBuildRequest_VolumeNotFound(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
	}
	r := New(fc, discardLogger)
	_, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "mysql",
			"databasement.schedule": "Daily",
			"databasement.volume":   "NonExistent",
		},
	})
	if err == nil {
		t.Fatal("expected error when volume not found")
	}
}

func TestBuildRequest_ScheduleLookupError(t *testing.T) {
	fc := &fakeClient{scheduleErr: errors.New("connection refused")}
	r := New(fc, discardLogger)
	_, err := r.buildRequest(ContainerInfo{
		ID:   "abc",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "mysql",
			"databasement.schedule": "Daily",
			"databasement.volume":   "s3",
		},
	})
	if err == nil {
		t.Fatal("expected error when schedule lookup fails")
	}
}

// --- Reconcile behaviour tests ---

func TestReconcile_SkipsContainerWithoutEnableLabel(t *testing.T) {
	fc := &fakeClient{}
	r := New(fc, discardLogger)
	err := r.Reconcile(ContainerInfo{
		ID:     "abc",
		Name:   "mydb",
		Labels: map[string]string{"databasement.type": "mysql"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.createCount != 0 {
		t.Error("CreateDatabaseServer should not be called for unlabelled containers")
	}
}

func TestReconcile_CreatesServerForNewContainer(t *testing.T) {
	fc := &fakeClient{
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "s3"}},
	}
	r := New(fc, discardLogger)
	err := r.Reconcile(ContainerInfo{
		ID:   "abc123",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "mysql",
			"databasement.schedule": "Daily",
			"databasement.volume":   "s3",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.createCount != 1 {
		t.Errorf("expected CreateDatabaseServer to be called once, got %d", fc.createCount)
	}
}

func TestReconcile_UpdatesExistingServer(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "mydb", ManagedBy: "databasewatcher"},
		},
		schedules: []client.BackupSchedule{{ID: "sched-1", Name: "Daily"}},
		volumes:   []client.Volume{{ID: "vol-1", Name: "s3"}},
	}
	r := New(fc, discardLogger)
	err := r.Reconcile(ContainerInfo{
		ID:   "abc123",
		Name: "mydb",
		Labels: map[string]string{
			"databasement.enabled":  "true",
			"databasement.type":     "mysql",
			"databasement.schedule": "Daily",
			"databasement.volume":   "s3",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.createCount != 0 {
		t.Error("CreateDatabaseServer should not be called for existing server")
	}
	if fc.updateCount != 1 {
		t.Errorf("expected UpdateDatabaseServer to be called once, got %d", fc.updateCount)
	}
}

// --- Remove tests ---

func TestRemove_DeletesManagedServer(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "mydb", ManagedBy: "databasewatcher"},
		},
	}
	r := New(fc, discardLogger)
	if err := r.Remove("mydb"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.deleteCalled != 1 {
		t.Errorf("expected DeleteDatabaseServer to be called once, got %d", fc.deleteCalled)
	}
}

func TestRemove_NoopWhenServerNotFound(t *testing.T) {
	fc := &fakeClient{}
	r := New(fc, discardLogger)
	if err := r.Remove("doesnotexist"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.deleteCalled != 0 {
		t.Error("DeleteDatabaseServer should not be called when no server matches")
	}
}

// --- CleanupOrphans tests ---

func TestCleanupOrphans_RemovesStaleServers(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "running-server", ManagedBy: "databasewatcher"},
			{ID: "srv-2", Name: "stopped-server", ManagedBy: "databasewatcher"},
			{ID: "srv-3", Name: "unmanaged", ManagedBy: ""},         // not managed — must not be deleted
			{ID: "srv-4", Name: "other", ManagedBy: "k8s:pod/name"}, // different manager — must not be deleted
		},
	}
	r := New(fc, discardLogger)
	if err := r.CleanupOrphans([]string{"running-server"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Only srv-2 is orphaned: managed by databasewatcher but not in running list.
	if fc.deleteCalled != 1 {
		t.Errorf("expected 1 deletion, got %d", fc.deleteCalled)
	}
}

// --- Disable tests ---

func TestDisable_SetsBackupsEnabledFalse(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "mydb", DatabaseType: "mongodb", Host: "db", Port: 27017,
				ManagedBy: "databasewatcher", BackupsEnabled: true},
		},
	}
	r := New(fc, discardLogger)
	if err := r.Disable("mydb"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.updateCount != 1 {
		t.Errorf("expected 1 UpdateDatabaseServer call, got %d", fc.updateCount)
	}
	if fc.lastUpdateReq.BackupsEnabled {
		t.Error("expected BackupsEnabled=false in update request")
	}
}

func TestDisable_SendsStaticUsernameForMysql(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "mydb", DatabaseType: "mysql", Host: "db", Port: 3306,
				ManagedBy: "databasewatcher", BackupsEnabled: true},
		},
	}
	r := New(fc, discardLogger)
	if err := r.Disable("mydb"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.lastUpdateReq.Username != "disabled" {
		t.Errorf("expected username %q, got %q", "disabled", fc.lastUpdateReq.Username)
	}
}

func TestDisable_SendsStaticUsernameForPostgres(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "mydb", DatabaseType: "postgres", Host: "db", Port: 5432,
				ManagedBy: "databasewatcher", BackupsEnabled: true},
		},
	}
	r := New(fc, discardLogger)
	if err := r.Disable("mydb"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.lastUpdateReq.Username != "disabled" {
		t.Errorf("expected username %q, got %q", "disabled", fc.lastUpdateReq.Username)
	}
}

func TestDisable_NoopWhenAlreadyDisabled(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "mydb", ManagedBy: "databasewatcher", BackupsEnabled: false},
		},
	}
	r := New(fc, discardLogger)
	if err := r.Disable("mydb"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.updateCount != 0 {
		t.Error("UpdateDatabaseServer should not be called when already disabled")
	}
}

func TestDisable_NoopWhenServerNotFound(t *testing.T) {
	fc := &fakeClient{}
	r := New(fc, discardLogger)
	if err := r.Disable("doesnotexist"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.updateCount != 0 {
		t.Error("UpdateDatabaseServer should not be called when no server matches")
	}
}

// --- DisableOrphans tests ---

func TestDisableOrphans_DisablesStaleServers(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "running-server", ManagedBy: "databasewatcher", BackupsEnabled: true},
			{ID: "srv-2", Name: "stopped-server", ManagedBy: "databasewatcher", BackupsEnabled: true},
			{ID: "srv-3", Name: "unmanaged", ManagedBy: "", BackupsEnabled: true},         // not managed
			{ID: "srv-4", Name: "other", ManagedBy: "k8s:pod/name", BackupsEnabled: true}, // different manager
		},
	}
	r := New(fc, discardLogger)
	if err := r.DisableOrphans([]string{"running-server"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Only srv-2 is orphaned and enabled.
	if fc.updateCount != 1 {
		t.Errorf("expected 1 UpdateDatabaseServer call, got %d", fc.updateCount)
	}
	if fc.lastUpdateReq.BackupsEnabled {
		t.Error("expected BackupsEnabled=false in update request")
	}
}

func TestDisableOrphans_SkipsAlreadyDisabledServers(t *testing.T) {
	fc := &fakeClient{
		servers: []client.DatabaseServer{
			{ID: "srv-1", Name: "stopped-server", ManagedBy: "databasewatcher", BackupsEnabled: false},
		},
	}
	r := New(fc, discardLogger)
	if err := r.DisableOrphans([]string{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if fc.updateCount != 0 {
		t.Error("UpdateDatabaseServer should not be called for already-disabled servers")
	}
}
