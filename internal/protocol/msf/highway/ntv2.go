package highway

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"

	"obrt/internal/netsec"
	"obrt/internal/protocol/msf/pb"
)

// MediaKind 标识媒体资源大类。
type MediaKind string

const (
	MediaKindImage  MediaKind = "image"
	MediaKindRecord MediaKind = "record"
	MediaKindVideo  MediaKind = "video"
	MediaKindFile   MediaKind = "file"
)

// ChatType 标识会话场景（私聊=1，群聊=2）。
type ChatType uint32

const (
	ChatTypeC2C   ChatType = 1
	ChatTypeGroup ChatType = 2
)

// MSF 媒体与文件相关 SSO 命令常量。
const (
	CmdHttpConnSession = "HttpConn.0x6ff_501"
	CmdGetRkey         = "OidbSvcTrpcTcp.0x9067_202"

	CmdC2CPicUpload     = "OidbSvcTrpcTcp.0x11c5_100"
	CmdC2CPicDownload   = "OidbSvcTrpcTcp.0x11c5_200"
	CmdGroupPicUpload   = "OidbSvcTrpcTcp.0x11c4_100"
	CmdGroupPicDownload = "OidbSvcTrpcTcp.0x11c4_200"

	CmdC2CPttUpload     = "OidbSvcTrpcTcp.0x126d_100"
	CmdC2CPttDownload   = "OidbSvcTrpcTcp.0x126d_200"
	CmdGroupPttUpload   = "OidbSvcTrpcTcp.0x126e_100"
	CmdGroupPttDownload = "OidbSvcTrpcTcp.0x126e_200"

	CmdC2CVideoUpload     = "OidbSvcTrpcTcp.0x11e9_100"
	CmdC2CVideoDownload   = "OidbSvcTrpcTcp.0x11e9_200"
	CmdGroupVideoUpload   = "OidbSvcTrpcTcp.0x11ea_100"
	CmdGroupVideoDownload = "OidbSvcTrpcTcp.0x11ea_200"

	CmdGroupFileUpload   = "OidbSvcTrpcTcp.0x6d6_0"
	CmdGroupFileResend   = "OidbSvcTrpcTcp.0x6d6_1"
	CmdGroupFileDownload = "OidbSvcTrpcTcp.0x6d6_2"
	CmdGroupFileDelete   = "OidbSvcTrpcTcp.0x6d6_3"
	CmdGroupFileRename   = "OidbSvcTrpcTcp.0x6d6_4"
	CmdGroupFileMove     = "OidbSvcTrpcTcp.0x6d6_5"

	CmdGroupFolderCreate = "OidbSvcTrpcTcp.0x6d7_0"
	CmdGroupFolderDelete = "OidbSvcTrpcTcp.0x6d7_1"
	CmdGroupFolderRename = "OidbSvcTrpcTcp.0x6d7_2"

	CmdGroupFileList  = "OidbSvcTrpcTcp.0x6d8_1"
	CmdGroupFileCount = "OidbSvcTrpcTcp.0x6d8_2"
	CmdGroupFileSpace = "OidbSvcTrpcTcp.0x6d8_3"

	CmdGroupFileForever = "OidbSvcTrpcTcp.0x6d9_0"
	CmdGroupFileFeed    = "OidbSvcTrpcTcp.0x6d9_4"

	CmdPrivateFileDownload = "OidbSvcTrpcTcp.0xe37_1200"
	CmdPrivateFileUpload   = "OidbSvcTrpcTcp.0xe37_1700"

	HighwayCmdIDC2CFile   uint32 = 69
	HighwayCmdIDGroupFile uint32 = 71

	// CommonElem53Field 为 Elem 中 CommonElem 的字段号。
	CommonElem53Field uint32 = 53
	// CommonElemServiceNTV2 为 NTV2 图片/语音/视频的 CommonElem serviceType。
	CommonElemServiceNTV2 uint32 = 48
	// CommonElemServiceFile 为文件卡片的 CommonElem serviceType。
	CommonElemServiceFile uint32 = 24
)

// NTV2MediaSpec 描述特定媒体类型和会话场景下的 OIDB 命令号、Highway commandId 与业务类型映射。
type NTV2MediaSpec struct {
	UploadCmd         string
	UploadOIDB        uint32
	DownloadCmd       string
	DownloadOIDB      uint32
	RequestType       uint32
	BusinessType      uint32
	SceneType         ChatType
	MediaType         uint32
	HighwayCmdID      uint32
	ThumbHighwayCmdID uint32
	ElemBusinessType  uint32
}

// GetNTV2MediaSpec 返回 image/record/video 在私聊/群聊场景下的 NTV2 RichMedia 协议常量映射。
func GetNTV2MediaSpec(kind MediaKind, chatType ChatType) (NTV2MediaSpec, error) {
	if chatType != ChatTypeC2C && chatType != ChatTypeGroup {
		return NTV2MediaSpec{}, newError(ErrCodeUpload, fmt.Sprintf("不支持的 NTV2 会话类型: %d", chatType))
	}
	switch kind {
	case MediaKindImage:
		if chatType == ChatTypeGroup {
			return NTV2MediaSpec{
				UploadCmd:        CmdGroupPicUpload,
				UploadOIDB:       0x11c4,
				DownloadCmd:      CmdGroupPicDownload,
				DownloadOIDB:     0x11c4,
				RequestType:      2,
				BusinessType:     1,
				SceneType:        ChatTypeGroup,
				MediaType:        1,
				HighwayCmdID:     1004,
				ElemBusinessType: 20,
			}, nil
		}
		return NTV2MediaSpec{
			UploadCmd:        CmdC2CPicUpload,
			UploadOIDB:       0x11c5,
			DownloadCmd:      CmdC2CPicDownload,
			DownloadOIDB:     0x11c5,
			RequestType:      2,
			BusinessType:     1,
			SceneType:        ChatTypeC2C,
			MediaType:        1,
			HighwayCmdID:     1003,
			ElemBusinessType: 10,
		}, nil
	case MediaKindRecord:
		if chatType == ChatTypeGroup {
			return NTV2MediaSpec{
				UploadCmd:        CmdGroupPttUpload,
				UploadOIDB:       0x126e,
				DownloadCmd:      CmdGroupPttDownload,
				DownloadOIDB:     0x126e,
				RequestType:      2,
				BusinessType:     3,
				SceneType:        ChatTypeGroup,
				MediaType:        3,
				HighwayCmdID:     1008,
				ElemBusinessType: 22,
			}, nil
		}
		return NTV2MediaSpec{
			UploadCmd:        CmdC2CPttUpload,
			UploadOIDB:       0x126d,
			DownloadCmd:      CmdC2CPttDownload,
			DownloadOIDB:     0x126d,
			RequestType:      2,
			BusinessType:     3,
			SceneType:        ChatTypeC2C,
			MediaType:        3,
			HighwayCmdID:     1007,
			ElemBusinessType: 12,
		}, nil
	case MediaKindVideo:
		if chatType == ChatTypeGroup {
			return NTV2MediaSpec{
				UploadCmd:         CmdGroupVideoUpload,
				UploadOIDB:        0x11ea,
				DownloadCmd:       CmdGroupVideoDownload,
				DownloadOIDB:      0x11ea,
				RequestType:       2,
				BusinessType:      2,
				SceneType:         ChatTypeGroup,
				MediaType:         2,
				HighwayCmdID:      1002,
				ThumbHighwayCmdID: 1006,
				ElemBusinessType:  21,
			}, nil
		}
		return NTV2MediaSpec{
			UploadCmd:         CmdC2CVideoUpload,
			UploadOIDB:        0x11e9,
			DownloadCmd:       CmdC2CVideoDownload,
			DownloadOIDB:      0x11e9,
			RequestType:       2,
			BusinessType:      2,
			SceneType:         ChatTypeC2C,
			MediaType:         2,
			HighwayCmdID:      1001,
			ThumbHighwayCmdID: 1005,
			ElemBusinessType:  11,
		}, nil
	default:
		return NTV2MediaSpec{}, newError(ErrCodeUpload, fmt.Sprintf("不支持的 NTV2 RichMedia 类型: %q", kind))
	}
}

// ============================================================================
// rkey 域名防泄露校验：仅允许 https://*.nt.qq.com.cn 无凭据 443 /download
// ============================================================================

// isTrustedNTV2Host 校验主机名是否为 nt.qq.com.cn 或严格合法的 *.nt.qq.com.cn 子域。
func isTrustedNTV2Host(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || len(h) > 255 {
		return false
	}
	if h == "nt.qq.com.cn" {
		return true
	}
	const suffix = ".nt.qq.com.cn"
	if !strings.HasSuffix(h, suffix) {
		return false
	}
	prefix := h[:len(h)-len(suffix)]
	if prefix == "" {
		return false
	}
	labels := strings.Split(prefix, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func hasASCIIControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// IsTrustedNTV2MediaURL 严格校验 URL 是否为允许携带 rkey 的腾讯 NTV2 下载端点：
// 仅放行 https://(*.nt.qq.com.cn | nt.qq.com.cn)、无 userinfo 凭据、默认/443 端口、路径为 /download。
func IsTrustedNTV2MediaURL(rawURL string) bool {
	if rawURL == "" || hasASCIIControl(rawURL) {
		return false
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if u.Opaque != "" || u.User != nil {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	if !isTrustedNTV2Host(u.Hostname()) {
		return false
	}
	if u.Path != "/download" || u.EscapedPath() != "/download" {
		return false
	}
	return true
}

// NeedsNTV2Rkey 判断 URL 是否为受信任 NTV2 下载地址且尚未携带 rkey 查询参数。
func NeedsNTV2Rkey(rawURL string) bool {
	if !IsTrustedNTV2MediaURL(rawURL) {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return !u.Query().Has("rkey")
}

// AppendRkeyToURL 在严格通过 IsTrustedNTV2MediaURL 校验且原 URL 未含 rkey 时追加 rkey，
// 保留原查询参数与 fragment；任何非白名单/跨源/非 443/带凭据/非 /download URL 原样返回绝不追加。
func AppendRkeyToURL(rawURL, rkeyParam string) string {
	if !IsTrustedNTV2MediaURL(rawURL) {
		return rawURL
	}
	rk := strings.TrimSpace(rkeyParam)
	if rk == "" {
		return rawURL
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return rawURL
	}
	if u.Query().Has("rkey") {
		return rawURL
	}

	clean := strings.TrimLeft(rk, "?&")
	if len(clean) >= 5 && strings.EqualFold(clean[:5], "rkey=") {
		clean = clean[5:]
	}
	clean = strings.TrimSpace(clean)
	if clean == "" || hasASCIIControl(clean) {
		return rawURL
	}

	param := "rkey=" + url.QueryEscape(clean)
	if u.RawQuery == "" {
		u.RawQuery = param
	} else {
		u.RawQuery = u.RawQuery + "&" + param
	}
	return u.String()
}

// NormalizeSafeURLPath 校验下载路径必须为单斜杠开头的相对路径，拒绝协议相对路径 // 与控制字符。
func NormalizeSafeURLPath(rawPath string) (string, error) {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\r\n\x00\\") {
		return "", newError(ErrCodeSSRF, "非法下载路径")
	}
	return p, nil
}

// FormatSafeDownloadHost 校验下载主机名，拦截内网/保留 IP 与非法主机字符。
func FormatSafeDownloadHost(rawHost string) (string, error) {
	host := strings.TrimSpace(rawHost)
	if host == "" || len(host) > 255 || strings.ContainsAny(host, " \t\r\n/@?#\\") {
		return "", newError(ErrCodeSSRF, fmt.Sprintf("非法下载主机名: %q", truncateStr(host, 64)))
	}
	unwrapped := host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		unwrapped = host[1 : len(host)-1]
	}
	if addr, err := netip.ParseAddr(unwrapped); err == nil && addr.IsValid() {
		if netsec.IsPrivateOrReservedIP(unwrapped) || netsec.IsPrivateOrReservedAddr(addr) {
			return "", newError(ErrCodeSSRF, fmt.Sprintf("下载主机名命中内网/保留 IP: %s", unwrapped))
		}
		if addr.Is6() {
			return "[" + addr.String() + "]", nil
		}
		return addr.String(), nil
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return "", newError(ErrCodeSSRF, fmt.Sprintf("非法下载主机名: %q", truncateStr(host, 64)))
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-') {
			return "", newError(ErrCodeSSRF, fmt.Sprintf("非法下载主机名: %q", truncateStr(host, 64)))
		}
	}
	return host, nil
}

// ============================================================================
// NTV2RichMediaHighwayExt 与 CommonElem #53 编解码
// ============================================================================

// NTV2HighwayExtParams 为构造 NTV2RichMediaHighwayExt 所需的输入参数。
type NTV2HighwayExtParams struct {
	FileUUID   string // 可选；留空时自动从 MsgInfoRaw 按 BodyIndex 提取
	UKey       string
	MsgInfoRaw []byte
	SHA1       []byte
	SHA1Blocks [][]byte
	Endpoints  []ServerEndpoint
	BodyIndex  int
	BlockSize  uint32 // 默认 Sha1BlockSize (1 MiB)
}

// NTV2HighwayExt 表示解码后的 NTV2RichMediaHighwayExt 结构。
type NTV2HighwayExt struct {
	FileUUID      string
	UKey          string
	Endpoints     []ServerEndpoint
	MsgInfoBodies [][]byte
	BlockSize     uint32
	FileSHA1s     [][]byte
}

// IsMsgInfoBodyFileExist 检查 msgInfoRaw 中第 bodyIndex 个 MsgInfoBody 是否标记为已存在（秒传）。
func IsMsgInfoBodyFileExist(msgInfoRaw []byte, bodyIndex int) bool {
	if len(msgInfoRaw) == 0 || bodyIndex < 0 {
		return false
	}
	mi, err := pb.Decode(msgInfoRaw)
	if err != nil {
		return false
	}
	bodies := mi.RepeatedBytes(1)
	if bodyIndex >= len(bodies) {
		return false
	}
	bodyMap, err := pb.Decode(bodies[bodyIndex])
	if err != nil {
		return false
	}
	exist, _ := bodyMap.Bool(5)
	return exist
}

// BuildNTV2HighwayExtendInfo 编码 NTV2RichMediaHighwayExt（ReqDataHighwayHead.f3）：
// f1=fileUuid, f2=uKey, f5=network.ipv4s, f6=repeated msgInfoBody,
// f10=blockSize(1 MiB), f11.f1=repeated fileSha1（每 1 MiB 小端中间态 + 末尾大端终态）。
func BuildNTV2HighwayExtendInfo(params NTV2HighwayExtParams) []byte {
	var bodies [][]byte
	fileUUID := params.FileUUID
	if len(params.MsgInfoRaw) > 0 {
		if mi, err := pb.Decode(params.MsgInfoRaw); err == nil {
			bodies = mi.RepeatedBytes(1)
			if fileUUID == "" && len(bodies) > 0 {
				idx := params.BodyIndex
				if idx < 0 || idx >= len(bodies) {
					idx = 0
				}
				if selMap, err := pb.Decode(bodies[idx]); err == nil && selMap.Has(1) {
					if idxNode, err := selMap.Message(1); err == nil && idxNode != nil {
						if u, ok := idxNode.String(2); ok {
							fileUUID = u
						}
					}
				}
			}
		}
	}

	w := pb.NewWriter().String(1, fileUUID).String(2, params.UKey)

	var v4List []ServerEndpoint
	for _, ep := range params.Endpoints {
		if ep.IP == "" {
			continue
		}
		if ep.Family == 4 || (!strings.ContainsRune(ep.IP, ':')) {
			v4List = append(v4List, ep)
			if len(v4List) == 8 {
				break
			}
		}
	}
	netList := v4List
	if len(netList) == 0 {
		for _, ep := range params.Endpoints {
			if ep.IP != "" {
				netList = []ServerEndpoint{ep}
				break
			}
		}
	}
	if len(netList) > 0 {
		w.Message(5, func(netW *pb.Writer) {
			for _, ep := range netList {
				port := ep.Port
				if port <= 0 || port > 65535 {
					port = 80
				}
				netW.Message(1, func(item *pb.Writer) {
					item.Message(1, func(d *pb.Writer) {
						d.Bool(1, true).String(2, ep.IP)
					}).Varint(2, uint64(port))
				})
			}
		})
	}

	for _, body := range bodies {
		if len(body) > 0 {
			w.BytesField(6, body)
		}
	}

	blockSize := params.BlockSize
	if blockSize == 0 {
		blockSize = Sha1BlockSize
	}
	w.Varint(10, uint64(blockSize))

	var sha1Entries [][]byte
	if len(params.SHA1Blocks) > 0 {
		sha1Entries = params.SHA1Blocks
	} else if len(params.SHA1) > 0 {
		sha1Entries = [][]byte{params.SHA1}
	}
	if len(sha1Entries) > 0 {
		w.Message(11, func(h *pb.Writer) {
			for _, entry := range sha1Entries {
				if len(entry) > 0 {
					h.BytesField(1, entry)
				}
			}
		})
	}
	return w.Bytes()
}

// DecodeNTV2HighwayExtendInfo 解码 NTV2RichMediaHighwayExt。
func DecodeNTV2HighwayExtendInfo(raw []byte) (*NTV2HighwayExt, error) {
	m, err := pb.Decode(raw)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 NTV2RichMediaHighwayExt 失败", err)
	}
	out := &NTV2HighwayExt{}
	if v, ok := m.String(1); ok {
		out.FileUUID = v
	}
	if v, ok := m.String(2); ok {
		out.UKey = v
	}
	if m.Has(5) {
		netMap, err := m.Message(5)
		if err != nil {
			return nil, wrapError(ErrCodeFrame, "解码 NTV2RichMediaHighwayExt.network 失败", err)
		}
		if netMap != nil {
			items, err := netMap.Messages(1)
			if err != nil {
				return nil, wrapError(ErrCodeFrame, "解码 NTV2RichMediaHighwayExt.network.ipv4s 失败", err)
			}
			for _, item := range items {
				if item == nil || !item.Has(1) {
					continue
				}
				dom, err := item.Message(1)
				if err != nil || dom == nil {
					continue
				}
				ipStr, _ := dom.String(2)
				portU32, _ := item.Uint32(2)
				if ipStr != "" {
					fam := 4
					if strings.ContainsRune(ipStr, ':') {
						fam = 6
					}
					proto := "http"
					if portU32 == 443 {
						proto = "https"
					}
					out.Endpoints = append(out.Endpoints, ServerEndpoint{
						IP:       ipStr,
						Port:     int(portU32),
						Protocol: proto,
						Family:   fam,
					})
				}
			}
		}
	}
	for _, b := range m.RepeatedBytes(6) {
		out.MsgInfoBodies = append(out.MsgInfoBodies, cloneBytes(b))
	}
	if v, ok := m.Uint32(10); ok {
		out.BlockSize = v
	}
	if m.Has(11) {
		hMap, err := m.Message(11)
		if err != nil {
			return nil, wrapError(ErrCodeFrame, "解码 NTV2RichMediaHighwayExt.hash 失败", err)
		}
		if hMap != nil {
			for _, b := range hMap.RepeatedBytes(1) {
				out.FileSHA1s = append(out.FileSHA1s, cloneBytes(b))
			}
		}
	}
	return out, nil
}

// CommonElem53 描述 NTQQ 消息 Elem.f53 (CommonElem) 结构。
type CommonElem53 struct {
	ServiceType  uint32 // f1: 48=NTV2 富媒体, 24=文件
	PbElem       []byte // f2: msgInfoRaw 或文件载荷
	BusinessType uint32 // f3: 10/20(图), 11/21(视频), 12/22(语音), 0(文件)
}

// EncodeCommonElem53 将 CommonElem53 封装为完整的 NTQQ Elem 字节流（外层 field 53）。
func EncodeCommonElem53(ce CommonElem53) []byte {
	return pb.NewWriter().Message(CommonElem53Field, func(w *pb.Writer) {
		w.Varint(1, uint64(ce.ServiceType)).
			BytesField(2, ce.PbElem).
			Varint(3, uint64(ce.BusinessType))
	}).Bytes()
}

// DecodeCommonElem53 从完整 Elem（包含 field 53）解码 CommonElem53。
func DecodeCommonElem53(elemRaw []byte) (*CommonElem53, error) {
	root, err := pb.Decode(elemRaw)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 Elem 失败", err)
	}
	if !root.Has(CommonElem53Field) {
		return nil, newError(ErrCodeFrame, "Elem 缺少 CommonElem #53")
	}
	ce, err := root.Message(CommonElem53Field)
	if err != nil || ce == nil {
		return nil, wrapError(ErrCodeFrame, "解码 CommonElem #53 失败", err)
	}
	svc, _ := ce.Uint32(1)
	payload, _ := ce.Bytes(2)
	biz, _ := ce.Uint32(3)
	return &CommonElem53{
		ServiceType:  svc,
		PbElem:       cloneBytes(payload),
		BusinessType: biz,
	}, nil
}

// UploadedMediaElemInput 为构造已上传媒体 CommonElem #53 的输入。
type UploadedMediaElemInput struct {
	Kind         MediaKind
	BusinessType uint32
	FileName     string
	FileID       string
	MsgInfoRaw   []byte
}

// BuildUploadedMediaElem 将已上传媒体结果编码为 NTQQ CommonElem #53：
// - NTV2 image/record/video -> serviceType=48, pbElem=msgInfoRaw, businessType=10/20/11/21/12/22
// - file -> serviceType=24, pbElem={f1: fileName, f2: fileId}, businessType=0
func BuildUploadedMediaElem(in UploadedMediaElemInput) ([]byte, error) {
	if in.Kind == MediaKindFile {
		if strings.TrimSpace(in.FileID) == "" {
			return nil, newError(ErrCodeUpload, "BuildUploadedMediaElem(file): 缺少 fileId")
		}
		inner := pb.NewWriter().String(1, in.FileName).String(2, in.FileID).Bytes()
		return EncodeCommonElem53(CommonElem53{
			ServiceType:  CommonElemServiceFile,
			PbElem:       inner,
			BusinessType: 0,
		}), nil
	}
	if len(in.MsgInfoRaw) == 0 {
		return nil, newError(ErrCodeUpload, fmt.Sprintf("BuildUploadedMediaElem(%s): 缺少 msgInfoRaw", in.Kind))
	}
	return EncodeCommonElem53(CommonElem53{
		ServiceType:  CommonElemServiceNTV2,
		PbElem:       in.MsgInfoRaw,
		BusinessType: in.BusinessType,
	}), nil
}

// ============================================================================
// NTV2 RichMedia Upload / Download / GetRkey OIDB 编解码（纯 pb 自包含）
// ============================================================================

// NTV2UploadFileInfo 描述 NTV2 上传请求中的单个文件（主文件或视频缩略图）元信息。
type NTV2UploadFileInfo struct {
	FileSize    uint64
	MD5Hex      string
	SHA1Hex     string
	FileName    string
	PicFormat   uint32
	HasPicFmt   bool
	VideoFormat uint32
	HasVideoFmt bool
	VoiceFormat uint32
	HasVoiceFmt bool
	Width       uint32
	Height      uint32
	DurationSec uint32
	Original    bool
	SubFileType uint32
}

// NTV2UploadRequest 描述一次 NTV2 RichMedia 上传申请（subCmd=100）。
type NTV2UploadRequest struct {
	Kind           MediaKind
	ChatType       ChatType
	PeerID         uint64
	PeerUID        string
	File           NTV2UploadFileInfo
	Thumb          *NTV2UploadFileInfo
	Summary        string
	SubType        uint32
	ClientRandomID uint32
}

// NTV2UploadResponse 描述解码后的 NTV2 上传响应（uKey 为空表示秒传）。
type NTV2UploadResponse struct {
	UKey         string
	UKeyTTLSec   uint32
	Endpoints    []ServerEndpoint
	MsgSeq       uint32
	MsgInfoRaw   []byte
	CompatQMsg   []byte
	SubFileUKeys map[uint32]string
}

// NTV2DownloadRequest 描述一次 NTV2 RichMedia 下载链接申请（subCmd=200）。
type NTV2DownloadRequest struct {
	Kind     MediaKind
	ChatType ChatType
	PeerID   uint64
	PeerUID  string
	FileUUID string
	FileSize uint64
	MD5Hex   string
	FileName string
}

// NTV2DownloadResponse 描述解码后的 NTV2 下载响应。
type NTV2DownloadResponse struct {
	URL        string
	Domain     string
	URLPath    string
	RKeyParam  string
	RKeyTTLSec uint32
}

// RkeyResponse 描述 OidbSvcTrpcTcp.0x9067_202 返回的私聊/群聊 rkey。
type RkeyResponse struct {
	PrivateKey  string
	GroupKey    string
	ExpiredTime int64
	TTLSec      uint64
}

func encodeOIDBPackage(cmd, subType uint32, body []byte, isUID bool) []byte {
	w := pb.NewWriter().
		Varint(1, uint64(cmd)).
		Varint(2, uint64(subType)).
		BytesField(4, body)
	if isUID {
		w.Varint(12, 1)
	}
	return w.Bytes()
}

func decodeOIDBPackage(cmd, subType uint32, raw []byte) (*pb.Map, error) {
	outer, err := pb.Decode(raw)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, fmt.Sprintf("解码 OIDB 0x%x_%d 外层包失败", cmd, subType), err)
	}
	if res, ok := outer.Int32(3); ok && res != 0 {
		errMsg, _ := outer.String(5)
		return nil, newError(ErrCodeUpload, fmt.Sprintf("OIDB 0x%x_%d 返回错误 result=%d msg=%s", cmd, subType, res, errMsg))
	}
	body, _ := outer.Bytes(4)
	inner, err := pb.Decode(body)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, fmt.Sprintf("解码 OIDB 0x%x_%d 内层体失败", cmd, subType), err)
	}
	return inner, nil
}

func sanitizeBaseName(raw string, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "base64:") || strings.HasPrefix(lower, "data:") ||
		strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") {
		return fallback
	}
	// 统一按 '/' 与 '\' 剥离目录部分，防本地路径泄露到协议报文。
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	base := path.Base(normalized)
	var b strings.Builder
	b.Grow(len(base))
	for i := 0; i < len(base); i++ {
		c := base[i]
		if c < 0x20 || strings.ContainsRune(`<>:"/\|?*`, rune(c)) {
			b.WriteByte('_')
		} else {
			b.WriteByte(c)
		}
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" || clean == "." || clean == ".." {
		return fallback
	}
	if len(clean) > 120 {
		clean = clean[:120]
	}
	return clean
}

func writeNTV2ReqHead(w *pb.Writer, spec NTV2MediaSpec, subCmd uint32, chatType ChatType, peerID uint64, peerUID string) {
	w.Message(1, func(head *pb.Writer) {
		head.Message(1, func(common *pb.Writer) {
			common.Varint(1, 1).Varint(2, uint64(subCmd))
		}).Message(2, func(scene *pb.Writer) {
			scene.Varint(101, uint64(spec.RequestType)).
				Varint(102, uint64(spec.BusinessType)).
				Varint(200, uint64(spec.SceneType))
			if chatType == ChatTypeGroup {
				scene.Message(202, func(grp *pb.Writer) {
					grp.Varint(1, peerID)
				})
			} else {
				scene.Message(201, func(c2c *pb.Writer) {
					c2c.Varint(1, 2)
					if peerUID != "" {
						c2c.String(2, peerUID)
					}
				})
			}
		}).Message(3, func(client *pb.Writer) {
			client.Varint(1, 2)
		})
	})
}

func writeNTV2FileInfo(w *pb.Writer, mediaType uint32, info NTV2UploadFileInfo) {
	w.Varint(1, info.FileSize).
		String(2, strings.ToLower(info.MD5Hex)).
		String(3, strings.ToLower(info.SHA1Hex)).
		String(4, sanitizeBaseName(info.FileName, "file.bin")).
		Message(5, func(ft *pb.Writer) {
			ft.Varint(1, uint64(mediaType))
			if info.HasPicFmt || info.PicFormat != 0 {
				ft.Varint(2, uint64(info.PicFormat))
			}
			if info.HasVideoFmt || info.VideoFormat != 0 {
				ft.Varint(3, uint64(info.VideoFormat))
			}
			if info.HasVoiceFmt || info.VoiceFormat != 0 {
				ft.Varint(4, uint64(info.VoiceFormat))
			}
		})
	if info.Width > 0 {
		w.Varint(6, uint64(info.Width))
	}
	if info.Height > 0 {
		w.Varint(7, uint64(info.Height))
	}
	if info.DurationSec > 0 {
		w.Varint(8, uint64(info.DurationSec))
	}
	orig := uint64(0)
	if info.Original {
		orig = 1
	}
	w.Varint(9, orig)
}

func randomClientID() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		v := binary.BigEndian.Uint32(b[:]) & 0x7fffffff
		if v > 0 {
			return v
		}
	}
	return 1
}

// EncodeNTV2UploadRequest 编码 NTV2 RichMedia 上传 OIDB 请求包。
func EncodeNTV2UploadRequest(req NTV2UploadRequest) (cmd string, oidb uint32, packet []byte, err error) {
	spec, err := GetNTV2MediaSpec(req.Kind, req.ChatType)
	if err != nil {
		return "", 0, nil, err
	}
	randID := req.ClientRandomID
	if randID == 0 {
		randID = randomClientID()
	}

	body := pb.NewWriter()
	writeNTV2ReqHead(body, spec, 100, req.ChatType, req.PeerID, req.PeerUID)
	// 实机已证：NTV2RichMediaReq.upload 位于 field 2。
	body.Message(2, func(up *pb.Writer) {
		up.Message(1, func(item *pb.Writer) {
			item.Message(1, func(fi *pb.Writer) {
				writeNTV2FileInfo(fi, spec.MediaType, req.File)
			}).Varint(2, uint64(req.File.SubFileType))
		})
		if req.Thumb != nil {
			thumbSubType := req.Thumb.SubFileType
			if thumbSubType == 0 {
				thumbSubType = 100
			}
			up.Message(1, func(item *pb.Writer) {
				item.Message(1, func(fi *pb.Writer) {
					writeNTV2FileInfo(fi, 1, *req.Thumb)
				}).Varint(2, uint64(thumbSubType))
			})
		}
		sceneIdx := uint64(1)
		if req.ChatType == ChatTypeGroup {
			sceneIdx = 2
		}
		up.Bool(2, true).
			Bool(3, false).
			Varint(4, uint64(randID)).
			Varint(5, sceneIdx).
			Message(6, func(ext *pb.Writer) {
				switch req.Kind {
				case MediaKindImage:
					ext.Message(1, func(picExt *pb.Writer) {
						picExt.Varint(1, uint64(req.SubType))
						if req.Summary != "" {
							picExt.String(2, req.Summary)
						}
					})
				case MediaKindVideo:
					ext.Message(2, func(vidExt *pb.Writer) {
						vidExt.Varint(1, 0)
					})
				default:
					ext.Message(3, func(pttExt *pb.Writer) {
						pttExt.Varint(1, 0).Varint(2, 0)
					})
				}
				ext.Varint(10, 0)
			})
	})

	return spec.UploadCmd, spec.UploadOIDB, encodeOIDBPackage(spec.UploadOIDB, 100, body.Bytes(), true), nil
}

// DecodeNTV2UploadResponse 解码 NTV2 RichMedia 上传 OIDB 响应。
func DecodeNTV2UploadResponse(kind MediaKind, chatType ChatType, buf []byte) (*NTV2UploadResponse, error) {
	spec, err := GetNTV2MediaSpec(kind, chatType)
	if err != nil {
		return nil, err
	}
	root, err := decodeOIDBPackage(spec.UploadOIDB, 100, buf)
	if err != nil {
		return nil, err
	}
	if root.Has(1) {
		respHead, err := root.Message(1)
		if err == nil && respHead != nil {
			if ret, ok := respHead.Int32(2); ok && ret != 0 {
				msg, _ := respHead.String(3)
				return nil, newError(ErrCodeUpload, fmt.Sprintf("NTV2 0x%x_100 返回错误 ret=%d msg=%s", spec.UploadOIDB, ret, msg))
			}
		}
	}

	var up *pb.Map
	if root.Has(2) {
		up, err = root.Message(2)
	} else if root.Has(3) {
		up, err = root.Message(3)
	}
	if err != nil || up == nil {
		return nil, newError(ErrCodeUpload, "NTV2 RichMedia 上传响应缺少 upload 子体")
	}

	var endpoints []ServerEndpoint
	v4List, err := up.Messages(3)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 NTV2 IPv4 节点失败", err)
	}
	for _, v4 := range v4List {
		if v4 == nil {
			continue
		}
		ipRaw, ok := v4.Uint64(1)
		portU32, _ := v4.Uint32(2)
		if ok && ipRaw > 0 && ipRaw <= 0xffffffff && portU32 >= 1 && portU32 <= 65535 {
			proto := "http"
			if portU32 == 443 {
				proto = "https"
			}
			endpoints = append(endpoints, ServerEndpoint{
				IP:       Uint32LEToIPv4(uint32(ipRaw)),
				Port:     int(portU32),
				Protocol: proto,
				Family:   4,
			})
		}
	}

	v6List, err := up.Messages(4)
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 NTV2 IPv6 节点失败", err)
	}
	for _, v6 := range v6List {
		if v6 == nil {
			continue
		}
		ipBytes, ok := v6.Bytes(1)
		portU32, _ := v6.Uint32(2)
		if ok && len(ipBytes) == 16 && portU32 >= 1 && portU32 <= 65535 {
			ipStr, ierr := IPv6BytesToString(ipBytes)
			if ierr != nil {
				continue
			}
			proto := "http"
			if portU32 == 443 {
				proto = "https"
			}
			endpoints = append(endpoints, ServerEndpoint{
				IP:       ipStr,
				Port:     int(portU32),
				Protocol: proto,
				Family:   6,
			})
		}
	}

	subFileUKeys := make(map[uint32]string)
	subField := uint32(10)
	if !up.Has(10) && up.Has(9) {
		subField = 9
	}
	if sfList, err := up.Messages(subField); err == nil {
		for _, sf := range sfList {
			if sf == nil {
				continue
			}
			st, _ := sf.Uint32(1)
			sk, _ := sf.String(2)
			if sk != "" {
				subFileUKeys[st] = sk
			}
		}
	}

	uKey, _ := up.String(1)
	uKeyTTL, _ := up.Uint32(2)
	msgSeq, _ := up.Uint32(5)
	msgInfoRaw, _ := up.Bytes(6)
	compatQMsg, _ := up.Bytes(8)

	return &NTV2UploadResponse{
		UKey:         uKey,
		UKeyTTLSec:   uKeyTTL,
		Endpoints:    endpoints,
		MsgSeq:       msgSeq,
		MsgInfoRaw:   cloneBytes(msgInfoRaw),
		CompatQMsg:   cloneBytes(compatQMsg),
		SubFileUKeys: subFileUKeys,
	}, nil
}

// EncodeNTV2DownloadRequest 编码 NTV2 RichMedia 下载链接 OIDB 请求包（field 3, store_id=5）。
func EncodeNTV2DownloadRequest(req NTV2DownloadRequest) (cmd string, oidb uint32, packet []byte, err error) {
	spec, err := GetNTV2MediaSpec(req.Kind, req.ChatType)
	if err != nil {
		return "", 0, nil, err
	}
	body := pb.NewWriter()
	writeNTV2ReqHead(body, spec, 200, req.ChatType, req.PeerID, req.PeerUID)
	body.Message(3, func(dl *pb.Writer) {
		dl.Message(1, func(node *pb.Writer) {
			node.Message(1, func(fi *pb.Writer) {
				if req.FileSize > 0 {
					fi.Varint(1, req.FileSize)
				}
				if req.MD5Hex != "" {
					fi.String(2, strings.ToLower(req.MD5Hex))
				}
				if req.FileName != "" {
					fi.String(4, sanitizeBaseName(req.FileName, "file.bin"))
				}
				fi.Message(5, func(ft *pb.Writer) {
					ft.Varint(1, uint64(spec.MediaType))
				})
			}).String(2, req.FileUUID).Varint(3, 5)
		}).Message(2, func(ext *pb.Writer) {
			if req.Kind == MediaKindImage {
				ext.Message(1, func(p *pb.Writer) {
					p.Varint(1, 0)
				})
			}
		})
	})
	return spec.DownloadCmd, spec.DownloadOIDB, encodeOIDBPackage(spec.DownloadOIDB, 200, body.Bytes(), true), nil
}

// DecodeNTV2DownloadResponse 解码 NTV2 RichMedia 下载响应，严格经过域名安全与 rkey 防跨源泄露校验。
func DecodeNTV2DownloadResponse(kind MediaKind, chatType ChatType, buf []byte) (*NTV2DownloadResponse, error) {
	spec, err := GetNTV2MediaSpec(kind, chatType)
	if err != nil {
		return nil, err
	}
	root, err := decodeOIDBPackage(spec.DownloadOIDB, 200, buf)
	if err != nil {
		return nil, err
	}
	if root.Has(1) {
		respHead, err := root.Message(1)
		if err == nil && respHead != nil {
			if ret, ok := respHead.Int32(2); ok && ret != 0 {
				msg, _ := respHead.String(3)
				return nil, newError(ErrCodeUpload, fmt.Sprintf("NTV2 0x%x_200 返回错误 ret=%d msg=%s", spec.DownloadOIDB, ret, msg))
			}
		}
	}

	var dl *pb.Map
	if root.Has(3) {
		dl, err = root.Message(3)
	} else if root.Has(2) {
		dl, err = root.Message(2)
	}
	if err != nil {
		return nil, wrapError(ErrCodeFrame, "解码 NTV2 下载子体失败", err)
	}
	if dl == nil {
		return &NTV2DownloadResponse{}, nil
	}
	rKeyParam, _ := dl.String(1)
	rKeyTTL, _ := dl.Uint32(2)
	var domain, urlPath string
	if dl.Has(3) {
		if info, ierr := dl.Message(3); ierr == nil && info != nil {
			domain, _ = info.String(1)
			urlPath, _ = info.String(2)
		}
	}
	if domain == "" || urlPath == "" {
		return &NTV2DownloadResponse{
			Domain:     domain,
			URLPath:    urlPath,
			RKeyParam:  rKeyParam,
			RKeyTTLSec: rKeyTTL,
		}, nil
	}
	safeHost, err := FormatSafeDownloadHost(domain)
	if err != nil {
		return nil, err
	}
	safePath, err := NormalizeSafeURLPath(urlPath)
	if err != nil {
		return nil, err
	}
	baseURL := "https://" + safeHost + safePath
	return &NTV2DownloadResponse{
		URL:        AppendRkeyToURL(baseURL, rKeyParam),
		Domain:     domain,
		URLPath:    urlPath,
		RKeyParam:  rKeyParam,
		RKeyTTLSec: rKeyTTL,
	}, nil
}

// EncodeGetRkeyRequest 编码 OidbSvcTrpcTcp.0x9067_202 rkey 请求包。
func EncodeGetRkeyRequest() []byte {
	body := pb.NewWriter().
		Message(1, func(reqHead *pb.Writer) {
			reqHead.Message(1, func(c *pb.Writer) {
				c.Varint(1, 1).Varint(2, 202)
			}).Message(2, func(s *pb.Writer) {
				s.Varint(101, 0).Varint(102, 0).Varint(200, 0)
			})
		}).
		Message(4, func(rkeyReq *pb.Writer) {
			rkeyReq.Varint(1, 10).Varint(1, 20)
		}).
		Bytes()
	return encodeOIDBPackage(0x9067, 202, body, true)
}

// DecodeGetRkeyResponse 解码 OidbSvcTrpcTcp.0x9067_202 响应。
func DecodeGetRkeyResponse(buf []byte, now time.Time) (*RkeyResponse, error) {
	root, err := decodeOIDBPackage(0x9067, 202, buf)
	if err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now()
	}
	var privateKey, groupKey string
	ttlSec := uint64(3600)
	var minPositiveTTL uint64

	if root.Has(4) {
		rkeyRsp, err := root.Message(4)
		if err != nil {
			return nil, wrapError(ErrCodeFrame, "解码 rkey 响应失败", err)
		}
		if rkeyRsp != nil {
			items, err := rkeyRsp.Messages(1)
			if err != nil {
				return nil, wrapError(ErrCodeFrame, "解码 rkey 项失败", err)
			}
			for _, item := range items {
				if item == nil {
					continue
				}
				keyStr, _ := item.String(1)
				rawTTL, ok := item.Uint64(2)
				ttl := uint64(3600)
				if ok && rawTTL > 0 && rawTTL <= 86400*30 {
					ttl = rawTTL
				}
				typeVal, _ := item.Uint64(5)
				if ttl > 0 && (minPositiveTTL == 0 || ttl < minPositiveTTL) {
					minPositiveTTL = ttl
				}
				switch typeVal {
				case 10, 1:
					if keyStr != "" {
						privateKey = keyStr
					}
				case 20, 2:
					if keyStr != "" {
						groupKey = keyStr
					}
				default:
					if keyStr != "" {
						if privateKey == "" {
							privateKey = keyStr
						} else if groupKey == "" {
							groupKey = keyStr
						}
					}
				}
			}
		}
	}
	if minPositiveTTL > 0 {
		ttlSec = minPositiveTTL
	}
	if groupKey == "" {
		groupKey = privateKey
	}
	return &RkeyResponse{
		PrivateKey:  privateKey,
		GroupKey:    groupKey,
		ExpiredTime: now.Unix() + int64(ttlSec),
		TTLSec:      ttlSec,
	}, nil
}
