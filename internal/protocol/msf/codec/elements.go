package codec

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
	"unicode/utf16"

	"obrt/internal/model"
	"obrt/internal/protocol/msf/pb"
)

const (
	NTV2MediaOrigin     = "https://multimedia.nt.qq.com.cn"
	GChatMediaOrigin    = "https://gchat.qpic.cn"
	C2CMediaOrigin      = "https://c2cpicdw.qpic.cn"
	MaxRichInflateBytes = 4 << 20
)

// ResolvedReplyTarget holds resolved metadata for encoding an outbound reply Elem #45.
type ResolvedReplyTarget struct {
	MsgSeq    int64
	SenderUIN int64
	SenderUID string
	Time      int64
	MsgRandom uint32
}

// OutboundElemOptions supplies optional lookups and pre-encoded media overrides
// when encoding BreezeFlow model.Element slices into NTQQ Elem wire messages.
type OutboundElemOptions struct {
	ResolveUID      func(uin int64) string
	ResolveReply    func(msgID int32, replySeq int64) *ResolvedReplyTarget
	PreencodedElems map[int][]byte
}

// InboundElemOptions supplies optional decoders/lookups when parsing NTQQ Elem slices.
type InboundElemOptions struct {
	ResolveUIN     func(uid string) (int64, bool)
	ResolveReplyID func(origSeq int64) (int32, bool)
}

// InboundMediaRef records an internal unsigned NTV2 download URL captured during
// inbound decoding so the driver can sign it with rkey without leaking an unsigned
// URL into external OneBot segments.
type InboundMediaRef struct {
	ElemIndex   int
	FileID      string
	MD5         string
	UnsignedURL string
}

// ParsedCommonMessage holds the structured fields extracted from an NTQQ CommonMessage.
type ParsedCommonMessage struct {
	FromUIN        int64
	FromUID        string
	ToUIN          int64
	ToUID          string
	GroupID        int64
	GroupName      string
	GroupCard      string
	SenderNickname string
	SenderRole     string
	MsgType        uint32
	SubType        uint32
	C2CCmd         uint32
	MsgRandom      uint32
	Seq            int64
	NTMsgSeq       int64
	MsgSeq         int64
	MsgTime        int64
	MsgUID         string
	Body           *pb.Map
	Elements       []model.Element
	MediaRefs      []InboundMediaRef
}

func encodeRichServicePayload(raw string) ([]byte, error) {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	if _, err := zw.Write([]byte(raw)); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	out := make([]byte, 1+compressed.Len())
	out[0] = 0x01
	copy(out[1:], compressed.Bytes())
	return out, nil
}

// DecodeRichServicePayload decodes an NTQQ LightApp/RichMsg payload with a 4 MiB inflate cap.
func DecodeRichServicePayload(buf []byte) (string, error) {
	if len(buf) == 0 {
		return "", nil
	}
	switch buf[0] {
	case 0x01:
		zr, err := zlib.NewReader(bytes.NewReader(buf[1:]))
		if err != nil {
			return "", fmt.Errorf("rich payload zlib open: %w", err)
		}
		defer zr.Close()
		raw, err := io.ReadAll(io.LimitReader(zr, MaxRichInflateBytes+1))
		if err != nil {
			return "", fmt.Errorf("rich payload zlib read: %w", err)
		}
		if len(raw) > MaxRichInflateBytes {
			return "", fmt.Errorf("rich payload exceeds %d bytes safety cap", MaxRichInflateBytes)
		}
		return string(raw), nil
	case 0x00:
		return string(buf[1:]), nil
	default:
		return string(buf), nil
	}
}

func buildAtAttr6Buf(display string, isAll bool, uin int64) []byte {
	utf16Len := len(utf16.Encode([]rune(display)))
	if utf16Len > 0xffff {
		utf16Len = 0xffff
	}
	buf := make([]byte, 12)
	binary.BigEndian.PutUint16(buf[0:2], 1)
	binary.BigEndian.PutUint16(buf[2:4], 0)
	binary.BigEndian.PutUint16(buf[4:6], uint16(utf16Len))
	if isAll {
		buf[6] = 1
	} else {
		buf[6] = 0
		binary.BigEndian.PutUint32(buf[7:11], uint32(uin))
	}
	buf[11] = 0
	return buf
}

// EncodeOutboundElems encodes BreezeFlow model.Element items into NTQQ Elem byte slices.
// Unsupported media/complex elements fail closed with *UnsupportedActionError unless supplied
// in opts.PreencodedElems.
func EncodeOutboundElems(elems []model.Element, opts OutboundElemOptions) ([][]byte, error) {
	out := make([][]byte, 0, len(elems))
	for i, el := range elems {
		if pre, ok := opts.PreencodedElems[i]; ok && len(pre) > 0 {
			cp := make([]byte, len(pre))
			copy(cp, pre)
			out = append(out, cp)
			continue
		}
		switch el.Type {
		case model.ElemText:
			if el.Text == "" {
				continue
			}
			out = append(out, pb.NewWriter().Message(1, func(t *pb.Writer) {
				t.String(1, el.Text)
			}).Bytes())

		case model.ElemFace:
			if el.FaceID < 0 {
				return nil, fmt.Errorf("sendMessage: invalid face id %d", el.FaceID)
			}
			out = append(out, pb.NewWriter().Message(2, func(f *pb.Writer) {
				f.Varint(1, uint64(el.FaceID))
			}).Bytes())

		case model.ElemAt:
			isAll := el.UIN == 0 && strings.TrimSpace(el.UID) == ""
			if !isAll && el.UIN < 0 {
				return nil, fmt.Errorf("sendMessage: invalid at uin %d", el.UIN)
			}
			var display string
			if isAll {
				display = "@全体成员"
			} else if name := strings.TrimSpace(el.Summary); name != "" {
				display = "@" + name
			} else if el.UIN > 0 {
				display = fmt.Sprintf("@%d", el.UIN)
			} else {
				display = "@" + el.UID
			}
			uid := ""
			if !isAll {
				uid = strings.TrimSpace(el.UID)
				if uid == "" && opts.ResolveUID != nil && el.UIN > 0 {
					uid = opts.ResolveUID(el.UIN)
				}
			}
			resv := pb.NewWriter()
			if isAll {
				resv.Varint(3, 1).Varint(4, 0)
			} else {
				resv.Varint(3, 2).Varint(4, uint64(el.UIN))
				if uid != "" {
					resv.String(9, uid)
				}
			}
			out = append(out, pb.NewWriter().Message(1, func(t *pb.Writer) {
				t.String(1, display).
					BytesField(3, buildAtAttr6Buf(display, isAll, el.UIN)).
					BytesField(12, resv.Bytes())
			}).Bytes())

		case model.ElemReply:
			var resolved *ResolvedReplyTarget
			if opts.ResolveReply != nil {
				resolved = opts.ResolveReply(el.ReplyMsgID, el.ReplySeq)
			}
			msgSeq := el.ReplySeq
			if resolved != nil && resolved.MsgSeq > 0 {
				msgSeq = resolved.MsgSeq
			}
			if msgSeq <= 0 && el.ReplyMsgID > 0 {
				msgSeq = int64(el.ReplyMsgID)
			}
			if msgSeq <= 0 {
				return nil, fmt.Errorf("sendMessage: reply segment missing valid seq or id")
			}
			senderUIN := el.ReplySender
			if resolved != nil && resolved.SenderUIN > 0 {
				senderUIN = resolved.SenderUIN
			}
			out = append(out, pb.NewWriter().Message(45, func(src *pb.Writer) {
				src.Varint(1, uint64(msgSeq))
				if senderUIN > 0 {
					src.Varint(2, uint64(senderUIN))
				}
				if resolved != nil && resolved.Time > 0 {
					src.Varint(3, uint64(resolved.Time))
				}
				src.Varint(4, 0)
				if resolved != nil && (resolved.MsgRandom > 0 || resolved.SenderUID != "") {
					src.Message(8, func(resv *pb.Writer) {
						if resolved.MsgRandom > 0 {
							resv.Varint(3, uint64(resolved.MsgRandom))
						}
						if resolved.SenderUID != "" {
							resv.String(6, resolved.SenderUID)
						}
						resv.Varint(8, uint64(msgSeq))
					})
				}
			}).Bytes())

		case model.ElemJSON:
			raw := el.Text
			if raw == "" {
				raw = "{}"
			}
			packed, err := encodeRichServicePayload(raw)
			if err != nil {
				return nil, err
			}
			out = append(out, pb.NewWriter().Message(51, func(la *pb.Writer) {
				la.BytesField(1, packed)
			}).Bytes())

		case model.ElemXML:
			packed, err := encodeRichServicePayload(el.Text)
			if err != nil {
				return nil, err
			}
			serviceID := uint64(1)
			if el.SubType > 0 {
				serviceID = uint64(el.SubType)
			}
			out = append(out, pb.NewWriter().Message(12, func(rm *pb.Writer) {
				rm.BytesField(1, packed).Varint(2, serviceID)
			}).Bytes())

		default:
			return nil, &UnsupportedActionError{Method: "sendMessage:segment:" + string(el.Type)}
		}
	}
	return out, nil
}

func isTrustedNTV2Host(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "nt.qq.com.cn" {
		return true
	}
	if !strings.HasSuffix(h, ".nt.qq.com.cn") {
		return false
	}
	prefix := strings.TrimSuffix(h, ".nt.qq.com.cn")
	if prefix == "" || strings.HasPrefix(prefix, ".") || strings.HasSuffix(prefix, ".") || strings.Contains(prefix, "..") {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func isUnsignedNTV2DownloadURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil {
		return false
	}
	port := u.Port()
	if port != "" && port != "443" {
		return false
	}
	if !isTrustedNTV2Host(u.Hostname()) {
		return false
	}
	if !strings.HasSuffix(strings.ToLower(u.Path), "/download") {
		return false
	}
	return !u.Query().Has("rkey")
}

func hasControlOrBackslash(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f || b == '\\' {
			return true
		}
	}
	return false
}

// NormalizeQQMediaURL normalizes QQ inbound relative or absolute media URLs into
// safe absolute HTTP(S) URLs, rejecting control chars, backslashes, protocol-relative
// URLs, and (by default) unsigned NTV2 /download URLs lacking rkey.
func NormalizeQQMediaURL(rawURL string, allowUnsignedNTV2, preferC2C bool) string {
	s := strings.TrimSpace(rawURL)
	if s == "" || hasControlOrBackslash(s) {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(s)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return ""
		}
		if !allowUnsignedNTV2 && isUnsignedNTV2DownloadURL(u) {
			return ""
		}
		return u.String()
	}
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") {
		return ""
	}
	var origin string
	switch {
	case lower == "/download" || strings.HasPrefix(lower, "/download?"):
		origin = NTV2MediaOrigin
	case strings.HasPrefix(lower, "/offpic_new/"):
		origin = C2CMediaOrigin
	case strings.HasPrefix(lower, "/gchatpic_new/"):
		origin = GChatMediaOrigin
	case preferC2C:
		origin = C2CMediaOrigin
	default:
		origin = GChatMediaOrigin
	}
	base, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	ref, err := url.Parse(s)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	if resolved.Scheme != base.Scheme || !strings.EqualFold(resolved.Host, base.Host) {
		return ""
	}
	if !allowUnsignedNTV2 && isUnsignedNTV2DownloadURL(resolved) {
		return ""
	}
	return resolved.String()
}

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < 32; i++ {
		c := s[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !ok {
			return false
		}
	}
	return true
}

func resolveInboundMediaURL(rawURL string, preferC2C bool, md5Fallback string) (publicURL, unsignedURL string) {
	if direct := NormalizeQQMediaURL(rawURL, false, preferC2C); direct != "" {
		return direct, ""
	}
	if internal := NormalizeQQMediaURL(rawURL, true, preferC2C); internal != "" {
		return "", internal
	}
	if isHex32(md5Fallback) {
		return GChatMediaOrigin + "/gchatpic_new/0/0-0-" + strings.ToUpper(md5Fallback) + "/0", ""
	}
	return "", ""
}

func tryDecodePb(raw []byte) *pb.Map {
	if len(raw) == 0 {
		return nil
	}
	m, err := pb.Decode(raw)
	if err != nil {
		return nil
	}
	return m
}

func trySubMessage(m *pb.Map, field uint32) *pb.Map {
	if m == nil {
		return nil
	}
	sub, err := m.Message(field)
	if err != nil {
		return nil
	}
	return sub
}

func decodeNTMsgInfoMedia(pbElem []byte, businessType uint32) (el model.Element, md5Hex string, unsignedURL string, ok bool) {
	info := tryDecodePb(pbElem)
	if info == nil {
		return model.Element{}, "", "", false
	}
	bodies, err := info.Messages(1)
	if err != nil || len(bodies) == 0 {
		return model.Element{}, "", "", false
	}
	body := bodies[0]
	index := trySubMessage(body, 1)
	fileInfo := trySubMessage(index, 1)
	if index == nil || fileInfo == nil {
		return model.Element{}, "", "", false
	}

	fileSize, _ := fileInfo.Uint64(1)
	fileHash, _ := fileInfo.String(2)
	fileName, _ := fileInfo.String(4)
	typeInfo := trySubMessage(fileInfo, 5)
	var mediaType uint32
	if typeInfo != nil {
		mediaType, _ = typeInfo.Uint32(1)
	}
	fileUUID, _ := index.String(2)
	picURL := ""
	if picInfo := trySubMessage(body, 2); picInfo != nil {
		picURL, _ = picInfo.String(1)
	}
	summary := ""
	if extInfo := trySubMessage(info, 2); extInfo != nil {
		if extPic := trySubMessage(extInfo, 1); extPic != nil {
			summary, _ = extPic.String(2)
		}
	}
	preferC2C := businessType == 10 || businessType == 11 || businessType == 12
	fileID := fileUUID
	if fileID == "" {
		fileID = firstNonEmpty(fileName, fileHash)
	}

	el = model.Element{
		FileID: fileID,
		Name:   fileName,
		Size:   int64(fileSize),
	}

	switch {
	case mediaType == 1 || businessType == 10 || businessType == 20:
		el.Type = model.ElemImage
		el.Summary = summary
		el.URL, unsignedURL = resolveInboundMediaURL(picURL, preferC2C, "")
	case mediaType == 3 || businessType == 12 || businessType == 22:
		el.Type = model.ElemRecord
		if picURL != "" {
			el.URL, unsignedURL = resolveInboundMediaURL(picURL, preferC2C, "")
		}
	case mediaType == 2 || businessType == 11 || businessType == 21:
		el.Type = model.ElemVideo
	default:
		el.Type = model.ElemFile
	}
	return el, fileHash, unsignedURL, true
}

type decodedImageMeta struct {
	md5Hex      string
	isNTV2      bool
	unsignedURL string
}

func imageDedupKey(el model.Element, md5Hex string) string {
	m := strings.ToLower(strings.TrimSpace(md5Hex))
	if isHex32(m) {
		return m
	}
	for _, candidate := range []string{el.Name, el.FileID} {
		s := strings.ToLower(strings.TrimSpace(candidate))
		if len(s) < 32 {
			continue
		}
		stem := s
		if dot := strings.IndexByte(stem, '.'); dot >= 0 {
			stem = stem[:dot]
		}
		if isHex32(stem) {
			return stem
		}
	}
	return ""
}

// DecodeRichTextBody decodes an NTQQ MsgBody (field 1 = rich_text) into BreezeFlow model.Element slices.
func DecodeRichTextBody(msgBody *pb.Map, opts InboundElemOptions) ([]model.Element, []InboundMediaRef, error) {
	richText := trySubMessage(msgBody, 1)
	if richText == nil {
		return nil, nil, nil
	}
	elemsPb, err := richText.Messages(2)
	if err != nil {
		return nil, nil, err
	}

	rawElems := make([]model.Element, 0, len(elemsPb))
	imgMeta := make([]decodedImageMeta, 0, len(elemsPb))

	appendElem := func(el model.Element, meta decodedImageMeta) {
		rawElems = append(rawElems, el)
		imgMeta = append(imgMeta, meta)
	}

	for _, elem := range elemsPb {
		if text := trySubMessage(elem, 1); text != nil {
			content, hasContent := text.String(1)
			if resvBytes, ok := text.Bytes(12); ok {
				if resv := tryDecodePb(resvBytes); resv != nil {
					atType, _ := resv.Uint32(3)
					if atType == 1 {
						appendElem(model.Element{Type: model.ElemAt, UIN: 0, Summary: "全体成员"}, decodedImageMeta{})
						continue
					}
					if atType == 2 {
						atUID, _ := resv.String(9)
						atUIN64, _ := resv.Uint64(4)
						atUIN := safeUINFromUint64(atUIN64)
						if atUIN == 0 && atUID != "" && opts.ResolveUIN != nil {
							if u, ok := opts.ResolveUIN(atUID); ok && u > 0 {
								atUIN = u
							}
						}
						if atUIN > 0 {
							appendElem(model.Element{Type: model.ElemAt, UIN: atUIN, UID: atUID}, decodedImageMeta{})
						} else {
							appendElem(model.Element{Type: model.ElemText, Text: content}, decodedImageMeta{})
						}
						continue
					}
				}
			}
			if attr6, ok := text.Bytes(3); ok && len(attr6) >= 11 {
				if attr6[6] == 1 {
					appendElem(model.Element{Type: model.ElemAt, UIN: 0, Summary: "全体成员"}, decodedImageMeta{})
					continue
				}
				legacyUIN := int64(binary.BigEndian.Uint32(attr6[7:11]))
				if legacyUIN > 0 {
					appendElem(model.Element{Type: model.ElemAt, UIN: legacyUIN}, decodedImageMeta{})
					continue
				}
			}
			if content != "" || hasContent {
				appendElem(model.Element{Type: model.ElemText, Text: content}, decodedImageMeta{})
			}
			continue
		}

		if face := trySubMessage(elem, 2); face != nil {
			id, _ := face.Uint32(1)
			appendElem(model.Element{Type: model.ElemFace, FaceID: int64(id)}, decodedImageMeta{})
			continue
		}

		if notOnlineImg := trySubMessage(elem, 4); notOnlineImg != nil {
			filePath, _ := notOnlineImg.String(1)
			fileLen, _ := notOnlineImg.Uint32(2)
			md5Bytes, _ := notOnlineImg.Bytes(7)
			md5Hex := hex.EncodeToString(md5Bytes)
			rawURL, _ := notOnlineImg.String(15)
			summary := ""
			if extBytes, ok := notOnlineImg.Bytes(29); ok {
				if ext := tryDecodePb(extBytes); ext != nil {
					summary, _ = ext.String(30)
				}
			}
			pubURL, unsignedURL := resolveInboundMediaURL(rawURL, true, md5Hex)
			appendElem(model.Element{
				Type:    model.ElemImage,
				FileID:  firstNonEmpty(filePath, md5Hex),
				Name:    filePath,
				URL:     pubURL,
				Size:    int64(fileLen),
				Summary: summary,
			}, decodedImageMeta{md5Hex: md5Hex, isNTV2: false, unsignedURL: unsignedURL})
			continue
		}

		if customFace := trySubMessage(elem, 8); customFace != nil {
			guid, _ := customFace.String(1)
			filePath, _ := customFace.String(2)
			md5Bytes, _ := customFace.Bytes(13)
			md5Hex := hex.EncodeToString(md5Bytes)
			rawURL, _ := customFace.String(16)
			size, _ := customFace.Uint32(25)
			summary := ""
			if extBytes, ok := customFace.Bytes(34); ok {
				if ext := tryDecodePb(extBytes); ext != nil {
					summary, _ = ext.String(9)
				}
			}
			pubURL, unsignedURL := resolveInboundMediaURL(rawURL, false, md5Hex)
			appendElem(model.Element{
				Type:    model.ElemImage,
				FileID:  firstNonEmpty(filePath, guid, md5Hex),
				Name:    firstNonEmpty(filePath, guid),
				URL:     pubURL,
				Size:    int64(size),
				Summary: summary,
			}, decodedImageMeta{md5Hex: md5Hex, isNTV2: false, unsignedURL: unsignedURL})
			continue
		}

		if richMsg := trySubMessage(elem, 12); richMsg != nil {
			rawBytes, _ := richMsg.Bytes(1)
			rawXML, _ := DecodeRichServicePayload(rawBytes)
			serviceID, _ := richMsg.Uint32(2)
			msgResID, _ := richMsg.String(3)
			if serviceID == 35 && msgResID != "" {
				appendElem(model.Element{Type: model.ElemForward, FileID: msgResID}, decodedImageMeta{})
			} else {
				appendElem(model.Element{Type: model.ElemXML, Text: rawXML, SubType: int64(serviceID)}, decodedImageMeta{})
			}
			continue
		}

		if videoFile := trySubMessage(elem, 19); videoFile != nil {
			uuid, _ := videoFile.String(1)
			name, _ := videoFile.String(3)
			size, _ := videoFile.Uint32(6)
			appendElem(model.Element{
				Type:   model.ElemVideo,
				FileID: firstNonEmpty(uuid, name),
				Name:   name,
				Size:   int64(size),
			}, decodedImageMeta{})
			continue
		}

		if transElem := trySubMessage(elem, 24); transElem != nil {
			if innerBytes, ok := transElem.Bytes(2); ok {
				if inner := tryDecodePb(innerBytes); inner != nil {
					f2, _ := inner.String(2)
					f1, _ := inner.String(1)
					f4, _ := inner.String(4)
					f3, _ := inner.String(3)
					fileID := firstNonEmpty(f2, f1)
					fileName := firstNonEmpty(f4, f3)
					fileSize, _ := inner.Uint64(5)
					if fileID != "" || fileName != "" {
						appendElem(model.Element{
							Type:   model.ElemFile,
							FileID: firstNonEmpty(fileID, fileName),
							Name:   fileName,
							Size:   int64(fileSize),
						}, decodedImageMeta{})
					}
				}
			}
			continue
		}

		if srcMsg := trySubMessage(elem, 45); srcMsg != nil {
			seqs, _ := srcMsg.RepeatedUint64(1)
			var origSeq int64
			if len(seqs) > 0 {
				origSeq = safeUINFromUint64(seqs[0])
			}
			senderUIN64, _ := srcMsg.Uint64(2)
			var mappedID int32
			if origSeq > 0 && opts.ResolveReplyID != nil {
				if id, ok := opts.ResolveReplyID(origSeq); ok {
					mappedID = id
				}
			}
			appendElem(model.Element{
				Type:        model.ElemReply,
				ReplySeq:    origSeq,
				ReplyMsgID:  mappedID,
				ReplySender: safeUINFromUint64(senderUIN64),
			}, decodedImageMeta{})
			continue
		}

		if lightApp := trySubMessage(elem, 51); lightApp != nil {
			rawBytes, _ := lightApp.Bytes(1)
			rawJSON, _ := DecodeRichServicePayload(rawBytes)
			if fwdID := extractMultimsgResID(rawJSON); fwdID != "" {
				appendElem(model.Element{Type: model.ElemForward, FileID: fwdID}, decodedImageMeta{})
			} else {
				appendElem(model.Element{Type: model.ElemJSON, Text: rawJSON}, decodedImageMeta{})
			}
			continue
		}

		if commonElem := trySubMessage(elem, 53); commonElem != nil {
			serviceType, _ := commonElem.Uint32(1)
			pbElem, hasPb := commonElem.Bytes(2)
			businessType, _ := commonElem.Uint32(3)
			if !hasPb {
				continue
			}
			switch serviceType {
			case 33:
				if sub := tryDecodePb(pbElem); sub != nil {
					if faceID, _ := sub.Uint32(1); faceID > 0 {
						appendElem(model.Element{Type: model.ElemFace, FaceID: int64(faceID)}, decodedImageMeta{})
					}
				}
			case 37:
				if sub := tryDecodePb(pbElem); sub != nil {
					if faceID, _ := sub.Uint32(3); faceID > 0 {
						appendElem(model.Element{Type: model.ElemFace, FaceID: int64(faceID)}, decodedImageMeta{})
					}
				}
			case 48:
				if el, md5Hex, unsignedURL, ok := decodeNTMsgInfoMedia(pbElem, businessType); ok {
					appendElem(el, decodedImageMeta{
						md5Hex:      md5Hex,
						isNTV2:      el.FileID != "",
						unsignedURL: unsignedURL,
					})
				}
			case 24:
				if filePb := tryDecodePb(pbElem); filePb != nil {
					fileName, _ := filePb.String(1)
					fileID, _ := filePb.String(2)
					if fileName != "" || fileID != "" {
						appendElem(model.Element{
							Type:   model.ElemFile,
							FileID: firstNonEmpty(fileID, fileName),
							Name:   fileName,
						}, decodedImageMeta{})
					}
				}
			}
		}
	}

	if ptt := trySubMessage(richText, 4); ptt != nil {
		hasRecord := false
		for _, el := range rawElems {
			if el.Type == model.ElemRecord {
				hasRecord = true
				break
			}
		}
		if !hasRecord {
			md5Bytes, _ := ptt.Bytes(4)
			md5Hex := hex.EncodeToString(md5Bytes)
			fileName, _ := ptt.String(5)
			fileSize, _ := ptt.Uint32(6)
			appendElem(model.Element{
				Type:   model.ElemRecord,
				FileID: firstNonEmpty(fileName, md5Hex),
				Name:   fileName,
				Size:   int64(fileSize),
			}, decodedImageMeta{md5Hex: md5Hex})
		}
	}

	// 去重合并同图的旧 CustomFace/NotOnlineImage 与 NTV2 CommonElem #48，保留 NTV2 段。
	deduped := make([]model.Element, 0, len(rawElems))
	dedupMeta := make([]decodedImageMeta, 0, len(rawElems))
	legacyIdxByKey := make(map[string]int)
	ntv2Keys := make(map[string]bool)

	for i, el := range rawElems {
		meta := imgMeta[i]
		if el.Type != model.ElemImage {
			deduped = append(deduped, el)
			dedupMeta = append(dedupMeta, meta)
			continue
		}
		key := imageDedupKey(el, meta.md5Hex)
		if key != "" {
			if meta.isNTV2 {
				ntv2Keys[key] = true
				if prevIdx, exists := legacyIdxByKey[key]; exists {
					deduped[prevIdx] = el
					dedupMeta[prevIdx] = meta
					delete(legacyIdxByKey, key)
					continue
				}
			} else if ntv2Keys[key] {
				continue
			} else if _, exists := legacyIdxByKey[key]; !exists {
				legacyIdxByKey[key] = len(deduped)
			}
		}
		deduped = append(deduped, el)
		dedupMeta = append(dedupMeta, meta)
	}

	var refs []InboundMediaRef
	for i, meta := range dedupMeta {
		if meta.unsignedURL != "" {
			refs = append(refs, InboundMediaRef{
				ElemIndex:   i,
				FileID:      deduped[i].FileID,
				MD5:         meta.md5Hex,
				UnsignedURL: meta.unsignedURL,
			})
		}
	}
	return deduped, refs, nil
}

func extractMultimsgResID(rawJSON string) string {
	if rawJSON == "" || !strings.Contains(rawJSON, "com.tencent.multimsg") {
		return ""
	}
	var obj struct {
		App  string `json:"app"`
		Meta struct {
			Detail struct {
				ResID string `json:"resid"`
			} `json:"detail"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil {
		return ""
	}
	if obj.App == "com.tencent.multimsg" && obj.Meta.Detail.ResID != "" {
		return obj.Meta.Detail.ResID
	}
	return ""
}

// MapGroupRole maps NTQQ routing role values (4=owner, 3=admin, else member).
func MapGroupRole(v uint32) string {
	switch v {
	case 4:
		return "owner"
	case 3:
		return "admin"
	default:
		return "member"
	}
}

// MapSex maps NTQQ sex integers (1=male, 2=female, else unknown).
func MapSex(v uint32) string {
	switch v {
	case 1:
		return "male"
	case 2:
		return "female"
	default:
		return "unknown"
	}
}

func safeUINFromUint64(v uint64) int64 {
	if v == 0 || v > 0x7fffffffffffffff {
		return 0
	}
	return int64(v)
}

// ParseCommonMessage decodes an NTQQ CommonMessage (shared by MsgPush, history, and forward).
func ParseCommonMessage(msg *pb.Map, opts InboundElemOptions) (*ParsedCommonMessage, error) {
	if msg == nil {
		return nil, &pb.DecodeError{Msg: "nil common message"}
	}
	routing := trySubMessage(msg, 1)
	content := trySubMessage(msg, 2)
	body := trySubMessage(msg, 3)

	var (
		fromUIN, toUIN, groupID  int64
		fromUID, toUID           string
		groupCard, groupName     string
		senderNickname           string
		senderRole               = "member"
		msgType, subType, c2cCmd uint32
		msgRandom                uint32
		seq, ntMsgSeq, msgTime   int64
		msgUID                   string
	)

	if routing != nil {
		if v, ok := routing.Uint64(1); ok {
			fromUIN = safeUINFromUint64(v)
		}
		fromUID, _ = routing.String(2)
		if v, ok := routing.Uint64(5); ok {
			toUIN = safeUINFromUint64(v)
		}
		toUID, _ = routing.String(6)
		c2c := trySubMessage(routing, 7)
		group := trySubMessage(routing, 8)
		if group != nil {
			if v, ok := group.Uint64(1); ok {
				groupID = safeUINFromUint64(v)
			}
			groupCard, _ = group.String(4)
			groupName, _ = group.String(7)
			if r, ok := group.Uint32(9); ok {
				senderRole = MapGroupRole(r)
			}
		}
		if c2c != nil {
			senderNickname, _ = c2c.String(1)
		}
		if senderNickname == "" {
			senderNickname = groupCard
		}
	}

	if content != nil {
		msgType, _ = content.Uint32(1)
		subType, _ = content.Uint32(2)
		c2cCmd, _ = content.Uint32(3)
		msgRandom, _ = content.Uint32(4)
		if v, ok := content.Uint64(5); ok {
			seq = safeUINFromUint64(v)
		}
		if v, ok := content.Uint32(6); ok {
			msgTime = int64(v)
		}
		if v, ok := content.Uint64(11); ok {
			ntMsgSeq = safeUINFromUint64(v)
		}
		if v, ok := content.Uint64(12); ok && v > 0 {
			msgUID = fmt.Sprintf("%d", v)
		}
	}

	isGroup := msgType == 82 || groupID > 0
	msgSeq := seq
	if !isGroup && ntMsgSeq > 0 {
		msgSeq = ntMsgSeq
	}

	elems, refs, err := DecodeRichTextBody(body, opts)
	if err != nil {
		return nil, err
	}

	return &ParsedCommonMessage{
		FromUIN:        fromUIN,
		FromUID:        fromUID,
		ToUIN:          toUIN,
		ToUID:          toUID,
		GroupID:        groupID,
		GroupName:      groupName,
		GroupCard:      groupCard,
		SenderNickname: senderNickname,
		SenderRole:     senderRole,
		MsgType:        msgType,
		SubType:        subType,
		C2CCmd:         c2cCmd,
		MsgRandom:      msgRandom,
		Seq:            seq,
		NTMsgSeq:       ntMsgSeq,
		MsgSeq:         msgSeq,
		MsgTime:        msgTime,
		MsgUID:         msgUID,
		Body:           body,
		Elements:       elems,
		MediaRefs:      refs,
	}, nil
}

// BuildMessageEvent projects a ParsedCommonMessage into a normalized BreezeFlow model.Event.
// chatTypeOverride: 0 = infer, 1 = private, 2 = group.
func BuildMessageEvent(parsed *ParsedCommonMessage, selfUIN int64, chatTypeOverride int) model.Event {
	chatType := chatTypeOverride
	if chatType != 1 && chatType != 2 {
		if parsed.MsgType == 82 || parsed.GroupID > 0 {
			chatType = 2
		} else {
			chatType = 1
		}
	}
	isSelf := selfUIN > 0 && parsed.FromUIN == selfUIN
	ts := time.Unix(parsed.MsgTime, 0)
	if parsed.MsgTime <= 0 {
		ts = time.Now()
	}

	if chatType == 2 {
		return model.Event{
			Kind:             model.KindGroupMessage,
			Time:             ts,
			SelfUIN:          selfUIN,
			GroupID:          parsed.GroupID,
			GroupName:        parsed.GroupName,
			PeerID:           parsed.GroupID,
			UserID:           parsed.FromUIN,
			Nick:             parsed.SenderNickname,
			Card:             parsed.GroupCard,
			Role:             parsed.SenderRole,
			Seq:              parsed.MsgSeq,
			NTSeq:            parsed.NTMsgSeq,
			SeqAuthoritative: parsed.MsgSeq > 0,
			Elements:         parsed.Elements,
			SubType:          "normal",
			BySelf:           isSelf,
			Random:           int64(parsed.MsgRandom),
		}
	}

	kind := model.KindFriendMessage
	subType := "friend"
	if parsed.MsgType == 141 {
		kind = model.KindTempMessage
		subType = "group"
	}
	peerID := parsed.FromUIN
	if isSelf && parsed.ToUIN > 0 {
		peerID = parsed.ToUIN
	}
	return model.Event{
		Kind:             kind,
		Time:             ts,
		SelfUIN:          selfUIN,
		GroupID:          parsed.GroupID,
		PeerID:           peerID,
		UserID:           parsed.FromUIN,
		Nick:             parsed.SenderNickname,
		Seq:              parsed.MsgSeq,
		NTSeq:            parsed.NTMsgSeq,
		SeqAuthoritative: parsed.NTMsgSeq > 0,
		Elements:         parsed.Elements,
		SubType:          subType,
		BySelf:           isSelf,
		Random:           int64(parsed.MsgRandom),
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
