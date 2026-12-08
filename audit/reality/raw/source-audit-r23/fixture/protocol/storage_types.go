// R23 support: exact source08 protocol/message.go lines402-421.
package protocol

type StorageDriver string

const (
	StorageGoogleDrive StorageDriver = "google_drive"
	StorageDropbox     StorageDriver = "dropbox"
	StorageS3          StorageDriver = "s3"
	StorageWebDAV      StorageDriver = "webdav"
	StorageDB          StorageDriver = "database" // generic DB connector
	StorageLocal       StorageDriver = "local"    // local path/SSD
)

// StorageMount describes an external storage mount request.
type StorageMount struct {
	ID         string            `json:"id"`          // unique mount ID
	Driver     StorageDriver     `json:"driver"`      // "google_drive", "s3", "database", etc.
	MountPoint string            `json:"mount_point"` // where to mount (e.g., "/mnt/gdrive")
	Auth       map[string]string `json:"auth"`        // auth tokens, client IDs, secrets
	Options    map[string]string `json:"options"`     // driver-specific options
	ReadOnly   bool              `json:"read_only"`
}
