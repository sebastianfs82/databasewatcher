package reconciler

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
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
	// usernames caches the username label per server name so that Disable and
	// DisableOrphans can include it in the update request without needing the
	// API to return it (the API response omits the credential fields).
	usernames       map[string]string
	credentialsFile string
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
// credentialsFile is the path to a JSON file used to persist the username cache
// across restarts; pass an empty string to disable persistence.
func New(c ClientAPI, logger *slog.Logger, credentialsFile string) *Reconciler {
	r := &Reconciler{
		client:          c,
		logger:          logger,
		usernames:       make(map[string]string),
		credentialsFile: credentialsFile,
	}
	r.loadCredentials()
	return r
}

// loadCredentials reads the persisted username cache from disk.
func (r *Reconciler) loadCredentials() {
	if r.credentialsFile == "" {
		return
	}
	data, err := os.ReadFile(r.credentialsFile)
	if err != nil {
		if !os.IsNotExist(err) {
			r.logger.Warn("could not read credentials file", "path", r.credentialsFile, "error", err)
		}
		return
	}
	if err := json.Unmarshal(data, &r.usernames); err != nil {
		r.logger.Warn("could not parse credentials file", "path", r.credentialsFile, "error", err)
	}
}

// saveCredentials writes the username cache to disk atomically.
func (r *Reconciler) saveCredentials() {
	if r.credentialsFile == "" {
		return
	}
	data, err := json.Marshal(r.usernames)
	if err != nil {
		r.logger.Warn("could not marshal credentials", "error", err)
		return
	}
	// Write to a temp file then rename for atomic replacement.
	dir := filepath.Dir(r.credentialsFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.logger.Warn("could not create credentials directory", "path", dir, "error", err)
		return
	}
	tmp := r.credentialsFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		r.logger.Warn("could not write credentials file", "path", tmp, "error", err)
		return
	}
	if err := os.Rename(tmp, r.credentialsFile); err != nil {
		r.logger.Warn("could not rename credentials file", "error", err)
	}
}

// CacheCredentials stores the username from the container's labels so that
// Disable and DisableOrphans can include it in update requests even after a
// watcher restart or when the container is no longer running. It is safe to
// call for any container regardless of whether databasement.enabled is set.
func (r *Reconciler) CacheCredentials(c ContainerInfo) {
	name := c.Labels[labelPrefix+"name"]
	if name == "" {
		name = c.Name
	}
	if username := c.Labels[labelPrefix+"username"]; username != "" {
		if r.usernames[name] != username {
			r.usernames[name] = username
			r.saveCredentials()
		}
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

	// Cache the username so Disable/DisableOrphans can include it in update
	// requests (the API response does not return credential fields).
	if r.usernames[req.Name] != req.Username {
		r.usernames[req.Name] = req.Username
		r.saveCredentials()
	}

	existing, err := r.client.FindDatabaseServerByManagedByAndName(managedByValue, req.Name)
	if err != nil {
		return fmt.Errorf("look up existing server for container %q: %w", container.Name, err)
	}

	if existing != nil {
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

	// The API response does not include credentials; look them up in the cache
	// populated the last time this server was reconciled from container labels.
	username := r.usernames[serverName]
	if username == "" && needsUsername(existing.DatabaseType) {
		r.logger.Warn("cannot disable server: username not in cache (watcher restarted while container was stopped)",
			"server_name", serverName,
			"database_type", existing.DatabaseType,
		)
		return nil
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

		username := r.usernames[srv.Name]
		if username == "" && needsUsername(srv.DatabaseType) {
			r.logger.Warn("cannot disable orphaned server: username not in cache (watcher restarted while container was stopped)",
				"server_name", srv.Name,
				"database_type", srv.DatabaseType,
			)
			continue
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

	// Backup configuration is required — both schedule and volume must be set.
	scheduleName := labels[labelPrefix+"schedule"]
	if scheduleName == "" {
		return nil, fmt.Errorf("label %sschedule is required", labelPrefix)
	}
	volumeName := labels[labelPrefix+"volume"]
	if volumeName == "" {
		return nil, fmt.Errorf("label %svolume is required", labelPrefix)
	}

	schedule, err := r.client.FindBackupScheduleByName(scheduleName)
	if err != nil {
		return nil, fmt.Errorf("look up schedule %q: %w", scheduleName, err)
	}
	if schedule == nil {
		return nil, fmt.Errorf("backup schedule %q not found in Databasement", scheduleName)
	}

	volume, err := r.client.FindVolumeByName(volumeName)
	if err != nil {
		return nil, fmt.Errorf("look up volume %q: %w", volumeName, err)
	}
	if volume == nil {
		return nil, fmt.Errorf("storage volume %q not found in Databasement", volumeName)
	}

	backup := client.Backup{
		BackupScheduleID: schedule.ID,
		VolumeID:         volume.ID,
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

	if gd := labels[labelPrefix+"retention-gfs-keep-daily"]; gd != "" {
		v, err := strconv.Atoi(gd)
		if err != nil {
			return nil, fmt.Errorf("invalid %sretention-gfs-keep-daily value %q: %w", labelPrefix, gd, err)
		}
		backup.GFSKeepDaily = &v
	}

	if gw := labels[labelPrefix+"retention-gfs-keep-weekly"]; gw != "" {
		v, err := strconv.Atoi(gw)
		if err != nil {
			return nil, fmt.Errorf("invalid %sretention-gfs-keep-weekly value %q: %w", labelPrefix, gw, err)
		}
		backup.GFSKeepWeekly = &v
	}

	if gm := labels[labelPrefix+"retention-gfs-keep-monthly"]; gm != "" {
		v, err := strconv.Atoi(gm)
		if err != nil {
			return nil, fmt.Errorf("invalid %sretention-gfs-keep-monthly value %q: %w", labelPrefix, gm, err)
		}
		backup.GFSKeepMonthly = &v
	}

	// Database selection — only applicable to mysql/postgres/mongodb
	dbs := labels[labelPrefix+"databases"]
	switch {
	case dbs == "" || dbs == "all":
		backup.DatabaseSelectionMode = "all"
	case strings.Contains(dbs, "*") || strings.Contains(dbs, "?"):
		backup.DatabaseSelectionMode = "pattern"
		backup.DatabaseIncludePattern = dbs
	default:
		backup.DatabaseSelectionMode = "selected"
		parts := strings.Split(dbs, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		backup.DatabaseNames = parts
	}

	req.Backups = []client.Backup{backup}

	return req, nil
}

// needsUsername reports whether the Databasement API requires a non-empty
// username field for the given database type (mysql and postgres only).
func needsUsername(dbType string) bool {
	return dbType == "mysql" || dbType == "postgres"
}
