package unit

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot/msgparse"
)

func TestParseArrayMessage(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`[{"type":"text","data":{"text":"hello"}}]`)
	elems, err := msgparse.ParseMessage(raw, false)
	require.NoError(t, err)
	require.Len(t, elems, 1)
	assert.Equal(t, model.ElemText, elems[0].Type)
	assert.Equal(t, "hello", elems[0].Text)
}

func TestParseCQMessage(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`"[CQ:at,qq=123]hello"`)
	elems, err := msgparse.ParseMessage(raw, false)
	require.NoError(t, err)
	require.Len(t, elems, 2)
	assert.Equal(t, model.ElemAt, elems[0].Type)
	assert.Equal(t, int64(123), elems[0].UIN)
	assert.Equal(t, model.ElemText, elems[1].Type)
	assert.Equal(t, "hello", elems[1].Text)
}

func TestParseMissingField(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`[{"type":"text"}]`)
	elems, err := msgparse.ParseMessage(raw, false)
	require.NoError(t, err)
	require.Len(t, elems, 1)
	assert.Equal(t, "", elems[0].Text)
}

func TestParseIllegalValue(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`[{"type":"unknown_kind","data":{}}]`)
	elems, err := msgparse.ParseMessage(raw, false)
	require.NoError(t, err)
	assert.Empty(t, elems)
}

func TestParseUnclosedCQ(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`"[CQ:at,qq=123"`)
	elems, err := msgparse.ParseMessage(raw, false)
	require.NoError(t, err)
	require.Len(t, elems, 1)
	assert.Equal(t, model.ElemText, elems[0].Type)
}

func TestEscapeRoundTrip(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
	}{
		{"plain", "hello world"},
		{"bracket", "a[b]c"},
		{"comma", "x,y,z"},
		{"cq-like", "[CQ:at,qq=1]"},
		{"mixed", "hi [CQ:image,file=a.jpg] there"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			escaped := msgparse.EscapeText(tc.in)
			unescaped := msgparse.UnescapeText(escaped)
			assert.Equal(t, tc.in, unescaped)
		})
	}
}

func TestParseObjectMessage(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`{"type":"text","data":{"text":"obj"}}`)
	elems, err := msgparse.ParseMessage(raw, false)
	require.NoError(t, err)
	require.Len(t, elems, 1)
	assert.Equal(t, "obj", elems[0].Text)
}

func TestParseEmpty(t *testing.T) {
	t.Parallel()
	elems, err := msgparse.ParseMessage(json.RawMessage(`""`), false)
	_ = elems
	_ = err
}

func TestRenderCQRoundTrip(t *testing.T) {
	t.Parallel()
	elems := []model.Element{
		{Type: model.ElemText, Text: "hello, world"},
		{Type: model.ElemAt, UIN: 456},
		{Type: model.ElemText, Text: "world"},
	}
	cq := msgparse.RenderCQ(elems)
	assert.Contains(t, cq, "hello, world", "plain text commas must not be escaped")
	parsed, err := msgparse.ParseMessage(json.RawMessage(`"`+cq+`"`), false)
	require.NoError(t, err)
	diff := cmp.Diff(elems, parsed)
	assert.Empty(t, diff, "round-trip mismatch")
}

func TestPlainTextUnescapeAndNoDoubleUnescape(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`"a,b &amp;#91;c&#93;"`)
	elems, err := msgparse.ParseMessage(raw, false)
	require.NoError(t, err)
	require.Len(t, elems, 1)
	assert.Equal(t, "a,b &#91;c]", elems[0].Text)
}

func TestUnknownCQPreservesParameters(t *testing.T) {
	t.Parallel()
	segs := msgparse.ParseCQ("[CQ:custom_x,foo=a&#44;b,bar=1]")
	require.Len(t, segs, 1)
	assert.Equal(t, "custom_x", segs[0].Type)
	assert.Equal(t, map[string]string{"foo": "a,b", "bar": "1"}, segs[0].Data)
}

func TestParseCQStressLinearTime(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
	}{
		{"unclosed-55k", "[CQ:image,file=" + strings.Repeat("a", 55000)},
		{"repeated-unclosed-3600", strings.Repeat("[CQ:at,qq=12345", 3600)},
		{"malformed-tail-13k", "[CQ:record" + strings.Repeat(",k=v", 13000) + ",!malformed]"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			segs := msgparse.ParseCQ(tc.in)
			assert.Less(t, time.Since(start), 50*time.Millisecond)
			require.Len(t, segs, 1)
			assert.Equal(t, "text", segs[0].Type)
		})
	}
}