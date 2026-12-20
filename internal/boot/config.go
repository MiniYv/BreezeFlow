package boot

import "obrt/internal/boot/config"

// Schema types live in internal/boot/config; aliases keep the boot API stable.
type WebUIConfig = config.WebUIConfig
type LogConfig = config.LogConfig
type SourceConfig = config.SourceConfig
type IdentityConfig = config.IdentityConfig
type QzoneConfig = config.QzoneConfig
type OneBotHTTP = config.OneBotHTTP
type OneBotWS = config.OneBotWS
type ServerConfig = config.ServerConfig
type OneBotConfig = config.OneBotConfig
type InstanceConfig = config.InstanceConfig
type FileConfig = config.FileConfig

// Default returns the built-in runtime configuration.
func Default() *FileConfig { return config.Default() }

// Load reads and validates an obrt.json file with defaults and env overrides.
func Load(path string) (*FileConfig, error) { return config.Load(path) }
