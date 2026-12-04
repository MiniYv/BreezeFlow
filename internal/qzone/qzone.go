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
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	defaultBaseURL = "https://h5.qzone.qq.com"
)

const (
	pathList    = "/proxy/domain/taotao.qzone.qq.com/cgi-bin/emotion_cgi_msglist_v6"
	pathDetail  = "/proxy/domain/taotao.qzone.qq.com/cgi-bin/emotion_cgi_msgdetail_v6"
	pathPublish = "/proxy/domain/taotao.qzone.qq.com/cgi-bin/emotion_cgi_publish_v6"
	pathUpload  = "/cgi-bin/upload/cgi_upload_image"
	pathLike    = "/proxy/domain/w.qzone.qq.com/cgi-bin/likes/internal_dolike_app"
	pathUnlike  = "/proxy/domain/w.qzone.qq.com/cgi-bin/likes/internal_unlike_app"
	pathComment = "/proxy/domain/taotao.qzone.qq.com/cgi-bin/emotion_cgi_re_feeds"
	pathReply   = "/proxy/domain/taotao.qzone.qq.com/cgi-bin/emotion_cgi_re_comment"
	pathDelete  = "/proxy/domain/taotao.qzone.qq.com/cgi-bin/emotion_cgi_delete_v6"
	pathRights  = "/proxy/domain/taotao.qzone.qq.com/cgi-bin/emotion_cgi_setright_v6"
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
	Credential    Credential
}

// New creates a client with the default Qzone host and http.DefaultClient.
func New(credential Credential) *Client {
	return &Client{HTTPClient: http.DefaultClient, BaseURL: defaultBaseURL, UploadBaseURL: defaultBaseURL, Credential: credential}
}

// NewClient creates a client with injectable transport and base URL.
func NewClient(credential Credential, httpClient *http.Client, baseURL string) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	return &Client{HTTPClient: httpClient, BaseURL: strings.TrimRight(baseURL, "/"), UploadBaseURL: strings.TrimRight(baseURL, "/"), Credential: credential}
}

func (c *Client) endpoint(path string) string { return strings.TrimRight(c.BaseURL, "/") + path }

// DecodeJSONP accepts JSON and common Qzone callback wrappers.
func DecodeJSONP(body []byte) ([]byte, error) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, errors.New("qzone: empty CGI response")
	}
	if json.Valid(body) {
		return body, nil
	}
	// Some responses contain multiple callback calls; inspect the last call.
	for _, name := range []string{"_Callback", "back", "callback"} {
		prefix := []byte(name + "(")
		start := bytes.LastIndex(body, prefix)
		if start < 0 {
			continue
		}
		payload := body[start+len(prefix):]
		if end := bytes.IndexByte(payload, ')'); end >= 0 {
			candidate := bytes.TrimSpace(payload[:end])
			if json.Valid(candidate) {
				return candidate, nil
			}
		}
	}
	end := bytes.LastIndexByte(body, '}')
	if end >= 0 {
		start := bytes.LastIndexByte(body[:end+1], '{')
		if start >= 0 {
			candidate := body[start : end+1]
			if json.Valid(candidate) {
				return candidate, nil
			}
		}
	}
	return nil, fmt.Errorf("qzone: invalid JSON/JSONP response: %q", string(body))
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
	u, err := url.Parse(c.endpoint(path))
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

// Detail fetches one feed.
func (c *Client) Detail(uin, tid string, num int) (Response, error) {
	f := url.Values{"uin": {uin}, "tid": {tid}, "num": {strconv.Itoa(num)}, "format": {"json"}}
	return c.do(http.MethodPost, pathDetail, f, nil)
}

// Profile fetches profile data using the Qzone profile CGI.
func (c *Client) Profile(uin string) (Response, error) {
	f := url.Values{"uin": {uin}, "format": {"json"}}
	return c.do(http.MethodPost, "/proxy/domain/base.qzone.qq.com/cgi-bin/user/cgi_userinfo_get_all", f, nil)
}

// PublishText publishes plain text. ugcRight follows the values in qznone-plan.md.
func (c *Client) PublishText(content string, ugcRight int, targetUins []string) (Response, error) {
	f := url.Values{"con": {content}, "hostuin": {c.Credential.UIN}, "ugc_right": {strconv.Itoa(ugcRight)}, "format": {"json"}, "qzreferrer": {"qzone"}}
	if len(targetUins) > 0 {
		f.Set("allow_uins", strings.Join(targetUins, "|"))
	}
	return c.do(http.MethodPost, pathPublish, f, nil)
}

// PublishFull publishes text with tab-separated richval values.
func (c *Client) PublishFull(content string, ugcRight int, targetUins, richvals []string) (Response, error) {
	f := url.Values{"con": {content}, "hostuin": {c.Credential.UIN}, "ugc_right": {strconv.Itoa(ugcRight)}, "format": {"json"}, "qzreferrer": {"qzone"}, "richtype": {"1"}, "richval": {strings.Join(richvals, "\t")}}
	if len(targetUins) > 0 {
		f.Set("allow_uins", strings.Join(targetUins, "|"))
	}
	return c.do(http.MethodPost, pathPublish, f, nil)
}

// UploadImageBytes uploads an image as base64.
func (c *Client) UploadImageBytes(data []byte) (Response, error) {
	return c.UploadImageBase64(base64.StdEncoding.EncodeToString(data))
}

// UploadImageBase64 uploads an already encoded image.
func (c *Client) UploadImageBase64(encoded string) (Response, error) {
	f := url.Values{"picfile": {encoded}, "uploadtype": {"1"}, "albumtype": {"7"}, "refer": {"shuoshuo"}, "output_type": {"jsonhtml"}, "base64": {"1"}}
	return c.do(http.MethodPost, pathUpload, f, nil)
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

// Comment adds a comment. richval is optional and follows the CGI's current field.
func (c *Client) Comment(hostUin, tid, content, richval string) (Response, error) {
	f := url.Values{"hostUin": {hostUin}, "topicId": {hostUin + "_" + tid + "__1"}, "content": {content}, "uin": {c.Credential.UIN}, "feedsType": {"100"}, "plat": {"qzone"}, "platformid": {"52"}}
	if richval != "" {
		f.Set("richval", richval)
	}
	return c.do(http.MethodPost, pathComment, f, nil)
}

// Reply adds a reply. replyToName is used in the optional mention marker.
func (c *Client) Reply(hostUin, tid, content, commentID, commentUin, replyToName string) (Response, error) {
	if replyToName != "" {
		content = "@{uin:" + commentUin + ",nick:" + replyToName + ",auto:1} " + content
	}
	f := url.Values{"hostUin": {hostUin}, "topicId": {hostUin + "_" + tid}, "content": {content}, "commentId": {commentID}, "commentUin": {commentUin}, "uin": {c.Credential.UIN}, "format": {"json"}}
	return c.do(http.MethodPost, pathReply, f, nil)
}

// Delete deletes a feed. CGI parameter names are based on the current web client.
func (c *Client) Delete(tid string) (Response, error) {
	f := url.Values{"hostuin": {c.Credential.UIN}, "tid": {tid}, "format": {"json"}}
	return c.do(http.MethodPost, pathDelete, f, nil)
}

// Rights changes feed visibility. targetUins are joined with '|'.
func (c *Client) Rights(tid string, ugcRight int, targetUins []string) (Response, error) {
	f := url.Values{"hostuin": {c.Credential.UIN}, "tid": {tid}, "ugc_right": {strconv.Itoa(ugcRight)}, "format": {"json"}}
	if len(targetUins) > 0 {
		f.Set("allow_uins", strings.Join(targetUins, "|"))
	}
	return c.do(http.MethodPost, pathRights, f, nil)
}
