package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
)

type upstreamList struct {
	groups model.AssetGroupListFilter
	assets model.AssetListFilter
}

func assetFilterLabel(value string, labels map[string]string) string {
	if labels == nil {
		return value
	}
	for key, label := range labels {
		if value == label {
			return key
		}
	}
	return ""
}

// Keep provider IDs byte-exact. An empty or malformed array must never
// silently turn a restricted query into an unfiltered one.
func assetFilterValues(value gjson.Result, labels map[string]string) ([]string, bool) {
	if !value.IsArray() {
		return nil, false
	}
	var values []string
	valid := true
	value.ForEach(func(_, v gjson.Result) bool {
		if v.Type != gjson.String || strings.TrimSpace(v.Str) == "" || len(values) >= 100 {
			valid = false
			return false
		}
		entry := assetFilterLabel(v.Str, labels)
		if entry == "" {
			valid = false
			return false
		}
		values = append(values, entry)
		return true
	})
	return values, valid && len(values) > 0
}

func parseUpstreamList(action string, input map[string]string) (upstreamList, bool) {
	var out upstreamList
	if project, ok := input["ProjectName"]; ok && project != "default" {
		return out, false
	}
	if by, ok := input["SortBy"]; ok && by != "CreateTime" {
		return out, false
	}
	order, ordered := input["SortOrder"]
	if ordered && order != "Asc" && order != "Desc" {
		return out, false
	}
	page, hasPage := input["PageNumber"]
	size, hasSize := input["PageSize"]
	if max, ok := input["MaxResults"]; ok {
		if hasSize {
			return out, false
		}
		size, hasSize = max, true
	}
	f := &out.groups
	f.Page, f.PageSize = assetPage(page, hasPage, 1), assetPage(size, hasSize, 20)
	if input["SortBy"] != "" || ordered || input["Filter"] != "" || input["MaxResults"] != "" {
		f.SortByCreateTime = true
		f.Ascending = order == "Asc"
	}
	if raw, ok := input["Filter"]; ok {
		valid := true
		gjson.Parse(raw).ForEach(func(k, v gjson.Result) bool {
			valid = out.addFilter(action, input, k.Str, v)
			return valid
		})
		if !valid {
			return out, false
		}
	}
	if strings.ContainsRune(input["Name"], 0) {
		return out, false
	}
	f.Name = input["Name"]
	if kind, ok := input["GroupType"]; ok {
		switch kind {
		case "AIGC":
			f.GroupKind = model.AssetKindGeneral
		case "RealPerson":
			f.GroupKind = model.AssetKindRealPerson
		default:
			return out, false
		}
	}
	if action == "ListAssetGroups" {
		return out, true
	}
	a := &out.assets
	a.Page, a.PageSize, a.Name = f.Page, f.PageSize, f.Name
	a.UpstreamListOptions = f.UpstreamListOptions
	a.GroupKind = f.GroupKind
	a.GroupID = input["GroupId"]
	a.MediaType = assetFilterLabel(input["AssetType"], actionAssetTypes)
	a.Status = assetFilterLabel(input["Status"], actionAssetStatuses)
	return out, input["Status"] == actionAssetStatuses[a.Status] && input["AssetType"] == actionAssetTypes[a.MediaType]
}

// Claim the legacy key even for an array, so duplicate keys and conflicting
// aliases fail in either order without flattening opaque IDs into a string.
func (list *upstreamList) addFilter(action string, input map[string]string, field string, value gjson.Result) bool {
	key := field
	switch field {
	case "GroupIds":
		key = "GroupId"
	case "Statuses":
		key = "Status"
	case "AssetTypes":
		key = "AssetType"
	}
	if _, exists := input[key]; exists {
		return false
	}
	input[key] = value.Str
	var ok bool
	switch field {
	case "GroupType", "Name":
		return value.Type == gjson.String
	case "GroupIds":
		list.groups.GroupIDs, ok = assetFilterValues(value, nil)
	case "Status", "AssetType":
		return action == "ListAssets" && value.Type == gjson.String && value.Str != ""
	case "Statuses":
		list.assets.Statuses, ok = assetFilterValues(value, actionAssetStatuses)
		return action == "ListAssets" && ok
	case "AssetTypes":
		list.assets.MediaTypes, ok = assetFilterValues(value, actionAssetTypes)
		return action == "ListAssets" && ok
	}
	return ok
}
