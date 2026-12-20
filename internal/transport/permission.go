package transport

import (
	"obrt/internal/manager/permission"
	"obrt/internal/model"
)

// endpointPrincipal identifies the inbound onebot endpoint calling an action.
// It is always attached by the transport, so no request path is trusted.
func endpointPrincipal(instanceID, endpointID, groupID string) model.Principal {
	if groupID == "" {
		groupID = permission.DefaultGroupID
	}
	return model.Principal{
		Protocol: "onebot", InstanceID: instanceID, EndpointID: endpointID,
		PermissionGroupID: groupID,
	}
}
