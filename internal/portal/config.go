package portal

import (
	"crypto/sha256"
	"log"
	"os"
	"strconv"
	"time"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	Listen                 string
	TLSCert                string
	TLSKey                 string
	APIRateLimit           int
	DBPath                 string
	MediaDir               string
	MasterKey              []byte
	MasterKeyIsDevFallback bool
	AdminToken             string
	ClientKey              string
	AnnounceToken          string
	AdminInitialPassword   string
	MaxMediaBytes          int64
	TicketRateLimit        int
	TicketRateWindow       time.Duration
	RegisterRateLimit      int
	LoginFailLimit         int
	LoginFailWindow        time.Duration
	SessionTTL             time.Duration
	AdminSessionTTL        time.Duration
	EventRetention         int
}

var devMasterKey = func() []byte {
	sum := sha256.Sum256([]byte("breezeflow-portal-dev-master-key"))
	return sum[:]
}()

// LoadConfig reads portal configuration from the environment.
func LoadConfig() Config {
	cfg := Config{
		Listen:               envOr("PORTAL_LISTEN", "127.0.0.1:8090"),
		TLSCert:              os.Getenv("PORTAL_TLS_CERT"),
		TLSKey:               os.Getenv("PORTAL_TLS_KEY"),
		APIRateLimit:         envInt("PORTAL_API_RATE_LIMIT", 600),
		DBPath:               envOr("PORTAL_DB", "data/portal.db"),
		MediaDir:             envOr("PORTAL_MEDIA_DIR", "data/portal-media"),
		AdminToken:           os.Getenv("PORTAL_ADMIN_TOKEN"),
		ClientKey:            os.Getenv("PORTAL_CLIENT_KEY"),
		AnnounceToken:        os.Getenv("PORTAL_ANNOUNCE_TOKEN"),
		AdminInitialPassword: os.Getenv("PORTAL_ADMIN_INITIAL_PASSWORD"),
		MaxMediaBytes:        4 << 20,
		TicketRateLimit:      envInt("PORTAL_TICKET_RATE_LIMIT", 20),
		TicketRateWindow:     time.Hour,
		RegisterRateLimit:    envInt("PORTAL_REGISTER_RATE_LIMIT", 50),
		LoginFailLimit:       envInt("PORTAL_LOGIN_FAIL_LIMIT", 5),
		LoginFailWindow:      15 * time.Minute,
		SessionTTL:           30 * 24 * time.Hour,
		AdminSessionTTL:      7 * 24 * time.Hour,
		EventRetention:       10000,
	}
	cfg.MasterKey, cfg.MasterKeyIsDevFallback = resolveMasterKey(os.Getenv("PORTAL_MASTER_KEY"))
	return cfg
}

// ResolveMasterKey converts a key string into a 32 byte AES key.
// Empty input uses a development fallback; callers should log a warning.
func ResolveMasterKey(raw string) ([]byte, bool) {
	return resolveMasterKey(raw)
}

func resolveMasterKey(raw string) ([]byte, bool) {
	if raw == "" {
		log.Printf("portal: PORTAL_MASTER_KEY is unset, using development fallback key")
		return append([]byte(nil), devMasterKey...), true
	}
	if key, ok := parseKey(raw); ok {
		return key, false
	}
	log.Printf("portal: PORTAL_MASTER_KEY has invalid length/encoding, deriving key via SHA-256")
	sum := sha256.Sum256([]byte(raw))
	return sum[:], false
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func envInt(name string, def int) int {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return def
	}
	return n
}
