package store

import (
	"encoding/json"
	"errors"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrConflict      = errors.New("conflict")
	ErrForbidden     = errors.New("forbidden")
	ErrValidation    = errors.New("validation")
	ErrBFIDExhausted = errors.New("bfid pool exhausted")
)

// SystemAdminBFID is reserved for administrator/system replies.
const SystemAdminBFID = 10000

// SystemAdminName is the default display name of administrator content.
const SystemAdminName = "系统管理员"

// User is the public community user object; internal fields are omitted from JSON.
type User struct {
	UserID         string `json:"userId"`
	BFID           int    `json:"bfid"`
	Username       string `json:"username,omitempty"`
	Nickname       string `json:"nickname"`
	AvatarURL      string `json:"avatarUrl"`
	Bio            string `json:"bio"`
	AccountType    string `json:"accountType"`
	Role           string `json:"role"`
	FollowerCount  int    `json:"followerCount"`
	FollowingCount int    `json:"followingCount"`
	CreatedAt      int64  `json:"createdAt"`

	PasswordHash   string  `json:"-"`
	AvatarMedia    string  `json:"-"`
	Banned         bool    `json:"-"`
	MutedUntil     int64   `json:"-"`
	DeletedAt      int64   `json:"-"`
	ConsentVersion string  `json:"-"`
	ConsentedAt    int64   `json:"-"`
	LastSeen       int64   `json:"-"`
	QQVersion      string  `json:"-"`
	Online         bool    `json:"-"`
	MemoryMB       float64 `json:"-"`
	CPUPercent     float64 `json:"-"`
	OS             string  `json:"-"`
	Instances      int     `json:"-"`
	TelemetryAt    int64   `json:"-"`
}

// UserSummary is the embedded author representation.
type UserSummary struct {
	UserID      string `json:"userId"`
	BFID        int    `json:"bfid"`
	Nickname    string `json:"nickname"`
	AvatarURL   string `json:"avatarUrl"`
	AccountType string `json:"accountType"`
	Role        string `json:"role"`
}

// Summary returns the compact public author view.
func (u *User) Summary() UserSummary {
	return UserSummary{
		UserID:      u.UserID,
		BFID:        u.BFID,
		Nickname:    u.Nickname,
		AvatarURL:   u.AvatarURL,
		AccountType: u.AccountType,
		Role:        u.Role,
	}
}

// SystemAdminSummary is the author view for administrator content.
func SystemAdminSummary() UserSummary {
	return UserSummary{
		UserID:      "system-admin",
		BFID:        SystemAdminBFID,
		Nickname:    SystemAdminName,
		AvatarURL:   "",
		AccountType: "admin",
		Role:        "admin",
	}
}

// Channel is a stable-ID discussion channel.
type Channel struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	SortOrder      int    `json:"sortOrder"`
	PostingEnabled bool   `json:"postingEnabled"`
	ReadOnly       bool   `json:"readOnly"`
	IsAnnouncement bool   `json:"isAnnouncement"`
	CreatedAt      int64  `json:"createdAt"`
}

// Image is an uploaded media reference.
type Image struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// Post is a community post.
type Post struct {
	ID              string      `json:"id"`
	ChannelID       string      `json:"channelId"`
	Title           string      `json:"title"`
	ContentMarkdown string      `json:"contentMarkdown"`
	Images          []Image     `json:"images"`
	Visibility      string      `json:"visibility"`
	Author          UserSummary `json:"author"`
	LikeCount       int         `json:"likeCount"`
	LikedByMe       bool        `json:"likedByMe"`
	ReplyCount      int         `json:"replyCount"`
	CreatedAt       int64       `json:"createdAt"`
	EditedAt        int64       `json:"editedAt,omitempty"`
	Pinned          bool        `json:"pinned"`
	Deleted         bool        `json:"deleted,omitempty"`

	UserID      string `json:"-"`
	DeletedAt   int64  `json:"-"`
	ChannelName string `json:"-"`
}

// PostInput is used to create a post.
type PostInput struct {
	ID              string
	ChannelID       string
	UserID          string
	Title           string
	ContentMarkdown string
	ImageIDs        []string
	Visibility      string
	Pinned          bool
}

// PostPatch contains optional edit fields.
type PostPatch struct {
	Title           *string
	ContentMarkdown *string
	ImageIDs        *[]string
	Visibility      *string
	Pinned          *bool
	ChannelID       *string
}

// Reply is a post comment.
type Reply struct {
	ID        string      `json:"id"`
	PostID    string      `json:"postId"`
	Author    UserSummary `json:"author"`
	Content   string      `json:"content"`
	CreatedAt int64       `json:"createdAt"`
	EditedAt  int64       `json:"editedAt,omitempty"`
	Deleted   bool        `json:"deleted,omitempty"`

	UserID    string `json:"-"`
	DeletedAt int64  `json:"-"`
}

// Media describes an uploaded file.
type Media struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	OwnerID     string `json:"-"`
	ContentType string `json:"-"`
	Size        int64  `json:"-"`
	CreatedAt   int64  `json:"-"`
}

// Announcement is a publishable release/community announcement.
type Announcement struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	ContentMarkdown string `json:"contentMarkdown"`
	VersionTag      string `json:"versionTag"`
	Pinned          bool   `json:"pinned"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt,omitempty"`
}

// AnnouncementInput is accepted by publish endpoints.
type AnnouncementInput struct {
	ID              string
	Title           string
	ContentMarkdown string
	VersionTag      string
	Pinned          bool
	CreatedAt       int64
}

// Notification is a per-user message.
type Notification struct {
	ID        string          `json:"id"`
	UserID    string          `json:"-"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	Read      bool            `json:"read"`
	CreatedAt int64           `json:"createdAt"`
}

// Ticket is a support ticket.
type Ticket struct {
	ID             string        `json:"id"`
	Category       string        `json:"category"`
	Title          string        `json:"title"`
	Content        string        `json:"content"`
	Contact        string        `json:"-"`
	ContactAdmin   string        `json:"contact,omitempty"`
	DiagnosticsRaw string        `json:"-"`
	Diagnostics    any           `json:"diagnostics,omitempty"`
	AppVersion     string        `json:"app_version,omitempty"`
	OSInfo         string        `json:"os,omitempty"`
	Status         string        `json:"status"`
	CreatedAt      int64         `json:"created_at"`
	UpdatedAt      int64         `json:"updated_at"`
	UserID         string        `json:"-"`
	ContentHash    string        `json:"-"`
	Replies        []TicketReply `json:"replies"`
}

// TicketReply is an administrator reply on a ticket.
type TicketReply struct {
	ID        string `json:"id"`
	TicketID  string `json:"-"`
	Author    string `json:"author"`
	BFID      int    `json:"bfid"`
	Content   string `json:"content"`
	CreatedAt int64  `json:"created_at"`
}

// TicketInput is used when creating a ticket.
type TicketInput struct {
	ID          string
	Category    string
	Title       string
	Content     string
	Contact     string
	Diagnostics string
	AppVersion  string
	OSInfo      string
	UserID      string
}

// Event is a realtime event row with an audience filter.
type Event struct {
	Seq  int64           `json:"seq"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`

	AudienceUserID string `json:"-"` // empty means public
}

// AuditEntry records an administrator write action.
type AuditEntry struct {
	ID        int64  `json:"id"`
	AdminID   string `json:"adminId"`
	AdminName string `json:"adminName"`
	Action    string `json:"action"`
	Target    string `json:"target"`
	CreatedAt int64  `json:"createdAt"`
}

// Admin is a portal administrator, separate from community users.
type Admin struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"`
	Status       string `json:"status"`
	CreatedAt    int64  `json:"createdAt"`
	LastLogin    int64  `json:"lastLogin,omitempty"`
}

// AdminSession is a logged-in administrator session.
type AdminSession struct {
	TokenHash string
	CSRF      string
	Admin     *Admin
	ExpiresAt int64
}

// AdminUserView is the administrator user list row.
type AdminUserView struct {
	UserID              string  `json:"userId"`
	BFID                int     `json:"bfid"`
	Username            string  `json:"username,omitempty"`
	Nickname            string  `json:"nickname"`
	AvatarURL           string  `json:"avatarUrl"`
	Bio                 string  `json:"bio"`
	AccountType         string  `json:"accountType"`
	Role                string  `json:"role"`
	OS                  string  `json:"os"`
	QQVersion           string  `json:"qqVersion"`
	Online              bool    `json:"online"`
	MemoryMB            float64 `json:"memoryMB"`
	CPUPercent          float64 `json:"cpuPercent"`
	Instances           int     `json:"instances"`
	Consent             bool    `json:"consent"`
	ConsentVersion      string  `json:"consentVersion,omitempty"`
	ConsentedAt         int64   `json:"consentedAt,omitempty"`
	TelemetryAuthorized bool    `json:"telemetryAuthorized"`
	TelemetryAt         int64   `json:"telemetryAt"`
	CreatedAt           int64   `json:"createdAt"`
	LastSeen            int64   `json:"lastSeen"`
	Banned              bool    `json:"banned"`
	Muted               bool    `json:"muted"`
	MutedUntil          int64   `json:"mutedUntil,omitempty"`
	PostCount           int     `json:"postCount"`
}
