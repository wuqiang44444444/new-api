package middleware

import "github.com/QuantumNous/new-api/setting/system_setting"

// A browser may re-use a grant for many range reads. Bound simultaneous storage
// and provider requests without consuming the video artifact download pool.
var previewLimiter = newTaskArtifactAccessLimiter(system_setting.LoadTaskArtifactAccessLimits())

func AcquireAssetPreview(ip, scope, id string) (func(), bool) {
	return previewLimiter.acquire(ip, scope, id)
}
