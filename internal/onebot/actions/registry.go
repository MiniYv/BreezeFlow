package actions

import (
	"context"
	"encoding/json"
	"sort"

	"obrt/internal/model"
)

type Handler func(ctx context.Context, params map[string]json.RawMessage) model.ActionResult

type Deps interface {
	SelfID() int64
	Identity() (uin int64, nickname string)
	Runtime() (online, good bool, uptimeSec int64)
	Send(ctx context.Context, req model.SendRequest) (model.SendResult, error)
	SendForward(ctx context.Context, req model.ForwardRequest) (model.SendResult, error)
	Delete(ctx context.Context, req model.DeleteRequest) error
	Poke(ctx context.Context, req model.PokeRequest) error
	Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error)
	ReplyTarget(messageID int32) (int64, bool)
	UserNick(ctx context.Context, uin int64) (string, error)
	Friends(ctx context.Context) ([]model.Friend, error)
	Groups(ctx context.Context, force bool) ([]model.Group, error)
	GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error)
	GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error)
	KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error
	BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error
	WholeBan(ctx context.Context, groupID int64, enable bool) error
	RenameGroup(ctx context.Context, groupID int64, name string) error
	SetMemberCard(ctx context.Context, groupID, userID int64, card string) error
	SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error
	LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error
	HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error
	// History reads a group's recent messages as projected message objects.
	History(ctx context.Context, groupID int64, count int) ([]map[string]any, error)
	// PrivateHistory reads one private conversation's recent messages.
	PrivateHistory(ctx context.Context, userID int64, count int) ([]map[string]any, error)
	Lookup(messageID int32) (model.MessageRecord, bool)
	FetchForward(ctx context.Context, rec model.MessageRecord) ([]map[string]any, error)
	// MediaURL turns a file reference into an http address a consumer fetches.
	MediaURL(path string) (string, bool)
	MessageFormat() string
	AppVersion() string
	// InjectEvent publishes a synthetic event through the real OneBot feed. The
	// consumer answers through the normal action path and the real QQ pipe.
	InjectEvent(ev model.Event)
	// HasAction reports whether an action name is registered, so a debug query
	// cannot claim an unknown name is a valid extension.
	HasAction(name string) bool
}

type ParamDoc struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	Desc     string `json:"desc"`
}

type Doc struct {
	Name     string     `json:"name"`
	Aliases  []string   `json:"aliases,omitempty"`
	Category string     `json:"category"`
	Summary  string     `json:"summary"`
	Params   []ParamDoc `json:"params,omitempty"`
	Returns  string     `json:"returns,omitempty"`
}

type Entry struct {
	Handler Handler
	Doc     Doc
}

type Registry struct {
	byName map[string]Entry
	docs   []Doc
	deps   Deps
}

func Build(deps Deps) *Registry {
	r := &Registry{byName: make(map[string]Entry), deps: deps}
	r.addAll(infoActions(deps))
	r.addAll(messageActions(deps))
	r.addAll(forwardActions(deps))
	r.addAll(userActions(deps))
	r.addAll(contactActions(deps))
	r.addAll(friendActions(deps))
	r.addAll(requestQueueActions(deps))
	r.addAll(groupActions(deps))
	r.addAll(groupInfoActions(deps))
	r.addAll(groupHonorActions(deps))
	r.addAll(groupNoticeActions(deps))
	r.addAll(qzoneActions(deps))
	r.addAll(profileActions(deps))
	r.addAll(profileStatusActions(deps))
	r.addAll(groupFileActions(deps))
	r.addAll(callActions(deps))
	r.addAll(pttTextActions(deps))
	r.addAll(customFaceActions(deps))
	sort.Slice(r.docs, func(i, j int) bool { return r.docs[i].Name < r.docs[j].Name })
	return r
}

type def struct {
	doc Doc
	run Handler
}

func (r *Registry) addAll(defs []def) {
	for _, d := range defs {
		entry := Entry{Handler: d.run, Doc: d.doc}
		r.byName[d.doc.Name] = entry
		for _, alias := range d.doc.Aliases {
			r.byName[alias] = entry
		}
		r.docs = append(r.docs, d.doc)
	}
}

func (r *Registry) Resolve(name string) (Entry, bool) {
	e, ok := r.byName[name]
	return e, ok
}

func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.byName))
	for n := range r.byName {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// actionCatalog renders the registry as plain data an outer adapter can consume
// without importing this package: name, category, summary, kind and parameters.
func actionCatalog(deps Deps) []map[string]any {
	r := Build(deps)
	docs := r.Docs()
	out := make([]map[string]any, 0, len(docs))
	for _, d := range docs {
		params := make([]map[string]any, 0, len(d.Params))
		for _, p := range d.Params {
			params = append(params, map[string]any{
				"name": p.Name, "type": p.Type, "required": p.Required, "desc": p.Desc,
			})
		}
		out = append(out, map[string]any{
			"name": d.Name, "category": d.Category, "summary": d.Summary,
			"type": APIKind(d.Name), "params": params, "returns": d.Returns,
			"aliases": d.Aliases,
		})
	}
	return out
}

func (r *Registry) Docs() []Doc { return r.docs }

// standardOneBot lists the OneBot v11 core actions. Anything else this runtime
// exposes is a BreezeFlow extension, which matters when debugging: the two have
// different parameter shapes and error semantics.
var standardOneBot = map[string]bool{
	"send_private_msg": true, "send_group_msg": true, "send_msg": true,
	"delete_msg": true, "get_msg": true, "get_forward_msg": true,
	"send_group_forward_msg": true, "send_private_forward_msg": true,
	"send_like":               true,
	"set_group_kick":          true,
	"set_group_ban":           true,
	"set_group_anonymous_ban": true,
	"set_group_whole_ban":     true,
	"set_group_admin":         true,
	"set_group_anonymous":     true,
	"set_group_card":          true,
	"set_group_name":          true,
	"set_group_leave":         true,
	"set_group_special_title": true,
	"set_friend_add_request":  true,
	"set_group_add_request":   true,
	"get_login_info":          true,
	"get_status":              true,
	"get_version_info":        true,
	"get_friend_list":         true,
	"get_group_list":          true,
	"get_group_info":          true,
	"get_group_at_all_remain": true,
	"get_group_member_info":   true,
	"get_group_member_list":   true,
	"get_group_honor_info":    true,
	"get_group_msg_history":   true,
	"get_private_msg_history": true,
	"get_group_history":       true,
	"get_friend_msg_history":  true,
	"get_group_file_url":      true,
	"get_private_file_url":    true,
	"get_stranger_info":       true,
	"get_cookies":             true,
	"get_csrf_token":          true,
	"get_credentials":         true,
	"get_record":              true,
	"get_image":               true,
	"can_send_image":          true,
	"can_send_record":         true,
	"set_restart":             true,
	"clean_cache":             true,
}

// IsStandard reports whether an action name belongs to the OneBot v11 core.
func IsStandard(name string) bool { return standardOneBot[name] }

// APIKind labels one action for a debugger: "onebot" for the standard set,
// "bf" for an extension this runtime adds.
func APIKind(name string) string {
	if IsStandard(name) {
		return "onebot"
	}
	return "bf"
}

func (r *Registry) Execute(ctx context.Context, e Entry, params map[string]json.RawMessage) model.ActionResult {
	return e.Handler(ctx, params)
}
