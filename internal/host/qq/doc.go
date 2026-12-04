// Package qq is the host-side bridge: it finds the QQ process, injects the BreezeFlow
// hook module, and exposes the module's named pipe as a session.Endpoint.
// It must not import onebot, transport, uiapi or boot.
package qq
