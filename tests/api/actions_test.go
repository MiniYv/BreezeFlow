package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/onebot/actions"
)

func TestBfApiTypeKnown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		action   string
		wantType string
	}{
		{"standard", "send_group_msg", "onebot"},
		{"extension", "inject_message", "bf"},
		{"ecosystem", "get_group_msg_history", "onebot"},
		{"ecosystem-file", "get_group_file_url", "onebot"},
		{"another-standard", "get_login_info", "onebot"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			kind := actions.APIKind(tc.action)
			assert.Equal(t, tc.wantType, kind)
		})
	}
}

func TestBfApiTypeUnknown(t *testing.T) {
	t.Parallel()
	kind := actions.APIKind("nonexistent_action_xyz")
	assert.Equal(t, "bf", kind, "an unknown name falls back to this runtime's label")
}

func TestIsStandard(t *testing.T) {
	t.Parallel()
	assert.True(t, actions.IsStandard("send_private_msg"))
	assert.True(t, actions.IsStandard("get_group_list"))
	assert.False(t, actions.IsStandard("inject_message"))
	assert.False(t, actions.IsStandard("bf_api_type"))
}

func TestRegistryNames(t *testing.T) {
	t.Parallel()
	r := actions.Build(nil)
	names := r.Names()
	require.NotEmpty(t, names)
	for _, expected := range []string{
		"send_group_msg", "send_private_msg", "get_login_info",
		"get_friend_list", "get_group_list", "get_status",
		"get_version_info", "delete_msg", "get_msg",
		"inject_message", "bf_api_type",
	} {
		assert.Contains(t, names, expected)
	}
}

func TestRegistryDocs(t *testing.T) {
	t.Parallel()
	r := actions.Build(nil)
	docs := r.Docs()
	require.NotEmpty(t, docs)
	for _, d := range docs {
		assert.NotEmpty(t, d.Name, "doc name must not be empty")
		assert.NotEmpty(t, d.Category, "doc category must not be empty")
	}
}

func TestRegistryResolve(t *testing.T) {
	t.Parallel()
	r := actions.Build(nil)
	entry, ok := r.Resolve("send_group_msg")
	require.True(t, ok)
	assert.Equal(t, "send_group_msg", entry.Doc.Name)
}

func TestRegistryResolveAlias(t *testing.T) {
	t.Parallel()
	r := actions.Build(nil)
	_, ok := r.Resolve("send_msg")
	assert.True(t, ok, "send_msg alias should resolve")
}

func TestRegistryResolveUnknown(t *testing.T) {
	t.Parallel()
	r := actions.Build(nil)
	_, ok := r.Resolve("totally_bogus_action")
	assert.False(t, ok)
}

func TestDocParams(t *testing.T) {
	t.Parallel()
	r := actions.Build(nil)
	docs := r.Docs()
	for _, d := range docs {
		for _, p := range d.Params {
			assert.NotEmpty(t, p.Name, "param name must not be empty in %s", d.Name)
			assert.NotEmpty(t, p.Type, "param type must not be empty in %s.%s", d.Name, p.Name)
		}
	}
}