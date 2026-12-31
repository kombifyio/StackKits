package storagequalify

import (
	"fmt"
	"slices"
	"strings"
)

// TargetType is a kind of place data can be put.
type TargetType string

const (
	// TargetLocalSSD is a flash disk of this server.
	TargetLocalSSD TargetType = "local-ssd"
	// TargetLocalHDD is a spinning disk of this server.
	TargetLocalHDD TargetType = "local-hdd"
	// TargetSMB is a share of another machine, mounted over SMB.
	TargetSMB TargetType = "smb"
	// TargetNFS is an export of another machine, mounted over NFS.
	TargetNFS TargetType = "nfs"
	// TargetS3Backup is a bucket of an S3-compatible store that takes backups
	// and nothing else.
	TargetS3Backup TargetType = "s3-backup"
	// TargetRAIDPool is an array or pool of this server's own disks that keeps
	// working when one of them fails.
	TargetRAIDPool TargetType = "raid-pool"
	// TargetSharedPool is a pool of this server's own disks that several
	// volumes, datasets or partitions are cut from.
	TargetSharedPool TargetType = "shared-pool"
)

// TargetTypes lists every target type the matrix knows.
func TargetTypes() []TargetType {
	return []TargetType{TargetLocalSSD, TargetLocalHDD, TargetSMB, TargetNFS, TargetS3Backup, TargetRAIDPool, TargetSharedPool}
}

// DataClass is a kind of data with one set of needs.
type DataClass string

const (
	// ClassSystem is the operating system and what the server boots from.
	ClassSystem DataClass = "system"
	// ClassDatabase is the files of a database engine, PostgreSQL and SQLite
	// included, whichever application it serves.
	ClassDatabase DataClass = "database"
	// ClassPhotoOriginals is the photos and videos as they were taken.
	ClassPhotoOriginals DataClass = "photo-originals"
	// ClassPhotoObjects is photos kept as objects in an object store of the
	// server.
	ClassPhotoObjects DataClass = "photo-objects"
	// ClassFiles is the files people keep in a file application.
	ClassFiles DataClass = "files"
	// ClassDocuments is scanned and filed documents.
	ClassDocuments DataClass = "documents"
	// ClassMovies is films and series that are played and not changed.
	ClassMovies DataClass = "movies"
	// ClassBackup is a copy of the backup.
	ClassBackup DataClass = "backup"
)

// DataClasses lists every data class the matrix knows.
func DataClasses() []DataClass {
	return []DataClass{ClassSystem, ClassDatabase, ClassPhotoOriginals, ClassPhotoObjects, ClassFiles, ClassDocuments, ClassMovies, ClassBackup}
}

// Applications of the matrix. The names are those of the catalog modules;
// AppHost and AppBackup stand for the server and for its own backup.
const (
	AppHost       = "host"
	AppBackup     = "backup"
	AppImmich     = "immich"
	AppEntePhotos = "ente-photos"
	AppNextcloud  = "nextcloud"
	AppOpenCloud  = "opencloud"
	AppCloudreve  = "cloudreve"
	AppPaperless  = "paperless-ngx"
	AppPapra      = "papra"
	AppJellyfin   = "jellyfin"
	AppEmby       = "emby"
)

// NeededAccess is what a class needs from the storage it lives on. Films are
// read; everything else is written too. An unknown class needs nothing that
// any storage could give, so the empty answer covers no placement.
func NeededAccess(class DataClass) Access {
	switch class {
	case ClassMovies:
		return AccessReadOnly
	case ClassSystem, ClassDatabase, ClassPhotoOriginals, ClassPhotoObjects, ClassFiles, ClassDocuments, ClassBackup:
		return AccessReadWrite
	default:
		return ""
	}
}

// Pair is one admitted combination of the matrix.
type Pair struct {
	App    string     `json:"app"`
	Class  DataClass  `json:"class"`
	Target TargetType `json:"target"`
}

// The four kinds of storage made of this server's own disks. A database and
// the system are admitted on these and nowhere else.
var ownDisks = []TargetType{TargetLocalSSD, TargetLocalHDD, TargetRAIDPool, TargetSharedPool}

// The matrix. Every line is a decision that was taken; a pair that is not
// written here is refused. Adding an application or a target is adding lines.
var matrix = []struct {
	app     string
	class   DataClass
	targets []TargetType
}{
	// The server itself boots from its own disks.
	{AppHost, ClassSystem, ownDisks},

	// Every database stays on the server's own disks: PostgreSQL and SQLite
	// rely on locks and on writes that are complete when they report so.
	{AppImmich, ClassDatabase, ownDisks},
	{AppEntePhotos, ClassDatabase, ownDisks},
	{AppNextcloud, ClassDatabase, ownDisks},
	{AppOpenCloud, ClassDatabase, ownDisks},
	{AppCloudreve, ClassDatabase, ownDisks},
	{AppPaperless, ClassDatabase, ownDisks},
	{AppPapra, ClassDatabase, ownDisks},
	{AppJellyfin, ClassDatabase, ownDisks},
	{AppEmby, ClassDatabase, ownDisks},

	// Photo originals: Immich keeps plain files and can keep them on a NAS.
	{AppImmich, ClassPhotoOriginals, []TargetType{TargetLocalSSD, TargetLocalHDD, TargetRAIDPool, TargetSharedPool, TargetSMB, TargetNFS}},

	// Photo objects: the object store of Ente needs a disk of the server; an
	// object store on a network share is not a supported place for it, and a
	// backup bucket is not a place photos are served from.
	{AppEntePhotos, ClassPhotoObjects, ownDisks},

	// Files.
	{AppNextcloud, ClassFiles, []TargetType{TargetLocalSSD, TargetLocalHDD, TargetRAIDPool, TargetSharedPool, TargetSMB, TargetNFS}},
	{AppOpenCloud, ClassFiles, ownDisks},
	{AppCloudreve, ClassFiles, ownDisks},

	// Documents.
	{AppPaperless, ClassDocuments, []TargetType{TargetLocalSSD, TargetLocalHDD, TargetRAIDPool, TargetSharedPool, TargetSMB, TargetNFS}},
	{AppPapra, ClassDocuments, ownDisks},

	// Films are read from wherever they are.
	{AppJellyfin, ClassMovies, []TargetType{TargetLocalSSD, TargetLocalHDD, TargetRAIDPool, TargetSharedPool, TargetSMB, TargetNFS}},
	{AppEmby, ClassMovies, []TargetType{TargetLocalSSD, TargetLocalHDD, TargetRAIDPool, TargetSharedPool, TargetSMB, TargetNFS}},

	// A copy of the backup goes anywhere that qualifies; it is the only class
	// a backup bucket takes.
	{AppBackup, ClassBackup, []TargetType{TargetLocalSSD, TargetLocalHDD, TargetRAIDPool, TargetSharedPool, TargetSMB, TargetNFS, TargetS3Backup}},
}

// SupportedPairs returns every admitted combination, in the order of the
// matrix.
func SupportedPairs() []Pair {
	var pairs []Pair
	for _, line := range matrix {
		for _, target := range line.targets {
			pairs = append(pairs, Pair{App: line.app, Class: line.class, Target: target})
		}
	}
	return pairs
}

// Supported reports whether the matrix records this exact combination. It
// says nothing about one particular mount or bucket: EvaluatePlacement does.
func Supported(app string, class DataClass, target TargetType) bool {
	for _, line := range matrix {
		if line.app == app && line.class == class && slices.Contains(line.targets, target) {
			return true
		}
	}
	return false
}

func knownApp(app string) bool {
	for _, line := range matrix {
		if line.app == app {
			return true
		}
	}
	return false
}

// remote reports whether a target lies outside this server.
func (t TargetType) remote() bool {
	return t == TargetSMB || t == TargetNFS || t == TargetS3Backup
}

// PlacementRequest asks whether one application may keep one class of data on
// one target.
type PlacementRequest struct {
	App    string
	Class  DataClass
	Target TargetType
	// NAS is the qualification of the mount the data would live on. A
	// placement on smb or nfs is refused without one that passed.
	NAS *NASQualification
	// S3 is the qualification of the bucket. A placement on s3-backup is
	// refused without one that passed.
	S3 *S3Qualification
}

// PlacementDecision is the answer to a PlacementRequest.
type PlacementDecision struct {
	Allowed bool       `json:"allowed"`
	Reason  ReasonCode `json:"reason"`
	Detail  string     `json:"detail,omitempty"`
	// Need is the access the class needs from its storage.
	Need Access `json:"need,omitempty"`
}

func refusePlacement(reason ReasonCode, need Access, format string, args ...any) PlacementDecision {
	return PlacementDecision{Reason: reason, Need: need, Detail: fmt.Sprintf(format, args...)}
}

// EvaluatePlacement applies the matrix. The system and every database are
// refused on smb, nfs and s3-backup before the application is even looked up,
// so the rule also holds for an application the matrix has never heard of.
// Anything that is not recorded is refused, and a recorded pair on a NAS or a
// bucket is admitted only with the passed qualification of that very target.
func EvaluatePlacement(req PlacementRequest) PlacementDecision {
	app := strings.TrimSpace(req.App)
	need := NeededAccess(req.Class)

	if !slices.Contains(TargetTypes(), req.Target) {
		return refusePlacement(ReasonUnknownTarget, need, "target type %q is not one this version knows", req.Target)
	}
	if !slices.Contains(DataClasses(), req.Class) {
		return refusePlacement(ReasonUnknownClass, need, "data class %q is not one this version knows", req.Class)
	}
	if req.Target.remote() {
		switch req.Class {
		case ClassSystem:
			return refusePlacement(ReasonSystemOnRemote, need, "the system boots from a disk of the server and cannot live on %s", req.Target)
		case ClassDatabase:
			return refusePlacement(ReasonDatabaseOnRemote, need, "a database needs a disk of the server and cannot live on %s", req.Target)
		}
	}
	if app == "" || !knownApp(app) {
		return refusePlacement(ReasonUnknownApp, need, "application %q has no entry in the storage matrix", req.App)
	}
	if !Supported(app, req.Class, req.Target) {
		return refusePlacement(ReasonUnsupportedPair, need, "%s is not supported to keep %s on %s", app, req.Class, req.Target)
	}

	switch req.Target {
	case TargetSMB, TargetNFS:
		switch {
		case req.NAS == nil || !req.NAS.Qualified():
			return refusePlacement(ReasonMountNotQualified, need, "%s on %s needs a mount that passed qualification", req.Class, req.Target)
		case req.NAS.Protocol != req.Target:
			return refusePlacement(ReasonMountOtherProtocol, need, "the mount was qualified for %s, not for %s", req.NAS.Protocol, req.Target)
		case !req.NAS.Access.covers(need):
			return refusePlacement(ReasonMountAccessTooNarrow, need, "%s needs %s storage and the mount was verified as %s", req.Class, need, req.NAS.Access)
		}
		if req.S3 != nil {
			return refusePlacement(ReasonQualificationMismatch, need, "a bucket qualification was given for a %s placement", req.Target)
		}
	case TargetS3Backup:
		if req.S3 == nil || !req.S3.Qualified() {
			return refusePlacement(ReasonBucketNotQualified, need, "a backup bucket needs a qualification that passed")
		}
		if req.NAS != nil {
			return refusePlacement(ReasonQualificationMismatch, need, "a mount qualification was given for a bucket placement")
		}
	default:
		if req.NAS != nil || req.S3 != nil {
			return refusePlacement(ReasonQualificationMismatch, need, "a NAS or bucket qualification was given for a placement on %s", req.Target)
		}
	}
	return PlacementDecision{Allowed: true, Reason: ReasonQualified, Need: need}
}
