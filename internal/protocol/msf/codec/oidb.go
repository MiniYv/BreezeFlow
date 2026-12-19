package codec

import (
	"fmt"

	"obrt/internal/protocol/msf/pb"
)

// Standard NTQQ MSF SSO and OIDB command names.
const (
	CmdPbSendMsg            = "MessageSvc.PbSendMsg"
	CmdPushMsg              = "trpc.msg.olpush.OlPushService.MsgPush"
	CmdLegacyPushMsg        = "trpc.msg.olpush.MsgPushService.PushMsg"
	CmdGroupRecallMsg       = "trpc.msg.msg_svc.MsgService.SsoGroupRecallMsg"
	CmdC2CRecallMsg         = "trpc.msg.msg_svc.MsgService.SsoC2CRecallMsg"
	CmdGetGroupMsg          = "trpc.msg.register_proxy.RegisterProxy.SsoGetGroupMsg"
	CmdGetC2CMsg            = "trpc.msg.register_proxy.RegisterProxy.SsoGetC2cMsg"
	CmdGetPeerSeq           = "trpc.msg.msg_svc.MsgService.SsoGetPeerSeq"
	CmdReadedReport         = "trpc.msg.msg_svc.MsgService.SsoReadedReport"
	CmdGetFriendList        = "OidbSvcTrpcTcp.0xfd4_1"
	CmdGetUserInfo          = "OidbSvcTrpcTcp.0xfe1_2"
	CmdGetGroupList         = "OidbSvcTrpcTcp.0xfe5_2"
	CmdGetGroupInfo         = "OidbSvcTrpcTcp.0x88d_0"
	CmdGetGroupMembers      = "OidbSvcTrpcTcp.0xfe7_3"
	CmdSetGroupBan          = "OidbSvcTrpcTcp.0x1253_1"
	CmdSetGroupWholeBan     = "OidbSvcTrpcTcp.0x89a_0"
	CmdSetGroupKick         = "OidbSvcTrpcTcp.0x8a0_1"
	CmdSetGroupCard         = "OidbSvcTrpcTcp.0x8fc_3"
	CmdSetGroupName         = "OidbSvcTrpcTcp.0x89a_15"
	CmdSetGroupAdmin        = "OidbSvcTrpcTcp.0x1096_1"
	CmdSetGroupSpecialTitle = "OidbSvcTrpcTcp.0x8fc_2"
	CmdSetGroupLeave        = "OidbSvcTrpcTcp.0x1097_1"
	CmdSetEssenceMsg        = "OidbSvcTrpcTcp.0xeac_1"
	CmdDeleteEssenceMsg     = "OidbSvcTrpcTcp.0xeac_2"
	CmdSendPoke             = "OidbSvcTrpcTcp.0xed3_1"
	CmdSendLike             = "OidbSvcTrpcTcp.0x7e5_104"
	CmdSetEmojiLike         = "OidbSvcTrpcTcp.0x9082_1"
	CmdUnsetEmojiLike       = "OidbSvcTrpcTcp.0x9082_2"
	CmdFetchEmojiLike       = "OidbSvcTrpcTcp.0x9083_1"
	CmdSetFriendAddRequest  = "OidbSvcTrpcTcp.0xb5d_44"
	CmdSetGroupAddRequest   = "OidbSvcTrpcTcp.0x10c8_1"
	CmdSetGroupInviteReq    = "OidbSvcTrpcTcp.0x10c8_2"
	CmdGetCookies           = "OidbSvcTrpcTcp.0x102a_0"
	CmdGetClientKey         = "OidbSvcTrpcTcp.0x102a_1"
	CmdSendLongMsg          = "trpc.group.long_msg_interface.MsgService.SsoSendLongMsg"
	CmdRecvLongMsg          = "trpc.group.long_msg_interface.MsgService.SsoRecvLongMsg"
)

// OIDBError represents a non-zero business result in an OIDBSSOPkg response.
type OIDBError struct {
	Cmd     uint32
	SubType uint32
	Result  int32
	ErrMsg  string
}

func (e *OIDBError) Error() string {
	return fmt.Sprintf("oidb 0x%x_%d failed (result=%d): %s", e.Cmd, e.SubType, e.Result, e.ErrMsg)
}

// SSOBusinessError represents a non-zero business result in a non-OIDB SSO response.
type SSOBusinessError struct {
	Cmd    string
	Result int32
	ErrMsg string
}

func (e *SSOBusinessError) Error() string {
	msg := e.ErrMsg
	if msg == "" {
		msg = "unknown"
	}
	return fmt.Sprintf("sso business error (%s, result=%d): %s", e.Cmd, e.Result, msg)
}

// UnsupportedActionError indicates a fail-closed rejection for an unsupported segment or action.
type UnsupportedActionError struct {
	Method string
}

func (e *UnsupportedActionError) Error() string {
	return fmt.Sprintf("msf codec unsupported: %s", e.Method)
}

// OIDBOptions configures OIDBSSOPkg wire encoding.
type OIDBOptions struct {
	// IsUID controls whether OIDBSSOPkg field 12 (=1) is emitted.
	// When false, field 12 is strictly omitted (required by real-device OIDB
	// commands such as 0xfd4_1, 0xfe5_2, 0xfe7_3, 0x1253_1, 0x8fc_3, 0x7e5_104,
	// 0x1096_1, and 0x9083_1).
	IsUID         bool
	ClientVersion string
}

// OIDBPacket holds the decoded fields of an OIDBSSOPkg envelope.
type OIDBPacket struct {
	Cmd           uint32
	SubType       uint32
	Result        int32
	ErrMsg        string
	ClientVersion string
	Body          []byte
	HasUIDFlag    bool
}

// EncodeOIDB encodes an OIDBSSOPkg envelope:
//
//	1=cmd, 2=service_type, 3=result(0), 4=bodybuffer, 12=1 (only when isUID is true).
func EncodeOIDB(cmd, subType uint32, body []byte, isUID bool) []byte {
	return EncodeOIDBWithOptions(cmd, subType, body, OIDBOptions{IsUID: isUID})
}

// EncodeOIDBWithOptions encodes an OIDBSSOPkg envelope with optional client_version and f12 control.
func EncodeOIDBWithOptions(cmd, subType uint32, body []byte, opts OIDBOptions) []byte {
	w := pb.NewWriter()
	w.Varint(1, uint64(cmd)).
		Varint(2, uint64(subType)).
		Varint(3, 0).
		BytesField(4, body)
	if opts.ClientVersion != "" {
		w.String(6, opts.ClientVersion)
	}
	if opts.IsUID {
		w.Varint(12, 1)
	}
	return w.Bytes()
}

// DecodeOIDB decodes an OIDBSSOPkg envelope from wire bytes.
func DecodeOIDB(data []byte) (*OIDBPacket, error) {
	m, err := pb.Decode(data)
	if err != nil {
		return nil, err
	}
	cmd, _ := m.Uint32(1)
	subType, _ := m.Uint32(2)
	result, _ := m.Int32(3)
	body, _ := m.Bytes(4)
	errMsg, _ := m.String(5)
	clientVersion, _ := m.String(6)
	return &OIDBPacket{
		Cmd:           cmd,
		SubType:       subType,
		Result:        result,
		ErrMsg:        errMsg,
		ClientVersion: clientVersion,
		Body:          body,
		HasUIDFlag:    m.Has(12),
	}, nil
}

// DecodeOIDBChecked decodes an OIDBSSOPkg envelope and returns *OIDBError if result != 0.
func DecodeOIDBChecked(expectedCmd, expectedSubType uint32, data []byte) ([]byte, error) {
	pkg, err := DecodeOIDB(data)
	if err != nil {
		return nil, err
	}
	if pkg.Result != 0 {
		cmd := pkg.Cmd
		if cmd == 0 {
			cmd = expectedCmd
		}
		sub := pkg.SubType
		if sub == 0 {
			sub = expectedSubType
		}
		return nil, &OIDBError{
			Cmd:     cmd,
			SubType: sub,
			Result:  pkg.Result,
			ErrMsg:  pkg.ErrMsg,
		}
	}
	return pkg.Body, nil
}

// UnwrapOIDB validates an OIDB response envelope and decodes its inner protobuf body.
func UnwrapOIDB(expectedCmd, expectedSubType uint32, data []byte) (*pb.Map, error) {
	body, err := DecodeOIDBChecked(expectedCmd, expectedSubType, data)
	if err != nil {
		return nil, err
	}
	return pb.Decode(body)
}
