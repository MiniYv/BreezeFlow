package tests

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"obrt/internal/host/qq"
	"obrt/internal/onebot/actions"
)

func TestHostGroupFileValidation(t *testing.T) {
	// A zero Service never touches the goq pipe; these paths fail before IPC.
	var svc qq.Service

	_, err := svc.CreateGroupFolder(context.Background(), 30001, "docs", "d-1")
	require.Error(t, err, "sub-folder create must be rejected")

	for _, uploadFile := range []bool{true, false} {
		_, err = svc.UploadGroupFile(context.Background(), 30001, "/no/such/a.bin", "a.bin", "/", uploadFile)
		require.Error(t, err, "group upload must fail on a missing file")
		_, err = svc.UploadPrivateFile(context.Background(), 10002, "/no/such/a.bin", "a.bin", uploadFile)
		require.Error(t, err, "private upload must fail on a missing file")
	}

	_, err = svc.GroupFileURL(context.Background(), 30001, "")
	require.Error(t, err, "empty file id must be rejected")
}

// TestHostSatisfiesGroupFileControl ensures the host still implements the
// capability the actions layer expects.
func TestHostSatisfiesGroupFileControl(t *testing.T) {
	var _ actions.GroupFileControl = (*qq.Service)(nil)
}
