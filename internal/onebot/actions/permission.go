package actions

import "obrt/internal/model"

// LockedActionNames returns the locked local action list from the shared model.
func LockedActionNames() []string { return model.LockedActions() }

// IsLockedAction reports whether an action bypasses permission groups.
func IsLockedAction(name string) bool { return model.IsLockedAction(name) }

// ActionPermissionInfo builds catalog permission metadata for one doc.
func ActionPermissionInfo(d Doc) model.PermissionActionInfo {
	return model.PermissionActionInfo{
		Name:     d.Name,
		Category: d.Category,
		Summary:  d.Summary,
		Locked:   IsLockedAction(d.Name),
	}
}

// DescribePermissionActions lists all registered actions with locked metadata.
func DescribePermissionActions() []model.PermissionActionInfo {
	docs := DescribeAll()
	out := make([]model.PermissionActionInfo, 0, len(docs))
	for _, d := range docs {
		out = append(out, ActionPermissionInfo(d))
	}
	return out
}

// annotateActionCatalog adds locked/selectable flags to bf_list_actions entries.
func annotateActionCatalog(entries []map[string]any) []map[string]any {
	for _, entry := range entries {
		name, _ := entry["name"].(string)
		locked := IsLockedAction(name)
		entry["locked"] = locked
		entry["selectable"] = !locked
	}
	return entries
}
