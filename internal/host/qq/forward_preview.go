package qq

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ForwardPreview carries optional card header text for a forward send.
type ForwardPreview struct {
	Source  string
	Summary string
	Prompt  string
	News    []string
}

// Empty reports whether no preview override was requested.
func (p ForwardPreview) Empty() bool {
	return p.Source == "" && p.Summary == "" && p.Prompt == "" && len(p.News) == 0
}

// longMsgNode is one node waiting to be uploaded into QQ's long-message store.
type longMsgNode struct {
	UserID   int64
	Nickname string
	Time     int64
	Elements []map[string]any
}

// protobuf encoding helpers; the long-msg service expects raw protobuf bytes.
func fpbVarint(v uint64) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

func fpbUint(field int, v uint64) []byte {
	return append(fpbVarint(uint64(field<<3)), fpbVarint(v)...)
}

func fpbBytes(field int, data []byte) []byte {
	out := fpbVarint(uint64(field<<3 | 2))
	out = append(out, fpbVarint(uint64(len(data)))...)
	return append(out, data...)
}

func fpbStr(field int, s string) []byte { return fpbBytes(field, []byte(s)) }

func forwardGzip(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(raw); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// forwardDeflate prefixes a raw deflate payload with QQ's 0x01 marker.
func forwardDeflate(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(raw); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return append([]byte{0x01}, buf.Bytes()...), nil
}

func rawMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func rawStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	switch v := m[key].(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

func rawInt(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return n
	}
	return 0
}

func rawBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func rawHexBytes(s string) []byte {
	if s == "" {
		return nil
	}
	if b, err := hex.DecodeString(s); err == nil {
		return b
	}
	return nil
}

func randomHex16() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}

// uploadLongMsg stores the forward nodes under the destination namespace and
// returns the real long-message resid QQ assigned.
func (s *Service) uploadLongMsg(ctx context.Context, dst Peer, selfUID string, accountUIN int64, nodes []longMsgNode) (string, error) {
	if len(nodes) == 0 {
		return "", fmt.Errorf("empty forward nodes")
	}
	group := dst.ChatType == ChatGroup
	var groupUin uint64
	uidStr := selfUID
	if group {
		v, err := strconv.ParseUint(strings.TrimSpace(dst.PeerUID), 10, 64)
		if err != nil || v == 0 {
			return "", fmt.Errorf("invalid forward group %q", dst.PeerUID)
		}
		groupUin = v
		uidStr = strconv.FormatUint(v, 10)
	}
	var actions []byte
	for i, node := range nodes {
		body, err := buildLongMsgBody(node, group, selfUID)
		if err != nil {
			return "", fmt.Errorf("forward node %d: %w", i, err)
		}
		actionData := fpbBytes(1, body)
		action := append(fpbStr(1, "MultiMsg"), fpbBytes(2, actionData)...)
		actions = append(actions, fpbBytes(2, action)...)
	}
	gz, err := forwardGzip(actions)
	if err != nil {
		return "", err
	}
	info := fpbUint(1, 1)
	if group {
		info = fpbUint(1, 3)
	}
	info = append(info, fpbBytes(2, fpbStr(2, uidStr))...)
	if group {
		info = append(info, fpbUint(3, groupUin)...)
	}
	info = append(info, fpbBytes(4, gz)...)
	settings := append(fpbUint(1, 4), fpbUint(2, 1)...)
	settings = append(settings, fpbUint(3, 7)...)
	settings = append(settings, fpbUint(4, 0)...)
	req := append(fpbBytes(2, info), fpbBytes(15, settings)...)

	namespace := "private"
	if group {
		namespace = "group"
	}
	if s.log != nil {
		s.log.Infof("uploadLongMsg namespace=%s uid=%s groupUin=%d nodes=%d reqLen=%d", namespace, uidStr, groupUin, len(nodes), len(req))
	}
	var reply struct {
		Result     json.RawMessage `json:"result"`
		ErrMsg     string          `json:"errMsg"`
		Rsp        string          `json:"rsp"`
		Candidates []string        `json:"candidates"`
	}
	account := strconv.FormatInt(accountUIN, 10)
	if err := s.Call("uploadLongMsg", base64.StdEncoding.EncodeToString(req), account).Do(ctx, &reply); err != nil {
		return "", err
	}
	raws := append([]string{reply.Rsp}, reply.Candidates...)
	for _, encoded := range raws {
		if encoded == "" {
			continue
		}
		rsp, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			continue
		}
		if resid, _ := parseSendLongMsgResid(rsp); resid != "" {
			if s.log != nil {
				s.log.Infof("uploadLongMsg namespace=%s resid=%s rspLen=%d", namespace, resid, len(rsp))
			}
			return resid, nil
		}
	}
	return "", fmt.Errorf("long-msg upload returned no resid: result=%s %s", string(reply.Result), reply.ErrMsg)
}

// parseSendLongMsgResid reads SendLongMsgResp.result.resId (field 2 -> 3).
func parseSendLongMsgResid(raw []byte) (string, int) {
	code := 0
	var walk func(data []byte, depth int) string
	walk = func(data []byte, depth int) string {
		for len(data) > 0 {
			key, n := readVarint(data)
			if n == 0 {
				return ""
			}
			data = data[n:]
			field := int(key >> 3)
			wire := int(key & 7)
			switch wire {
			case 0:
				_, n = readVarint(data)
				if n == 0 {
					return ""
				}
				data = data[n:]
			case 2:
				l, n2 := readVarint(data)
				if n2 == 0 || l > uint64(len(data)-n2) {
					return ""
				}
				data = data[n2:]
				val := data[:l]
				data = data[l:]
				if depth == 0 && field == 2 {
					sub := val
					for len(sub) > 0 {
						k2, n3 := readVarint(sub)
						if n3 == 0 {
							break
						}
						sub = sub[n3:]
						f2 := int(k2 >> 3)
						w2 := int(k2 & 7)
						if w2 == 2 {
							l2, n4 := readVarint(sub)
							if n4 == 0 || l2 > uint64(len(sub)-n4) {
								break
							}
							sub = sub[n4:]
							v2 := sub[:l2]
							sub = sub[l2:]
							if f2 == 3 {
								return string(v2)
							}
						} else if w2 == 0 {
							_, n4 := readVarint(sub)
							if n4 == 0 {
								break
							}
							sub = sub[n4:]
						} else {
							break
						}
					}
					if depth == 0 && field == 3 {
						return string(val)
					}
				} else if depth == 0 && field == 3 {
					return string(val)
				}
			case 5:
				if len(data) < 4 {
					return ""
				}
				data = data[4:]
			case 1:
				if len(data) < 8 {
					return ""
				}
				data = data[8:]
			default:
				return ""
			}
		}
		return ""
	}
	return walk(raw, 0), code
}

func readVarint(data []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(data) && i < 10; i++ {
		b := data[i]
		v |= uint64(b&0x7f) << (7 * i)
		if b < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

// buildLongMsgBody encodes one PushMsgBody node.
func buildLongMsgBody(node longMsgNode, group bool, selfUID string) ([]byte, error) {
	var elems []byte
	var msgContent []byte
	for _, raw := range node.Elements {
		encoded, content, err := convertLongMsgElement(raw, group)
		if err != nil {
			return nil, err
		}
		for _, el := range encoded {
			elems = append(elems, fpbBytes(2, el)...)
		}
		if len(content) > 0 && len(msgContent) == 0 {
			msgContent = content
		}
	}
	if len(elems) == 0 && len(msgContent) == 0 {
		return nil, fmt.Errorf("node has no encodable content")
	}
	now := time.Now().Unix()
	if node.Time <= 0 {
		node.Time = now
	}
	nick := strings.TrimSpace(node.Nickname)
	if nick == "" {
		nick = strconv.FormatInt(node.UserID, 10)
	}
	respHead := fpbUint(1, uint64(node.UserID))
	respHead = append(respHead, fpbStr(6, selfUID)...)
	respHead = append(respHead, fpbBytes(7, fpbStr(6, nick))...)
	contentHead := fpbUint(1, 9)
	contentHead = append(contentHead, fpbUint(2, 4)...)
	contentHead = append(contentHead, fpbUint(3, 0)...)
	contentHead = append(contentHead, fpbUint(4, uint64(mrand()&0x7fffffff))...)
	contentHead = append(contentHead, fpbUint(5, uint64(mrand()%9000000+1000000))...)
	contentHead = append(contentHead, fpbUint(6, uint64(node.Time))...)
	body := fpbBytes(1, elems)
	if len(msgContent) > 0 {
		body = append(body, fpbBytes(2, msgContent)...)
	}
	out := fpbBytes(1, respHead)
	out = append(out, fpbBytes(2, contentHead)...)
	out = append(out, fpbBytes(3, body)...)
	return out, nil
}

func mrand() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return uint32(time.Now().UnixNano())
	}
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// convertLongMsgElement turns one raw QQ element into Elem protobuf entries
// and optional MessageBody.msgContent (the private-file sidecar).
func convertLongMsgElement(raw map[string]any, group bool) ([][]byte, []byte, error) {
	if m := rawMap(raw["textElement"]); m != nil {
		text := rawStr(m, "content")
		elem := fpbStr(1, text)
		atType := rawInt(m, "atType")
		if atType != 0 {
			extra := fpbUint(3, uint64(atType))
			if uin := rawInt(m, "atUid"); uin > 0 {
				extra = append(extra, fpbUint(4, uint64(uin))...)
			}
			extra = append(extra, fpbUint(5, 0)...)
			uid := rawStr(m, "atNtUid")
			if atType == 1 {
				uid = "all"
			}
			extra = append(extra, fpbStr(9, uid)...)
			elem = append(elem, fpbBytes(12, extra)...)
		}
		return [][]byte{fpbBytes(1, elem)}, nil, nil
	}
	if m := rawMap(raw["faceElement"]); m != nil {
		index := rawInt(m, "faceIndex")
		if index < 260 && rawInt(m, "faceType") <= 1 {
			return [][]byte{fpbBytes(2, fpbUint(1, uint64(index)))}, nil, nil
		}
		small := fpbUint(1, uint64(index))
		small = append(small, fpbStr(2, "")...)
		small = append(small, fpbStr(3, "")...)
		common := fpbUint(1, 33)
		common = append(common, fpbBytes(2, small)...)
		common = append(common, fpbUint(3, 1)...)
		return [][]byte{fpbBytes(53, common)}, nil, nil
	}
	if m := rawMap(raw["replyElement"]); m != nil {
		seq := rawInt(m, "replayMsgSeq")
		if seq == 0 {
			seq = rawInt(m, "replyMsgClientSeq")
		}
		src := fpbUint(1, uint64(seq))
		if uin := rawInt(m, "senderUid"); uin > 0 {
			src = append(src, fpbUint(2, uint64(uin))...)
		}
		if t := rawInt(m, "replyMsgTime"); t > 0 {
			src = append(src, fpbUint(3, uint64(t))...)
		}
		return [][]byte{fpbBytes(45, src)}, nil, nil
	}
	if m := rawMap(raw["picElement"]); m != nil {
		return convertPicElement(m, group)
	}
	if m := rawMap(raw["pttElement"]); m != nil {
		return convertPttElement(m, group)
	}
	if m := rawMap(raw["videoElement"]); m != nil {
		return convertVideoElement(m, group)
	}
	if m := rawMap(raw["fileElement"]); m != nil {
		return convertFileElement(m, group)
	}
	if m := rawMap(raw["marketFaceElement"]); m != nil {
		faceID := rawHexBytes(rawStr(m, "emojiId"))
		mf := fpbStr(1, rawStr(m, "faceName"))
		mf = append(mf, fpbUint(2, 6)...)
		mf = append(mf, fpbUint(3, 1)...)
		if len(faceID) > 0 {
			mf = append(mf, fpbBytes(4, faceID)...)
		}
		mf = append(mf, fpbUint(5, uint64(rawInt(m, "emojiPackageId")))...)
		mf = append(mf, fpbUint(6, 3)...)
		mf = append(mf, fpbStr(7, rawStr(m, "key"))...)
		mf = append(mf, fpbUint(10, 300)...)
		mf = append(mf, fpbUint(11, 300)...)
		mf = append(mf, fpbBytes(13, fpbUint(8, 1))...)
		return [][]byte{fpbBytes(6, mf)}, nil, nil
	}
	if m := rawMap(raw["arkElement"]); m != nil {
		payload := rawStr(m, "bytesData")
		if payload == "" {
			return nil, nil, fmt.Errorf("ark element without bytesData")
		}
		data, err := forwardDeflate([]byte(payload))
		if err != nil {
			return nil, nil, err
		}
		return [][]byte{fpbBytes(51, fpbBytes(1, data))}, nil, nil
	}
	if m := rawMap(raw["multiForwardMsgElement"]); m != nil {
		resid := rawStr(m, "resId")
		if resid == "" {
			return nil, nil, fmt.Errorf("forward element without resid")
		}
		card := buildForwardARK(resid, 1, nil, nil, ForwardPreview{})
		rawCard, _ := json.Marshal(card)
		data, err := forwardDeflate(rawCard)
		if err != nil {
			return nil, nil, err
		}
		return [][]byte{fpbBytes(51, fpbBytes(1, data))}, nil, nil
	}
	return nil, nil, fmt.Errorf("unsupported raw element in forward node")
}

func picFileInfo(m map[string]any) []byte {
	info := fpbUint(1, uint64(rawInt(m, "fileSize")))
	if md5 := rawStr(m, "md5HexStr"); md5 != "" {
		info = append(info, fpbStr(2, md5)...)
	}
	if name := rawStr(m, "fileName"); name != "" {
		info = append(info, fpbStr(4, name)...)
	}
	if ftype := rawInt(m, "picType"); ftype > 0 {
		info = append(info, fpbBytes(5, fpbUint(1, uint64(ftype)))...)
	}
	if w := rawInt(m, "picWidth"); w > 0 {
		info = append(info, fpbUint(6, uint64(w))...)
	}
	if h := rawInt(m, "picHeight"); h > 0 {
		info = append(info, fpbUint(7, uint64(h))...)
	}
	if rawBool(m, "original") {
		info = append(info, fpbUint(9, 1)...)
	}
	return info
}

func convertPicElement(m map[string]any, group bool) ([][]byte, []byte, error) {
	info := picFileInfo(m)
	index := fpbBytes(1, info)
	if uuid := rawStr(m, "fileUuid"); uuid != "" {
		index = append(index, fpbStr(2, uuid)...)
	}
	if store := rawInt(m, "storeID"); store > 0 {
		index = append(index, fpbUint(3, uint64(store))...)
	}
	body := fpbBytes(1, index)
	if url := rawStr(m, "originImageUrl"); url != "" {
		body = append(body, fpbBytes(2, fpbStr(1, url))...)
	}
	summary := rawStr(m, "summary")
	picExt := fpbUint(1, 1)
	picExt = append(picExt, fpbStr(2, summary)...)
	subType := rawInt(m, "picSubType")
	extData := fpbUint(1, uint64(subType))
	extData = append(extData, fpbStr(9, summary)...)
	picExt = append(picExt, fpbBytes(12, extData)...)
	extBiz := fpbBytes(1, picExt)
	msgInfo := fpbBytes(1, body)
	msgInfo = append(msgInfo, fpbBytes(2, extBiz)...)
	businessType := uint64(10)
	if group {
		businessType = 20
	}
	common := fpbUint(1, 48)
	common = append(common, fpbBytes(2, msgInfo)...)
	common = append(common, fpbUint(3, businessType)...)
	out := [][]byte{fpbBytes(53, common)}
	if md5 := rawHexBytes(rawStr(m, "md5HexStr")); len(md5) > 0 {
		name := rawStr(m, "fileName")
		size := rawInt(m, "fileSize")
		w := rawInt(m, "picWidth")
		h := rawInt(m, "picHeight")
		if group {
			cf := fpbStr(2, name)
			cf = append(cf, fpbBytes(13, md5)...)
			cf = append(cf, fpbUint(22, uint64(w))...)
			cf = append(cf, fpbUint(23, uint64(h))...)
			cf = append(cf, fpbUint(25, uint64(size))...)
			out = append(out, fpbBytes(8, cf))
		} else {
			noi := fpbStr(1, name)
			noi = append(noi, fpbUint(2, uint64(size))...)
			noi = append(noi, fpbBytes(7, md5)...)
			noi = append(noi, fpbUint(8, uint64(h))...)
			noi = append(noi, fpbUint(9, uint64(w))...)
			out = append(out, fpbBytes(4, noi))
		}
	}
	return out, nil, nil
}

func convertPttElement(m map[string]any, group bool) ([][]byte, []byte, error) {
	info := fpbUint(1, uint64(rawInt(m, "fileSize")))
	if md5 := rawStr(m, "md5HexStr"); md5 != "" {
		info = append(info, fpbStr(2, md5)...)
	}
	if name := rawStr(m, "fileName"); name != "" {
		info = append(info, fpbStr(4, name)...)
	}
	if format := rawInt(m, "formatType"); format > 0 {
		info = append(info, fpbBytes(5, fpbUint(4, uint64(format)))...)
	}
	index := fpbBytes(1, info)
	if uuid := rawStr(m, "fileUuid"); uuid != "" {
		index = append(index, fpbStr(2, uuid)...)
	}
	if store := rawInt(m, "storeID"); store > 0 {
		index = append(index, fpbUint(3, uint64(store))...)
	}
	msgBody := fpbBytes(1, index)
	pttExt := fpbUint(1, uint64(mrand()))
	if scene := rawInt(m, "voiceType"); scene > 0 {
		pttExt = append(pttExt, fpbUint(2, uint64(scene))...)
	}
	if ptype := rawInt(m, "formatType"); ptype > 0 {
		pttExt = append(pttExt, fpbUint(3, uint64(ptype))...)
	}
	if wave, ok := m["waveAmplitudes"].([]any); ok {
		amps := make([]byte, 0, len(wave))
		for _, v := range wave {
			switch n := v.(type) {
			case float64:
				amps = append(amps, byte(int(n)))
			}
		}
		waveform := fpbUint(1, uint64(len(amps)))
		if len(amps) > 0 {
			waveform = append(waveform, fpbBytes(2, amps)...)
		}
		pttExt = append(pttExt, fpbBytes(5, waveform)...)
	}
	if auto := rawInt(m, "autoConvertText"); auto > 0 {
		pttExt = append(pttExt, fpbUint(6, uint64(auto))...)
	}
	extBiz := fpbBytes(3, pttExt)
	msgInfo := fpbBytes(1, msgBody)
	msgInfo = append(msgInfo, fpbBytes(2, extBiz)...)
	businessType := uint64(12)
	if group {
		businessType = 22
	}
	common := fpbUint(1, 48)
	common = append(common, fpbBytes(2, msgInfo)...)
	common = append(common, fpbUint(3, businessType)...)
	return [][]byte{fpbBytes(53, common)}, nil, nil
}

func convertVideoElement(m map[string]any, group bool) ([][]byte, []byte, error) {
	info := fpbUint(1, uint64(rawInt(m, "fileSize")))
	if md5 := rawStr(m, "videoMd5"); md5 != "" {
		info = append(info, fpbStr(2, md5)...)
	}
	if name := rawStr(m, "fileName"); name != "" {
		info = append(info, fpbStr(4, name)...)
	}
	if format := rawInt(m, "fileFormat"); format > 0 {
		info = append(info, fpbBytes(5, fpbUint(3, uint64(format)))...)
	}
	if w := rawInt(m, "thumbWidth"); w > 0 {
		info = append(info, fpbUint(6, uint64(w))...)
	}
	if h := rawInt(m, "thumbHeight"); h > 0 {
		info = append(info, fpbUint(7, uint64(h))...)
	}
	if t := rawInt(m, "fileTime"); t > 0 {
		info = append(info, fpbUint(8, uint64(t))...)
	}
	index := fpbBytes(1, info)
	if uuid := rawStr(m, "fileUuid"); uuid != "" {
		index = append(index, fpbStr(2, uuid)...)
	}
	if store := rawInt(m, "storeID"); store > 0 {
		index = append(index, fpbUint(3, uint64(store))...)
	}
	msgBody := fpbBytes(1, index)
	videoExt := fpbUint(1, 0)
	videoExt = append(videoExt, fpbUint(2, 0)...)
	extBiz := fpbBytes(2, videoExt)
	msgInfo := fpbBytes(1, msgBody)
	msgInfo = append(msgInfo, fpbBytes(2, extBiz)...)
	businessType := uint64(11)
	if group {
		businessType = 21
	}
	common := fpbUint(1, 48)
	common = append(common, fpbBytes(2, msgInfo)...)
	common = append(common, fpbUint(3, businessType)...)
	return [][]byte{fpbBytes(53, common)}, nil, nil
}

func convertFileElement(m map[string]any, group bool) ([][]byte, []byte, error) {
	fileName := rawStr(m, "fileName")
	fileSize := uint64(rawInt(m, "fileSize"))
	fileUUID := rawStr(m, "fileUuid")
	md5 := rawHexBytes(rawStr(m, "fileMd5"))
	sha := rawHexBytes(rawStr(m, "fileSha"))
	if group {
		info := fpbUint(1, 102)
		info = append(info, fpbStr(2, fileUUID)...)
		info = append(info, fpbUint(3, fileSize)...)
		info = append(info, fpbStr(4, fileName)...)
		info = append(info, fpbUint(5, 0)...)
		if len(sha) > 0 {
			info = append(info, fpbBytes(6, sha)...)
		}
		info = append(info, fpbStr(7, "")...)
		if len(md5) > 0 {
			info = append(info, fpbBytes(8, md5)...)
		}
		inner := fpbBytes(2, info)
		extra := fpbUint(1, 6)
		extra = append(extra, fpbStr(2, fileName)...)
		extra = append(extra, fpbBytes(7, inner)...)
		value := []byte{0x01, byte(len(extra) >> 8), byte(len(extra))}
		value = append(value, extra...)
		trans := fpbUint(1, 24)
		trans = append(trans, fpbBytes(2, value)...)
		return [][]byte{fpbBytes(5, trans)}, nil, nil
	}
	// C2C file metadata rides in MessageBody.msgContent, not in elems.
	notOnline := fpbUint(1, 0)
	notOnline = append(notOnline, fpbStr(3, fileUUID)...)
	if len(md5) > 0 {
		notOnline = append(notOnline, fpbBytes(4, md5)...)
	}
	notOnline = append(notOnline, fpbStr(5, fileName)...)
	notOnline = append(notOnline, fpbUint(6, fileSize)...)
	notOnline = append(notOnline, fpbUint(9, 1)...)
	notOnline = append(notOnline, fpbUint(50, 0)...)
	notOnline = append(notOnline, fpbUint(55, uint64(time.Now().Unix()+7*24*3600))...)
	if sub := rawStr(m, "fileSubId"); sub != "" {
		notOnline = append(notOnline, fpbStr(57, sub)...)
	}
	extra := fpbBytes(1, notOnline)
	return nil, extra, nil
}

// buildForwardARK builds the com.tencent.multimsg ARK JSON QQ clients render.
func buildForwardARK(resid string, nodeCount int, names []string, previews []string, preview ForwardPreview) map[string]any {
	uniseq := randomHex16()
	source := preview.Source
	if source == "" {
		source = "聊天记录"
	}
	summary := preview.Summary
	if summary == "" {
		summary = fmt.Sprintf("查看%d条转发消息", nodeCount)
	}
	prompt := preview.Prompt
	if prompt == "" {
		prompt = "[聊天记录]"
	}
	news := make([]map[string]any, 0)
	if len(preview.News) > 0 {
		for _, text := range preview.News {
			news = append(news, map[string]any{"text": text})
		}
	} else {
		for i := range names {
			text := names[i]
			if i < len(previews) && previews[i] != "" {
				text = names[i] + ": " + previews[i]
			}
			if strings.TrimSpace(text) != "" {
				news = append(news, map[string]any{"text": text})
			}
		}
	}
	return map[string]any{
		"app": "com.tencent.multimsg",
		"config": map[string]any{
			"autosize": 1, "forward": 1, "round": 1, "type": "normal", "width": 300,
		},
		"desc": prompt,
		"extra": map[string]any{
			"filename": uniseq, "tsum": nodeCount,
		},
		"meta": map[string]any{
			"detail": map[string]any{
				"news": news, "resid": resid, "source": source, "summary": summary, "uniseq": uniseq,
			},
		},
		"prompt": prompt,
		"ver":    "0.0.0.5",
		"view":   "contact",
	}
}

// rawElementPreview makes a short text line for the default news list.
func rawElementPreview(raw map[string]any) string {
	if m := rawMap(raw["textElement"]); m != nil {
		text := []rune(rawStr(m, "content"))
		if len(text) > 60 {
			text = text[:60]
		}
		return string(text)
	}
	if rawMap(raw["picElement"]) != nil {
		return "[图片]"
	}
	if rawMap(raw["faceElement"]) != nil || rawMap(raw["marketFaceElement"]) != nil {
		return "[表情]"
	}
	if m := rawMap(raw["fileElement"]); m != nil {
		return "[文件]" + rawStr(m, "fileName")
	}
	if rawMap(raw["pttElement"]) != nil {
		return "[语音]"
	}
	if rawMap(raw["videoElement"]) != nil {
		return "[视频]"
	}
	if rawMap(raw["replyElement"]) != nil {
		return "[回复]"
	}
	if rawMap(raw["arkElement"]) != nil || rawMap(raw["multiForwardMsgElement"]) != nil {
		return "[聊天记录]"
	}
	return ""
}

// rawMessageByID reads one message record from a conversation by server id.
func (s *Service) rawMessageByID(ctx context.Context, peer Peer, id string) (map[string]any, error) {
	var reply struct {
		Result  *int              `json:"result"`
		ErrMsg  string            `json:"errMsg"`
		MsgList []json.RawMessage `json:"msgList"`
	}
	if err := s.Call("messageById", peer.ChatType, peer.PeerUID, id).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.Result == nil || *reply.Result != 0 {
		return nil, fmt.Errorf("read message %s failed: %s", id, reply.ErrMsg)
	}
	for _, raw := range reply.MsgList {
		var row stagedMessage
		if json.Unmarshal(raw, &row) != nil || row.MsgID != id {
			continue
		}
		var generic map[string]any
		if json.Unmarshal(raw, &generic) == nil {
			return generic, nil
		}
	}
	return nil, fmt.Errorf("message %s not found", id)
}

// previewNode builds one upload node from a raw QQ message row.
func previewNode(userID int64, nickname string, rawMsg map[string]any) longMsgNode {
	node := longMsgNode{UserID: userID, Nickname: nickname, Time: rawInt(rawMsg, "msgTime")}
	if elems, ok := rawMsg["elements"].([]any); ok {
		for _, item := range elems {
			if el := rawMap(item); el != nil {
				node.Elements = append(node.Elements, el)
			}
		}
	}
	return node
}

// sendPreviewCard uploads nodes under dst's namespace with preview metadata,
// then sends our own ARK card and verifies it expands to the expected nodes.
func (s *Service) sendPreviewCard(ctx context.Context, dst Peer, baseline map[string]struct{}, selfUID string, selfUIN int64, expected []string, nodes []longMsgNode, preview ForwardPreview) (ForwardCard, error) {
	resid, err := s.uploadLongMsg(ctx, dst, selfUID, selfUIN, nodes)
	if err != nil {
		return ForwardCard{}, err
	}
	return s.sendPreviewCardWithResid(ctx, dst, baseline, selfUID, expected, resid, nodes, preview)
}

// buildForwardResid asks QQ to upload a forward card from stored messages.
func (s *Service) buildForwardResid(ctx context.Context, src Peer, msgIDs []string) (string, error) {
	elements, err := s.BuildMultiForwardElements(ctx, src, msgIDs)
	if err != nil {
		return "", err
	}
	for _, element := range elements {
		ark := rawMap(element["arkElement"])
		if ark == nil {
			continue
		}
		data := rawStr(ark, "bytesData")
		if data == "" {
			continue
		}
		var card struct {
			App  string `json:"app"`
			Meta struct {
				Detail struct {
					Resid string `json:"resid"`
				} `json:"detail"`
			} `json:"meta"`
		}
		if json.Unmarshal([]byte(data), &card) == nil && card.Meta.Detail.Resid != "" {
			return card.Meta.Detail.Resid, nil
		}
	}
	return "", fmt.Errorf("buildMultiForwardMsg returned no resid")
}

// stageForwardResid sends a native forward into the staging conversation and
// returns the real resid it minted. A private target stages invisibly into the
// self chat; a group target stages into the group, the only way to mint a
// group-namespace resid.
func (s *Service) stageForwardResid(ctx context.Context, staging Peer, src Peer, ids []string, names []string, metas []map[string]any, selfUID string, expected []string) (string, error) {
	rows, err := s.recentDestinationRows(ctx, staging, forwardRecentCount)
	if err != nil {
		return "", fmt.Errorf("read staging conversation: %w", err)
	}
	baseline := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		baseline[row.MsgID] = struct{}{}
	}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- s.MultiForwardMsgWithComment(callCtx, staging, src, ids, names, metas)
	}()
	card, err := s.waitForwardCardWithCall(ctx, staging, baseline, selfUID, expected, result)
	if err != nil {
		return "", err
	}
	if card.Resid == "" {
		return "", fmt.Errorf("staged forward card has no resid")
	}
	return card.Resid, nil
}

// sendPreviewCardWithResid builds and sends the preview ARK using a known resid.
func (s *Service) sendPreviewCardWithResid(ctx context.Context, dst Peer, baseline map[string]struct{}, selfUID string, expected []string, resid string, nodes []longMsgNode, preview ForwardPreview) (ForwardCard, error) {
	if len(resid) == 0 {
		return ForwardCard{}, fmt.Errorf("empty forward resid")
	}
	if s.log != nil {
		s.log.Infof("sendPreviewCardWithResid dst=%d/%s resid=%s nodes=%d", dst.ChatType, dst.PeerUID, resid, len(nodes))
	}
	names := make([]string, len(nodes))
	previews := make([]string, len(nodes))
	for i, node := range nodes {
		names[i] = node.Nickname
		if len(node.Elements) > 0 {
			previews[i] = rawElementPreview(node.Elements[0])
		}
	}
	ark := buildForwardARK(resid, len(nodes), names, previews, preview)
	rawARK, err := json.Marshal(ark)
	if err != nil {
		return ForwardCard{}, err
	}
	if s.log != nil {
		s.log.Infof("sendPreviewCardWithResid ARK built resid=%s arkLen=%d", resid, len(rawARK))
	}
	elem := map[string]any{
		"elementType": 10,
		"elementId":   "",
		"arkElement":  map[string]any{"bytesData": string(rawARK)},
	}
	sent, sendErr := s.SendElements(ctx, dst.ChatType, dst.PeerUID, []map[string]any{elem})
	if sendErr != nil {
		return ForwardCard{}, fmt.Errorf("send preview card: %w", sendErr)
	}
	if sent == nil || sent.ServerMsgID == "" {
		return ForwardCard{}, fmt.Errorf("preview card send returned no server message id")
	}
	if s.log != nil {
		s.log.Infof("sendPreviewCardWithResid SendElements ok serverMsgID=%s resid=%s", sent.ServerMsgID, resid)
	}
	// SendElements already confirmed the commit from the onAddSendMsg echo and
	// the card content is ours, so the sent server message id is the success
	// signal. Polling recentMsgs for a matching resid echo is the native-forward
	// path's job; a hand-built ARK has no native upload echo to wait for.
	return ForwardCard{
		ServerMsgID: sent.ServerMsgID,
		Time:        sent.Time,
		Resid:       resid,
		Summary:     preview.Summary,
	}, nil
}
