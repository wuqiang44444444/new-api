package dto

import (
	"net/url"

	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
)

const AssetActionVersion = kitdto.AssetActionVersion

// ParseAssetActionQuery is shared by dispatch and evidence eligibility. An
// arbitrary POST to the site root must not qualify as a media operation.
func ParseAssetActionQuery(raw string) (string, []string) {
	query, err := url.ParseQuery(raw)
	if err != nil || len(query) != 2 || len(query["Action"]) != 1 ||
		len(query["Version"]) != 1 || query.Get("Version") != AssetActionVersion {
		return "", nil
	}
	action := query.Get("Action")
	switch action {
	case "CreateAssetGroup":
		return action, []string{"Model", "Name", "Description", "GroupType"}
	case "GetAssetGroup", "GetAsset", "DeleteAsset":
		return action, []string{"Model", "Id"}
	case "CreateAsset":
		return action, []string{"Model", "Name", "GroupId", "AssetType", "URL", "AssetKind"}
	case "ListAssetGroups":
		return action, []string{"Model", "PageNumber", "PageSize", "Name", "GroupType", "Filter", "MaxResults", "SortBy", "SortOrder", "ProjectName"}
	case "ListAssets":
		return action, []string{"Model", "PageNumber", "PageSize", "Name", "GroupId", "AssetType", "Status", "Filter", "MaxResults", "SortBy", "SortOrder", "ProjectName"}
	case "UpdateAsset":
		return action, []string{"Model", "Id", "Name"}
	case "CreateVisualValidateSession":
		return action, []string{"Model", "CallbackURL"}
	case "GetVisualValidateResult":
		return action, []string{"Model", "BytedToken"}
	default:
		return "", nil
	}
}
