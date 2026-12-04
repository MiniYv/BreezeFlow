package onebot

import (
	"context"
	"strings"
	"time"

	"obrt/internal/model"
)

func (e *Engine) handleStatusCommand(ev model.Event) bool {
	if ev.IsSelfSent() || !ev.Kind.IsMessage() {
		return false
	}
	text := strings.TrimSpace(ev.Text)
	if text != "#bf" && text != "#状态" {
		return false
	}
	info := RuntimeInfo{Uptime: time.Duration(e.Status().Time) * time.Second}
	if e.cfg.RuntimeInfo != nil {
		info = e.cfg.RuntimeInfo()
	}
	request := model.SendRequest{Elements: []model.Element{{Type: model.ElemText, Text: formatRuntime(e.AppVersion(), info)}}}
	if ev.GroupID > 0 {
		request.GroupID = ev.GroupID
	} else {
		request.PeerID = ev.UserID
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), e.cfg.CommandTimeout)
		defer cancel()
		if _, err := e.Send(ctx, request); err != nil && e.log != nil {
			e.log.Warnf("status command reply failed: %v", err)
		}
	}()
	return true
}
