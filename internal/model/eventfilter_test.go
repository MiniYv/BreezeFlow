package model

import "testing"

func testFilter(mode string, entries ...EventFilterEntry) EventFilter {
	f := EventFilter{Version: EventFilterVersion, Enabled: true, Mode: mode, Entries: entries}
	f.Normalize()
	return f
}

func TestEventFilterBlacklistDropsListedOnly(t *testing.T) {
	f := testFilter(EventFilterModeBlacklist,
		EventFilterEntry{Kind: EventFilterPrivate, UIN: 100},
		EventFilterEntry{Kind: EventFilterGroup, UIN: 300},
	)
	// Listed private peer and listed group are dropped.
	if !f.Drop(Event{Kind: KindFriendMessage, UserID: 100, SelfUIN: 1}) {
		t.Fatal("listed private message must be dropped")
	}
	if !f.Drop(Event{Kind: KindGroupMessage, GroupID: 300, UserID: 100}) {
		t.Fatal("listed group message must be dropped")
	}
	// A listed private peer speaking inside a group is still group traffic.
	if f.Drop(Event{Kind: KindGroupMessage, GroupID: 301, UserID: 100}) {
		t.Fatal("private entry must not drop an unlisted group's message")
	}
	// Unlisted subjects pass.
	if f.Drop(Event{Kind: KindFriendMessage, UserID: 101}) {
		t.Fatal("unlisted private message must pass")
	}
	if f.Drop(Event{Kind: KindGroupMessage, GroupID: 301, UserID: 5}) {
		t.Fatal("unlisted group message must pass")
	}
}

func TestEventFilterWhitelistDropsUnlisted(t *testing.T) {
	f := testFilter(EventFilterModeWhitelist,
		EventFilterEntry{Kind: EventFilterPrivate, UIN: 100},
		EventFilterEntry{Kind: EventFilterGroup, UIN: 300},
	)
	if f.Drop(Event{Kind: KindFriendMessage, UserID: 100}) {
		t.Fatal("whitelisted private must pass")
	}
	if f.Drop(Event{Kind: KindGroupMessage, GroupID: 300, UserID: 9}) {
		t.Fatal("whitelisted group must pass")
	}
	if !f.Drop(Event{Kind: KindFriendMessage, UserID: 101}) {
		t.Fatal("unlisted private must be dropped in whitelist mode")
	}
	if !f.Drop(Event{Kind: KindGroupMessage, GroupID: 301, UserID: 100}) {
		t.Fatal("unlisted group must be dropped in whitelist mode")
	}
}

func TestEventFilterEmptyWhitelistDropsEverything(t *testing.T) {
	f := testFilter(EventFilterModeWhitelist)
	if !f.Drop(Event{Kind: KindFriendMessage, UserID: 100}) {
		t.Fatal("empty whitelist must drop private messages")
	}
	if !f.Drop(Event{Kind: KindGroupMessage, GroupID: 300, UserID: 100}) {
		t.Fatal("empty whitelist must drop group messages")
	}
}

func TestEventFilterDisabledAndNonMessageEventsPass(t *testing.T) {
	f := testFilter(EventFilterModeBlacklist, EventFilterEntry{Kind: EventFilterPrivate, UIN: 100}, EventFilterEntry{Kind: EventFilterGroup, UIN: 300})
	if f.Drop(Event{Kind: KindFriendRequest, UserID: 100}) {
		t.Fatal("friend requests are never dropped")
	}
	if f.Drop(Event{Kind: KindGroupRecall, GroupID: 300}) {
		t.Fatal("recalls are never dropped")
	}
	if f.Drop(Event{Kind: KindGroupInvite, GroupID: 300, UserID: 100}) {
		t.Fatal("group invites are never dropped")
	}
	f.Enabled = false
	if f.Drop(Event{Kind: KindFriendMessage, UserID: 100}) {
		t.Fatal("disabled filter must not drop")
	}
}

func TestEventFilterNeverDropsSelfEcho(t *testing.T) {
	f := testFilter(EventFilterModeBlacklist,
		EventFilterEntry{Kind: EventFilterPrivate, UIN: 100},
		EventFilterEntry{Kind: EventFilterGroup, UIN: 300},
	)
	if f.Drop(Event{Kind: KindGroupMessage, GroupID: 300, UserID: 7, SelfUIN: 7}) {
		t.Fatal("own group echo must pass")
	}
	if f.Drop(Event{Kind: KindFriendMessage, UserID: 7, PeerID: 100, SelfUIN: 7}) {
		t.Fatal("own private echo must pass")
	}
}

func TestEventFilterSelfEchoUsesPeerForOtherParty(t *testing.T) {
	f := testFilter(EventFilterModeBlacklist, EventFilterEntry{Kind: EventFilterPrivate, UIN: 100})
	// Not self (UserID != SelfUIN): peer is 100, must drop.
	if !f.Drop(Event{Kind: KindFriendMessage, UserID: 100, SelfUIN: 7}) {
		t.Fatal("incoming private from listed uin must drop")
	}
	// Self echo carries SelfUIN and PeerID 100; it must not be counted.
	if f.Drop(Event{Kind: KindFriendMessage, UserID: 7, PeerID: 100, SelfUIN: 7}) {
		t.Fatal("self echo must pass")
	}
}

func TestEventFilterUnresolvedUINIsFailClosedInWhitelist(t *testing.T) {
	wl := testFilter(EventFilterModeWhitelist, EventFilterEntry{Kind: EventFilterPrivate, UIN: 100})
	if !wl.Drop(Event{Kind: KindFriendMessage, UserID: 0, SelfUIN: 7}) {
		t.Fatal("unresolved private uin must drop in whitelist")
	}
	if !wl.Drop(Event{Kind: KindGroupMessage, GroupID: 0, UserID: 5}) {
		t.Fatal("unresolved group id must drop in whitelist")
	}
	bl := testFilter(EventFilterModeBlacklist, EventFilterEntry{Kind: EventFilterPrivate, UIN: 100})
	if bl.Drop(Event{Kind: KindFriendMessage, UserID: 0, SelfUIN: 7}) {
		t.Fatal("unresolved uin cannot match a blacklist")
	}
}

func TestEventFilterUIDStringsNeverMatch(t *testing.T) {
	f := testFilter(EventFilterModeBlacklist, EventFilterEntry{Kind: EventFilterPrivate, UIN: 100})
	// A message whose UserID is 0 but peer uid text exists must not match by uid.
	if f.Drop(Event{Kind: KindFriendMessage, UserID: 0, Nick: "u_abc"}) {
		t.Fatal("uid strings must not be treated as uin matches")
	}
}

func TestEventFilterValidateRejectsBadEntries(t *testing.T) {
	bad := []EventFilter{
		{Version: EventFilterVersion, Mode: "nope"},
		{Version: EventFilterVersion, Mode: EventFilterModeBlacklist, Entries: []EventFilterEntry{{Kind: "weird", UIN: 1}}},
		{Version: EventFilterVersion, Mode: EventFilterModeBlacklist, Entries: []EventFilterEntry{{Kind: EventFilterPrivate, UIN: 0}}},
	}
	for i, f := range bad {
		if err := f.Validate(); err == nil {
			t.Fatalf("case %d must fail validation", i)
		}
	}
}

func TestParseEventFilterUINs(t *testing.T) {
	uins, invalid := ParseEventFilterUINs(" 123456, 654321 ,123456, abc, 0, 99 ")
	if len(uins) != 3 || uins[0] != 123456 || uins[1] != 654321 || uins[2] != 99 {
		t.Fatalf("uins = %v", uins)
	}
	if len(invalid) != 2 || invalid[0] != "abc" || invalid[1] != "0" {
		t.Fatalf("invalid = %v", invalid)
	}
}

func TestEventFilterNormalizeDedupesAndSorts(t *testing.T) {
	f := EventFilter{Enabled: true, Mode: " BLACKLIST ", Entries: []EventFilterEntry{
		{Kind: "GROUP", UIN: 20},
		{Kind: "private", UIN: 30},
		{Kind: "group", UIN: 20},
		{Kind: "private", UIN: 0},
	}}
	f.Normalize()
	if f.Version != EventFilterVersion || f.Mode != EventFilterModeBlacklist {
		t.Fatalf("normalized header = %+v", f.Version)
	}
	if len(f.Entries) != 2 {
		t.Fatalf("entries = %+v", f.Entries)
	}
	if f.Entries[0].Kind != EventFilterGroup || f.Entries[0].UIN != 20 {
		t.Fatalf("order = %+v", f.Entries)
	}
	if f.Entries[0].NameSource != EventFilterNameAPI {
		t.Fatalf("nameSource = %q", f.Entries[0].NameSource)
	}
}

func TestEventFilterScopesEntriesPerAccount(t *testing.T) {
	f := &EventFilter{
		Version: EventFilterVersion,
		Enabled: true,
		Mode:    EventFilterModeBlacklist,
		Entries: []EventFilterEntry{
			{Kind: EventFilterGroup, Account: 111, UIN: 900, NameSource: EventFilterNameAPI},
			{Kind: EventFilterGroup, Account: 222, UIN: 901, NameSource: EventFilterNameAPI},
		},
	}
	f.Normalize()
	if err := f.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	group := func(self, gid int64) Event {
		return Event{Kind: KindGroupMessage, SelfUIN: self, GroupID: gid, GroupName: "g"}
	}
	// Each account only drops its own listed group.
	if !f.Drop(group(111, 900)) {
		t.Fatal("account 111 should drop its listed group")
	}
	if f.Drop(group(111, 901)) {
		t.Fatal("account 111 must not drop another account's entry")
	}
	if f.Drop(group(222, 900)) {
		t.Fatal("account 222 must not drop another account's entry")
	}
	if !f.Drop(group(222, 901)) {
		t.Fatal("account 222 should drop its listed group")
	}
	// An entry without an account applies to every account.
	f.Entries = append(f.Entries, EventFilterEntry{Kind: EventFilterGroup, UIN: 902, NameSource: EventFilterNameAPI})
	f.Normalize()
	if !f.Drop(group(111, 902)) || !f.Drop(group(222, 902)) {
		t.Fatal("global entry must apply to every account")
	}
}
