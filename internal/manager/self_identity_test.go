package manager

import "testing"

func TestSetSelfIdentityBindsForwardAccount(t *testing.T) {
	link := newQQLink(nil, nil, "")
	link.SetSelfIdentity(10001, "tester")
	link.mu.Lock()
	uin, cfgUIN, nick, cfgNick := link.selfUIN, link.cfgUIN, link.nick, link.cfgNick
	link.mu.Unlock()
	if uin != 10001 || cfgUIN != 10001 || nick != "tester" || cfgNick != "tester" {
		t.Fatalf("identity state: self=%d cfg=%d nick=%q cfgNick=%q", uin, cfgUIN, nick, cfgNick)
	}
}
