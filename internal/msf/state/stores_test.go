package state

import (
	"fmt"
	"math"
	"strconv"
	"sync"
	"testing"
)

// deterministic LCG for property tests (pure stdlib, reproducible across Go versions).
type testPRNG struct {
	s uint64
}

func newTestPRNG(seed uint64) *testPRNG {
	return &testPRNG{s: seed}
}

func (r *testPRNG) next() uint64 {
	r.s = r.s*6364136223846793005 + 1442695040888963407
	return r.s
}

func (r *testPRNG) intN(n int) int {
	return int(r.next() % uint64(n))
}

func assertUidMapInvariants(t *testing.T, m *UidMap) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.uinToNode) > m.maxEntries {
		t.Fatalf("UidMap size %d exceeds maxEntries %d", len(m.uinToNode), m.maxEntries)
	}
	if len(m.uinToNode) != len(m.uidToUin) {
		t.Fatalf("UidMap bijection broken: len(uinToNode)=%d != len(uidToUin)=%d", len(m.uinToNode), len(m.uidToUin))
	}
	for uin, node := range m.uinToNode {
		if node.uin != uin {
			t.Fatalf("UidMap node.uin=%d != key=%d", node.uin, uin)
		}
		if rev, ok := m.uidToUin[node.uid]; !ok || rev != uin {
			t.Fatalf("UidMap reverse index mismatch for uin=%d uid=%q: rev=%d ok=%v", uin, node.uid, rev, ok)
		}
	}
	for uid, uin := range m.uidToUin {
		node, ok := m.uinToNode[uin]
		if !ok || node.uid != uid {
			t.Fatalf("UidMap dangling reverse entry uid=%q -> uin=%d", uid, uin)
		}
	}
	count := 0
	var prev *uidNode
	for cur := m.head; cur != nil; cur = cur.next {
		if cur.prev != prev {
			t.Fatalf("UidMap broken prev pointer at uin=%d", cur.uin)
		}
		prev = cur
		count++
	}
	if prev != m.tail {
		t.Fatalf("UidMap tail mismatch")
	}
	if count != len(m.uinToNode) {
		t.Fatalf("UidMap list count %d != map len %d", count, len(m.uinToNode))
	}
}

func TestUidMapBidirectionalLRUAndSyncEviction(t *testing.T) {
	t.Parallel()

	def := NewUidMap(0)
	if def.maxEntries != DefaultUidMapCapacity {
		t.Fatalf("default capacity=%d, want %d", def.maxEntries, DefaultUidMapCapacity)
	}

	m := NewUidMap(2)
	// Invalid inputs are ignored.
	m.Remember(0, "u_zero")
	m.Remember(-1, "u_neg")
	m.Remember(10001, "   ")
	if m.Len() != 0 {
		t.Fatalf("invalid entries should be ignored, len=%d", m.Len())
	}

	m.Remember(10001, " u_10001 ")
	m.Remember(10002, "u_10002")
	assertUidMapInvariants(t, m)

	// Refresh 10001 via reverse lookup (GetUIN).
	if uin, ok := m.GetUIN("u_10001"); !ok || uin != 10001 {
		t.Fatalf("GetUIN(u_10001)=%d,%v want 10001,true", uin, ok)
	}
	// Inserting 10003 must evict 10002 from BOTH maps.
	m.Remember(10003, "u_10003")
	assertUidMapInvariants(t, m)
	if _, ok := m.GetUID(10002); ok {
		t.Fatal("10002 should have been evicted")
	}
	if _, ok := m.GetUIN("u_10002"); ok {
		t.Fatal("u_10002 reverse index should have been evicted")
	}

	// Overwrite UIN -> new UID cleans old UID.
	m.Remember(10001, "u_10001_v2")
	assertUidMapInvariants(t, m)
	if _, ok := m.GetUIN("u_10001"); ok {
		t.Fatal("stale u_10001 should be removed on overwrite")
	}
	if uin, ok := m.GetUIN("u_10001_v2"); !ok || uin != 10001 {
		t.Fatalf("expected 10001 for u_10001_v2, got %d,%v", uin, ok)
	}

	// Overwrite UID -> new UIN cleans old UIN.
	m.Remember(10004, "u_10001_v2")
	assertUidMapInvariants(t, m)
	if _, ok := m.GetUID(10001); ok {
		t.Fatal("stale 10001 should be removed when UID reassigned to 10004")
	}

	if !m.DeleteUID("u_10001_v2") || m.DeleteUID("u_10001_v2") {
		t.Fatal("DeleteUID return value mismatch")
	}
	assertUidMapInvariants(t, m)

	m.Clear()
	if m.Len() != 0 {
		t.Fatalf("expected empty after Clear, got %d", m.Len())
	}
	assertUidMapInvariants(t, m)
}

func TestUidMapPropertyZeroResidue(t *testing.T) {
	t.Parallel()

	rng := newTestPRNG(0x55aa01)
	m := NewUidMap(16)
	for i := 0; i < 2000; i++ {
		op := rng.intN(6)
		uin := int64(10001 + rng.intN(40))
		uid := fmt.Sprintf("u_%d", rng.intN(40))
		switch op {
		case 0, 1, 2:
			m.Remember(uin, uid)
		case 3:
			m.GetUID(uin)
		case 4:
			m.GetUIN(uid)
		case 5:
			if i%2 == 0 {
				m.DeleteUIN(uin)
			} else {
				m.DeleteUID(uid)
			}
		}
		assertUidMapInvariants(t, m)
	}
}

func TestUidMapConcurrent(t *testing.T) {
	t.Parallel()

	m := NewUidMap(64)
	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				uin := int64(10001 + (g*31+i)%100)
				uid := fmt.Sprintf("u_%d", (g*17+i)%100)
				m.Remember(uin, uid)
				_, _ = m.GetUID(uin)
				_, _ = m.GetUIN(uid)
				if i%50 == 0 {
					m.DeleteUIN(uin)
				}
			}
		}()
	}
	wg.Wait()
	assertUidMapInvariants(t, m)
}

func assertMessageStoreInvariants(t *testing.T, s *MessageStore) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.byID) > s.maxEntries {
		t.Fatalf("MessageStore size %d exceeds maxEntries %d", len(s.byID), s.maxEntries)
	}
	if len(s.bySeq) > len(s.byID) {
		t.Fatalf("MessageStore bySeq (%d) exceeds byID (%d)", len(s.bySeq), len(s.byID))
	}
	if len(s.byUID) > len(s.byID) {
		t.Fatalf("MessageStore byUID (%d) exceeds byID (%d)", len(s.byUID), len(s.byID))
	}
	for id, node := range s.byID {
		if id < 1 || id > MaxMessageID {
			t.Fatalf("MessageStore invalid id %d", id)
		}
		if node.msg.MessageID != id {
			t.Fatalf("MessageStore node.msg.MessageID=%d != key=%d", node.msg.MessageID, id)
		}
		if node.msg.MsgSeq > 0 {
			sk := msgSeqKey{chatType: node.msg.ChatType, peerID: node.msg.PeerID, msgSeq: node.msg.MsgSeq}
			if gotID, ok := s.bySeq[sk]; !ok || gotID != id {
				t.Fatalf("MessageStore bySeq mismatch for id=%d sk=%+v: got=%d ok=%v", id, sk, gotID, ok)
			}
		}
	}
	for sk, id := range s.bySeq {
		node, ok := s.byID[id]
		if !ok {
			t.Fatalf("MessageStore dangling bySeq %+v -> %d", sk, id)
		}
		wantSK := msgSeqKey{chatType: node.msg.ChatType, peerID: node.msg.PeerID, msgSeq: node.msg.MsgSeq}
		if wantSK != sk {
			t.Fatalf("MessageStore stale bySeq %+v points to %+v", sk, wantSK)
		}
	}
	for uid, id := range s.byUID {
		node, ok := s.byID[id]
		if !ok {
			t.Fatalf("MessageStore dangling byUID %q -> %d", uid, id)
		}
		if node.msg.MsgUID != uid {
			t.Fatalf("MessageStore stale byUID %q points to msg with uid %q", uid, node.msg.MsgUID)
		}
	}
	count := 0
	var prev *msgNode
	for cur := s.head; cur != nil; cur = cur.next {
		if cur.prev != prev {
			t.Fatalf("MessageStore broken prev pointer at id=%d", cur.msg.MessageID)
		}
		prev = cur
		count++
	}
	if prev != s.tail || count != len(s.byID) {
		t.Fatalf("MessageStore list integrity broken: count=%d len=%d", count, len(s.byID))
	}
}

func TestMessageStoreTriIndexReuseEvictionAndWraparound(t *testing.T) {
	t.Parallel()

	if got := FormatSeqKey(ChatTypeGroup, 500, 12); got != "2:500:12" {
		t.Fatalf("FormatSeqKey=%q, want 2:500:12", got)
	}

	def := NewMessageStore(-1)
	if def.maxEntries != DefaultMessageStoreCapacity {
		t.Fatalf("default capacity=%d, want %d", def.maxEntries, DefaultMessageStoreCapacity)
	}

	s := NewMessageStore(2)
	m1 := s.Remember(StoredMessage{ChatType: ChatTypeGroup, PeerID: 500, MsgSeq: 10, MsgUID: "muid_1", RawMessage: "a"})
	m2 := s.Remember(StoredMessage{ChatType: ChatTypeGroup, PeerID: 500, MsgSeq: 11, MsgUID: "muid_2", RawMessage: "b"})
	if m1.MessageID != 1 || m2.MessageID != 2 {
		t.Fatalf("expected monotonic IDs 1,2 got %d,%d", m1.MessageID, m2.MessageID)
	}

	// Same (ChatType, PeerID, MsgSeq) reuses MessageID=1 and cleans old MsgUID "muid_1".
	m1Updated := s.Remember(StoredMessage{ChatType: ChatTypeGroup, PeerID: 500, MsgSeq: 10, MsgUID: "muid_1_new", RawMessage: "a2"})
	if m1Updated.MessageID != m1.MessageID {
		t.Fatalf("expected reuse of id %d, got %d", m1.MessageID, m1Updated.MessageID)
	}
	if _, ok := s.GetByUID("muid_1"); ok {
		t.Fatal("stale muid_1 should be cleaned on update")
	}
	if got, ok := s.GetByKey("muid_1_new"); !ok || got.RawMessage != "a2" {
		t.Fatalf("GetByKey(muid_1_new)=%+v,%v", got, ok)
	}
	if got, ok := s.GetByKey("1"); !ok || got.MessageID != 1 {
		t.Fatalf("GetByKey(1)=%+v,%v", got, ok)
	}

	// m1 was just touched; inserting m3 evicts m2 and ALL of m2's indexes.
	m3 := s.Remember(StoredMessage{ChatType: ChatTypePrivate, PeerID: 10001, MsgSeq: 7, MsgUID: "muid_3", RawMessage: "c"})
	if m3.MessageID != 3 || s.Len() != 2 {
		t.Fatalf("unexpected m3=%+v len=%d", m3, s.Len())
	}
	if _, ok := s.GetByID(m2.MessageID); ok {
		t.Fatal("m2 should be evicted from byID")
	}
	if _, ok := s.GetBySeq(ChatTypeGroup, 500, 11); ok {
		t.Fatal("m2 should be evicted from bySeq")
	}
	if _, ok := s.GetByUID("muid_2"); ok {
		t.Fatal("m2 should be evicted from byUID")
	}
	assertMessageStoreInvariants(t, s)

	// MarkDeleted and MarkDeletedByKey.
	if !s.MarkDeleted(m1.MessageID) {
		t.Fatal("MarkDeleted(1) should succeed")
	}
	if got, ok := s.GetByID(m1.MessageID); !ok || !got.Deleted {
		t.Fatalf("expected m1 deleted, got %+v,%v", got, ok)
	}
	if !s.MarkDeletedByKey("muid_3") {
		t.Fatal("MarkDeletedByKey(muid_3) should succeed")
	}
	if got, ok := s.GetBySeq(ChatTypePrivate, 10001, 7); !ok || !got.Deleted {
		t.Fatalf("expected m3 deleted, got %+v,%v", got, ok)
	}
	if s.MarkDeleted(9999) {
		t.Fatal("MarkDeleted(9999) should fail")
	}

	vals := s.Values()
	if len(vals) != 2 || vals[0].MessageID != m1.MessageID || vals[1].MessageID != m3.MessageID {
		t.Fatalf("unexpected Values order: %+v", vals)
	}

	// Wrap-around at MaxMessageID (0x7fffffff -> 1), skipping occupied ID 1.
	wrap := NewMessageStore(4)
	kept := wrap.Remember(StoredMessage{MessageID: 1, ChatType: ChatTypeGroup, PeerID: 500, MsgSeq: 1})
	edge := wrap.Remember(StoredMessage{MessageID: MaxMessageID, ChatType: ChatTypeGroup, PeerID: 500, MsgSeq: 2})
	next := wrap.Remember(StoredMessage{ChatType: ChatTypeGroup, PeerID: 500, MsgSeq: 3})
	if kept.MessageID != 1 || edge.MessageID != MaxMessageID || next.MessageID != 2 {
		t.Fatalf("wraparound failed: kept=%d edge=%d next=%d", kept.MessageID, edge.MessageID, next.MessageID)
	}
	assertMessageStoreInvariants(t, wrap)

	s.Clear()
	if s.Len() != 0 {
		t.Fatalf("expected empty after Clear, got %d", s.Len())
	}
	assertMessageStoreInvariants(t, s)
}

func TestMessageStorePropertyAndConcurrent(t *testing.T) {
	t.Parallel()

	rng := newTestPRNG(0xdeadbeef)
	s := NewMessageStore(12)
	for i := 0; i < 2000; i++ {
		op := rng.intN(7)
		ct := ChatTypePrivate
		if rng.intN(2) == 1 {
			ct = ChatTypeGroup
		}
		peer := int64(500 + rng.intN(5))
		seq := int64(rng.intN(20)) // includes 0 (unsequenced)
		uid := ""
		if rng.intN(3) != 0 {
			uid = fmt.Sprintf("mu_%d", rng.intN(25))
		}
		switch op {
		case 0, 1, 2:
			var explicitID int32
			if rng.intN(5) == 0 {
				explicitID = int32(1 + rng.intN(20))
			}
			s.Remember(StoredMessage{
				MessageID:  explicitID,
				ChatType:   ct,
				PeerID:     peer,
				MsgSeq:     seq,
				MsgUID:     uid,
				RawMessage: fmt.Sprintf("m-%d", i),
			})
		case 3:
			_, _ = s.GetBySeq(ct, peer, seq)
		case 4:
			_, _ = s.GetByUID(uid)
		case 5:
			_, _ = s.GetByKey(strconv.Itoa(1 + rng.intN(30)))
		case 6:
			_ = s.MarkDeleted(int32(1 + rng.intN(30)))
		}
		assertMessageStoreInvariants(t, s)
	}

	// Concurrency stress test.
	cs := NewMessageStore(64)
	var wg sync.WaitGroup
	for g := 0; g < 10; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				m := cs.Remember(StoredMessage{
					ChatType: ChatTypeGroup,
					PeerID:   int64(500 + g%3),
					MsgSeq:   int64(1 + (g*13+i)%120),
					MsgUID:   fmt.Sprintf("uid_%d_%d", g%3, i%80),
				})
				_, _ = cs.GetByID(m.MessageID)
				_, _ = cs.GetBySeq(m.ChatType, m.PeerID, m.MsgSeq)
				_, _ = cs.GetByKey(m.MsgUID)
				if i%10 == 0 {
					cs.MarkDeleted(m.MessageID)
				}
			}
		}()
	}
	wg.Wait()
	assertMessageStoreInvariants(t, cs)
}

func TestRequestStoreAndStatelessFlags(t *testing.T) {
	t.Parallel()

	def := NewRequestStore(0)
	if def.maxEntries != DefaultRequestStoreCapacity {
		t.Fatalf("default RequestStore capacity=%d, want %d", def.maxEntries, DefaultRequestStoreCapacity)
	}

	rs := NewRequestStore(2)
	rs.Remember(StoredRequest{Kind: RequestKindFriend, Flag: "", UserID: 1})
	if rs.Len() != 0 {
		t.Fatal("empty flag should not be stored")
	}

	rs.Remember(StoredRequest{Kind: RequestKindFriend, Flag: "f1", UserID: 10001, UserUID: "u_10001"})
	rs.Remember(StoredRequest{Kind: RequestKindGroup, SubType: GroupRequestAdd, Flag: "g1", GroupID: 500, UserID: 10002, ReqSeq: 77})
	// Refresh f1 LRU via Get.
	if got, ok := rs.Get("f1"); !ok || got.UserID != 10001 {
		t.Fatalf("Get(f1)=%+v,%v", got, ok)
	}
	rs.Remember(StoredRequest{Kind: RequestKindGroup, SubType: GroupRequestInvite, Flag: "g2", GroupID: 600, UserID: 10003, ReqSeq: 88})
	if rs.Len() != 2 {
		t.Fatalf("expected len=2, got %d", rs.Len())
	}
	if _, ok := rs.Get("g1"); ok {
		t.Fatal("g1 should have been evicted")
	}
	if !rs.Delete("f1") || rs.Delete("f1") {
		t.Fatal("Delete(f1) return value mismatch")
	}
	rs.Clear()
	if rs.Len() != 0 {
		t.Fatal("expected empty RequestStore after Clear")
	}

	// Friend request flag round-trip including ':' and UTF-8 in UID.
	fFlag := EncodeFriendRequestFlag(10001, "u:foo/bar+baz 测%试", math.MaxUint64)
	if fFlag != "msf:friend:10001:18446744073709551615:u%3Afoo%2Fbar%2Bbaz%20%E6%B5%8B%25%E8%AF%95" {
		t.Fatalf("unexpected encoded friend flag: %q", fFlag)
	}
	pf, ok := ParseFriendRequestFlag("  " + fFlag + "  ")
	if !ok || pf.UserID != 10001 || pf.Seq != math.MaxUint64 || pf.UserUID != "u:foo/bar+baz 测%试" {
		t.Fatalf("ParseFriendRequestFlag failed: %+v ok=%v", pf, ok)
	}
	// Legacy friend flag.
	if lf, ok := ParseFriendRequestFlag("friend:10001:u_legacy%3A1"); !ok || lf.UserID != 10001 || lf.Seq != 0 || lf.UserUID != "u_legacy:1" {
		t.Fatalf("legacy ParseFriendRequestFlag failed: %+v ok=%v", lf, ok)
	}
	// Friend flag rejects uint64 overflow, bad percent, zero+empty, wrong arity.
	overflowSeq := "18446744073709551616"
	for _, bad := range []string{
		"",
		"msf:friend:100:" + overflowSeq + ":u_1",
		"msf:friend:0:1:",
		"msf:friend:100:1:%ZZ",
		"msf:friend:-1:1:u_1",
		"msf:friend:100:1:u_1:extra",
		"unknown:1:2",
	} {
		if got, ok := ParseFriendRequestFlag(bad); ok {
			t.Fatalf("ParseFriendRequestFlag(%q) should fail, got %+v", bad, got)
		}
	}

	// Group request flag round-trip (add & invite, max uint64, 6-part, compact).
	gFlag := EncodeGroupRequestFlag(GroupRequestInvite, 888, math.MaxUint64, 22, 10001)
	if gFlag != "msf:group:invite:888:18446744073709551615:22:10001" {
		t.Fatalf("unexpected encoded group flag: %q", gFlag)
	}
	pg, ok := ParseGroupRequestFlag(gFlag)
	if !ok || pg.SubType != GroupRequestInvite || pg.GroupID != 888 || pg.Seq != math.MaxUint64 || !pg.HasEventType || pg.EventType != 22 || pg.UserID != 10001 {
		t.Fatalf("ParseGroupRequestFlag failed: %+v ok=%v", pg, ok)
	}
	if pg6, ok := ParseGroupRequestFlag("msf:group:add:500:42:1"); !ok || pg6.SubType != GroupRequestAdd || pg6.UserID != 0 || pg6.EventType != 1 {
		t.Fatalf("6-part ParseGroupRequestFlag failed: %+v ok=%v", pg6, ok)
	}
	if pgSimple, ok := ParseGroupRequestFlag("500:42:7"); !ok || pgSimple.GroupID != 500 || pgSimple.Seq != 42 || !pgSimple.HasEventType || pgSimple.EventType != 7 {
		t.Fatalf("compact ParseGroupRequestFlag failed: %+v ok=%v", pgSimple, ok)
	}
	if pgSimple2, ok := ParseGroupRequestFlag("500:42"); !ok || pgSimple2.GroupID != 500 || pgSimple2.Seq != 42 || pgSimple2.HasEventType {
		t.Fatalf("2-part compact ParseGroupRequestFlag failed: %+v ok=%v", pgSimple2, ok)
	}
	for _, bad := range []string{
		"",
		"msf:group:add:100:" + overflowSeq + ":1:1",
		"100:" + overflowSeq,
		"msf:group:other:100:1:1:1",
		"msf:group:add:0:1:1:1",
		"msf:group:add:100:0:1:1",
		"msf:group:add:100:1:-1:1",
		"msf:group:add:100:1",
	} {
		if got, ok := ParseGroupRequestFlag(bad); ok {
			t.Fatalf("ParseGroupRequestFlag(%q) should fail, got %+v", bad, got)
		}
	}

	// Property test: 200 randomized round-trips.
	rng := newTestPRNG(0x443322)
	for i := 0; i < 200; i++ {
		uid := fmt.Sprintf("u:%d/%d+%d", i, rng.intN(100), rng.intN(100))
		uin := int64(1 + rng.intN(100000))
		seq := rng.next()
		if seq == 0 {
			seq = 1
		}
		f := EncodeFriendRequestFlag(uin, uid, seq)
		gotF, ok := ParseFriendRequestFlag(f)
		if !ok || gotF.UserID != uin || gotF.Seq != seq || gotF.UserUID != uid {
			t.Fatalf("friend roundtrip %d failed: %+v ok=%v", i, gotF, ok)
		}
		st := GroupRequestAdd
		if i%2 == 1 {
			st = GroupRequestInvite
		}
		gid := int64(1 + rng.intN(99999))
		evType := rng.intN(50)
		g := EncodeGroupRequestFlag(st, gid, seq, evType, uin)
		gotG, ok := ParseGroupRequestFlag(g)
		if !ok || gotG.SubType != st || gotG.GroupID != gid || gotG.Seq != seq || gotG.EventType != evType || gotG.UserID != uin {
			t.Fatalf("group roundtrip %d failed: %+v ok=%v", i, gotG, ok)
		}
	}
}

func TestSeenEventDeduper(t *testing.T) {
	t.Parallel()

	def := NewSeenEventDeduper(0)
	if def.maxEntries != DefaultSeenDeduperCapacity {
		t.Fatalf("default deduper capacity=%d, want %d", def.maxEntries, DefaultSeenDeduperCapacity)
	}

	d := NewSeenEventDeduper(2)
	if d.Seen("") || d.Len() != 0 {
		t.Fatal("empty key must return false and not consume capacity")
	}
	if d.Seen("k1") {
		t.Fatal("first k1 must be false")
	}
	if d.Seen("k2") {
		t.Fatal("first k2 must be false")
	}
	if !d.Seen("k1") {
		t.Fatal("second k1 must be true and refresh LRU")
	}
	// k3 evicts k2, keeps k1.
	if d.Seen("k3") {
		t.Fatal("first k3 must be false")
	}
	if d.Len() != 2 {
		t.Fatalf("expected len=2, got %d", d.Len())
	}
	if !d.Seen("k1") {
		t.Fatal("k1 should still be present")
	}
	if d.Seen("k2") {
		t.Fatal("k2 was evicted so should return false")
	}
	d.Clear()
	if d.Len() != 0 {
		t.Fatal("expected empty after Clear")
	}

	// Concurrency check.
	cd := NewSeenEventDeduper(128)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				cd.Seen(fmt.Sprintf("ev:%d", (g*11+i)%256))
			}
		}()
	}
	wg.Wait()
	if cd.Len() > 128 {
		t.Fatalf("deduper exceeded maxEntries: %d", cd.Len())
	}
}

func assertMediaTokenStoreInvariants(t *testing.T, s *MediaTokenStore) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.entries) > s.maxEntries {
		t.Fatalf("MediaTokenStore len %d > maxEntries %d", len(s.entries), s.maxEntries)
	}
	for alias, pk := range s.aliasToKey {
		if _, isPrimary := s.entries[alias]; isPrimary {
			t.Fatalf("MediaTokenStore alias %q shadows primary key", alias)
		}
		node, ok := s.entries[pk]
		if !ok {
			t.Fatalf("MediaTokenStore dangling alias %q -> %q", alias, pk)
		}
		found := false
		for _, a := range node.aliases {
			if a == alias {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("MediaTokenStore alias %q -> %q not in node.aliases %v", alias, pk, node.aliases)
		}
	}
	count := 0
	var prev *mediaTokenNode
	for cur := s.head; cur != nil; cur = cur.next {
		if cur.prev != prev {
			t.Fatalf("MediaTokenStore broken prev pointer at %q", cur.key)
		}
		prev = cur
		count++
	}
	if prev != s.tail || count != len(s.entries) {
		t.Fatalf("MediaTokenStore list count %d != entries len %d", count, len(s.entries))
	}
}

func TestMediaTokenStoreLRUAliasSyncAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	def := NewMediaTokenStore(0)
	if def.maxEntries != DefaultMediaTokenCapacity {
		t.Fatalf("default MediaTokenStore capacity=%d, want %d", def.maxEntries, DefaultMediaTokenCapacity)
	}

	store := NewMediaTokenStore(2)
	store.Remember(MediaTokenEntry{FileKey: "k1", FileUUID: "u1", MD5: "m1", URL: "https://example.invalid/a", Aliases: []string{"a1"}})
	store.Remember(MediaTokenEntry{FileKey: "k2", FileUUID: "u2", URL: "https://example.invalid/b"})
	assertMediaTokenStoreInvariants(t, store)

	// Hit via alias refreshes k1 LRU and returns defensive copy.
	hit1, ok := store.Get("u1")
	if !ok || hit1.FileKey != "k1" {
		t.Fatalf("Get(u1)=%+v,%v", hit1, ok)
	}
	hit1.URL = "mutated"
	hit1.Aliases[0] = "mutated-alias"
	again1, _ := store.Get("k1")
	if again1.URL != "https://example.invalid/a" || again1.Aliases[0] != "a1" {
		t.Fatalf("stored entry was mutated by caller: %+v", again1)
	}

	// k3 evicts k2 and its alias u2.
	store.Remember(MediaTokenEntry{FileKey: "k3", FileUUID: "u3"})
	assertMediaTokenStoreInvariants(t, store)
	if store.Len() != 2 {
		t.Fatalf("expected len=2, got %d", store.Len())
	}
	if _, ok := store.Get("k2"); ok {
		t.Fatal("k2 should be evicted")
	}
	if _, ok := store.Get("u2"); ok {
		t.Fatal("u2 alias should be evicted")
	}
	if got, ok := store.Get("k1"); !ok || got.FileKey != "k1" {
		t.Fatal("k1 should still be present")
	}

	// Overwrite k1 with new aliases: old alias u1 cleaned, case variants & custom aliases indexed.
	store.Remember(MediaTokenEntry{
		FileKey:  "k1",
		FileUUID: "u1-new",
		MD5:      "ab12",
		FileName: "AB12.JPG",
		Aliases:  []string{"raw-file.jpg"},
	})
	assertMediaTokenStoreInvariants(t, store)
	if _, ok := store.Get("u1"); ok {
		t.Fatal("old alias u1 should be unlinked")
	}
	for _, alias := range []string{"u1-new", "AB12.JPG", "ab12", "AB12", "raw-file.jpg"} {
		if got, ok := store.Get(alias); !ok || got.FileKey != "k1" {
			t.Fatalf("Get(%q)=%+v,%v want k1", alias, got, ok)
		}
	}

	// Delete via alias removes primary and all aliases.
	if !store.Delete("u1-new") {
		t.Fatal("Delete(u1-new) should succeed")
	}
	assertMediaTokenStoreInvariants(t, store)
	if _, ok := store.Get("k1"); ok {
		t.Fatal("k1 should be deleted")
	}
	if _, ok := store.Get("AB12.JPG"); ok {
		t.Fatal("AB12.JPG alias should be deleted")
	}
	if store.Len() != 1 {
		t.Fatalf("expected len=1, got %d", store.Len())
	}

	store.Clear()
	if store.Len() != 0 {
		t.Fatal("expected empty after Clear")
	}
	if _, ok := store.Get("u3"); ok {
		t.Fatal("u3 should be cleared")
	}
	assertMediaTokenStoreInvariants(t, store)
}

func TestMediaTokenStorePropertyAndConcurrent(t *testing.T) {
	t.Parallel()

	rng := newTestPRNG(0x998877)
	store := NewMediaTokenStore(10)
	for i := 0; i < 1500; i++ {
		op := rng.intN(5)
		pk := fmt.Sprintf("k_%d", rng.intN(20))
		al := fmt.Sprintf("a_%d", rng.intN(25))
		switch op {
		case 0, 1, 2:
			store.Remember(MediaTokenEntry{
				FileKey:  pk,
				FileUUID: al,
				MD5:      fmt.Sprintf("md5_%x", rng.intN(15)),
				Aliases:  []string{fmt.Sprintf("k_%d", rng.intN(20)), fmt.Sprintf("c_%d", rng.intN(20))},
			})
		case 3:
			_, _ = store.Get(al)
		case 4:
			if i%2 == 0 {
				store.Delete(pk)
			} else {
				store.Delete(al)
			}
		}
		assertMediaTokenStoreInvariants(t, store)
	}

	// Concurrency stress test.
	cStore := NewMediaTokenStore(32)
	var wg sync.WaitGroup
	for g := 0; g < 10; g++ {
		g := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				pk := fmt.Sprintf("k_%d", (g*7+i)%50)
				uuid := fmt.Sprintf("u_%d", (g*13+i)%50)
				cStore.Remember(MediaTokenEntry{FileKey: pk, FileUUID: uuid, MD5: fmt.Sprintf("m%d", i%20)})
				_, _ = cStore.Get(uuid)
				if i%15 == 0 {
					cStore.Delete(pk)
				}
			}
		}()
	}
	wg.Wait()
	assertMediaTokenStoreInvariants(t, cStore)
}
