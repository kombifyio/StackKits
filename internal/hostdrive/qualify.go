package hostdrive

// What a drive may be offered for.
const (
	// RoleAppData is a place applications may keep their data. It needs Unix
	// owners and permissions; each application still checks its own needs.
	RoleAppData = "app-data"
	// RoleBackup is a second copy of the backup.
	RoleBackup = "backup"
	// RoleMedia is films, music and photos that applications read and add to.
	RoleMedia = "media"
	// RoleMediaReadOnly is media that is only read; nothing on the drive changes.
	RoleMediaReadOnly = "media-read-only"
	// RoleImport is copying files from the drive into the home.
	RoleImport = "import"
	// RolePrepare is a disk without a filesystem that can get one once all of
	// it was read and found empty.
	RolePrepare = "prepare"
)

// Checks that have to pass before a role is used.
const (
	// CheckDriver is that the kernel of this server can mount the filesystem.
	CheckDriver = "driver"
	// CheckWrite is that the mounted filesystem takes a write: only then is a
	// drive from a Windows computer known to be closed and intact.
	CheckWrite = "write"
)

// Qualification is what one drive can be used for on a Linux server.
type Qualification struct {
	Roles []string `json:"roles,omitempty"`
	// Checks are run before the roles that write are used.
	Checks []string `json:"checks,omitempty"`
	// Note says where to turn for a role the drive cannot take.
	Note string `json:"note,omitempty"`
}

const noteNeedsPOSIX = "applications need Unix owners and permissions, which this filesystem does not keep; put application data on a drive with ext4, XFS or Btrfs"

// Qualify applies the filesystem matrix: ext4, XFS and Btrfs can hold
// application data; NTFS, exFAT and FAT offer import, media that is read and,
// once driver and writing are checked, a backup copy made for them. A drive
// that is unusable qualifies for nothing but, where it can be read, reading.
func Qualify(drive Drive) Qualification {
	switch {
	case drive.State == StateBlank:
		return Qualification{Roles: []string{RolePrepare}}
	case drive.State == StateUnusable && drive.readable:
		return Qualification{Roles: []string{RoleImport, RoleMediaReadOnly}}
	case drive.State != StateReady:
		return Qualification{}
	}
	switch drive.FSType {
	case "ext4", "xfs", "btrfs":
		return Qualification{Roles: []string{RoleAppData, RoleBackup, RoleMedia, RoleMediaReadOnly, RoleImport}, Checks: []string{CheckWrite}}
	case "ext2", "ext3":
		// Without the journal or the checks applications rely on.
		return Qualification{Roles: []string{RoleBackup, RoleMedia, RoleMediaReadOnly, RoleImport}, Checks: []string{CheckWrite}, Note: noteNeedsJournal}
	case "ntfs", "exfat", "vfat":
		return Qualification{Roles: []string{RoleImport, RoleMediaReadOnly, RoleBackup}, Checks: []string{CheckDriver, CheckWrite}, Note: noteNeedsPOSIX}
	default:
		return Qualification{}
	}
}

const noteNeedsJournal = "application data needs a current filesystem; put it on a drive with ext4, XFS or Btrfs"

// Offers reports whether the drive qualifies for role.
func (d Drive) Offers(role string) bool {
	for _, offered := range Qualify(d).Roles {
		if offered == role {
			return true
		}
	}
	return false
}
