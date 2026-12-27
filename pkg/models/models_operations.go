package models

// BackupSpec maps to CUE #BackupConfig — backup configuration.
type BackupSpec struct {
	// Enabled activates backups (default true via CUE).
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Engine: "kopia".
	Engine string `yaml:"engine,omitempty" json:"engine,omitempty"`
	// Backend is a legacy alias for Engine. Only "kopia" is valid.
	Backend string `yaml:"backend,omitempty" json:"backend,omitempty"`
	// Schedule in cron format (default derived from compute tier).
	Schedule string `yaml:"schedule,omitempty" json:"schedule,omitempty"`
	// DataClasses lists state classes covered by the backup policy.
	DataClasses []string `yaml:"dataClasses,omitempty" json:"dataClasses,omitempty"`
	// Resilience defines recovery layers around the primary Kopia repository.
	Resilience *BackupResilienceSpec `yaml:"resilience,omitempty" json:"resilience,omitempty"`
	// Retention defines how many backups to keep.
	Retention *BackupRetentionSpec `yaml:"retention,omitempty" json:"retention,omitempty"`
	// Destinations lists backup targets.
	Destinations []BackupDestinationSpec `yaml:"destinations,omitempty" json:"destinations,omitempty"`
	// Paths to include in backups.
	Paths []string `yaml:"paths,omitempty" json:"paths,omitempty"`
	// Excludes lists patterns to exclude from backups.
	Excludes []string `yaml:"excludes,omitempty" json:"excludes,omitempty"`
}

// BackupResilienceSpec defines recovery layers around the primary backup.
type BackupResilienceSpec struct {
	SingleServer      *SingleServerBackupSafetySpec  `yaml:"singleServer,omitempty" json:"singleServer,omitempty"`
	MultiServer       *MultiServerBackupSafetySpec   `yaml:"multiServer,omitempty" json:"multiServer,omitempty"`
	EmergencyExport   *BackupEmergencyExportSpec     `yaml:"emergencyExport,omitempty" json:"emergencyExport,omitempty"`
	ManagedServerless *ManagedServerlessRecoverySpec `yaml:"managedServerless,omitempty" json:"managedServerless,omitempty"`
}

// SingleServerBackupSafetySpec captures safer one-node defaults.
type SingleServerBackupSafetySpec struct {
	Enabled                  *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	MinimumRecoveryCopies    int    `yaml:"minimumRecoveryCopies,omitempty" json:"minimumRecoveryCopies,omitempty"`
	RequireLocalRepo         *bool  `yaml:"requireLocalRepo,omitempty" json:"requireLocalRepo,omitempty"`
	RequireEmergencyExport   *bool  `yaml:"requireEmergencyExport,omitempty" json:"requireEmergencyExport,omitempty"`
	RequireRestoreDrill      *bool  `yaml:"requireRestoreDrill,omitempty" json:"requireRestoreDrill,omitempty"`
	RequireOffHostCopy       *bool  `yaml:"requireOffHostCopy,omitempty" json:"requireOffHostCopy,omitempty"`
	RecommendOffsite         *bool  `yaml:"recommendOffsite,omitempty" json:"recommendOffsite,omitempty"`
	RecommendImmutableCopy   *bool  `yaml:"recommendImmutableCopy,omitempty" json:"recommendImmutableCopy,omitempty"`
	KopiaIndependentFallback string `yaml:"kopiaIndependentFallback,omitempty" json:"kopiaIndependentFallback,omitempty"`
}

// MultiServerBackupSafetySpec captures HA/fleet backup release-readiness.
type MultiServerBackupSafetySpec struct {
	Enabled                      *bool                             `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Topology                     string                            `yaml:"topology,omitempty" json:"topology,omitempty"`
	MinServers                   int                               `yaml:"minServers,omitempty" json:"minServers,omitempty"`
	MinManagers                  int                               `yaml:"minManagers,omitempty" json:"minManagers,omitempty"`
	QuorumSize                   int                               `yaml:"quorumSize,omitempty" json:"quorumSize,omitempty"`
	ToleratedManagerFailures     int                               `yaml:"toleratedManagerFailures,omitempty" json:"toleratedManagerFailures,omitempty"`
	CapacityHeadroomNodes        int                               `yaml:"capacityHeadroomNodes,omitempty" json:"capacityHeadroomNodes,omitempty"`
	ReleaseReadyHA               *bool                             `yaml:"releaseReadyHA,omitempty" json:"releaseReadyHA,omitempty"`
	CoordinationMode             string                            `yaml:"coordinationMode,omitempty" json:"coordinationMode,omitempty"`
	RequireOffsiteRepo           *bool                             `yaml:"requireOffsiteRepo,omitempty" json:"requireOffsiteRepo,omitempty"`
	RequireEmergencyExport       *bool                             `yaml:"requireEmergencyExport,omitempty" json:"requireEmergencyExport,omitempty"`
	RequireRestoreDrill          *bool                             `yaml:"requireRestoreDrill,omitempty" json:"requireRestoreDrill,omitempty"`
	RequireSharedVolumeInventory *bool                             `yaml:"requireSharedVolumeInventory,omitempty" json:"requireSharedVolumeInventory,omitempty"`
	RequirePlacementSpread       *bool                             `yaml:"requirePlacementSpread,omitempty" json:"requirePlacementSpread,omitempty"`
	RequireManagedServerlessPlan *bool                             `yaml:"requireManagedServerlessPlan,omitempty" json:"requireManagedServerlessPlan,omitempty"`
	Media                        *MultiServerBackupMediaSpec       `yaml:"media,omitempty" json:"media,omitempty"`
	Performance                  *MultiServerBackupPerformanceSpec `yaml:"performance,omitempty" json:"performance,omitempty"`
}

// MultiServerBackupMediaSpec captures clustered backup media policy.
type MultiServerBackupMediaSpec struct {
	DocumentsMode           string `yaml:"documentsMode,omitempty" json:"documentsMode,omitempty"`
	PhotosMode              string `yaml:"photosMode,omitempty" json:"photosMode,omitempty"`
	LargeMediaMode          string `yaml:"largeMediaMode,omitempty" json:"largeMediaMode,omitempty"`
	ExcludeGeneratedCaches  *bool  `yaml:"excludeGeneratedCaches,omitempty" json:"excludeGeneratedCaches,omitempty"`
	RequireExternalMediaMap *bool  `yaml:"requireExternalMediaMap,omitempty" json:"requireExternalMediaMap,omitempty"`
}

// MultiServerBackupPerformanceSpec captures backup workload-shaping policy.
type MultiServerBackupPerformanceSpec struct {
	Profile                    string `yaml:"profile,omitempty" json:"profile,omitempty"`
	AvoidPrimaryOnlySnapshots  *bool  `yaml:"avoidPrimaryOnlySnapshots,omitempty" json:"avoidPrimaryOnlySnapshots,omitempty"`
	StaggerNodeSnapshots       *bool  `yaml:"staggerNodeSnapshots,omitempty" json:"staggerNodeSnapshots,omitempty"`
	MaxConcurrentNodeSnapshots int    `yaml:"maxConcurrentNodeSnapshots,omitempty" json:"maxConcurrentNodeSnapshots,omitempty"`
	PreferRepoServerFanIn      *bool  `yaml:"preferRepoServerFanIn,omitempty" json:"preferRepoServerFanIn,omitempty"`
}

// BackupEmergencyExportSpec defines the Kopia-independent fallback export.
type BackupEmergencyExportSpec struct {
	Enabled        *bool                     `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Mode           string                    `yaml:"mode,omitempty" json:"mode,omitempty"`
	Format         string                    `yaml:"format,omitempty" json:"format,omitempty"`
	Schedule       string                    `yaml:"schedule,omitempty" json:"schedule,omitempty"`
	IncludeClasses []string                  `yaml:"includeClasses,omitempty" json:"includeClasses,omitempty"`
	LargeMediaMode string                    `yaml:"largeMediaMode,omitempty" json:"largeMediaMode,omitempty"`
	Target         *BackupDestinationSpec    `yaml:"target,omitempty" json:"target,omitempty"`
	Manifest       *BackupExportManifestSpec `yaml:"manifest,omitempty" json:"manifest,omitempty"`
}

// BackupExportManifestSpec controls portable export metadata.
type BackupExportManifestSpec struct {
	Enabled               *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	IncludeRestoreRunbook *bool `yaml:"includeRestoreRunbook,omitempty" json:"includeRestoreRunbook,omitempty"`
	IncludeChecksums      *bool `yaml:"includeChecksums,omitempty" json:"includeChecksums,omitempty"`
}

// ManagedServerlessRecoverySpec captures server-independent managed recovery.
type ManagedServerlessRecoverySpec struct {
	Enabled                    *bool    `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	NoServerDependency         *bool    `yaml:"noServerDependency,omitempty" json:"noServerDependency,omitempty"`
	Authority                  string   `yaml:"authority,omitempty" json:"authority,omitempty"`
	ProtectedClasses           []string `yaml:"protectedClasses,omitempty" json:"protectedClasses,omitempty"`
	ControlPlaneSnapshot       *bool    `yaml:"controlPlaneSnapshot,omitempty" json:"controlPlaneSnapshot,omitempty"`
	ProviderNativeBackups      *bool    `yaml:"providerNativeBackups,omitempty" json:"providerNativeBackups,omitempty"`
	RequireProviderDataHandles *bool    `yaml:"requireProviderDataHandles,omitempty" json:"requireProviderDataHandles,omitempty"`
	RequireRebuildIntent       *bool    `yaml:"requireRebuildIntent,omitempty" json:"requireRebuildIntent,omitempty"`
	PortableManifest           *bool    `yaml:"portableManifest,omitempty" json:"portableManifest,omitempty"`
	PreChangeSnapshot          *bool    `yaml:"preChangeSnapshot,omitempty" json:"preChangeSnapshot,omitempty"`
	Schedule                   string   `yaml:"schedule,omitempty" json:"schedule,omitempty"`
}

// BackupRetentionSpec defines backup retention policy.
type BackupRetentionSpec struct {
	Daily   int `yaml:"daily,omitempty" json:"daily,omitempty"`
	Weekly  int `yaml:"weekly,omitempty" json:"weekly,omitempty"`
	Monthly int `yaml:"monthly,omitempty" json:"monthly,omitempty"`
	Yearly  int `yaml:"yearly,omitempty" json:"yearly,omitempty"`
}

// BackupDestinationSpec defines a backup target.
type BackupDestinationSpec struct {
	Name string `yaml:"name" json:"name"`
	Type string `yaml:"type" json:"type"` // "local", "s3", "b2", "sftp"
	Path string `yaml:"path,omitempty" json:"path,omitempty"`
	// S3-specific fields.
	S3Bucket   string `yaml:"s3Bucket,omitempty" json:"s3Bucket,omitempty"`
	S3Endpoint string `yaml:"s3Endpoint,omitempty" json:"s3Endpoint,omitempty"`
	S3Region   string `yaml:"s3Region,omitempty" json:"s3Region,omitempty"`
	// SFTP-specific fields.
	SFTPHost string `yaml:"sftpHost,omitempty" json:"sftpHost,omitempty"`
	SFTPUser string `yaml:"sftpUser,omitempty" json:"sftpUser,omitempty"`
	SFTPPath string `yaml:"sftpPath,omitempty" json:"sftpPath,omitempty"`
}

// ObservabilitySpec maps to CUE #LoggingConfig + #MetricsConfig + #AlertingConfig.
type ObservabilitySpec struct {
	// Logging configuration.
	Logging *LoggingSpec `yaml:"logging,omitempty" json:"logging,omitempty"`
	// Metrics configuration.
	Metrics *MetricsSpec `yaml:"metrics,omitempty" json:"metrics,omitempty"`
	// Alerting configuration.
	Alerting *AlertingSpec `yaml:"alerting,omitempty" json:"alerting,omitempty"`
}

// LoggingSpec configures container/host logging.
type LoggingSpec struct {
	// Driver: "json-file", "journald", "loki", "none".
	Driver string `yaml:"driver,omitempty" json:"driver,omitempty"`
	// Level: "debug", "info", "warn", "error".
	Level string `yaml:"level,omitempty" json:"level,omitempty"`
	// MaxSize per log file (e.g. "50m").
	MaxSize string `yaml:"maxSize,omitempty" json:"maxSize,omitempty"`
	// MaxFile count of rotated log files.
	MaxFile int `yaml:"maxFile,omitempty" json:"maxFile,omitempty"`
}

// MetricsSpec configures metrics collection.
type MetricsSpec struct {
	// Enabled activates metrics collection.
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Backend: "prometheus", "victoriametrics", "none".
	Backend string `yaml:"backend,omitempty" json:"backend,omitempty"`
	// ScrapeInterval (e.g. "15s").
	ScrapeInterval string `yaml:"scrapeInterval,omitempty" json:"scrapeInterval,omitempty"`
	// Retention period (e.g. "15d", "30d").
	Retention string `yaml:"retention,omitempty" json:"retention,omitempty"`
}

// AlertingSpec configures alerting.
type AlertingSpec struct {
	// Enabled activates alerting.
	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Receivers lists alert destinations.
	Receivers []AlertReceiverSpec `yaml:"receivers,omitempty" json:"receivers,omitempty"`
}

// AlertReceiverSpec defines an alert destination.
type AlertReceiverSpec struct {
	Name string `yaml:"name" json:"name"`
	Type string `yaml:"type" json:"type"` // "email", "slack", "discord", "telegram", "webhook"
}
