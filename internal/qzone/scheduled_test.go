package qzone

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestPublishScheduledUsesTimerEndpoint(t *testing.T) {
	var gotForm url.Values
	var gotPath string
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.Method != http.MethodPost {
			t.Errorf("method=%s", r.Method)
		}
		b, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(b))
		io.WriteString(w, `{"code":0,"tid":"timed-1"}`)
	})
	defer s.Close()
	r, err := c.PublishScheduled("timed body", 16, []string{"7", "8"}, nil, 1800000000)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != pathScheduledPublish {
		t.Fatalf("path=%q", gotPath)
	}
	if rawString(r.Raw, "tid", "") != "timed-1" {
		t.Fatalf("raw=%v", r.Raw)
	}
	for k, v := range map[string]string{
		"time": "1800000000", "con": "timed body", "ugc_right": "16",
		"allow_uins": "7|8", "hostuin": "123", "subrichtype": "1",
	} {
		if gotForm.Get(k) != v {
			t.Errorf("%s=%q want %q", k, gotForm.Get(k), v)
		}
	}
	if gotForm.Get("richtype") != "" || gotForm.Get("richval") != "" {
		t.Errorf("unexpected rich fields: %v", gotForm)
	}
}

func TestDetailSendsPosAndNum(t *testing.T) {
	var got url.Values
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		io.WriteString(w, `{"code":0,"tid":"t1"}`)
	})
	defer s.Close()
	if _, err := c.Detail("9", "t1", 5, 10); err != nil {
		t.Fatal(err)
	}
	if got.Get("pos") != "5" || got.Get("num") != "10" {
		t.Fatalf("query=%v", got)
	}
}

func TestReplyMentionUsesReplyUin(t *testing.T) {
	var gotForm url.Values
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(b))
		io.WriteString(w, `{"code":0,"data":{"id":3}}`)
	})
	defer s.Close()
	if _, err := c.Reply("9", "t1", "hi", "c1", "8", "22", "A,B}%"); err != nil {
		t.Fatal(err)
	}
	want := "@{uin:22,nick:A%2CB%7D%25,auto:1} hi"
	if !strings.HasPrefix(gotForm.Get("content"), want) {
		t.Fatalf("content=%q want prefix %q", gotForm.Get("content"), want)
	}
}

func TestCommentImageRichvalSetsRichType(t *testing.T) {
	var gotForm url.Values
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(b))
		io.WriteString(w, `{"code":0}`)
	})
	defer s.Close()
	if _, err := c.Comment("9", "t1", "hi", "https://img/1\thttps://img/2"); err != nil {
		t.Fatal(err)
	}
	if gotForm.Get("richtype") != "1" || gotForm.Get("richval") != "https://img/1\thttps://img/2" {
		t.Fatalf("form=%v", gotForm)
	}
}
