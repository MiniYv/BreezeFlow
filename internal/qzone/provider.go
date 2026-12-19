package qzone

import "context"

// CredentialSource retrieves QQ login material without exposing it to callers.
type CredentialSource interface {
	UIN() string
	Cookies(context.Context) (map[string]string, error)
	ClientKey(context.Context) (string, error)
	ClientKeyForce(context.Context) (string, error)
	SKey(context.Context, string, string) (string, error)
	PSKey(context.Context, string) (string, error)
}

// Provider exposes the Qzone operations supported by OneBot extensions.
type Provider interface {
	List(context.Context, string, int, int) (Response, error)
	Detail(context.Context, string, string, int, int) (Response, error)
	Profile(context.Context, string) (Response, error)
	PublishText(context.Context, string, int, []string) (Response, error)
	PublishFull(context.Context, string, int, []string, []string) (Response, error)
	PublishScheduled(context.Context, string, int, []string, []string, int64) (Response, error)
	UploadImage(context.Context, string) (Response, error)
	Delete(context.Context, string) (Response, error)
	Like(context.Context, string, string, int64, bool) (Response, error)
	Comment(context.Context, string, string, string, string) (Response, error)
	Reply(context.Context, string, string, string, string, string, string, string) (Response, error)
	Rights(context.Context, string, int, []string) (Response, error)
	CookieString(context.Context) (string, string, error)
	// Visitors fetches the who-viewed-me list. blocked selects the
	// blocked-visitor list (yellow diamond only). mask/mod/clear/fupdate pass
	// through to the visitor CGI; pos/num page the items.
	Visitors(ctx context.Context, blocked bool, mask, mod, clear, fupdate, pos, num int, cursor string) (Response, error)
	// FriendFeeds reads one page of the friends timeline (feeds3_html_more).
	FriendFeeds(ctx context.Context, pageNum, count int, cursor string) (Response, error)
	// HomeFeeds reads one page of an account's space main-page feeds (gotrpc).
	HomeFeeds(ctx context.Context, targetUin, cursor string) (Response, error)
	// PublicFeeds reads one page of the public square feeds (gotrpc).
	PublicFeeds(ctx context.Context, cursor string) (Response, error)
}
