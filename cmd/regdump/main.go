package main

// regdump: prints the registered action names to verify the OneBot v11 API set.
import (
	"context"
	"fmt"
	_ "obrt/internal/winconsole"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

type stub struct{}

func (stub) SelfID() int64                  { return 10001 }
func (stub) Identity() (int64, string)      { return 10001, "tester" }
func (stub) Runtime() (bool, bool, int64)   { return true, true, 42 }
func (stub) MediaURL(string) (string, bool) { return "", false }
func (stub) MessageFormat() string          { return "array" }
func (stub) AppVersion() string             { return "BreezeFlow/0.1" }
func (stub) InjectEvent(ev model.Event)     {}
func (stub) HasAction(string) bool          { return true }
func (stub) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (stub) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, fmt.Errorf("forward nodes unsupported in regdump")
}
func (stub) Delete(context.Context, model.DeleteRequest) error { return nil }
func (stub) Poke(context.Context, model.PokeRequest) error     { return nil }
func (stub) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (stub) ReplyTarget(int32) (int64, bool)                     { return 0, false }
func (stub) Friends(context.Context) ([]model.Friend, error)     { return nil, nil }
func (stub) Groups(context.Context, bool) ([]model.Group, error) { return nil, nil }
func (stub) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (stub) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}

// Group admin methods exist only to satisfy the Deps interface; regdump prints
// action names and never calls them.
func (stub) KickMember(context.Context, int64, int64, bool) error           { return nil }
func (stub) BanMember(context.Context, int64, int64, int32) error           { return nil }
func (stub) WholeBan(context.Context, int64, bool) error                    { return nil }
func (stub) RenameGroup(context.Context, int64, string) error               { return nil }
func (stub) SetGroupAdmin(context.Context, int64, int64, bool) error        { return nil }
func (stub) LeaveGroup(context.Context, int64, bool) error                  { return nil }
func (stub) HandleGroupRequest(context.Context, string, bool, string) error { return nil }

func (stub) Lookup(int32) (model.MessageRecord, bool) { return model.MessageRecord{}, false }
func (stub) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return nil, nil
}
func (stub) SetMemberCard(context.Context, int64, int64, string) error { return nil }
func (stub) History(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}

func (stub) PrivateHistory(ctx context.Context, userID int64, count int) ([]map[string]any, error) {
	return nil, nil
}

func main() {
	r := actions.Build(stub{})
	fmt.Println(r.Names())
}
func (stub) UserNick(context.Context, int64) (string, error) { return "", nil }
