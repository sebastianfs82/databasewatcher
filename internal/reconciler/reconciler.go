package reconciler

import (
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/sebastianfs82/databasewatcher/internal/client"
)

const labelPrefix = "databasement."
const managedByValue = "databasewatcher"

// defaultPorts maps database type strings to their conventional ports.
var defaultPorts = map[string]int{
	"mysql":    3306,
	"postgres": 5432,
	"mongodb":  27017,
	"redis":    6379,
	"sqlite":   0,
	"mssql":    1433,
	"firebird": 3050,
}

// ContainerInfo carries the relevant data extracted from a Docker container.
type ContainerInfo struct {
	// ID is the full 64-character Docker container ID.
	ID string
	// Name is the container name without the leading slash.
	Name string
	// Labels are the Docker labels set on the container.
	Labels map[string]string
}

// ClientAPI is the subset of the Databasement API used by the Reconciler.
// *client.Client satisfies this interface.
type ClientAPI interface {
	FindDatabaseServerByManagedByAndName(managedBy, name string) (*client.DatabaseServer, error)
	CreateDatabaseServer(req client.SaveDatabaseServerRequest) (*client.DatabaseServer, error)
	UpdateDatabaseServer(id string, req client.SaveDatabaseServerRequest) (*client.DatabaseServer, error)
	DeleteDatabaseServer(id string) error
	ListDatabaseServers() ([]client.DatabaseServer, error)
	FindBackupScheduleByName(name string) (*client.BackupSchedule, error)
	FindVolumeByName(name string) (*client.Volume, error)
}

// Reconciler syncs Docker container labels with Databasement database servers.
type Reconciler struct {
	client ClientAPI
	logger *slog.Logger
}

// ServerName returns the Databasement server name for a container: the value of
// the databasement.name label if set, otherwise the container name.
func ServerName(c ContainerInfo) string {
	if n := c.Labels[labelPrefix+"name"]; n != "" {
		return n
	}
	return c.Name
}

// New creates a Reconciler using the provided Databasement client.
func New(c ClientAPI, logger *slog.Logger) *Reconciler {
	return &Reconciler{
		client: c,
		logger: logger,
	}
}

// Reconcile creates or updates a Databasement database server for the given
// container if it carries the databasement.enabled=true label.
func (r *Reconciler) Reconcile(container ContainerInfo) error {
	if container.Labels[labelPrefix+"enabled"] != "true" {
		return nil
	}

	req, err := r.buildRequest(container)
	if err != nil {
		return fmt.Errorf("build request for container %q: %w", container.Name, err)
	}
	req.ManagedBy = managedByValue

	existing, err := r.client.FindDatabaseServerByManagedByAndName(managedByValue, req.Name)
	if err != nil {
		return fmt.Errorf("look up existing server for container %q: %w", container.Name, err)
	}

	if existing != nil {
		// Databasement replaces the backup configurations of a server with the
		// ones in the request and deletes any whose id is not sent. Carry the
		// existing id over so the configuration (and the retention of its
		// snapshots) survives every reconcile.
		if len(existing.Backups) > 0 && len(req.Backups) > 0 {
			req.Backups[0].ID = existing.Backups[0].ID
		}
		r.logger.Info("updating database server",
			"container", container.Name,
			"server_id", existing.ID,
		)
		_, err = r.client.UpdateDatabaseServer(existing.ID, *req)
		if err != nil {
			return fmt.Errorf("update server %s: %w", existing.ID, err)
		}
	} else {
		r.logger.Info("creating database server",
			"container", container.Name,
			"type", req.DatabaseType,
			"host", req.Host,
		)
		_, err = r.client.CreateDatabaseServer(*req)
		if err != nil {
			return fmt.Errorf("create server for container %q: %w", container.Name, err)
		}
	}

	return nil
}

// Disable sets BackupsEnabled to false on the Databasement database server with
// the given name. If no such server exists or backups are already disabled, the
// call is a no-op.
func (r *Reconciler) Disable(serverName string) error {
	existing, err := r.client.FindDatabaseServerByManagedByAndName(managedByValue, serverName)
	if err != nil {
		return fmt.Errorf("look up server %q: %w", serverName, err)
	}
	if existing == nil || !existing.BackupsEnabled {
		return nil
	}

	username := ""
	if needsUsername(existing.DatabaseType) {
		username = "disabled"
	}

	r.logger.Info("disabling database server",
		"server_name", serverName,
		"server_id", existing.ID,
	)
	req := client.SaveDatabaseServerRequest{
		Name:           existing.Name,
		DatabaseType:   existing.DatabaseType,
		Host:           existing.Host,
		Port:           existing.Port,
		Username:       username,
		Description:    existing.Description,
		BackupsEnabled: false,
		ManagedBy:      existing.ManagedBy,
		Backups:        existing.Backups,
	}
	_, err = r.client.UpdateDatabaseServer(existing.ID, req)
	return err
}

// Remove deletes the Databasement database server with the given name.
// If no such server exists the call is a no-op.
func (r *Reconciler) Remove(serverName string) error {
	existing, err := r.client.FindDatabaseServerByManagedByAndName(managedByValue, serverName)
	if err != nil {
		return fmt.Errorf("look up server %q: %w", serverName, err)
	}
	if existing == nil {
		return nil
	}

	r.logger.Info("deleting database server",
		"server_name", serverName,
		"server_id", existing.ID,
	)
	return r.client.DeleteDatabaseServer(existing.ID)
}

// CleanupOrphans deletes managed database servers whose name is not present in
// runningServerNames. Called on startup (and periodically) to remove servers
// left over from containers that stopped while the watcher was offline.
func (r *Reconciler) CleanupOrphans(runningServerNames []string) error {
	running := make(map[string]struct{}, len(runningServerNames))
	for _, name := range runningServerNames {
		running[name] = struct{}{}
	}

	servers, err := r.client.ListDatabaseServers()
	if err != nil {
		return fmt.Errorf("list database servers: %w", err)
	}

	for _, srv := range servers {
		if srv.ManagedBy != managedByValue {
			continue
		}
		if _, ok := running[srv.Name]; ok {
			continue
		}

		r.logger.Info("removing orphaned database server",
			"server_id", srv.ID,
			"server_name", srv.Name,
		)
		if err := r.client.DeleteDatabaseServer(srv.ID); err != nil {
			r.logger.Error("failed to delete orphaned server",
				"server_id", srv.ID,
				"error", err,
			)
		}
	}
	return nil
}

// DisableOrphans sets BackupsEnabled to false on managed database servers whose
// name is not present in runningServerNames. Called on startup and during
// periodic reconciliation when deleteOnStop is false.
func (r *Reconciler) DisableOrphans(runningServerNames []string) error {
	running := make(map[string]struct{}, len(runningServerNames))
	for _, name := range runningServerNames {
		running[name] = struct{}{}
	}

	servers, err := r.client.ListDatabaseServers()
	if err != nil {
		return fmt.Errorf("list database servers: %w", err)
	}

	for _, srv := range servers {
		if srv.ManagedBy != managedByValue {
			continue
		}
		if _, ok := running[srv.Name]; ok {
			continue
		}
		if !srv.BackupsEnabled {
			continue // already disabled
		}

		username := ""
		if needsUsername(srv.DatabaseType) {
			username = "disabled"
		}

		r.logger.Info("disabling orphaned database server",
			"server_id", srv.ID,
			"server_name", srv.Name,
		)
		req := client.SaveDatabaseServerRequest{
			Name:           srv.Name,
			DatabaseType:   srv.DatabaseType,
			Host:           srv.Host,
			Port:           srv.Port,
			Username:       username,
			Description:    srv.Description,
			BackupsEnabled: false,
			ManagedBy:      srv.ManagedBy,
			Backups:        srv.Backups,
		}
		if _, err := r.client.UpdateDatabaseServer(srv.ID, req); err != nil {
			r.logger.Error("failed to disable orphaned server",
				"server_id", srv.ID,
				"error", err,
			)
		}
	}
	return nil
}

// buildRequest translates a container's labels into a SaveDatabaseServerRequest.
func (r *Reconciler) buildRequest(container ContainerInfo) (*client.SaveDatabaseServerRequest, error) {
	labels := container.Labels

	dbType := labels[labelPrefix+"type"]
	if dbType == "" {
		return nil, fmt.Errorf("label %stype is required", labelPrefix)
	}
	if _, ok := defaultPorts[dbType]; !ok {
		return nil, fmt.Errorf("unsupported %stype value %q", labelPrefix, dbType)
	}
	if err := validateTypeLabels(dbType, labels); err != nil {
		return nil, err
	}

	name := labels[labelPrefix+"name"]
	if name == "" {
		name = container.Name
	}

	host := labels[labelPrefix+"host"]
	if host == "" {
		// Default: container is reachable by its name within the Docker network.
		host = container.Name
	}

	port := defaultPorts[dbType]
	if p := labels[labelPrefix+"port"]; p != "" {
		parsed, err := strconv.Atoi(p)
		if err != nil {
			return nil, fmt.Errorf("invalid %sport value %q: %w", labelPrefix, p, err)
		}
		port = parsed
	}

	username := labels[labelPrefix+"username"]

	password := labels[labelPrefix+"password"]

	const defaultDescription = "Managed by databasewatcher. Do not touch, changes will be overwritten!"
	description := labels[labelPrefix+"description"]
	if description == "" {
		description = defaultDescription
	}
	dumpFlags := labels[labelPrefix+"dump-flags"]

	req := &client.SaveDatabaseServerRequest{
		Name:           name,
		DatabaseType:   dbType,
		Host:           host,
		Port:           port,
		Username:       username,
		Password:       password,
		Description:    description,
		DumpFlags:      dumpFlags,
		BackupsEnabled: true,
	}

	if err := applyTypeOptions(req, labels); err != nil {
		return nil, err
	}

	// Backup configuration is required — both schedule and volume must be set.
	scheduleName := labels[labelPrefix+"schedule"]
	if scheduleName == "" {
		return nil, fmt.Errorf("label %sschedule is required", labelPrefix)
	}
	volumeNames := splitList(labels[labelPrefix+"volume"])
	if len(volumeNames) == 0 {
		return nil, fmt.Errorf("label %svolume is required", labelPrefix)
	}

	schedule, err := r.client.FindBackupScheduleByName(scheduleName)
	if err != nil {
		return nil, fmt.Errorf("look up schedule %q: %w", scheduleName, err)
	}
	if schedule == nil {
		return nil, fmt.Errorf("backup schedule %q not found in Databasement", scheduleName)
	}

	volumeIDs := make([]string, 0, len(volumeNames))
	for _, volumeName := range volumeNames {
		volume, err := r.client.FindVolumeByName(volumeName)
		if err != nil {
			return nil, fmt.Errorf("look up volume %q: %w", volumeName, err)
		}
		if volume == nil {
			return nil, fmt.Errorf("storage volume %q not found in Databasement", volumeName)
		}
		volumeIDs = append(volumeIDs, volume.ID)
	}

	backup := client.Backup{
		BackupScheduleID: schedule.ID,
		VolumeIDs:        volumeIDs,
		RetentionPolicy:  "forever", // safe default; can be overridden via label
	}

	if p := labels[labelPrefix+"path"]; p != "" {
		backup.Path = p
	}

	if rp := labels[labelPrefix+"retention-policy"]; rp != "" {
		backup.RetentionPolicy = rp
	}

	if rd := labels[labelPrefix+"retention-days"]; rd != "" {
		days, err := strconv.Atoi(rd)
		if err != nil {
			return nil, fmt.Errorf("invalid %sretention-days value %q: %w", labelPrefix, rd, err)
		}
		backup.RetentionDays = &days
	}

	if gd := labels[labelPrefix+"retention-gfs-daily"]; gd != "" {
		v, err := strconv.Atoi(gd)
		if err != nil {
			return nil, fmt.Errorf("invalid %sretention-gfs-daily value %q: %w", labelPrefix, gd, err)
		}
		backup.GFSKeepDaily = &v
	}

	if gw := labels[labelPrefix+"retention-gfs-weekly"]; gw != "" {
		v, err := strconv.Atoi(gw)
		if err != nil {
			return nil, fmt.Errorf("invalid %sretention-gfs-weekly value %q: %w", labelPrefix, gw, err)
		}
		backup.GFSKeepWeekly = &v
	}

	if gm := labels[labelPrefix+"retention-gfs-monthly"]; gm != "" {
		v, err := strconv.Atoi(gm)
		if err != nil {
			return nil, fmt.Errorf("invalid %sretention-gfs-monthly value %q: %w", labelPrefix, gm, err)
		}
		backup.GFSKeepMonthly = &v
	}

	if err := applyDatabaseSelection(&backup, dbType, labels[labelPrefix+"databases"]); err != nil {
		return nil, err
	}

	if tables := splitList(labels[labelPrefix+"excluded-tables"]); len(tables) > 0 {
		for _, t := range tables {
			if !tableNamePattern.MatchString(t) {
				return nil, fmt.Errorf("invalid table name %q in %sexcluded-tables: only letters, digits, _ and $ are allowed", t, labelPrefix)
			}
		}
		backup.ExcludedTables = tables
	}

	req.Backups = []client.Backup{backup}

	return req, nil
}

// typeOnlyLabels lists labels that are only valid for some database types.
var typeOnlyLabels = map[string][]string{
	"dump-format":         {"postgres"},
	"dump-privileges":     {"postgres"},
	"connection-database": {"postgres"},
	"auth-source":         {"mongodb"},
	"excluded-tables":     {"mysql", "postgres"},
}

// tableNamePattern mirrors Databasement's rule for excluded table names.
var tableNamePattern = regexp.MustCompile(`^[A-Za-z0-9_$]{1,64}$`)

// validateTypeLabels rejects type-specific labels set on a container of
// another type, so a misplaced label is reported clearly instead of being
// silently ignored or rejected by the API.
func validateTypeLabels(dbType string, labels map[string]string) error {
	for label, types := range typeOnlyLabels {
		if labels[labelPrefix+label] == "" {
			continue
		}
		if !slices.Contains(types, dbType) {
			return fmt.Errorf("label %s%s is only supported for type %s, not %q",
				labelPrefix, label, strings.Join(types, "/"), dbType)
		}
	}
	return nil
}

// applyTypeOptions sets the per-type connection and dump options. For the
// types they belong to they are always sent, so that removing a label also
// clears the value stored in Databasement.
func applyTypeOptions(req *client.SaveDatabaseServerRequest, labels map[string]string) error {
	switch req.DatabaseType {
	case "postgres":
		format := labels[labelPrefix+"dump-format"]
		if format == "" {
			format = "plain"
		}
		if format != "plain" && format != "custom" {
			return fmt.Errorf("invalid %sdump-format value %q: must be plain or custom", labelPrefix, format)
		}
		req.DumpFormat = &format

		privileges := false
		if v := labels[labelPrefix+"dump-privileges"]; v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("invalid %sdump-privileges value %q: %w", labelPrefix, v, err)
			}
			privileges = b
		}
		req.DumpPrivileges = &privileges

		connDB := strings.TrimSpace(labels[labelPrefix+"connection-database"])
		req.ConnectionDatabase = &connDB
	case "mongodb":
		authSource := labels[labelPrefix+"auth-source"]
		req.AuthSource = &authSource
	}
	return nil
}

// applyDatabaseSelection fills the database selection fields of a backup from
// the databasement.databases label.
func applyDatabaseSelection(backup *client.Backup, dbType, dbs string) error {
	switch {
	case identifiesDatabasesByPath(dbType):
		// SQLite and Firebird back up database files: the label is a
		// comma-separated list of paths and is required.
		paths := splitList(dbs)
		if len(paths) == 0 || dbs == "all" {
			return fmt.Errorf("label %sdatabases is required for type %s: set it to the database file path(s)", labelPrefix, dbType)
		}
		backup.DatabaseNames = paths
	case dbType == "redis":
		// Redis backs up the whole instance; no selection fields are sent.
		if dbs != "" && dbs != "all" {
			return fmt.Errorf("label %sdatabases is not supported for type redis", labelPrefix)
		}
	case dbs == "" || dbs == "all":
		backup.DatabaseSelectionMode = "all"
	case strings.Contains(dbs, "*") || strings.Contains(dbs, "?"):
		backup.DatabaseSelectionMode = "pattern"
		backup.DatabaseIncludePattern = dbs
	default:
		backup.DatabaseSelectionMode = "selected"
		backup.DatabaseNames = splitList(dbs)
	}
	return nil
}

// identifiesDatabasesByPath reports whether the database type selects its
// databases by file path rather than by name.
func identifiesDatabasesByPath(dbType string) bool {
	return dbType == "sqlite" || dbType == "firebird"
}

// splitList splits a comma-separated label value, trimming whitespace and
// dropping empty entries.
func splitList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// needsUsername reports whether the Databasement API requires a non-empty
// username field for the given database type (every type with a network
// connection except mongodb and redis).
func needsUsername(dbType string) bool {
	switch dbType {
	case "mysql", "postgres", "mssql", "firebird":
		return true
	}
	return false
}
