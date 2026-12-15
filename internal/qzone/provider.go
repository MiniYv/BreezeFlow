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
}
