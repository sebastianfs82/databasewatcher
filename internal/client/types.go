package client

import "time"

// DatabaseServer represents a Databasement database server resource.
type DatabaseServer struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Host           string    `json:"host"`
	Port           int       `json:"port"`
	DatabaseType   string    `json:"database_type"`
	Description    string    `json:"description,omitempty"`
	BackupsEnabled bool      `json:"backups_enabled"`
	ManagedBy      string    `json:"managed_by,omitempty"`
	Backups        []Backup  `json:"backups,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Backup represents a single backup configuration attached to a database server.
type Backup struct {
	ID                     string   `json:"id,omitempty"`
	VolumeID               string   `json:"volume_id"`
	Path                   string   `json:"path,omitempty"`
	BackupScheduleID       string   `json:"backup_schedule_id"`
	RetentionPolicy        string   `json:"retention_policy"`
	RetentionDays          *int     `json:"retention_days,omitempty"`
	GFSKeepDaily           *int     `json:"gfs_keep_daily,omitempty"`
	GFSKeepWeekly          *int     `json:"gfs_keep_weekly,omitempty"`
	GFSKeepMonthly         *int     `json:"gfs_keep_monthly,omitempty"`
	DatabaseSelectionMode  string   `json:"database_selection_mode,omitempty"`
	DatabaseNames          []string `json:"database_names,omitempty"`
	DatabaseIncludePattern string   `json:"database_include_pattern,omitempty"`
}

// SaveDatabaseServerRequest is used for both create and update operations.
type SaveDatabaseServerRequest struct {
	Name           string   `json:"name"`
	DatabaseType   string   `json:"database_type"`
	Host           string   `json:"host,omitempty"`
	Port           int      `json:"port,omitempty"`
	Username       string   `json:"username,omitempty"`
	Password       string   `json:"password,omitempty"`
	Description    string   `json:"description,omitempty"`
	DumpFlags      string   `json:"dump_flags,omitempty"`
	BackupsEnabled bool     `json:"backups_enabled"`
	ManagedBy      string   `json:"managed_by,omitempty"`
	Backups        []Backup `json:"backups,omitempty"`
}

// BackupSchedule represents a Databasement backup schedule.
type BackupSchedule struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Expression string    `json:"expression"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Volume represents a Databasement storage volume.
type Volume struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// paginatedResponse is the standard Laravel pagination envelope.
type paginatedResponse[T any] struct {
	Data []T `json:"data"`
	Meta struct {
		CurrentPage int `json:"current_page"`
		LastPage    int `json:"last_page"`
		PerPage     int `json:"per_page"`
		Total       int `json:"total"`
	} `json:"meta"`
}

// dataWrapper is used for single-resource responses.
type dataWrapper[T any] struct {
	Data T `json:"data"`
}
