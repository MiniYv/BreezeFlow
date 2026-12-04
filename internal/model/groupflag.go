package model

import (
	"fmt"
	"strconv"
	"strings"
)

// EncodeGroupFlag packs the parts a set_group_add_request needs to call back.
func EncodeGroupFlag(groupCode int64, seq, notifyType string) string {
	return fmt.Sprintf("%d|%s|%s", groupCode, seq, notifyType)
}

// DecodeGroupFlag splits a flag back into its three parts. ok is false when the
// flag does not carry all three segments or the group code is not a number.
func DecodeGroupFlag(flag string) (groupCode int64, seq, notifyType string, ok bool) {
	parts := strings.Split(flag, "|")
	if len(parts) != 3 {
		return 0, "", "", false
	}
	code, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, "", "", false
	}
	return code, parts[1], parts[2], true
}
