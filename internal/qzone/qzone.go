// Package qzone provides a small standard-library-only client for Qzone CGI.
//
// Qzone CGI details are not a stable public API. In particular, reply and
// rights parameter names are based on the current web client contract and may
// need adjustment when QQ changes its CGI. The client returns the CGI code and
// message so callers can diagnose such changes.
package qzone

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBaseURL   = "https://h5.qzone.qq.com"
	defaultUploadURL = "https://up.qzone.qq.com"
	defaultUserURL   = "https://user.qzone.qq.com"
	defaultTaotaoURL = "https://taotao.qzone.qq.com"
)

const (
	pathList    = "/proxy/domain/taotao.qq.com/cgi-bin/emotion_cgi_msglist_v6"
	pathDetail  = "/proxy/domain/taotao.qq.com/cgi-bin/emotion_cgi_msgdetail_v6"
	pathPublish = "/proxy/domain/taotao.qq.com/cgi-bin/emotion_cgi_publish_v6"
	pathUpload  = "/cgi-bin/upload/cgi_upload_image"
	pathLike    = "/proxy/domain/w.qzone.qq.com/cgi-bin/likes/internal_dolike_app"
	pathUnlike  = "/proxy/domain/w.qzone.qq.com/cgi-bin/likes/internal_unlike_app"
	pathComment = "/proxy/domain/taotao.qq.com/cgi-bin/emotion_cgi_re_feeds"
	pathReply   = "/proxy/domain/taotao.qq.com/cgi-bin/emotion_cgi_addreply_ugc"
	pathDelete  = "/proxy/domain/taotao.qq.com/cgi-bin/emotion_cgi_delete_v6"
	pathRights  = "/proxy/domain/taotao.qq.com/cgi-bin/emotion_cgi_update"
	// Current Qzone web posts timer CGIs directly to taotao.qzone.qq.com.
	pathScheduledPublish = "/cgi-bin/emotion_cgi_publish_timershuoshuo_v6"
	pathScheduledDelete  = "/cgi-bin/emotion_cgi_del_timershuoshuo_v6"
	// The schedule tab reads the timer list through the user.qzone proxy.
	pathScheduledList = "/proxy/domain/taotao.qq.com/cgi-bin/emotion_cgi_timershuoshuolist_v6"
	// Visitor list lives on the g.qzone.qq.com friendshow host, reached through
	// the h5s proxy like the other taotao/qzone CGIs (direct g.qzone now 404s).
	pathVisitorSimple = "/proxy/domain/g.qzone.qq.com/cgi-bin/friendshow/cgi_get_visitor_simple"
	// Friends timeline (动态 tab) lives on the ic2.qzone host via user.qzone proxy.
	friendFeedBase  = "https://user.qzone.qq.com"
	pathFriendFeeds = "/proxy/domain/ic2.qzone.qq.com/cgi-bin/feeds/feeds3_html_more"
	// The newer space main-page / public-square feeds go through gotrpc.
	feedsReaderService = "trpc.qzone.feeds_reader.FeedsReader"
)

// Credential is the short-lived Qzone login state. UIN is the decimal QQ ID.
type Credential struct{ UIN, SKey, PSKey string }

// BKN returns the CSRF token derived from skey.
func (c Credential) BKN() int64 {
	key := c.PSKey
	if key == "" {
		key = c.SKey
	}
	var h uint32 = 5381
	for i := 0; i < len(key); i++ {
		h = h*33 + uint32(key[i])
	}
	return int64(h & 0x7fffffff)
}

// Cookie returns the four-cookie form expected by Qzone CGI.
func (c Credential) Cookie() string {
	u := "o" + c.UIN
	return "p_uin=" + u + "; p_skey=" + c.PSKey + "; skey=" + c.SKey + "; uin=" + u
}

// Response is the common CGI envelope. Data preserves endpoint-specific JSON.
type Response struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Raw     map[string]any  `json:"-"`
}

// Client sends Qzone CGI requests.
type Client struct {
	HTTPClient    *http.Client
	BaseURL       string
	UploadBaseURL string
	UserBaseURL   string
	TaotaoBaseURL string
	Credential    Credential
}

// New creates a client with the default Qzone host and http.DefaultClient.
func New(credential Credential) *Client {
	return &Client{HTTPClient: http.DefaultClient, BaseURL: defaultBaseURL, UploadBaseURL: defaultUploadURL, UserBaseURL: defaultUserURL, TaotaoBaseURL: defaultTaotaoURL, Credential: credential}
}

// NewClient creates a client with injectable transport and base URL.
func NewClient(credential Credential, httpClient *http.Client, baseURL string) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	return &Client{HTTPClient: httpClient, BaseURL: baseURL, UploadBaseURL: baseURL, UserBaseURL: baseURL, TaotaoBaseURL: baseURL, Credential: credential}
}

func (c *Client) endpoint(path string) string { return strings.TrimRight(c.BaseURL, "/") + path }

func (c *Client) uploadEndpoint(path string) string {
	return strings.TrimRight(c.UploadBaseURL, "/") + path
}

// DecodeJSONP accepts JSON and common Qzone callback wrappers.
func DecodeJSONP(body []byte) ([]byte, error) {
	body = bytes.TrimSpace(body)
	body = bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM
	if len(body) == 0 {
		return nil, errors.New("qzone: empty CGI response")
	}
	if json.Valid(body) {
		return body, nil
	}
	// A callback wrapper is name({...}); the name is irrelevant and the payload
	// may contain ')' inside strings, so locate each JSON value by its balanced
	// span instead of scanning for a closing bracket byte.
	for i := 0; i < len(body); i++ {
		if body[i] != '{' && body[i] != '[' {
			continue
		}
		end := jsonValueEnd(body, i)
		if end <= i {
			continue
		}
		candidate := body[i : end+1]
		if json.Valid(candidate) {
			return candidate, nil
		}
	}
	// Cap the echoed body so a huge callback reply cannot flood an error log.
	return nil, fmt.Errorf("qzone: invalid JSON/JSONP response (len %d): %.160q", len(body), body)
}

// jsonValueEnd returns the index of the byte that closes the JSON value starting
// at start (which must point at '{' or '['), or -1 when it never closes.
func jsonValueEnd(body []byte, start int) int {
	var stack []byte
	inStr := false
	esc := false
	for i := start; i < len(body); i++ {
		c := body[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[':
			stack = append(stack, c)
		case '}', ']':
			if len(stack) == 0 {
				return -1
			}
			open := stack[len(stack)-1]
			if (open == '{' && c != '}') || (open == '[' && c != ']') {
				return -1
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return i
			}
		}
	}
	return -1
}

func decodeResponse(body []byte) (Response, error) {
	plain, err := DecodeJSONP(body)
	if err != nil {
		return Response{}, err
	}
	var raw map[string]any
	if err := json.Unmarshal(plain, &raw); err != nil {
		return Response{}, err
	}
	r := Response{Raw: raw, Data: json.RawMessage("null")}
	if v, ok := raw["code"].(float64); ok {
		r.Code = int(v)
	}
	if v, ok := raw["message"].(string); ok {
		r.Message = v
	}
	if r.Message == "" {
		if v, ok := raw["msg"].(string); ok {
			r.Message = v
		}
	}
	if v, ok := raw["data"]; ok {
		r.Data, _ = json.Marshal(v)
	}
	return r, nil
}

func (c *Client) do(method, path string, form url.Values, query url.Values) (Response, error) {
	return c.doAt(c.BaseURL, method, path, form, query)
}

func (c *Client) doAt(baseURL, method, path string, form url.Values, query url.Values) (Response, error) {
	if form == nil {
		form = url.Values{}
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("g_tk", strconv.FormatInt(c.Credential.BKN(), 10))
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader(form.Encode())
	}
	u, err := url.Parse(strings.TrimRight(baseURL, "/") + path)
	if err != nil {
		return Response{}, err
	}
	u.RawQuery = query.Encode()
	req, err := http.NewRequest(method, u.String(), body)
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Cookie", c.Credential.Cookie())
	req.Header.Set("Referer", "https://qzone.qq.com/")
	req.Header.Set("Origin", "https://qzone.qq.com")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return Response{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Response{}, fmt.Errorf("qzone: HTTP %s: %s", resp.Status, strings.TrimSpace(string(payload)))
	}
	r, err := decodeResponse(payload)
	if err != nil {
		return Response{}, err
	}
	if r.Code != 0 {
		return r, fmt.Errorf("qzone: CGI code %d: %s", r.Code, r.Message)
	}
	return r, nil
}

// List fetches a page of feeds.
func (c *Client) List(uin string, pos, num int) (Response, error) {
	f := url.Values{"uin": {uin}, "pos": {strconv.Itoa(pos)}, "num": {strconv.Itoa(num)}, "format": {"json"}}
	return c.do(http.MethodPost, pathList, f, nil)
}

// Detail fetches one feed and a page of its comments.
func (c *Client) Detail(uin, tid string, pos, num int) (Response, error) {
	q := url.Values{"uin": {uin}, "tid": {tid}, "t1_source": {"1"}, "not_trunc_con": {"1"}, "need_right": {"1"}, "not_adapt_outpic": {"1"}, "pos": {strconv.Itoa(pos)}, "num": {strconv.Itoa(num)}, "format": {"json"}}
	return c.do(http.MethodGet, pathDetail, nil, q)
}

// Profile fetches profile data using the Qzone profile CGI. vuin/hostuin mark
// the visitor as self; without them the CGI leaves avatar/signature empty.
func (c *Client) Profile(uin string) (Response, error) {
	vuin := c.Credential.UIN
	if vuin == "" {
		vuin = uin
	}
	f := url.Values{
		"uin":     {uin},
		"vuin":    {vuin},
		"hostuin": {vuin},
		"fupdate": {"1"},
		"format":  {"json"},
	}
	r, err := c.do(http.MethodPost, "/proxy/domain/base.qzone.qq.com/cgi-bin/user/cgi_userinfo_get_all", f, nil)
	if r.Raw != nil {
		normalizeProfileFields(r.Raw, uin)
	}
	return r, err
}

func profileFieldString(raw map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := raw[k].(string); ok {
			if t := strings.TrimSpace(s); t != "" {
				return t
			}
		}
	}
	return ""
}

// normalizeProfileFields fills avatar/signature from alternate field names and
// logs only the raw field names (no values) for diagnosis.
func normalizeProfileFields(raw map[string]any, uin string) {
	avatar := profileFieldString(raw, "avatar", "avatarUrl", "avatar_url", "head", "head_url", "headUrl", "portrait", "portraitUrl", "portrait_url", "face", "faceUrl", "face_url", "qlogo")
	if avatar == "" {
		avatar = profileFieldString(raw, "avatar")
	}
	if avatar == "" && uin != "" {
		// qlogo is the canonical avatar URL QQ clients use for any account.
		avatar = "https://q.qlogo.cn/headimg_dl?dst_uin=" + url.QueryEscape(uin) + "&spec=640"
	}
	if avatar != "" {
		raw["avatar"] = avatar
	}
	sig := profileFieldString(raw, "signature", "sign", "desc", "longNick", "long_nick", "personalized_signature")
	if sig != "" {
		raw["signature"] = sig
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	log.Printf("qzone profile uin=%s fields=%s avatar=%v signature=%v", uin, strings.Join(keys, ","), raw["avatar"] != "", raw["signature"] != "")
}

const privateQzoneRight = 64

func safeQzoneRight(right int, targetUins []string) (int, []string) {
	switch right {
	case 1, 4, 64:
		return right, nil
	case 16, 128:
		if len(targetUins) > 0 {
			return right, targetUins
		}
	}
	return privateQzoneRight, nil
}

func publishForm(credential Credential, content string, right int, targetUins, richvals []string) (url.Values, error) {
	if credential.UIN == "" {
		return nil, errors.New("qzone: publishing requires the account uin")
	}
	if content == "" {
		return nil, errors.New("qzone: content is required")
	}
	right, targetUins = safeQzoneRight(right, targetUins)
	richType, richval := "", ""
	if len(richvals) > 0 {
		richType = "1"
		richval = strings.Join(richvals, "\t")
	}
	f := url.Values{
		"syn_tweet_verson": {"1"}, "paramstr": {"1"}, "pic_template": {""},
		"richtype": {richType}, "richval": {richval}, "special_url": {""},
		"subrichtype": {""}, "con": {content}, "feedversion": {"1"}, "ver": {"1"},
		"ugc_right": {strconv.Itoa(right)}, "to_sign": {"0"}, "who": {"1"},
		"hostuin": {credential.UIN}, "code_version": {"1"}, "format": {"json"},
		"qzreferrer": {"https://user.qzone.qq.com/" + credential.UIN},
	}
	if right == 16 || right == 128 {
		f.Set("allow_uins", strings.Join(targetUins, "|"))
	}
	return f, nil
}

// PublishText publishes a text-only feed. Unsafe visibility values fail closed to private.
func (c *Client) PublishText(content string, ugcRight int, targetUins []string) (Response, error) {
	f, err := publishForm(c.Credential, content, ugcRight, targetUins, nil)
	if err != nil {
		return Response{}, err
	}
	q := url.Values{"uin": {c.Credential.UIN}}
	return c.do(http.MethodPost, pathPublish, f, q)
}

// PublishFull publishes text with tab-separated richval values.
func (c *Client) PublishFull(content string, ugcRight int, targetUins, richvals []string) (Response, error) {
	f, err := publishForm(c.Credential, content, ugcRight, targetUins, richvals)
	if err != nil {
		return Response{}, err
	}
	q := url.Values{"uin": {c.Credential.UIN}}
	return c.do(http.MethodPost, pathPublish, f, q)
}

func (c *Client) taotaoBase() string {
	if c.TaotaoBaseURL != "" {
		return c.TaotaoBaseURL
	}
	return defaultTaotaoURL
}

func rawKeyList(raw map[string]any) string {
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func scheduledItems(raw map[string]any) []any {
	if raw == nil {
		return nil
	}
	if items := rawSlice(raw["msglist"]); len(items) > 0 {
		return items
	}
	if items := rawSlice(raw["posts"]); len(items) > 0 {
		return items
	}
	if data := rawMap(raw["data"]); data != nil {
		if items := rawSlice(data["msglist"]); len(items) > 0 {
			return items
		}
		if items := rawSlice(data["posts"]); len(items) > 0 {
			return items
		}
	}
	return nil
}

func timerTIDBase(tid string) string {
	return strings.TrimPrefix(strings.TrimSpace(tid), "timerid_")
}

func withTimerTIDPrefix(tid string) string {
	if tid == "" || strings.HasPrefix(tid, "timerid_") {
		return tid
	}
	return "timerid_" + tid
}

func scheduledItemTime(m map[string]any) (int64, bool) {
	for _, key := range []string{"created_time", "time", "timer_time"} {
		if t, ok := rawTime(m[key]); ok {
			return t, true
		}
	}
	return 0, false
}

func scheduledPublishForm(credential Credential, content string, right int, targetUins, richvals []string, publishAt int64) (url.Values, error) {
	if publishAt <= 0 {
		return nil, errors.New("qzone: scheduled publish time is required")
	}
	f, err := publishForm(credential, content, right, targetUins, richvals)
	if err != nil {
		return nil, err
	}
	// Qzone's timer CGI takes the same feed fields as publish_v6 plus time.
	f.Set("time", strconv.FormatInt(publishAt, 10))
	f.Set("to_tweet", "0")
	f.Set("to_sign", "0")
	f.Set("format", "fs")
	return f, nil
}

func (c *Client) scheduledListRaw(pos, num int) (map[string]any, error) {
	base := c.UserBaseURL
	if base == "" {
		base = defaultUserURL
	}
	q := url.Values{
		"uin": {c.Credential.UIN}, "hostUin": {c.Credential.UIN}, "hostuin": {c.Credential.UIN},
		"inCharset": {"utf-8"}, "outCharset": {"utf-8"},
		"notice": {"0"}, "sort": {"0"},
		"pos": {strconv.Itoa(pos)}, "num": {strconv.Itoa(num)},
		"code_version": {"1"}, "format": {"jsonp"},
		"need_private_comment": {"1"}, "callback": {"_Callback"},
	}
	r, err := c.doAt(base, http.MethodGet, pathScheduledList, nil, q)
	items := 0
	if r.Raw != nil {
		items = len(scheduledItems(r.Raw))
	}
	timerDiag("list pos=%d num=%d err=%v code=%d msg=%q keys=%s items=%d msglist=%d posts=%d",
		pos, num, err, r.Code, r.Message, rawKeyList(r.Raw), items,
		len(rawSlice(r.Raw["msglist"])), len(rawSlice(r.Raw["posts"])))
	if r.Raw != nil {
		if list := scheduledItems(r.Raw); len(list) > 0 {
			if first := rawMap(list[0]); first != nil {
				// The list tid has no timerid_ prefix; log keys only for shape drift.
				timerDiag("list first keys=%s tid=%q created_time=%v haspublish=%v",
					rawKeyList(first), valueString(first["tid"]), first["created_time"], first["haspublish"])
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if r.Raw == nil {
		return map[string]any{}, nil
	}
	return r.Raw, nil
}

// scheduledTIDFallback recovers the timer feed id from the scheduled list.
func (c *Client) scheduledTIDFallback(content string, publishAt int64) string {
	raw, err := c.scheduledListRaw(0, 20)
	if err != nil {
		return ""
	}
	bestID := ""
	var bestDelta int64 = -1
	for _, item := range scheduledItems(raw) {
		m := rawMap(item)
		if m == nil || valueString(m["content"]) != content {
			continue
		}
		t, ok := scheduledItemTime(m)
		if !ok {
			continue
		}
		delta := t - publishAt
		if delta < 0 {
			delta = -delta
		}
		if delta > 300 {
			continue
		}
		if bestDelta < 0 || delta < bestDelta {
			bestDelta = delta
			bestID = valueString(m["tid"])
		}
	}
	return bestID
}

// scheduledDeleteTime finds the scheduled time the timer delete CGI requires.
func (c *Client) scheduledDeleteTime(tid string) (int64, bool) {
	want := timerTIDBase(tid)
	pos := 0
	for page := 0; page < 10; page++ {
		raw, err := c.scheduledListRaw(pos, 20)
		if err != nil {
			return 0, false
		}
		items := scheduledItems(raw)
		for _, item := range items {
			m := rawMap(item)
			if m == nil || timerTIDBase(valueString(m["tid"])) != want {
				continue
			}
			return scheduledItemTime(m)
		}
		if len(items) < 20 {
			break
		}
		pos += len(items)
	}
	return 0, false
}

func (c *Client) deleteScheduled(tid string) (Response, error) {
	publishAt, ok := c.scheduledDeleteTime(tid)
	if !ok {
		timerDiag("delete tid=%s not found in timer list", tid)
		return Response{}, fmt.Errorf("qzone: scheduled post %s not found in timer list", tid)
	}
	// The timer list and delete CGI use the bare tid without the timerid_ prefix.
	bare := timerTIDBase(tid)
	f := url.Values{
		"hostuin": {c.Credential.UIN}, "tid": {bare},
		"time":         {strconv.FormatInt(publishAt, 10)},
		"code_version": {"1"}, "format": {"fs"},
	}
	res, err := c.doAt(c.taotaoBase(), http.MethodPost, pathScheduledDelete, f, nil)
	timerDiag("delete tid=%s bare=%s time=%d err=%v code=%d msg=%q keys=%s",
		tid, bare, publishAt, err, res.Code, res.Message, rawKeyList(res.Raw))
	return res, err
}

// PublishScheduled creates a timed feed through Qzone's own timer CGI.
func (c *Client) PublishScheduled(content string, ugcRight int, targetUins, richvals []string, publishAt int64) (Response, error) {
	f, err := scheduledPublishForm(c.Credential, content, ugcRight, targetUins, richvals, publishAt)
	if err != nil {
		return Response{}, err
	}
	q := url.Values{"uin": {c.Credential.UIN}}
	res, err := c.doAt(c.taotaoBase(), http.MethodPost, pathScheduledPublish, f, q)
	if err != nil {
		timerDiag("publish time=%d err=%v code=%d msg=%q keys=%s", publishAt, err, res.Code, res.Message, rawKeyList(res.Raw))
		return res, err
	}
	if res.Raw == nil {
		res.Raw = map[string]any{}
	}
	tid := publishTID(res.Raw)
	timerDiag("publish time=%d code=%d msg=%q keys=%s tid=%q serverTime=%v t1_time=%v",
		publishAt, res.Code, res.Message, rawKeyList(res.Raw), tid, res.Raw["time"], res.Raw["t1_time"])
	if tid == "" {
		// Some timer replies carry no id; read the scheduled list for the real one.
		if id := c.scheduledTIDFallback(content, publishAt); id != "" {
			res.Raw["tid"] = withTimerTIDPrefix(id)
			tid = withTimerTIDPrefix(id)
		}
	}
	if tid != "" {
		// Prefer the schedule time stored by QQ when the list already reports it.
		if listed, ok := c.scheduledDeleteTime(tid); ok {
			res.Raw["time"] = listed
			timerDiag("publish verified tid=%s listedTime=%d", tid, listed)
		} else {
			timerDiag("publish tid=%s not present in timer list yet", tid)
		}
	}
	return res, err
}

// UploadImageBytes uploads an image as base64.
func (c *Client) UploadImageBytes(data []byte) (Response, error) {
	return c.UploadImageBase64(base64.StdEncoding.EncodeToString(data))
}

// UploadImageBase64 uploads an already encoded image.
func (c *Client) UploadImageBase64(encoded string) (Response, error) {
	f := url.Values{"picfile": {encoded}, "uploadtype": {"1"}, "albumtype": {"7"}, "refer": {"shuoshuo"}, "output_type": {"jsonhtml"}, "base64": {"1"}}
	return c.doAt(c.UploadBaseURL, http.MethodPost, pathUpload, f, nil)
}

func (c *Client) like(targetUin, tid string, abstime int64, unlike bool) (Response, error) {
	p := pathLike
	if unlike {
		p = pathUnlike
	}
	f := url.Values{"opuin": {targetUin}, "fid": {tid}, "unikey": {"http://user.qzone.qq.com/" + targetUin + "/mood/" + tid}, "appid": {"311"}, "abstime": {strconv.FormatInt(abstime, 10)}, "format": {"json"}}
	return c.do(http.MethodPost, p, f, nil)
}

// Like likes a feed.
func (c *Client) Like(targetUin, tid string, abstime int64) (Response, error) {
	return c.like(targetUin, tid, abstime, false)
}

// Unlike removes a like from a feed.
func (c *Client) Unlike(targetUin, tid string, abstime int64) (Response, error) {
	return c.like(targetUin, tid, abstime, true)
}

// Comment adds a comment. richval carries image URLs when present.
func (c *Client) Comment(hostUin, tid, content, richval string) (Response, error) {
	f := url.Values{"qzreferrer": {"https://user.qzone.qq.com/" + c.Credential.UIN}, "inCharset": {"utf-8"}, "outCharset": {"utf-8"}, "hostUin": {hostUin}, "format": {"json"}, "ref": {"feeds"}, "topicId": {hostUin + "_" + tid + "__1"}, "feedsType": {"100"}, "private": {"0"}, "paramstr": {"1"}, "isSignIn": {""}, "content": {content}, "uin": {c.Credential.UIN}, "plat": {"qzone"}, "source": {"ic"}, "platformid": {"52"}}
	if richval != "" {
		f.Set("richtype", "1")
		f.Set("richval", richval)
	} else {
		f.Set("richtype", "")
		f.Set("richval", "")
	}
	return c.do(http.MethodPost, pathComment, f, nil)
}

// mentionName escapes separators used by the @{uin,nick,auto} marker.
func mentionName(name string) string {
	name = strings.ReplaceAll(name, "%", "%25")
	name = strings.ReplaceAll(name, ",", "%2C")
	return strings.ReplaceAll(name, "}", "%7D")
}

// Reply adds a reply. replyUin/name identify the addressed author in the mention.
func (c *Client) Reply(hostUin, tid, content, commentID, commentUin, replyUin, replyToName string) (Response, error) {
	if replyToName != "" {
		// Fall back to the parent author when the caller only supplied a parent.
		target := replyUin
		if target == "" {
			target = commentUin
		}
		content = "@{uin:" + target + ",nick:" + mentionName(replyToName) + ",auto:1} " + content
	}
	f := url.Values{"uin": {c.Credential.UIN}, "hostUin": {hostUin}, "hostuin": {c.Credential.UIN}, "topicId": {hostUin + "_" + tid}, "content": {content}, "commentId": {commentID}, "commentUin": {commentUin}, "inCharset": {"utf-8"}, "outCharset": {"utf-8"}, "ref": {""}, "code_version": {"1"}, "format": {"fs"}, "qzreferrer": {"https://user.qzone.qq.com/" + hostUin}}
	return c.do(http.MethodPost, pathReply, f, nil)
}

// Delete deletes a feed. CGI parameter names are based on the current web client.
func (c *Client) Delete(tid string) (Response, error) {
	if strings.HasPrefix(tid, "timerid_") {
		return c.deleteScheduled(tid)
	}
	f := url.Values{"hostuin": {c.Credential.UIN}, "tid": {tid}, "format": {"json"}}
	return c.do(http.MethodPost, pathDelete, f, nil)
}

func rawString(raw map[string]any, key, fallback string) string {
	if value, ok := raw[key].(string); ok && value != "" {
		return value
	}
	if value, ok := raw[key].(float64); ok {
		return strconv.FormatInt(int64(value), 10)
	}
	return fallback
}

func updateRichval(raw map[string]any) (string, string, error) {
	pics, _ := raw["pic"].([]any)
	var richvals, bos []string
	for _, item := range pics {
		pic, ok := item.(map[string]any)
		if !ok {
			return "", "", errors.New("qzone: malformed pic detail; refusing rights update")
		}
		id := rawString(pic, "pic_id", "")
		parts := strings.Split(id, ",")
		if len(parts) < 3 || parts[1] == "" || parts[2] == "" {
			return "", "", errors.New("qzone: incomplete pic_id; refusing rights update")
		}
		picType := rawString(pic, "pictype", rawString(pic, "type", "22"))
		height := rawString(pic, "height", rawString(pic, "b_height", "0"))
		width := rawString(pic, "width", rawString(pic, "b_width", "0"))
		richvals = append(richvals, ","+parts[1]+","+parts[2]+","+parts[2]+","+picType+","+height+","+width+",,0,0")
		for _, key := range []string{"smallurl", "url1", "url2", "url3"} {
			if u := rawString(pic, key, ""); u != "" {
				if parsed, err := url.Parse(u); err == nil && parsed.Query().Get("bo") != "" {
					bos = append(bos, parsed.Query().Get("bo"))
					break
				}
			}
		}
	}
	if len(richvals) == 0 {
		if rawString(raw, "richtype", "") == "1" {
			return "", "", errors.New("qzone: image detail is missing usable pic metadata; refusing rights update")
		}
		return "", "", nil
	}
	bo := strings.Join(bos, ",")
	if bo != "" {
		bo += "\t" + bo
	}
	return strings.Join(richvals, "\t"), bo, nil
}

// Rights changes visibility using a two-step detail/read and full update request.
func (c *Client) Rights(tid string, ugcRight int, targetUins []string) (Response, error) {
	if tid == "" {
		return Response{}, errors.New("qzone: tid is required")
	}
	if c.Credential.UIN == "" {
		return Response{}, errors.New("qzone: account uin is required")
	}
	right, targetUins := safeQzoneRight(ugcRight, targetUins)
	detail, err := c.Detail(c.Credential.UIN, tid, 0, 20)
	if err != nil {
		return detail, err
	}
	if rawString(detail.Raw, "tid", "") != tid {
		return detail, errors.New("qzone: detail response tid mismatch; refusing rights update")
	}
	content := rawString(detail.Raw, "content", "")
	if list, ok := detail.Raw["conlist"].([]any); ok && len(list) > 0 {
		var b strings.Builder
		for _, item := range list {
			if m, ok := item.(map[string]any); ok {
				b.WriteString(rawString(m, "con", ""))
			}
		}
		content = strings.TrimSpace(b.String())
	}
	if content == "" {
		return detail, errors.New("qzone: detail response has no content; refusing rights update")
	}
	richval, picBo, err := updateRichval(detail.Raw)
	if err != nil {
		return detail, err
	}
	rightID := rawString(detail.Raw, "ugcright_id", tid)
	f := url.Values{
		"syn_tweet_verson": {"1"}, "tid": {tid}, "paramstr": {"1"},
		"pic_template": {rawString(detail.Raw, "pic_template", "")}, "richtype": {rawString(detail.Raw, "richtype", "")},
		"richval": {func() string {
			if richval != "" {
				return richval
			}
			return rawString(detail.Raw, "richval", "")
		}()},
		"special_url": {rawString(detail.Raw, "special_url", "")}, "subrichtype": {rawString(detail.Raw, "t1_subtype", rawString(detail.Raw, "subrichtype", ""))},
		"pic_bo": {picBo}, "con": {content}, "feedversion": {rawString(detail.Raw, "feedversion", "1")},
		"ver": {rawString(detail.Raw, "ver", "1")}, "ugc_right": {strconv.Itoa(right)},
		"to_sign": {rawString(detail.Raw, "to_sign", "0")}, "ugcright_id": {rightID},
		"hostuin": {c.Credential.UIN}, "code_version": {rawString(detail.Raw, "code_version", "1")},
		"format": {"fs"}, "qzreferrer": {"https://user.qzone.qq.com/" + c.Credential.UIN},
	}
	if right == 16 || right == 128 {
		f.Set("allow_uins", strings.Join(targetUins, "|"))
	}
	return c.do(http.MethodPost, pathRights, f, nil)
}

// visitorBase is the h5s proxy that fronts the g.qzone friendshow host. Direct
// g.qzone.qq.com now returns a 404 HTML page, so the visitor CGI must be reached
// through the same h5s proxy the other qzone calls use.
const visitorBase = "https://h5s.qzone.qq.com"

// Visitors fetches the "who viewed me" list. blocked selects the blocked-visitor
// list (yellow diamond only), which the visitor CGI distinguishes by the mod=8
// dimension rather than a dedicated type parameter: the CGI silently ignores a
// "type=blocked" query and returns the normal list, so blocked must switch mod.
// The reply carries qzone_vip (0 = no yellow diamond) and, when mod=8, the
// blocked-visitor items; an account without yellow diamond simply gets an empty
// items array with code 0, so the caller must inspect qzone_vip to reject the
// request instead of faking an empty success.
func (c *Client) Visitors(blocked bool, mask, mod, clear, fupdate int, pos, num int, cursor string) (Response, error) {
	if blocked {
		// mod=8 is the blocked-visitor dimension of the friendshow visitor CGI.
		mod = 8
	}
	f := url.Values{
		"uin":     {c.Credential.UIN},
		"mask":    {strconv.Itoa(mask)},
		"mod":     {strconv.Itoa(mod)},
		"clear":   {strconv.Itoa(clear)},
		"fupdate": {strconv.Itoa(fupdate)},
		"pos":     {strconv.Itoa(pos)},
		"num":     {strconv.Itoa(num)},
		"format":  {"json"},
	}
	if cursor != "" {
		f.Set("cursor", cursor)
	}
	return c.doAt(visitorBase, http.MethodGet, pathVisitorSimple, nil, f)
}

// FriendFeeds reads one page of the friends timeline through feeds3_html_more,
// the legacy ic2.qzone CGI that the Qzone web client still uses for the 动态
// (friends) tab. Its reply is a JavaScript object literal (not JSON), so the
// caller must parse it with parseJsLiteral rather than decodeResponse.
func (c *Client) FriendFeeds(pageNum, count int, cursor string) (Response, error) {
	// feeds3_html_more pages by "basetime" carried in the externparam/main blob,
	// not by a numeric offset. When a cursor is supplied it encodes that state
	// and overrides page_num; otherwise page_num selects the first page.
	q := url.Values{
		"uin":     {c.Credential.UIN},
		"scope":   {"0"},
		"view":    {"1"},
		"flag":    {"1"},
		"filter":  {"all"},
		"applist": {"all"},
		"refresh": {"0"},
		"pagenum": {strconv.Itoa(pageNum)},
		"refer":   {"2"},
		"count":   {strconv.Itoa(count)},
		"useutf8": {"1"},
		"g_tk":    {strconv.FormatInt(c.Credential.BKN(), 10)},
	}
	if cursor != "" {
		q.Set("externparam", cursor)
	}
	// feeds3_html_more returns a JS object literal wrapped in _Callback(...),
	// which decodeResponse's JSONP path cannot parse. Fetch the raw body and
	// hand it back so the caller can run parseJsLiteral over it.
	return c.getRaw(friendFeedBase, pathFriendFeeds, q)
}

// getRaw performs a GET and returns the raw (unparsed) response body wrapped in
// a Response whose Raw holds the decoded JS literal. It exists because some
// Qzone CGIs reply in JS object-literal form that is not valid JSON/JSONP.
func (c *Client) getRaw(baseURL, path string, query url.Values) (Response, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/") + path)
	if err != nil {
		return Response{}, err
	}
	u.RawQuery = query.Encode()
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Cookie", c.Credential.Cookie())
	req.Header.Set("Referer", "https://user.qzone.qq.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return Response{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Response{}, fmt.Errorf("qzone: HTTP %s: %s", resp.Status, strings.TrimSpace(string(payload)))
	}
	// Locate the first '{' after the callback '(' and parse it as a JS literal.
	open := bytes.IndexByte(payload, '(')
	if open < 0 {
		open = 0
	}
	brace := bytes.IndexByte(payload[open:], '{')
	if brace < 0 {
		return Response{}, fmt.Errorf("qzone: no JS object in feeds3 reply (len %d)", len(payload))
	}
	value, err := parseJsLiteral(payload[open+brace:])
	if err != nil {
		return Response{}, err
	}
	raw, ok := value.(map[string]any)
	if !ok {
		return Response{}, fmt.Errorf("qzone: feeds3 top level is not an object")
	}
	return Response{Raw: raw, Data: json.RawMessage("null")}, nil
}

// HomeFeeds reads one page of an account's space main-page feeds through the
// gotrpc FeedsReader.GetMainPageFeeds method (host_uin = target, empty = self).
func (c *Client) HomeFeeds(targetUin string, cursor string) (Response, error) {
	return c.gotrpc(feedsReaderService, "GetMainPageFeeds", "0x9794", "2", map[string]any{
		"host_uid":                "",
		"host_uin":                targetUin,
		"attach_info":             cursor,
		"refresh_attach_info":     "",
		"feed_action_domain_type": 1,
	})
}

// PublicFeeds reads one page of the public square (公域推荐) through the gotrpc
// FeedsReader.GetPublicRecomFeeds method. cursor encodes refresh/attach state.
func (c *Client) PublicFeeds(cursor string) (Response, error) {
	refreshID := c.Credential.UIN + "_" + strconv.FormatInt(timeNowUnix(), 10)
	params := map[string]any{"refresh_id": refreshID}
	if cursor != "" {
		// The cursor carries the upstream attach_info; refresh_id stays stable
		// for the same session and is re-issued only for a fresh pull.
		params["attach_info"] = cursor
	}
	return c.gotrpc(feedsReaderService, "GetPublicRecomFeeds", "0x9a38", "0", params)
}

// gotrpc calls a Qzone trpc-over-HTTP (gotrpc) endpoint and decodes the standard
// {retcode, message, data} envelope into a Response. The oidb command/service
// type travel in the x-oidb header as decimal strings.
func (c *Client) gotrpc(service, method, command, serviceType string, params map[string]any) (Response, error) {
	body, err := json.Marshal(params)
	if err != nil {
		return Response{}, err
	}
	endpoint := "https://h5.qzone.qq.com/http2rpc/gotrpc/v1/" + service + "/" + method +
		"?g_tk=" + strconv.FormatInt(c.Credential.BKN(), 10)
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Cookie", c.Credential.Cookie())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://h5.qzone.qq.com/pc-qzone/index.html")
	req.Header.Set("x-web-qua", "V1_HT5_QZ_9.9.32_001_IDC_B")
	req.Header.Set("x-oidb", `{"uint32_command":"`+command+`","uint32_service_type":"`+serviceType+`"}`)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return Response{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Response{}, fmt.Errorf("qzone: gotrpc HTTP %s: %s", resp.Status, strings.TrimSpace(string(payload)))
	}
	r, err := decodeResponse(payload)
	if err != nil {
		return Response{}, err
	}
	if r.Code != 0 {
		return r, fmt.Errorf("qzone: gotrpc retcode %d: %s", r.Code, r.Message)
	}
	return r, nil
}

func timeNowUnix() int64 {
	return time.Now().Unix()
}
