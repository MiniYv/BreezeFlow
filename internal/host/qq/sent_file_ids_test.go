package qq

import (
	"encoding/json"
	"testing"
)

func TestResolveSentFileIDsReturnsStagedPathForUpload(t *testing.T) {
	svc := &Service{}
	path := `E:\data\media\staged.pdf`
	svc.rememberSentFilePaths(ChatPrivate, "u_peer", "m1", []map[string]any{{
		"fileElement": map[string]any{"fileName": "doc.pdf", "filePath": path},
	}})
	raw := json.RawMessage(`[{"msgId":"m1","elements":[{"elementType":3,"fileElement":{"fileName":"doc.pdf","fileUuid":"server-uuid"}}]}]`)
	got := svc.resolveSentFileIDs(ChatPrivate, "u_peer", raw)
	var rows []map[string]any
	if err := json.Unmarshal(got, &rows); err != nil {
		t.Fatal(err)
	}
	fe := rows[0]["elements"].([]any)[0].(map[string]any)["fileElement"].(map[string]any)
	if fe["fileUuid"] != path {
		t.Fatalf("fileUuid = %v, want %s", fe["fileUuid"], path)
	}
	// A different conversation must keep the server uuid untouched.
	other := svc.resolveSentFileIDs(ChatPrivate, "u_other", raw)
	if string(other) != string(raw) {
		t.Fatalf("unrelated row was rewritten: %s", other)
	}
}
