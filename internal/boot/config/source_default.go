package config

// DefaultSource returns the platform standard QQ source defaults.
func DefaultSource() SourceConfig { return defaultSource() }

// DefaultSourceKind returns the platform standard source kind.
func DefaultSourceKind() string { return defaultSourceKind() }

// DefaultSourceAddr returns the platform standard source address.
func DefaultSourceAddr() string { return defaultSourceAddr() }

// DefaultInjectMode returns the platform default inject mode for a kind.
func DefaultInjectMode(kind string) string { return defaultInjectMode(kind) }
