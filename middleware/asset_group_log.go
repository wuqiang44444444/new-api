package middleware

import "strings"

// The identifier may itself authorize a verification lookup. Match the
// decoded path even on unmatched routes or malformed verification queries.
func redactAssetGroupPath(decoded, formatted string) string {
	if strings.HasPrefix(decoded, "/v1/asset-groups/") {
		return "/v1/asset-groups/{id}"
	}
	return formatted
}
