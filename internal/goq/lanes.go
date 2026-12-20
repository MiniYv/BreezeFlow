package main

// lanes.go — per-resource action scheduling. The serve loop never blocks on an
// action; fast message queries bypass every lane, mutations stay serialized,
// and stateful families serialize only against their own shared state.

import "sync"

var (
	// mutationMu serializes all native state-changing actions.
	mutationMu sync.Mutex
	// groupMu guards groupAtom's JS queues/listeners and shared caches.
	groupMu sync.Mutex
	// friendMu guards friendAtom actions sharing service/cache state.
	friendMu sync.Mutex
	// notifyMu guards notifyAtom login state and notification reads.
	notifyMu sync.Mutex
	// miscMu guards miscAtom's emoji/device JS globals.
	miscMu sync.Mutex
	// qzoneMu serializes slow qzone ticket/cookie lookups.
	qzoneMu sync.Mutex
	// avMu guards avAtom's globalThis call/listener state.
	avMu sync.Mutex
	// honorMu serializes slow HTTP-backed group honor lookups.
	honorMu sync.Mutex
	// stateMu is the fallback lane for unclassified actions.
	stateMu sync.Mutex
)

// fastActions are lock-free: each touches only its own refs and sync.Maps.
var fastActions = map[string]bool{
	"recentMsgs":       true,
	"awaitSend":        true,
	"msgsBySeq":        true,
	"privateFileUrl":   true,
	"mediaPath":        true,
	"fetchMultiMsgRaw": true,
	"messageById":      true,
	"downloadMedia":    true,
	"status":           true,
	"getSelfUin":       true,
	"uidFromConverter": true,
	"uidFromFriends":   true,
	"uidFromGroups":    true,
	"uidFromDetail":    true,
	"uinFromUid":       true,
	// groupMemberFast touches only gcache (sync.Map) and stateless napi
	// primitives (getMemberInfoCache + __goqPickMember). It must bypass groupMu
	// so AstrBot's per-@ get_group_member_info never waits behind the slow
	// groupMembers full-list lane.
	"groupMemberFast": true,
	// profileDetails and loginDays only read native services and keep no shared
	// state, so concurrent batches can overlap instead of serializing.
	"profileDetails": true,
	"loginDays":      true,
}

// mutationActions change QQ state and must not overlap.
var mutationActions = map[string]bool{
	"sendMsg":                    true,
	"recallMsg":                  true,
	"multiForwardMsgWithComment": true,
	"multiForwardMsg":            true,
	"buildMultiForwardMsg":       true,
	"uploadLongMsg":              true,
	"sendPoke":                   true,
	"pttText":                    true,
	"sendNudge":                  true,
	"setStatus":                  true,
	"sendShowInputStatusReq":     true,
	"setLongNick":                true,
	"modifyProfile":              true,
	"setQQAvatar":                true,
	"buddyLike":                  true,
	"friendRemark":               true,
	"friendDelete":               true,
	"friendApply":                true,
	"handleGroupRequest":         true,
	"approvalDoubtBuddyReq":      true,
	"operateSysNotify":           true,
	"addFavEmoji":                true,
	"deleteFavEmoji":             true,
	"modifyFavEmojiDesc":         true,
	"moveCustomFace":             true,
	"destroyGroup":               true,
	"kickMember":                 true,
	"modifyGroupName":            true,
	"modifyMemberCardName":       true,
	"modifyMemberRole":           true,
	"publishGroupBulletin":       true,
	"quitGroup":                  true,
	"setGroupShutUp":             true,
	"setMemberShutUp":            true,
	"groupFileCreateFolder":      true,
	"groupFileMove":              true,
	"groupFileInvalidate":        true,
	"groupFileUploadInit":        true,
	"privateFileUploadInit":      true,
	"uploadRMFile":               true,
	"uploadFileViaSend":          true,
	"avsdkListen":                true,
	"avsdkUnlisten":              true,
	"bfAvCallStart":              true,
	"bfAvCallHangup":             true,
	"bfCallStart":                true,
	"bfCallHangup":               true,
	"loginPicture":               true,
	"loginPoll":                  true,
	"loginAbort":                 true,
	"quickLogin":                 true,
	"loginAuto":                  true,
}

// familyActions map each atom to the lane guarding its shared state.
var groupActions = map[string]bool{
	"groupList":            true,
	"groupMembers":         true,
	"groupMemberInfo":      true,
	"groupDetailInfo":      true,
	"groupDetails":         true,
	"groupRemainAtTimes":   true,
	"groupBulletinList":    true,
	"publishGroupBulletin": true,
	"kickMember":           true,
	"setMemberShutUp":      true,
	"setGroupShutUp":       true,
	"modifyGroupName":      true,
	"modifyMemberCardName": true,
	"modifyMemberRole":     true,
	"quitGroup":            true,
	"destroyGroup":         true,

	"groupFileList":         true,
	"groupFileCreateFolder": true,
	"groupFileMove":         true,
	"groupFileUrl":          true,
	"groupFileInvalidate":   true,
	"groupFileUploadInit":   true,
	"privateFileUploadInit": true,
	"uploadRMFile":          true,
	"uploadFileViaSend":     true,
}

var friendActions = map[string]bool{
	"buddyList":           true,
	"coreInfo":            true,
	"strangerProfile":     true,
	"buddyNick":           true,
	"buddyRemark":         true,
	"friendApply":         true,
	"friendDelete":        true,
	"friendRemark":        true,
	"friendsWithCategory": true,
	"buddyLike":           true,
}

var notifyActions = map[string]bool{
	"operateSysNotify":        true,
	"handleGroupRequest":      true,
	"getSingleScreenNotifies": true,
	"getDoubtBuddyReq":        true,
	"approvalDoubtBuddyReq":   true,
	"loginPicture":            true,
	"loginStatus":             true,
	"loginPoll":               true,
	"loginAbort":              true,
	"loginList":               true,
	"quickLogin":              true,
	"loginAuto":               true,
	"setStatus":               true,
	"sendShowInputStatusReq":  true,
	"setLongNick":             true,
	"modifyProfile":           true,
}

var miscActions = map[string]bool{
	"fetchFavEmoji":      true,
	"addFavEmoji":        true,
	"deleteFavEmoji":     true,
	"modifyFavEmojiDesc": true,
	"moveCustomFace":     true,
	"getOnLineDev":       true,
	"setQQAvatar":        true,
}

var qzoneActions = map[string]bool{
	"qzoneClientKey":      true,
	"qzoneClientKeyForce": true,
	"qzoneCookies":        true,
	"cookiesForDomain":    true,
	"qzoneSKey":           true,
	"qzonePSkey":          true,
}

var honorActions = map[string]bool{
	"groupHonorList": true,
	"groupHonorAll":  true,
}

var avActions = map[string]bool{
	"bfAvCallState":  true,
	"bfAvCallStart":  true,
	"bfAvCallHangup": true,
	"avsdkListen":    true,
	"avsdkUnlisten":  true,
	"bfCallStart":    true,
	"bfCallHangup":   true,
	"bfCallEvidence": true,
	"bfCallState":    true,
}

// lockAction acquires the action's lane locks in a fixed order and returns
// the combined unlock func.
func lockAction(name string) func() {
	var unlocks [2]func()
	n := 0
	if mutationActions[name] {
		mutationMu.Lock()
		unlocks[n] = mutationMu.Unlock
		n++
	}
	if !fastActions[name] {
		var mu *sync.Mutex
		switch {
		case groupActions[name]:
			mu = &groupMu
		case friendActions[name]:
			mu = &friendMu
		case notifyActions[name]:
			mu = &notifyMu
		case miscActions[name]:
			mu = &miscMu
		case qzoneActions[name]:
			mu = &qzoneMu
		case avActions[name]:
			mu = &avMu
		case honorActions[name]:
			mu = &honorMu
		default:
			mu = &stateMu
		}
		mu.Lock()
		unlocks[n] = mu.Unlock
		n++
	}
	return func() {
		for i := n - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
}
