package qq

// profile_status_host.go — presence and profile mutations. Each method maps one
// capability interface onto a single atomic bridge call; the bridge resolves the
// native service and reports QQ's own rejection text as an error.

import (
	"context"
	"strconv"
	"strings"
)

// OnlineClients returns the logged-in account's online device snapshot, already
// shaped by the bridge into OneBot's {app_id, device_name, device_kind} entries.
func (s *Service) OnlineClients(ctx context.Context) ([]map[string]any, error) {
	return s.onlineClients(ctx)
}

// OnlineClientsNoCache skips the goq device cache when noCache is set.
func (s *Service) OnlineClientsNoCache(ctx context.Context, noCache bool) ([]map[string]any, error) {
	if !noCache {
		return s.onlineClients(ctx)
	}
	return s.onlineClients(ctx, true)
}

func (s *Service) onlineClients(ctx context.Context, args ...any) ([]map[string]any, error) {
	var reply struct {
		Clients []map[string]any `json:"clients"`
		Err     string           `json:"err"`
	}
	if err := s.Call("getOnLineDev", args...).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.Clients == nil {
		reply.Clients = []map[string]any{}
	}
	return reply.Clients, nil
}

// SetOnlineStatus sets the presence status (10 online, 40 invisible, ...).
func (s *Service) SetOnlineStatus(ctx context.Context, status, extStatus, batteryStatus int) error {
	var out map[string]any
	if err := s.Call("setStatus", status, extStatus, batteryStatus).Do(ctx, &out); err != nil {
		return err
	}
	return nil
}

// SetInputStatus shows or clears a typing hint in one conversation. A private
// peer is an account number and must be resolved to the uid the protocol uses.
func (s *Service) SetInputStatus(ctx context.Context, chatType int, peer int64, eventType int) error {
	target := strconv.FormatInt(peer, 10)
	if chatType == ChatPrivate {
		uid, err := s.ResolveUID(target)
		if err != nil {
			return err
		}
		target = uid
	}
	var out map[string]any
	if err := s.Call("sendShowInputStatusReq", chatType, eventType, target).Do(ctx, &out); err != nil {
		return err
	}
	return nil
}

// SetSelfLongNick updates the personal signature (long nickname).
func (s *Service) SetSelfLongNick(ctx context.Context, longNick string) error {
	var out map[string]any
	if err := s.Call("setLongNick", longNick).Do(ctx, &out); err != nil {
		return err
	}
	return nil
}

// SetQQProfile updates profile fields. Empty strings and sex -1 mean "leave
// unchanged", so only the fields actually set are forwarded; birthday is
// YYYY-MM-DD and is split into the three parts the bridge expects.
func (s *Service) SetQQProfile(ctx context.Context, nickname, note string, sex int, birthday string) error {
	arg := map[string]any{}
	if nickname != "" {
		arg["nick"] = nickname
	}
	if note != "" {
		arg["longNick"] = note
	}
	if sex >= 0 {
		arg["sex"] = sex
	}
	if birthday != "" {
		if year, month, day, ok := splitBirthday(birthday); ok {
			arg["birthday"] = map[string]any{"year": year, "month": month, "day": day}
		}
	}
	var out map[string]any
	if err := s.Call("modifyProfile", arg).Do(ctx, &out); err != nil {
		return err
	}
	return nil
}

// splitBirthday turns YYYY-MM-DD into its three parts.
func splitBirthday(s string) (year, month, day string, ok bool) {
	parts := strings.Split(s, "-")
	if len(parts) != 3 {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}
