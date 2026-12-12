package main

// ser.go — JSON serialization for events and replies pushed back to obrtd.
//
// bridge.js carried its own ser() so cyclic QQ objects did not throw
// JSON.stringify. Go values cannot be cyclic, so json.Marshal is enough here;
// the engine has already read the parts of a native object into plain Go values
// before anything reaches this file.

import "encoding/json"

// marshalAny serializes v for the wire. The error is surfaced so a bad value
// fails a command instead of silently dropping the reply.
func marshalAny(v any) ([]byte, error) {
	return json.Marshal(v)
}

// marshalEvent builds one event frame body: the listener name plus its raw
// arguments, matching the shape bridge.js pushLine produced (name + args array).
func marshalEvent(name string, args []any) ([]byte, error) {
	return json.Marshal(eventBody{Name: name, Args: args})
}

// eventBody is the wire shape of a pushed event. See ipc.go for the frame
// envelope around it.
type eventBody struct {
	Name string `json:"name"`
	Args []any  `json:"args"`
}
