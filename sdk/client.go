package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

type transport interface {
	Call(ctx context.Context, action string, params any) (Response, error)
	Close() error
}

type Client struct {
	tr      transport
	timeout time.Duration
}

func DialHTTP(opt HTTPOptions) (*Client, error) {
	tr, err := newHTTPTransport(opt)
	if err != nil {
		return nil, err
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Client{tr: tr, timeout: timeout}, nil
}

func DialWS(opt WSOptions) (*Client, error) {
	tr, err := newWSTransport(opt)
	if err != nil {
		return nil, err
	}
	return &Client{tr: tr, timeout: 10 * time.Second}, nil
}

func (c *Client) Call(action string, params map[string]any) (Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()
	return c.CallContext(ctx, action, params)
}

func (c *Client) CallContext(ctx context.Context, action string, params map[string]any) (Response, error) {
	if params == nil {
		params = map[string]any{}
	}
	res, err := c.tr.Call(ctx, action, params)
	if err != nil {
		return Response{}, err
	}
	if err := asAPIError(res); err != nil {
		return res, err
	}
	return res, nil
}

func (c *Client) GetStatus() (Status, error) {
	var out Status
	if err := c.decode("get_status", nil, &out); err != nil {
		return Status{}, err
	}
	return out, nil
}

func (c *Client) GetLoginInfo() (LoginInfo, error) {
	var out LoginInfo
	if err := c.decode("get_login_info", nil, &out); err != nil {
		return LoginInfo{}, err
	}
	return out, nil
}

func (c *Client) GetVersionInfo() (VersionInfo, error) {
	var out VersionInfo
	if err := c.decode("get_version_info", nil, &out); err != nil {
		return VersionInfo{}, err
	}
	return out, nil
}

func (c *Client) decode(action string, params map[string]any, out any) error {
	res, err := c.Call(action, params)
	if err != nil {
		return err
	}
	if len(res.Data) == 0 {
		return fmt.Errorf("sdk: %s returned empty data", action)
	}
	if err := json.Unmarshal(res.Data, out); err != nil {
		return fmt.Errorf("sdk: decode %s data: %w", action, err)
	}
	return nil
}

func (c *Client) SendGroupMsg(groupID int64, msg Message) (int32, error) {
	return c.messageID("send_group_msg", map[string]any{"group_id": groupID, "message": msg})
}

func (c *Client) SendPrivateMsg(userID int64, msg Message) (int32, error) {
	return c.messageID("send_private_msg", map[string]any{"user_id": userID, "message": msg})
}

type Target struct {
	GroupID int64
	UserID  int64
}

func (c *Client) SendMsg(target Target, msg Message) (int32, error) {
	params := map[string]any{"message": msg}
	switch {
	case target.GroupID > 0 && target.UserID > 0:
		params["message_type"] = "private"
		params["group_id"] = target.GroupID
		params["user_id"] = target.UserID
	case target.GroupID > 0:
		params["message_type"] = "group"
		params["group_id"] = target.GroupID
	case target.UserID > 0:
		params["message_type"] = "private"
		params["user_id"] = target.UserID
	default:
		return 0, fmt.Errorf("sdk: Target requires GroupID or UserID")
	}
	return c.messageID("send_msg", params)
}

func (c *Client) DeleteMsg(messageID int32) error {
	_, err := c.Call("delete_msg", map[string]any{"message_id": messageID})
	return err
}

func (c *Client) messageID(action string, params map[string]any) (int32, error) {
	var out struct {
		MessageID int32 `json:"message_id"`
	}
	if err := c.decode(action, params, &out); err != nil {
		return 0, err
	}
	return out.MessageID, nil
}

func (c *Client) Close() error { return c.tr.Close() }
