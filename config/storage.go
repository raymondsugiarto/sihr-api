package config

// StorageConfig is storage.yml (employee documents and photos).
type StorageConfig struct {
	// Driver: "local" (MVP). S3-compatible storage is a drop-in implementation of storage.Storage.
	Driver string `mapstructure:"driver"`
	// LocalRoot is the directory for the local driver.
	LocalRoot string `mapstructure:"localRoot"`
	// MaxUploadBytes caps one uploaded file.
	MaxUploadBytes int64 `mapstructure:"maxUploadBytes"`
}
