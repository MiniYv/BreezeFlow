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
		if r.URL.Path == pathScheduledList {
			io.WriteString(w, `{"code":0,"msglist":[]}`)
			return
		}
		gotPath = r.URL.Path
		if r.Method != http.MethodPost {
			t.Errorf("method=%s", r.Method)
		}
		b, _ := io.ReadAll(r.Body)
		gotForm, _ = url.ParseQuery(string(b))
		io.WriteString(w, `{"code":0,"tid":"timed-1","time":"1800000123"}`)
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
		"allow_uins": "7|8", "hostuin": "123", "to_tweet": "0", "to_sign": "0",
		"format": "fs",
	} {
		if gotForm.Get(k) != v {
			t.Errorf("%s=%q want %q", k, gotForm.Get(k), v)
		}
	}
	if gotForm.Get("richtype") != "" || gotForm.Get("richval") != "" {
		t.Errorf("unexpected rich fields: %v", gotForm)
	}
}

func TestPublishScheduledReadsTIDFromScheduledList(t *testing.T) {
	timerBody := `<html><body><script>frameElement.callback({` +
		`"code":0,"message":"","result":{"code":0,"now":1}});</script></body></html>`
	var timerPath, listPath string
	var listQuery url.Values
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathScheduledPublish:
			timerPath = r.URL.Path
			io.WriteString(w, timerBody)
		case pathScheduledList:
			listPath = r.URL.Path
			listQuery = r.URL.Query()
			io.WriteString(w, `{"code":0,"total":1,"posts":[`+
				`{"tid":"timer-tid-9","content":"timed body","created_time":1800000000,"timershuoshuo":1,"haspublish":0}]}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	defer s.Close()
	r, err := c.PublishScheduled("timed body", 1, nil, nil, 1800000000)
	if err != nil {
		t.Fatal(err)
	}
	if timerPath != pathScheduledPublish || listPath != pathScheduledList {
		t.Fatalf("paths=%q %q", timerPath, listPath)
	}
	if listQuery.Get("uin") != "123" || listQuery.Get("hostUin") != "123" ||
		listQuery.Get("format") != "jsonp" || listQuery.Get("callback") != "_Callback" ||
		listQuery.Get("need_private_comment") != "1" {
		t.Fatalf("list query=%v", listQuery)
	}
	if publishTID(r.Raw) != "timerid_timer-tid-9" {
		t.Fatalf("tid=%q raw=%v", publishTID(r.Raw), r.Raw)
	}
	if r.Raw["time"] != int64(1800000000) {
		t.Fatalf("time=%v", r.Raw["time"])
	}
}

func TestDeleteScheduledUsesTimerDelete(t *testing.T) {
	var listPath, deletePath string
	var deleteForm url.Values
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathScheduledList:
			listPath = r.URL.Path
			io.WriteString(w, `{"code":0,"total":2,"posts":[`+
				`{"tid":"other","content":"other","created_time":1700000000,"haspublish":1},`+
				`{"tid":"x","content":"mine","created_time":1800000000,"haspublish":0}]}`)
		case pathScheduledDelete:
			deletePath = r.URL.Path
			if r.Method != http.MethodPost {
				t.Errorf("delete method=%s", r.Method)
			}
			b, _ := io.ReadAll(r.Body)
			deleteForm, _ = url.ParseQuery(string(b))
			io.WriteString(w, `{"code":0,"message":""}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	defer s.Close()
	if _, err := c.Delete("timerid_x"); err != nil {
		t.Fatal(err)
	}
	if listPath != pathScheduledList || deletePath != pathScheduledDelete {
		t.Fatalf("paths=%q %q", listPath, deletePath)
	}
	for k, v := range map[string]string{
		"hostuin": "123", "tid": "x", "time": "1800000000",
		"code_version": "1", "format": "fs",
	} {
		if deleteForm.Get(k) != v {
			t.Errorf("%s=%q want %q", k, deleteForm.Get(k), v)
		}
	}
}

func TestDeleteScheduledMissingFromListFails(t *testing.T) {
	deleteCalled := false
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathScheduledList:
			io.WriteString(w, `{"code":0,"total":0,"msglist":[]}`)
		case pathScheduledDelete:
			deleteCalled = true
			io.WriteString(w, `{"code":0}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	defer s.Close()
	if _, err := c.Delete("timerid_missing"); err == nil {
		t.Fatal("expected an error when the timer post cannot be located")
	}
	if deleteCalled {
		t.Fatal("timer delete must not run without the scheduled time")
	}
}

func TestDeleteNormalTidUsesFeedDelete(t *testing.T) {
	var deletePath string
	var deleteForm url.Values
	c, s := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == pathScheduledList || r.URL.Path == pathScheduledDelete {
			t.Fatalf("normal delete must not touch timer endpoints: %s", r.URL.Path)
		}
		deletePath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		deleteForm, _ = url.ParseQuery(string(b))
		io.WriteString(w, `{"code":0}`)
	})
	defer s.Close()
	if _, err := c.Delete("normal_tid"); err != nil {
		t.Fatal(err)
	}
	if deletePath != pathDelete || deleteForm.Get("tid") != "normal_tid" || deleteForm.Get("hostuin") != "123" {
		t.Fatalf("path=%q form=%v", deletePath, deleteForm)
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
