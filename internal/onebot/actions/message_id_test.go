package actions

import (
	"strconv"
	"testing"

	"obrt/internal/model"
)

func TestGetMsgRejectsMessageIDTruncation(t *testing.T) {
	deps := &fakeDeps{online: true, records: map[int32]model.MessageRecord{
		5:           {MessageID: 5},
		-1:          {MessageID: -1},
		-2147483648: {MessageID: -2147483648},
		2147483647:  {MessageID: 2147483647},
	}}
	r := newRegistry(deps)
	for _, id := range []int64{2147483648, -2147483649, 4294967301, -4294967291, 7717251274075718694} {
		t.Run(strconv.FormatInt(id, 10), func(t *testing.T) {
			res := call(t, r, "get_msg", map[string]any{"message_id": id})
			if res.Retcode != model.RetBadRequest {
				t.Fatalf("out-of-range ID must not wrap to a cached message: %+v", res)
			}
		})
	}
	for _, id := range []int64{-2147483648, -1, 5, 2147483647} {
		t.Run("valid/"+strconv.FormatInt(id, 10), func(t *testing.T) {
			res := call(t, r, "get_msg", map[string]any{"message_id": id})
			if res.Failed() || res.Data.(map[string]any)["real_id"] != int32(id) {
				t.Fatalf("signed runtime ID was rejected or changed: %+v", res)
			}
		})
	}
}
