package qqsrc

import (
	"regexp"
	"strconv"
	"strings"
)

// Identity carries the self account extracted from the capture stream.
type Identity struct {
	UIN      int64
	Nickname string
}

// Self identity appears only in QQ's own-account log lines.
var (
	accountRe = regexp.MustCompile(`"account"\s*:\s*"(\d{6,12})"`)
	uinRe     = regexp.MustCompile(`"uin"\s*:\s*"?(\d{6,12})"?`)
	nickRe    = regexp.MustCompile(`"nickname"\s*:\s*"([^"]{1,32})"`)
)

// ExtractIdentity pulls the SELF identity out of a capture entry.
// Only AuthStore/self-related lines qualify; message senders and peers
// are not self identity and must not overwrite it.
func ExtractIdentity(entry string) (Identity, bool) {
	if !strings.Contains(entry, "AuthStore") &&
		!strings.Contains(entry, "getDataUserUsedNTQQ") &&
		!strings.Contains(entry, "selfUin") {
		return Identity{}, false
	}
	var id Identity
	ok := false
	if m := accountRe.FindStringSubmatch(entry); m != nil {
		if v, err := strconv.ParseInt(m[1], 10, 64); err == nil && v > 10000 {
			id.UIN = v
			ok = true
		}
	} else if m := uinRe.FindStringSubmatch(entry); m != nil {
		if v, err := strconv.ParseInt(m[1], 10, 64); err == nil && v > 10000 {
			id.UIN = v
			ok = true
		}
	}
	if m := nickRe.FindStringSubmatch(entry); m != nil {
		id.Nickname = m[1]
		ok = true
	}
	return id, ok
}
