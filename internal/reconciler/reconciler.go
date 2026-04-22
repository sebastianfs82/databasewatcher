package reconciler

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/sebastianfs82/databasewatcher/internal/client"
)

const labelPrefix = "databasement."
const managedByPrefix = "docker:"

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
	FindDatabaseServerByManagedBy(managedBy string) (*client.DatabaseServer, error)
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

// New creates a Reconciler using the provided Databasement client.
func New(c ClientAPI, logger *slog.Logger) *Reconciler {
	return &Reconciler{client: c, logger: logger}
}

// Reconcile creates or updates a Databasement database server for the given
// container if it carries the databasement.enable=true label.
func (r *Reconciler) Reconcile(container ContainerInfo) error {
	if container.Labels[labelPrefix+"enable"] != "true" {
		return nil
	}

	managedBy := managedByPrefix + container.ID

	req, err := r.buildRequest(container)
	if err != nil {
		return fmt.Errorf("build request for container %q: %w", container.Name, err)
	}
	req.ManagedBy = managedBy

	existing, err := r.client.FindDatabaseServerByManagedBy(managedBy)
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

// Disable sets BackupsEnabled to false on the Databasement database server owned
// by the given container ID. If no such server exists or backups are already
// disabled, the call is a no-op.
func (r *Reconciler) Disable(containerID string) error {
	managedBy := managedByPrefix + containerID
	existing, err := r.client.FindDatabaseServerByManagedBy(managedBy)
	if err != nil {
		return fmt.Errorf("look up server for container %s: %w", shortID(containerID), err)
	}
	if existing == nil || !existing.BackupsEnabled {
		return nil
	}

	r.logger.Info("disabling database server",
		"container_id", shortID(containerID),
		"server_id", existing.ID,
		"server_name", existing.Name,
	)
	req := client.SaveDatabaseServerRequest{
		Name:           existing.Name,
		DatabaseType:   existing.DatabaseType,
		Host:           existing.Host,
		Port:           existing.Port,
		Description:    existing.Description,
		BackupsEnabled: false,
		ManagedBy:      existing.ManagedBy,
		Backups:        existing.Backups,
	}
	_, err = r.client.UpdateDatabaseServer(existing.ID, req)
	return err
}

// Remove deletes the Databasement database server owned by the given container ID.
// If no such server exists the call is a no-op.
func (r *Reconciler) Remove(containerID string) error {
	managedBy := managedByPrefix + containerID
	existing, err := r.client.FindDatabaseServerByManagedBy(managedBy)
	if err != nil {
		return fmt.Errorf("look up server for container %s: %w", shortID(containerID), err)
	}
	if existing == nil {
		return nil
	}

	r.logger.Info("deleting database server",
		"container_id", shortID(containerID),
		"server_id", existing.ID,
		"server_name", existing.Name,
	)
	return r.client.DeleteDatabaseServer(existing.ID)
}

// CleanupOrphans deletes managed database servers whose container IDs are not
// present in runningContainerIDs. This is called once on startup to remove
// servers left over from containers that stopped while the watcher was offline.
func (r *Reconciler) CleanupOrphans(runningContainerIDs []string) error {
	running := make(map[string]struct{}, len(runningContainerIDs))
	for _, id := range runningContainerIDs {
		running[id] = struct{}{}
	}

	servers, err := r.client.ListDatabaseServers()
	if err != nil {
		return fmt.Errorf("list database servers: %w", err)
	}

	for _, srv := range servers {
		if !strings.HasPrefix(srv.ManagedBy, managedByPrefix) {
			continue
		}
		containerID := strings.TrimPrefix(srv.ManagedBy, managedByPrefix)
		if _, ok := running[containerID]; ok {
			continue
		}

		r.logger.Info("removing orphaned database server",
			"server_id", srv.ID,
			"server_name", srv.Name,
			"container_id", shortID(containerID),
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
// container IDs are not present in runningContainerIDs. This is called on startup
// and during periodic reconciliation when deleteOnStop is false.
func (r *Reconciler) DisableOrphans(runningContainerIDs []string) error {
	running := make(map[string]struct{}, len(runningContainerIDs))
	for _, id := range runningContainerIDs {
		running[id] = struct{}{}
	}

	servers, err := r.client.ListDatabaseServers()
	if err != nil {
		return fmt.Errorf("list database servers: %w", err)
	}

	for _, srv := range servers {
		if !strings.HasPrefix(srv.ManagedBy, managedByPrefix) {
			continue
		}
		containerID := strings.TrimPrefix(srv.ManagedBy, managedByPrefix)
		if _, ok := running[containerID]; ok {
			continue
		}
		if !srv.BackupsEnabled {
			continue // already disabled
		}

		r.logger.Info("disabling orphaned database server",
			"server_id", srv.ID,
			"server_name", srv.Name,
			"container_id", shortID(containerID),
		)
		req := client.SaveDatabaseServerRequest{
			Name:           srv.Name,
			DatabaseType:   srv.DatabaseType,
			Host:           srv.Host,
			Port:           srv.Port,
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

	description := labels[labelPrefix+"description"]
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

	if rp := labels[labelPrefix+"retention"]; rp != "" {
		backup.RetentionPolicy = rp
	}

	if rd := labels[labelPrefix+"retention-days"]; rd != "" {
		days, err := strconv.Atoi(rd)
		if err != nil {
			return nil, fmt.Errorf("invalid %sretention-days value %q: %w", labelPrefix, rd, err)
		}
		backup.RetentionDays = &days
	}

	if gd := labels[labelPrefix+"gfs-keep-daily"]; gd != "" {
		v, err := strconv.Atoi(gd)
		if err != nil {
			return nil, fmt.Errorf("invalid %sgfs-keep-daily value %q: %w", labelPrefix, gd, err)
		}
		backup.GFSKeepDaily = &v
	}

	if gw := labels[labelPrefix+"gfs-keep-weekly"]; gw != "" {
		v, err := strconv.Atoi(gw)
		if err != nil {
			return nil, fmt.Errorf("invalid %sgfs-keep-weekly value %q: %w", labelPrefix, gw, err)
		}
		backup.GFSKeepWeekly = &v
	}

	if gm := labels[labelPrefix+"gfs-keep-monthly"]; gm != "" {
		v, err := strconv.Atoi(gm)
		if err != nil {
			return nil, fmt.Errorf("invalid %sgfs-keep-monthly value %q: %w", labelPrefix, gm, err)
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

// shortID returns the first 12 characters of a container ID for log output.
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
