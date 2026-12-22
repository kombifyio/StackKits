// Package foundation - Reusable Validation Patterns
//
// Provides regex-based validators and constraint patterns
// used across all StackKit schemas for consistent input validation.

package foundation

// =============================================================================
// BACKUP DECISION TREE
// =============================================================================

// #BackupDecision provides a decision tree for backup configuration
#BackupDecision: {
	enabled: bool | *true

	// When enabled, all backup fields are required
	if enabled == true {
		engine:   #BackupEngine | *"kopia"
		backend?: engine
		schedule: string | *"0 2 * * *"
		dataClasses: [...#BackupDataClass] | *["config", "secrets", "platform-state", "database", "user-content"]

		_resolvedPolicy: #BackupPolicyForClasses & {
			classes: dataClasses
		}

		resilience: #BackupResilienceConfig

		retention: {
			daily:   int & >=1 | *7
			weekly:  int & >=0 | *4
			monthly: int & >=0 | *6
		}

		destination: #BackupDestination
	}
}

// #BackupDestination is defined once in observability.cue — the canonical
// definition shared by #BackupConfig and #BackupDecision.

// Notification channels are defined once in observability.cue
// (#NotificationChannelV1, consumed by #AlertingConfig receivers).
// The former #AlertingDecision/#NotificationChannel pair
// duplicated that vocabulary with plaintext tokens and had no consumer.
